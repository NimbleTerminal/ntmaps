package tiles3d

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strings"
	"sync"

	"nimbleterminal.dev/nt3d"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	nt3dmesh "nimbleterminal.dev/nt3d/mesh"
	nt3dgltf "nimbleterminal.dev/nt3d/mesh/gltf"
	"nimbleterminal.dev/ntmaps/city"
)

// Stats summarizes the current frame's 3D Tiles selection and loaded state.
type Stats struct {
	SelectedTiles  int
	LoadingTiles   int
	LoadedTiles    int
	LoadedBytes    int64
	TrianglesDrawn int
	MaxSSE         float64
	Origin         city.Geodetic
	Attribution    string
}

type decodedPiece struct {
	geom      nt3d.Geometry
	rtcOffset city.Vec3
	triangles int
}

type tileRuntime struct {
	id             int
	baseURI        string
	geometricError float64
	refineAdd      bool
	worldECEF      Mat4d
	tileToENU      Mat4d
	bound          Bound
	contentURIs    []string
	children       []*tileRuntime

	state     tileLoadState
	loadErr   error
	bytes     int64
	triangles int
	nodeIDs   []nt3d.NodeID
	visible   bool
}

type tileLoadState uint8

const (
	tileUnloaded tileLoadState = iota
	tileLoading
	tileLoaded
	tileFailed
)

// LoadResult is delivered by async load workers back to the main Update goroutine.
type LoadResult struct {
	TileID  int
	Pieces  []decodedPiece
	Subtree *Tileset
	SubBase string
	Bytes   int64
	Err     error
}

// Manager traverses an OGC 3D Tiles 1.1 hierarchy, computes screen-space error,
// streams glTF/b3dm content, and manages nodes on an nt3d.Scene.
type Manager struct {
	Scene       *nt3d.Scene
	Fetcher     Fetcher
	ENU         city.ENU
	enuFromECEF Mat4d
	MaxSSE      float64

	root         *tileRuntime
	byID         map[int]*tileRuntime
	nextID       int
	attributions []string
	loadedBytes  int64
	loadedTiles  int
	selected     int
	loading      int
	drawnTris    int

	mu      sync.Mutex
	pending map[int]bool
}

// Options configures a Manager.
type Options struct {
	// Origin overrides the local ENU origin; nil anchors ENU at the root tile's center.
	Origin *city.Geodetic
	// MaxSSE is the maximum screen-space error in pixels before refining (default 16).
	MaxSSE float64
}

// Open loads the root tileset.json and prepares a Manager over scene.
func Open(ctx context.Context, scene *nt3d.Scene, fetcher Fetcher, rootURI string, opts Options) (*Manager, error) {
	if scene == nil {
		scene = nt3d.NewScene()
	}
	raw, err := fetcher.Fetch(ctx, rootURI)
	if err != nil {
		return nil, err
	}
	ts, err := ParseTileset(raw)
	if err != nil {
		return nil, err
	}

	rootWorld := Identity4d()
	if ts.Root.Transform != nil {
		rootWorld = Mat4d(*ts.Root.Transform)
	}
	var origin city.Geodetic
	if opts.Origin != nil {
		origin = *opts.Origin
	} else {
		centerECEF := ecefCenter(ts.Root.BoundingVolume, rootWorld)
		g, ok := city.ECEFToGeodetic(centerECEF)
		if !ok {
			return nil, fmt.Errorf("tiles3d: invalid root ECEF center %+v", centerECEF)
		}
		origin = g
	}
	enu := city.ENU{Origin: origin}
	ecefFromENU := Mat4d(enu.Matrix())
	enuFromECEF, ok := ecefFromENU.InverseAffine()
	if !ok {
		return nil, fmt.Errorf("tiles3d: singular ENU matrix at %+v", origin)
	}
	maxSSE := opts.MaxSSE
	if maxSSE <= 0 {
		maxSSE = 16
	}
	m := &Manager{
		Scene:       scene,
		Fetcher:     fetcher,
		ENU:         enu,
		enuFromECEF: enuFromECEF,
		MaxSSE:      maxSSE,
		byID:        make(map[int]*tileRuntime),
		pending:     make(map[int]bool),
	}
	if attr := ts.Asset.Attribution(); attr != "" {
		m.attributions = []string{attr}
	}
	m.root = m.buildRuntime(ts.Root, rootURI, Identity4d(), false)
	return m, nil
}

