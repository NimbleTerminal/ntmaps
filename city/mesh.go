package city

import (
	"fmt"
	"image/color"
	"maps"
	"math"
	"slices"
)

type Vec3 struct{ X, Y, Z float64 }
type Vertex struct {
	Position, Normal Vec3
	Color            color.RGBA
}
type Mesh struct {
	Vertices []Vertex
	Indices  []uint32
}
type Volume struct {
	ID, Name  string
	Tags      map[string]string
	Footprint []Vec3
	Holes     [][]Vec3
	Min, Max  Vec3
	Height    Height
	Mesh      Mesh
}

// Issue is a building or footprint that was left out, and why. Its JSON
// keys are part of the district sidecar format.
type Issue struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}
type Stats struct{ Recorded, Levels, Default, Superseded int }
type Scene struct {
	Projection  Projection
	Datum       float64 // Elevation in meters at Projection.Origin subtracted from local Z (0 when flat).
	Ground      [4]Vec3
	Terrain     Mesh // Subdivided (TerrainGrid+1)^2 terrain mesh when Elevation succeeds; empty when flat.
	TerrainGrid int  // Number of terrain cells per axis; 0 when flat.
	Buildings   []Volume
	Roads       [][]Vec3 // All clipped highway segments, for rendering.
	Driveable   []Way
	Footways    []Way
	Sidewalks   []Way
	Plazas      []Way
	Crosswalks  []Way
	Issues      []Issue
	Stats       Stats
	Min, Max    Vec3
}

func (s Scene) Scale() float64 {
	return 2 / max(s.Max.X-s.Min.X, s.Max.Y-s.Min.Y, s.Max.Z-s.Min.Z, .001)
}

// Normalize uses the same uniform centering as the viewer's chart adapter.
func (s Scene) Normalize(p Vec3) Vec3 {
	k := s.Scale()
	return Vec3{(p.X - (s.Min.X+s.Max.X)/2) * k, (p.Y - (s.Min.Y+s.Max.Y)/2) * k, (p.Z - (s.Min.Z+s.Max.Z)/2) * k}
}

// Build compiles immutable meshes once, outside camera updates. Explicit heights
// are orange, floor estimates blue, defaults gray. Flat roofs preserve total height.
func Build(d Dataset, policy HeightPolicy) (Scene, error) {
	return BuildWithOptions(d, policy, BuildOptions{})
}

// BuildOptions budgets input ways and emitted building geometry. Zero fields
// select defaults; negative or nonfinite values are invalid. MaxHeight clamps
// resolved heights in meters. SynthesizeSidewalks adds approximate parallel paths.
// When Elevation is non-nil, BuildWithOptions subdivides the ground into a
// TerrainGrid × TerrainGrid heightfield mesh (default 32, max 256), drapes
// roads onto the terrain, and seats buildings onto local ground elevation.
type BuildOptions struct {
	MaxBuildings, MaxRoads, MaxTriangles int
	MaxHeight                            float64
	SynthesizeSidewalks                  bool
	Elevation                            ElevationFunc
	TerrainGrid                          int
}

func (o BuildOptions) defaults() (BuildOptions, error) {
	if o.MaxBuildings < 0 || o.MaxRoads < 0 || o.MaxTriangles < 0 || !finite(o.MaxHeight) || o.MaxHeight < 0 || o.TerrainGrid < 0 || o.TerrainGrid > maxTerrainGrid {
		return o, fmt.Errorf("city: invalid build limits")
	}
	if o.MaxBuildings == 0 {
		o.MaxBuildings = 2000
	}
	if o.MaxRoads == 0 {
		o.MaxRoads = 4000
	}
	if o.MaxTriangles == 0 {
		o.MaxTriangles = 200000
	}
	if o.MaxHeight == 0 {
		o.MaxHeight = 1000
	}
	if o.TerrainGrid == 0 {
		o.TerrainGrid = defaultTerrainGrid
	}
	return o, nil
}