func (m *Manager) buildRuntime(t Tile, baseURI string, parentECEF Mat4d, parentAdd bool) *tileRuntime {
	world := parentECEF
	if t.Transform != nil {
		world = parentECEF.Mul(Mat4d(*t.Transform))
	}
	refineAdd := parentAdd
	switch strings.ToUpper(t.Refine) {
	case "ADD":
		refineAdd = true
	case "REPLACE":
		refineAdd = false
	}
	tileToENU := m.enuFromECEF.Mul(world)
	m.nextID++
	rt := &tileRuntime{
		id:             m.nextID,
		baseURI:        baseURI,
		geometricError: t.GeometricError,
		refineAdd:      refineAdd,
		worldECEF:      world,
		tileToENU:      tileToENU,
		bound:          boundInENU(t.BoundingVolume, tileToENU, m.ENU),
		contentURIs:    t.contents(),
	}
	if len(rt.contentURIs) == 0 {
		rt.state = tileLoaded // router node with no payload of its own
	}
	m.byID[rt.id] = rt
	for _, ch := range t.Children {
		rt.children = append(rt.children, m.buildRuntime(ch, baseURI, world, refineAdd))
	}
	return rt
}

// RootBound returns the root tile's bounding volume in ENU meters.
func (m *Manager) RootBound() Bound { return m.root.bound }

// Stats returns a snapshot of traversal and load counters.
func (m *Manager) Stats() Stats {
	return Stats{
		SelectedTiles:  m.selected,
		LoadingTiles:   m.loading,
		LoadedTiles:    m.loadedTiles,
		LoadedBytes:    m.loadedBytes,
		TrianglesDrawn: m.drawnTris,
		MaxSSE:         m.MaxSSE,
		Origin:         m.ENU.Origin,
		Attribution:    strings.Join(m.attributions, " · "),
	}
}

// Select updates tile LOD selection for camera and viewportHeight (in pixels),
// toggling node visibilities on m.Scene and returning tile IDs that need loading.
func (m *Manager) Select(camera nt3d.Camera, viewportHeight int) []int {
	if viewportHeight <= 0 {
		viewportHeight = 720
	}
	fov := camera.YFOV
	if fov <= 0 {
		fov = math.Pi / 4
	}
	sseScale := float64(viewportHeight) / (2 * math.Tan(fov*0.5))
	eye := camera.WorldEye()

	wantVisible := make(map[int]bool)
	var toLoad []int
	queue := func(rt *tileRuntime) {
		if rt.state == tileUnloaded {
			rt.state = tileLoading
			toLoad = append(toLoad, rt.id)
		}
	}

	var visit func(rt *tileRuntime) bool
	visit = func(rt *tileRuntime) bool {
		dist := rt.bound.DistanceTo(eye)
		sse := math.Inf(1)
		if dist > 1e-6 {
			sse = rt.geometricError * sseScale / dist
		} else if rt.geometricError == 0 {
			sse = 0
		}
		refine := len(rt.children) > 0 && sse > m.MaxSSE
		if !refine {
			if len(rt.contentURIs) > 0 {
				queue(rt)
				if rt.state == tileLoaded {
					wantVisible[rt.id] = true
					return true
				}
				return false
			}
			// Contentless router whose geometricError met threshold: show children if any.
			if len(rt.children) == 0 {
				return true
			}
		}

		if rt.refineAdd {
			if len(rt.contentURIs) > 0 {
				queue(rt)
				if rt.state == tileLoaded {
					wantVisible[rt.id] = true
				}
			}
			for _, ch := range rt.children {
				visit(ch)
			}
			return true
		}

		// REPLACE refinement: check whether every child subtree is ready to display.
		allChildrenReady := true
		childVis := make(map[int]bool)
		var collectChild func(c *tileRuntime) bool
		collectChild = func(c *tileRuntime) bool {
			cdist := c.bound.DistanceTo(eye)
			csse := math.Inf(1)
			if cdist > 1e-6 {
				csse = c.geometricError * sseScale / cdist
			} else if c.geometricError == 0 {
				csse = 0
			}
			if len(c.children) > 0 && (csse > m.MaxSSE || len(c.contentURIs) == 0) {
				if c.refineAdd && len(c.contentURIs) > 0 {
					queue(c)
					if c.state == tileLoaded {
						childVis[c.id] = true
					}
				}
				subReady := true
				for _, gc := range c.children {
					if !collectChild(gc) {
						subReady = false
					}
				}
				if subReady {
					return true
				}
				if len(c.contentURIs) > 0 {
					queue(c)
					if c.state == tileLoaded {
						childVis[c.id] = true
						return true
					}
				}
				return false
			}
			if len(c.contentURIs) == 0 {
				return true
			}
			queue(c)
			if c.state == tileLoaded {
				childVis[c.id] = true
				return true
			}
			return false
		}

		for _, ch := range rt.children {
			if !collectChild(ch) {
				allChildrenReady = false
			}
		}
		if allChildrenReady || len(rt.contentURIs) == 0 {
			for id := range childVis {
				wantVisible[id] = true
			}
			return allChildrenReady
		}
		// Keep loaded parent visible until every needed REPLACE child finishes loading.
		queue(rt)
		if rt.state == tileLoaded {
			wantVisible[rt.id] = true
			return true
		}
		for id := range childVis {
			wantVisible[id] = true
		}
		return false
	}

	visit(m.root)

	selected, loading, tris := 0, 0, 0
	for _, rt := range m.byID {
		if rt.state == tileLoading {
			loading++
		}
		vis := wantVisible[rt.id]
		if vis {
			selected++
			tris += rt.triangles
		}
		if rt.visible != vis {
			rt.visible = vis
			for _, nid := range rt.nodeIDs {
				_ = m.Scene.SetVisible(nid, vis)
			}
		}
	}
	m.selected = selected
	m.loading = loading
	m.drawnTris = tris
	return toLoad
}