// BuildWithOptions builds a scene with explicit resource budgets.
func BuildWithOptions(d Dataset, policy HeightPolicy, options BuildOptions) (Scene, error) {
	options, err := options.defaults()
	if err != nil {
		return Scene{}, err
	}
	s := Scene{Projection: Projection{d.Bounds.Center()}}
	if err := d.Bounds.Validate(); err != nil {
		return s, err
	}
	if err := policy.Validate(); err != nil {
		return s, err
	}
	drawn := 0
	for _, b := range d.Buildings {
		if !b.Outline {
			drawn++
		}
	}
	if drawn > options.MaxBuildings {
		return s, fmt.Errorf("city: too many buildings")
	}
	if len(d.Roads) > options.MaxRoads {
		return s, fmt.Errorf("city: too many roads")
	}
	west, south := s.Projection.Project(Coordinate{d.Bounds.South, d.Bounds.West})
	east, north := s.Projection.Project(Coordinate{d.Bounds.North, d.Bounds.East})
	rings := make([][]Vec3, len(d.Buildings))
	holes := make([][][]Vec3, len(d.Buildings))
	for i, b := range d.Buildings {
		if b.Outline {
			// Its parts are drawn in its place.
			s.Stats.Superseded++
			continue
		}
		ring, err := footprint(b.Footprint, s.Projection)
		if err != nil {
			s.Issues = append(s.Issues, Issue{b.ID, err.Error()})
			continue
		}
		if len(b.Holes) > 0 {
			hs, err := validateHoles(ring, b.Holes, s.Projection)
			if err != nil {
				s.Issues = append(s.Issues, Issue{b.ID, err.Error()})
				continue
			}
			holes[i] = hs
		}
		rings[i] = ring
	}

	superseded := make([]bool, len(d.Buildings))
	parentOutline := make([]int, len(d.Buildings))
	for i := range parentOutline {
		parentOutline[i] = -1
	}
	for i, b := range d.Buildings {
		if b.Part || rings[i] == nil {
			continue
		}
		ring, bHoles := rings[i], holes[i]
		for j, part := range d.Buildings {
			if !part.Part || rings[j] == nil {
				continue
			}
			inside := true
			for _, p := range rings[j] {
				if !containsWithHoles(ring, bHoles, p) {
					inside = false
					break
				}
			}
			if inside {
				superseded[i] = true
				if parentOutline[j] < 0 {
					parentOutline[j] = i
				}
			}
		}
	}

	roofPolys := make([][]Vec3, len(d.Buildings))
	roofIndices := make([][]uint32, len(d.Buildings))
	footMinX, footMinY := west, south
	footMaxX, footMaxY := east, north
	validBuildings := 0
	for i, b := range d.Buildings {
		ring := rings[i]
		if ring == nil {
			continue
		}
		if superseded[i] {
			s.Stats.Superseded++
			continue
		}
		bHoles := holes[i]
		roofPoly := ring
		if len(bHoles) > 0 {
			var err error
			roofPoly, err = bridgeHoles(ring, bHoles)
			if err != nil {
				s.Issues = append(s.Issues, Issue{b.ID, err.Error()})
				continue
			}
		}
		indices, err := triangulate(roofPoly)
		if err != nil {
			s.Issues = append(s.Issues, Issue{b.ID, err.Error()})
			continue
		}
		roofPolys[i] = roofPoly
		roofIndices[i] = indices
		validBuildings++
		for _, p := range ring {
			footMinX = min(footMinX, p.X)
			footMinY = min(footMinY, p.Y)
			footMaxX = max(footMaxX, p.X)
			footMaxY = max(footMaxY, p.Y)
		}
	}

	groundMinX, groundMinY := west, south
	groundMaxX, groundMaxY := east, north
	// Expand the ground plane whenever complete building footprints straddle
	// the neighborhood boundary so border buildings sit on ground rather than void.
	if validBuildings > 0 && (footMinX < west || footMaxX > east || footMinY < south || footMaxY > north) {
		const apron = 14.0
		groundMinX = min(west, footMinX-apron)
		groundMinY = min(south, footMinY-apron)
		groundMaxX = max(east, footMaxX+apron)
		groundMaxY = max(north, footMaxY+apron)
	}

	s.Ground = [4]Vec3{
		{groundMinX, groundMinY, -terrainSurfaceBias},
		{groundMaxX, groundMinY, -terrainSurfaceBias},
		{groundMaxX, groundMaxY, -terrainSurfaceBias},
		{groundMinX, groundMaxY, -terrainSurfaceBias},
	}
	s.Min, s.Max = Vec3{groundMinX, groundMinY, -terrainSurfaceBias}, Vec3{groundMaxX, groundMaxY, 0}

	if options.Elevation != nil {
		if datum, terrain, ok := buildTerrain(s.Projection, groundMinX, groundMinY, groundMaxX, groundMaxY, options.TerrainGrid, options.Elevation); ok {
			s.Datum = datum
			s.Terrain = terrain
			s.TerrainGrid = options.TerrainGrid
			stride := options.TerrainGrid + 1
			s.Ground = [4]Vec3{
				terrain.Vertices[0].Position,
				terrain.Vertices[options.TerrainGrid].Position,
				terrain.Vertices[options.TerrainGrid*stride+options.TerrainGrid].Position,
				terrain.Vertices[options.TerrainGrid*stride].Position,
			}
			first := terrain.Vertices[0].Position
			s.Min, s.Max = first, Vec3{first.X, first.Y, first.Z + terrainSurfaceBias}
			for _, v := range terrain.Vertices {
				p := v.Position
				s.Min = Vec3{min(s.Min.X, p.X), min(s.Min.Y, p.Y), min(s.Min.Z, p.Z)}
				s.Max = Vec3{max(s.Max.X, p.X), max(s.Max.Y, p.Y), max(s.Max.Z, p.Z+terrainSurfaceBias)}
			}
		} else {
			s.Issues = append(s.Issues, Issue{"terrain", "no valid elevation samples"})
		}
	}

	triangles := 0
	for i, b := range d.Buildings {
		roofPoly, indices := roofPolys[i], roofIndices[i]
		if roofPoly == nil {
			continue
		}
		ring, bHoles := rings[i], holes[i]
		h := clampBuildingHeight(policy.Resolve(b.Tags), options.MaxHeight)
		if s.HasTerrain() {
			minG, maxG, centroidG := s.footprintGrades(ring, bHoles)
			refG := centroidG
			if parent := parentOutline[i]; parent >= 0 && rings[parent] != nil {
				pc := ringCentroid(rings[parent])
				refG = s.GroundElevation(pc.X, pc.Y)
			}
			h = groundBuildingHeight(h, minG, maxG, refG)
		}
		c := color.RGBA{151, 161, 172, 255}
		switch h.Source {
		case HeightTag:
			s.Stats.Recorded++
			c = color.RGBA{222, 174, 111, 255}
		case HeightLevels:
			s.Stats.Levels++
			c = color.RGBA{111, 173, 205, 255}
		default:
			s.Stats.Default++
		}
		mesh := buildBuildingMesh(roofPoly, indices, ring, bHoles, h, c)
		count := len(mesh.Indices) / 3
		if count > options.MaxTriangles-triangles {
			return Scene{}, fmt.Errorf("city: scene exceeds %d triangles", options.MaxTriangles)
		}
		triangles += count
		for _, v := range mesh.Vertices {
			p := v.Position
			s.Min = Vec3{min(s.Min.X, p.X), min(s.Min.Y, p.Y), min(s.Min.Z, p.Z)}
			s.Max = Vec3{max(s.Max.X, p.X), max(s.Max.Y, p.Y), max(s.Max.Z, p.Z)}
		}
		lo, hi := Vec3{ring[0].X, ring[0].Y, h.Base}, Vec3{ring[0].X, ring[0].Y, h.Top}
		for _, p := range ring {
			lo.X = min(lo.X, p.X)
			lo.Y = min(lo.Y, p.Y)
			hi.X = max(hi.X, p.X)
			hi.Y = max(hi.Y, p.Y)
		}
		s.Buildings = append(s.Buildings, Volume{ID: b.ID, Name: b.Tags["name"], Tags: maps.Clone(b.Tags), Footprint: ring, Holes: bHoles, Min: lo, Max: hi, Height: h, Mesh: mesh})
	}
	for _, road := range d.Roads {
		if len(road.Points) > 512 {
			return Scene{}, fmt.Errorf("city: road exceeds 512 points")
		}
		for i := 1; i < len(road.Points); i++ {
			a, b := road.Points[i-1], road.Points[i]
			if !a.Valid() || !b.Valid() {
				continue
			}
			ax, ay := s.Projection.Project(a)
			bx, by := s.Projection.Project(b)
			if a, b, ok := clipLine(Vec3{ax, ay, 0}, Vec3{bx, by, 0}, west, south, east, north); ok {
				if a == b {
					continue
				}
				if s.HasTerrain() {
					segs := s.drapeRoadSegment(a, b)
					for _, seg := range segs {
						for _, p := range seg {
							s.Min.Z = min(s.Min.Z, p.Z)
							s.Max.Z = max(s.Max.Z, p.Z)
						}
					}
					s.Roads = append(s.Roads, segs...)
					a.Z = s.GroundElevation(a.X, a.Y)
					b.Z = s.GroundElevation(b.X, b.Y)
				} else {
					s.Roads = append(s.Roads, []Vec3{a, b})
				}
				ids := []int64{0, 0}
				if len(road.NodeIDs) == len(road.Points) {
					if math.Hypot(a.X-ax, a.Y-ay) < 1e-8 {
						ids[0] = road.NodeIDs[i-1]
					}
					if math.Hypot(b.X-bx, b.Y-by) < 1e-8 {
						ids[1] = road.NodeIDs[i]
					}
				}
				way := Way{ID: road.ID, Name: road.Name, Highway: road.Highway, OneWay: road.OneWay, Width: road.Width, Points: []Vec3{a, b}, NodeIDs: ids, Tags: maps.Clone(road.Tags)}
				s.addWay(way, options.SynthesizeSidewalks)
			}
		}
	}
	return s, nil
}
func cross(a, b, c Vec3) float64 { return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X) }
func onSegment(a, b, p Vec3) bool {
	return math.Abs(cross(a, b, p)) < 1e-8 && p.X >= min(a.X, b.X)-1e-8 && p.X <= max(a.X, b.X)+1e-8 && p.Y >= min(a.Y, b.Y)-1e-8 && p.Y <= max(a.Y, b.Y)+1e-8
}
func intersects(a, b, c, d Vec3) bool {
	x, y, z, w := cross(a, b, c), cross(a, b, d), cross(c, d, a), cross(c, d, b)
	return (x*y < 0 && z*w < 0) || onSegment(a, b, c) || onSegment(a, b, d) || onSegment(c, d, a) || onSegment(c, d, b)
}
func contains(r []Vec3, p Vec3) bool {
	in := false
	for i, a := range r {
		b := r[(i+1)%len(r)]
		if onSegment(a, b, p) {
			return true
		}
		if (a.Y > p.Y) != (b.Y > p.Y) && p.X < (b.X-a.X)*(p.Y-a.Y)/(b.Y-a.Y)+a.X {
			in = !in
		}
	}
	return in
}