// FetchTile runs off the main goroutine to download and decode one tile's content.
func (m *Manager) FetchTile(ctx context.Context, tileID int) LoadResult {
	rt, ok := m.byID[tileID]
	if !ok {
		return LoadResult{TileID: tileID, Err: fmt.Errorf("tiles3d: unknown tile %d", tileID)}
	}
	var pieces []decodedPiece
	var totalBytes int64
	for _, ref := range rt.contentURIs {
		uri, err := resolveURI(rt.baseURI, ref)
		if err != nil {
			return LoadResult{TileID: tileID, Err: err}
		}
		raw, err := m.Fetcher.Fetch(ctx, uri)
		if err != nil {
			return LoadResult{TileID: tileID, Err: err}
		}
		totalBytes += int64(len(raw))

		trimmed := bytes.TrimLeft(raw, " \t\r\n")
		if strings.HasSuffix(strings.ToLower(strings.SplitN(uri, "?", 2)[0]), ".json") ||
			(len(trimmed) > 0 && trimmed[0] == '{' && !strings.HasSuffix(strings.ToLower(uri), ".gltf")) {
			ts, err := ParseTileset(raw)
			if err != nil {
				return LoadResult{TileID: tileID, Err: err}
			}
			return LoadResult{TileID: tileID, Subtree: &ts, SubBase: uri, Bytes: totalBytes}
		}

		var rtc [3]float64
		payload := raw
		if len(raw) >= 4 && string(raw[:4]) == "b3dm" {
			payload, rtc, err = UnwrapB3DM(raw)
			if err != nil {
				return LoadResult{TileID: tileID, Err: err}
			}
		}
		opts := &nt3dmesh.Options{
			MaxBytes: MaxPayloadBytes,
			Open: func(side string) ([]byte, error) {
				sideURI, err := resolveURI(uri, side)
				if err != nil {
					return nil, err
				}
				return m.Fetcher.Fetch(ctx, sideURI)
			},
		}
		model, err := nt3dgltf.Decode(payload, opts)
		if err != nil {
			return LoadResult{TileID: tileID, Err: err}
		}
		for _, obj := range model.Objects {
			g := obj.Geometry
			offset := city.Vec3{X: rtc[0], Y: rtc[1], Z: rtc[2]}
			// Recenter meshes authored directly at ECEF magnitudes so float32 vertices stay exact.
			if g.Bounds.IsValid() {
				cx := float64(g.Bounds.Min.X+g.Bounds.Max.X) * 0.5
				cy := float64(g.Bounds.Min.Y+g.Bounds.Max.Y) * 0.5
				cz := float64(g.Bounds.Min.Z+g.Bounds.Max.Z) * 0.5
				if math.Sqrt(cx*cx+cy*cy+cz*cz) > 10_000 {
					shift := nt3dmath.Vec3{X: float32(cx), Y: float32(cy), Z: float32(cz)}
					for i := range g.Vertices {
						g.Vertices[i].Position = g.Vertices[i].Position.Sub(shift)
					}
					for i := range g.Points {
						g.Points[i].Position = g.Points[i].Position.Sub(shift)
					}
					for i := range g.Lines {
						g.Lines[i].Position = g.Lines[i].Position.Sub(shift)
					}
					g.Bounds = nt3d.GeometryBounds(g)
					offset.X += cx
					offset.Y += cy
					offset.Z += cz
				}
			}
			pieces = append(pieces, decodedPiece{
				geom:      g,
				rtcOffset: offset,
				triangles: len(g.Indices) / 3,
			})
		}
	}
	return LoadResult{TileID: tileID, Pieces: pieces, Bytes: totalBytes}
}