// maxRingPoints is the most points of a ring the mesher takes: checking a
// ring against itself costs the square of its length and triangulating it
// more.
const maxRingPoints = 512

func footprint(points []Coordinate, p Projection) ([]Vec3, error) {
	if len(points) < 4 || len(points) > maxRingPoints || points[0] != points[len(points)-1] {
		return nil, fmt.Errorf("unsupported open/oversized ring")
	}
	r, err := projectRing(points, p)
	if err != nil {
		return nil, err
	}
	return cleanRing(r)
}

// projectRing is a closed ring of coordinates in the plane, without its
// closing point or a point repeated in a row.
func projectRing(points []Coordinate, p Projection) ([]Vec3, error) {
	r := make([]Vec3, 0, len(points)-1)
	for _, c := range points[:len(points)-1] {
		if !c.Valid() {
			return nil, fmt.Errorf("invalid coordinate")
		}
		x, y := p.Project(c)
		v := Vec3{x, y, 0}
		if len(r) == 0 || r[len(r)-1] != v {
			r = append(r, v)
		}
	}
	if len(r) > 1 && r[0] == r[len(r)-1] {
		r = r[:len(r)-1]
	}
	return r, nil
}

// cleanRing drops the points of r that lie on the line between their
// neighbors, refuses a ring with no area or one that crosses itself, and
// returns it counterclockwise.
func cleanRing(r []Vec3) ([]Vec3, error) {
	for changed := true; changed && len(r) > 3; {
		changed = false
		for i := range r {
			a, b, c := r[(i+len(r)-1)%len(r)], r[i], r[(i+1)%len(r)]
			if onSegment(a, c, b) {
				r = append(r[:i], r[i+1:]...)
				changed = true
				break
			}
		}
	}
	if len(r) < 3 {
		return nil, fmt.Errorf("degenerate footprint")
	}
	area := 0.0
	for i, a := range r {
		b := r[(i+1)%len(r)]
		area += a.X*b.Y - a.Y*b.X
		for j := i + 1; j < len(r); j++ {
			if j == i+1 || (i == 0 && j == len(r)-1) {
				continue
			}
			if intersects(a, b, r[j], r[(j+1)%len(r)]) {
				return nil, fmt.Errorf("self-intersecting footprint")
			}
		}
	}
	if !finite(area) || math.Abs(area) < .01 {
		return nil, fmt.Errorf("degenerate footprint")
	}
	if area < 0 {
		for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
			r[i], r[j] = r[j], r[i]
		}
	}
	return r, nil
}
func sameXY(a, b Vec3) bool {
	return math.Abs(a.X-b.X) <= 1e-8 && math.Abs(a.Y-b.Y) <= 1e-8
}

func onRingBoundary(r []Vec3, p Vec3) bool {
	for i, a := range r {
		if onSegment(a, r[(i+1)%len(r)], p) {
			return true
		}
	}
	return false
}

func strictlyContains(r []Vec3, p Vec3) bool {
	return contains(r, p) && !onRingBoundary(r, p)
}

func containsWithHoles(outer []Vec3, holes [][]Vec3, p Vec3) bool {
	if !contains(outer, p) {
		return false
	}
	for _, h := range holes {
		if strictlyContains(h, p) {
			return false
		}
	}
	return true
}

func ringsIntersect(a, b []Vec3) bool {
	for i, p0 := range a {
		p1 := a[(i+1)%len(a)]
		for j, q0 := range b {
			q1 := b[(j+1)%len(b)]
			if intersects(p0, p1, q0, q1) {
				return true
			}
		}
	}
	return false
}

func validateHoles(outer []Vec3, rawHoles [][]Coordinate, p Projection) ([][]Vec3, error) {
	if len(rawHoles) > 32 {
		return nil, fmt.Errorf("too many courtyard holes")
	}
	out := make([][]Vec3, 0, len(rawHoles))
	for _, hc := range rawHoles {
		h, err := footprint(hc, p)
		if err != nil {
			return nil, err
		}
		// Reverse CCW -> CW so hole interiors lie on the right and wall normals face inward.
		slices.Reverse(h)
		for _, v := range h {
			if !strictlyContains(outer, v) {
				return nil, fmt.Errorf("hole outside outer footprint")
			}
		}
		if ringsIntersect(outer, h) {
			return nil, fmt.Errorf("hole intersects outer footprint")
		}
		for _, prev := range out {
			if ringsIntersect(prev, h) || contains(prev, h[0]) || contains(h, prev[0]) {
				return nil, fmt.Errorf("overlapping courtyard holes")
			}
		}
		out = append(out, h)
	}
	return out, nil
}