// Apply attaches a completed LoadResult onto m.Scene on the main goroutine.
func (m *Manager) Apply(res LoadResult) error {
	rt, ok := m.byID[res.TileID]
	if !ok {
		return nil
	}
	if res.Err != nil {
		rt.state = tileFailed
		rt.loadErr = res.Err
		return res.Err
	}
	if res.Subtree != nil {
		if len(m.byID) < maxTileNodes {
			if attr := res.Subtree.Asset.Attribution(); attr != "" && !containsFold(m.attributions, attr) {
				m.attributions = append(m.attributions, attr)
			}
			subRoot := m.buildRuntime(res.Subtree.Root, res.SubBase, rt.worldECEF, rt.refineAdd)
			rt.children = append(rt.children, subRoot)
		}
		rt.contentURIs = nil
		rt.state = tileLoaded
		return nil
	}

	origin, local := rt.tileToENU.DecomposeToNode()
	for idx, p := range res.Pieces {
		name := fmt.Sprintf("tile-%d-%d", rt.id, idx)
		nid, err := m.Scene.Add(nt3d.Root, name)
		if err != nil {
			rt.state = tileFailed
			return err
		}
		pieceOrigin := origin
		if p.rtcOffset != (city.Vec3{}) {
			shifted := rt.tileToENU.TransformPoint(p.rtcOffset)
			pieceOrigin = [3]float64{shifted.X, shifted.Y, shifted.Z}
		}
		if err := m.Scene.SetNodeOrigin(nid, pieceOrigin); err != nil {
			_ = m.Scene.Remove(nid)
			rt.state = tileFailed
			return err
		}
		if err := m.Scene.SetTransform(nid, local); err != nil {
			_ = m.Scene.Remove(nid)
			rt.state = tileFailed
			return err
		}
		if err := m.Scene.SetNodeGeometry(nid, p.geom); err != nil {
			_ = m.Scene.Remove(nid)
			rt.state = tileFailed
			return err
		}
		_ = m.Scene.SetVisible(nid, rt.visible)
		rt.nodeIDs = append(rt.nodeIDs, nid)
		rt.triangles += p.triangles
	}
	rt.bytes = res.Bytes
	rt.state = tileLoaded
	m.loadedBytes += res.Bytes
	m.loadedTiles++
	return nil
}

// LoadSync synchronously resolves and loads every tile required for camera and
// viewportHeight, iterating until REPLACE children settle (used by -snapshot and tests).
func (m *Manager) LoadSync(ctx context.Context, camera nt3d.Camera, viewportHeight int) error {
	for range maxTilesetDepth + 4 {
		ids := m.Select(camera, viewportHeight)
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			res := m.FetchTile(ctx, id)
			if err := m.Apply(res); err != nil {
				return err
			}
		}
	}
	m.Select(camera, viewportHeight)
	return nil
}