func inCone(prev, cur, next, p Vec3) bool {
	if cross(prev, cur, next) >= -1e-8 {
		return cross(prev, cur, p) > 1e-8 && cross(cur, next, p) > 1e-8
	}
	return cross(prev, cur, p) > 1e-8 || cross(cur, next, p) > 1e-8
}

// bridgeHoles splices CW holes into CCW outer using Eberly's rightmost-vertex
// horizontal visibility bridges, yielding a single simple polygon for roof/floor ear clipping.
func bridgeHoles(outer []Vec3, holes [][]Vec3) ([]Vec3, error) {
	ordered := slices.Clone(holes)
	maxHoleX := func(h []Vec3) float64 {
		mx := h[0].X
		for _, v := range h[1:] {
			mx = max(mx, v.X)
		}
		return mx
	}
	slices.SortFunc(ordered, func(a, b []Vec3) int {
		xa, xb := maxHoleX(a), maxHoleX(b)
		if xa > xb {
			return -1
		}
		if xa < xb {
			return 1
		}
		return 0
	})

	poly := slices.Clone(outer)
	for _, hole := range ordered {
		if len(poly)+len(hole)+2 > 512 {
			return nil, fmt.Errorf("bridged footprint exceeds vertex budget")
		}
		hIdx := 0
		for i := 1; i < len(hole); i++ {
			if hole[i].X > hole[hIdx].X || (hole[i].X == hole[hIdx].X && hole[i].Y < hole[hIdx].Y) {
				hIdx = i
			}
		}
		m := hole[hIdx]

		bestX := math.Inf(1)
		edgeVertex := -1
		for i := range poly {
			a, b := poly[i], poly[(i+1)%len(poly)]
			// Interior of poly is on the left of a -> b, so the first boundary hit
			// along +X from interior point m is an upward edge (a.Y <= m.Y < b.Y).
			if !(a.Y <= m.Y && b.Y > m.Y) {
				continue
			}
			ix := a.X + (m.Y-a.Y)*(b.X-a.X)/(b.Y-a.Y)
			if ix > m.X && ix < bestX {
				bestX = ix
				if math.Abs(m.Y-a.Y) <= 1e-8 {
					edgeVertex = i
				} else if a.X >= b.X {
					edgeVertex = i
				} else {
					edgeVertex = (i + 1) % len(poly)
				}
			}
		}
		if edgeVertex < 0 {
			return nil, fmt.Errorf("no visibility bridge for hole")
		}

		intersect := Vec3{X: bestX, Y: m.Y}
		pEdge := poly[edgeVertex]
		targetPos := pEdge
		if math.Abs(pEdge.Y-m.Y) > 1e-8 {
			bestAngle := math.Inf(1)
			bestDist := math.Inf(1)
			for k := range poly {
				vk := poly[k]
				if sameXY(vk, m) || sameXY(vk, pEdge) {
					continue
				}
				prev := poly[(k+len(poly)-1)%len(poly)]
				nxt := poly[(k+1)%len(poly)]
				if cross(prev, vk, nxt) >= 1e-8 {
					continue // convex vertex cannot block visibility
				}
				if !pointInTriXY(vk, m, intersect, pEdge) {
					continue
				}
				ang := math.Abs(math.Atan2(vk.Y-m.Y, vk.X-m.X))
				dist := (vk.X-m.X)*(vk.X-m.X) + (vk.Y-m.Y)*(vk.Y-m.Y)
				if ang < bestAngle-1e-12 || (math.Abs(ang-bestAngle) <= 1e-12 && dist < bestDist) {
					bestAngle, bestDist, targetPos = ang, dist, vk
				}
			}
		}

		bridgeIdx := -1
		for k := range poly {
			if !sameXY(poly[k], targetPos) {
				continue
			}
			prev := poly[(k+len(poly)-1)%len(poly)]
			nxt := poly[(k+1)%len(poly)]
			if bridgeIdx < 0 || inCone(prev, poly[k], nxt, m) {
				bridgeIdx = k
				if inCone(prev, poly[k], nxt, m) {
					break
				}
			}
		}
		if bridgeIdx < 0 {
			return nil, fmt.Errorf("bridge vertex lost")
		}

		merged := make([]Vec3, 0, len(poly)+len(hole)+2)
		merged = append(merged, poly[:bridgeIdx+1]...)
		for k := range hole {
			merged = append(merged, hole[(hIdx+k)%len(hole)])
		}
		merged = append(merged, hole[hIdx], poly[bridgeIdx])
		merged = append(merged, poly[bridgeIdx+1:]...)
		poly = merged
	}
	return poly, nil
}

func pointInTriXY(p, a, b, c Vec3) bool {
	if cross(a, b, c) < 0 {
		b, c = c, b
	}
	return cross(a, b, p) >= -1e-8 && cross(b, c, p) >= -1e-8 && cross(c, a, p) >= -1e-8
}

func triangulate(r []Vec3) ([]uint32, error) {
	remaining := make([]int, len(r))
	for i := range remaining {
		remaining[i] = i
	}
	out := make([]uint32, 0, 3*(len(r)-2))
	for len(remaining) > 3 {
		found := false
		for i, b := range remaining {
			prevIdx := (i + len(remaining) - 1) % len(remaining)
			nextIdx := (i + 1) % len(remaining)
			a, c := remaining[prevIdx], remaining[nextIdx]
			if cross(r[a], r[b], r[c]) <= 1e-8 {
				continue
			}
			aPrev := remaining[(prevIdx+len(remaining)-1)%len(remaining)]
			cNext := remaining[(nextIdx+1)%len(remaining)]
			if !inCone(r[aPrev], r[a], r[b], r[c]) || !inCone(r[b], r[c], r[cNext], r[a]) {
				continue
			}
			blocked := false
			for _, j := range remaining {
				if j == a || j == b || j == c || sameXY(r[j], r[a]) || sameXY(r[j], r[b]) || sameXY(r[j], r[c]) {
					continue
				}
				if cross(r[a], r[b], r[j]) >= -1e-8 && cross(r[b], r[c], r[j]) >= -1e-8 && cross(r[c], r[a], r[j]) >= -1e-8 {
					blocked = true
					break
				}
			}
			if blocked {
				continue
			}
			out = append(out, uint32(a), uint32(b), uint32(c))
			remaining = append(remaining[:i], remaining[i+1:]...)
			found = true
			break
		}
		if !found {
			return nil, fmt.Errorf("cannot triangulate footprint")
		}
	}
	if cross(r[remaining[0]], r[remaining[1]], r[remaining[2]]) > 1e-8 {
		out = append(out, uint32(remaining[0]), uint32(remaining[1]), uint32(remaining[2]))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("degenerate triangulation")
	}
	return out, nil
}

func extrude(r []Vec3, roof []uint32, h Height, c color.RGBA) Mesh {
	return extrudeRings(r, roof, r, nil, h, c)
}

func extrudeRings(roofPoly []Vec3, roof []uint32, outer []Vec3, holes [][]Vec3, h Height, c color.RGBA) Mesh {
	m := Mesh{}
	for _, z := range []float64{h.Top, h.Base} {
		normal := Vec3{Z: 1}
		if z == h.Base {
			normal.Z = -1
		}
		for _, p := range roofPoly {
			p.Z = z
			m.Vertices = append(m.Vertices, Vertex{p, normal, c})
		}
	}
	m.Indices = append(m.Indices, roof...)
	n := uint32(len(roofPoly))
	for i := 0; i < len(roof); i += 3 {
		m.Indices = append(m.Indices, roof[i+2]+n, roof[i+1]+n, roof[i]+n)
	}
	addWallRing := func(ring []Vec3) {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			dx, dy := b.X-a.X, b.Y-a.Y
			l := math.Hypot(dx, dy)
			if l <= 1e-9 {
				continue
			}
			normal := Vec3{dy / l, -dx / l, 0}
			o := uint32(len(m.Vertices))
			for _, p := range []Vec3{{a.X, a.Y, h.Base}, {b.X, b.Y, h.Base}, {b.X, b.Y, h.Top}, {a.X, a.Y, h.Top}} {
				m.Vertices = append(m.Vertices, Vertex{p, normal, c})
			}
			m.Indices = append(m.Indices, o, o+1, o+2, o, o+2, o+3)
		}
	}
	addWallRing(outer)
	for _, hole := range holes {
		addWallRing(hole)
	}
	return m
}
func clipLine(a, b Vec3, w, s, e, n float64) (Vec3, Vec3, bool) {
	dx, dy := b.X-a.X, b.Y-a.Y
	t0, t1 := 0.0, 1.0
	for _, v := range [][2]float64{{-dx, a.X - w}, {dx, e - a.X}, {-dy, a.Y - s}, {dy, n - a.Y}} {
		p, q := v[0], v[1]
		if p == 0 {
			if q < 0 {
				return a, b, false
			}
			continue
		}
		t := q / p
		if p < 0 {
			t0 = max(t0, t)
		} else {
			t1 = min(t1, t)
		}
	}
	if t0 > t1 {
		return a, b, false
	}
	return Vec3{a.X + t0*dx, a.Y + t0*dy, 0}, Vec3{a.X + t1*dx, a.Y + t1*dy, 0}, true
}
