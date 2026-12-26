package tiles3d

import (
	"context"
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	"nimbleterminal.dev/nt3d"
	nt3dgeo "nimbleterminal.dev/nt3d/geo"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	"nimbleterminal.dev/ntmaps"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	"nimbleterminal.dev/ntmaps/geoid"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

const groundSurfaceBias = 0.15

// MaxGroundExtent is the widest half-width, in metres, a ground plan has:
// PlanGround fits no wider a ground around a root, and PlanGroundAt is
// given no wider one.
const MaxGroundExtent = 2500.0

var groundSlateColor = color.RGBA{R: 44, G: 55, B: 64, A: 255}

// GroundStyle names one of the interactive basemap styles cycled by S.
type GroundStyle struct {
	Name   string
	Source func() tile.Source
}

// Styles lists the basemaps cycled by S in tiles3dview. It leaves out CARTO's
// two styles when there is no key for them.
func Styles() []GroundStyle {
	all := []GroundStyle{
		{"OSM", func() tile.Source { return demorun.OpenStreetMap() }},
	}
	if demorun.CartoKey() != "" {
		all = append(all,
			GroundStyle{"Light", func() tile.Source { return demorun.CartoLight() }},
			GroundStyle{"Dark", func() tile.Source { return demorun.CartoDark() }},
		)
	}
	return append(all,
		GroundStyle{"Topo", func() tile.Source { p := tile.OpenTopoMap(); p.UserAgent = demorun.UserAgent; return p }},
		GroundStyle{"Satellite", func() tile.Source { p := tile.ArcGISWorldImagery(); p.UserAgent = demorun.UserAgent; return p }},
		GroundStyle{"USGS WMTS", func() tile.Source {
			fallback := tile.ArcGISWorldImagery()
			fallback.UserAgent = demorun.UserAgent
			return tile.FirstOf(tile.WMTS{
				Name:        "usgs-imagery-wmts",
				URL:         "https://basemap.nationalmap.gov/arcgis/rest/services/USGSImageryOnly/MapServer/WMTS/tile/1.0.0/USGSImageryOnly/default/GoogleMapsCompatible/{TileMatrix}/{TileRow}/{TileCol}",
				Layer:       "USGSImageryOnly",
				Attribution: "USGS The National Map (3DEP / NAIP, Public Domain)",
				MaxZoom:     16,
				UserAgent:   demorun.UserAgent,
			}, fallback)
		}},
	)
}

// groundStyleNames maps the -ground values to the names in Styles.
var groundStyleNames = map[string]string{
	"osm": "OSM", "light": "Light", "dark": "Dark", "topo": "Topo", "satellite": "Satellite", "usgs": "USGS WMTS",
}

// GroundPlan describes where the ground/DEM mesh sits beneath a 3D Tileset in
// the scene's WGS84 ENU frame.
type GroundPlan struct {
	Frame         nt3dgeo.ENU
	CenterX       float64
	CenterY       float64
	FootZ         float64
	FootGeoHeight float64
	// TopGeoHeight is the ellipsoidal height of the top of the tileset's
	// root above the ground's centre: with FootGeoHeight, the heights the
	// tileset spans there.
	TopGeoHeight float64
	CenterLat    float64
	CenterLon    float64
	Extent       float64 // half-width in ENU meters
	Bounds       city.Bounds
	ValidGeo     bool
	// Ellipsoidal says the tileset's heights are above the WGS84
	// ellipsoid, as a world-wide tileset's are: DEM terrain is drawn at its
	// true height without asking the root's heights (see
	// BuildGroundGeometry).
	Ellipsoidal bool
}

// Origin returns the float64 ENU node origin for Scene.SetNodeOrigin.
func (p GroundPlan) Origin() [3]float64 {
	return [3]float64{p.CenterX, p.CenterY, p.FootZ - groundSurfaceBias}
}

// PlanGround derives a georeferenced ground apron around a tileset's root OBB.
func PlanGround(frame nt3dgeo.ENU, box nt3dmath.OBBd, hasBox bool) GroundPlan {
	p := GroundPlan{Frame: frame, Extent: 300}
	topZ := 0.0
	if hasBox {
		p.CenterX = box.Center.X
		p.CenterY = box.Center.Y
		p.FootZ = box.Center.Z
		topZ = box.Center.Z
		maxSpan := 160.0
		for _, c := range box.Corners() {
			p.FootZ = min(p.FootZ, c.Z)
			topZ = max(topZ, c.Z)
			maxSpan = max(maxSpan, math.Abs(c.X-p.CenterX), math.Abs(c.Y-p.CenterY))
		}
		p.Extent = max(250.0, min(MaxGroundExtent, maxSpan*1.75))
	}
	if top, err := frame.Geodetic(nt3dmath.Vec3d{X: p.CenterX, Y: p.CenterY, Z: topZ}); err == nil {
		p.TopGeoHeight = top.Height
	}
	p.locate()
	return p
}

// PlanGroundAt plans the ground as a square of half-width extent metres
// (up to MaxGroundExtent) centred on frame's origin, for a tileset whose
// root covers too much of the Earth to fit (tiles3dview -focus). The
// tileset is taken to be at true,
// ellipsoidal heights, and the ground with no DEM is at the origin's height.
func PlanGroundAt(frame nt3dgeo.ENU, extent float64) GroundPlan {
	p := GroundPlan{Frame: frame, Extent: extent, Ellipsoidal: true}
	p.locate()
	p.TopGeoHeight = p.FootGeoHeight
	return p
}

// locate fills in where p's centre and square are on the Earth, from its
// frame, centre, foot and extent.
func (p *GroundPlan) locate() {
	centerGeo, err := p.Frame.Geodetic(nt3dmath.Vec3d{X: p.CenterX, Y: p.CenterY, Z: p.FootZ})
	if err != nil {
		return
	}
	p.CenterLat = centerGeo.Lat
	p.CenterLon = centerGeo.Lon
	p.FootGeoHeight = centerGeo.Height

	minLat, maxLat := math.Inf(1), math.Inf(-1)
	minLon, maxLon := math.Inf(1), math.Inf(-1)
	for _, off := range [4][2]float64{
		{-p.Extent, -p.Extent},
		{p.Extent, -p.Extent},
		{p.Extent, p.Extent},
		{-p.Extent, p.Extent},
	} {
		g, gErr := p.Frame.Geodetic(nt3dmath.Vec3d{X: p.CenterX + off[0], Y: p.CenterY + off[1], Z: p.FootZ})
		if gErr != nil {
			return
		}
		minLat, maxLat = min(minLat, g.Lat), max(maxLat, g.Lat)
		minLon, maxLon = min(minLon, g.Lon), max(maxLon, g.Lon)
	}
	b := city.Bounds{South: minLat, West: minLon, North: maxLat, East: maxLon}
	if b.Validate() == nil && math.Abs(minLat) <= tile.MaxLatitude && math.Abs(maxLat) <= tile.MaxLatitude {
		p.Bounds = b
		p.ValidGeo = true
	}
}

// GroundDrape holds an nt3d texture and Web Mercator corner UVs aligned to GroundPlan.Bounds.
type GroundDrape struct {
	Texture     *nt3d.Texture
	UV          [4]nt3d.UV // SW, SE, NE, NW
	Label       string
	Attribution string
	Zoom        int
}

// RenderGround composes raster basemap tiles covering bounds into an nt3d.Texture.
func RenderGround(ctx context.Context, bounds city.Bounds, src tile.Source, loader *tile.Loader, label string) (*GroundDrape, error) {
	if err := bounds.Validate(); err != nil {
		return nil, err
	}
	if !tile.Fetchable(src) {
		return nil, tile.ErrNoSource
	}
	const maxPixels = 1536
	info := src.Info()
	tileSize := info.Size()
	maxZoom := min(info.Max(), 19)

	zoom := 1
	w, h := maxPixels, maxPixels
	for z := maxZoom; z >= 1; z-- {
		xWest, yNorth, _ := tile.Project(bounds.North, bounds.West, z, tileSize)
		xEast, ySouth, _ := tile.Project(bounds.South, bounds.East, z, tileSize)
		needW := int(math.Ceil(xEast-xWest)) + 4
		needH := int(math.Ceil(ySouth-yNorth)) + 4
		if (needW <= maxPixels && needH <= maxPixels) || z == 1 {
			zoom = z
			w = max(4, min(maxPixels, needW))
			h = max(4, min(maxPixels, needH))
			break
		}
	}

	xWest, yNorth, _ := tile.Project(bounds.North, bounds.West, zoom, tileSize)
	xEast, ySouth, _ := tile.Project(bounds.South, bounds.East, zoom, tileSize)
	centerLat, centerLng := tile.Unproject((xWest+xEast)/2, (yNorth+ySouth)/2, zoom, tileSize)
	cx, cy, _ := tile.Project(centerLat, centerLng, zoom, tileSize)

	img, err := ntmaps.Render(ctx, ntmaps.RenderOptions{
		Source:        src,
		Loader:        loader,
		Lat:           centerLat,
		Lng:           centerLng,
		Zoom:          zoom,
		Width:         w,
		Height:        h,
		NoAttribution: true,
		UserAgent:     demorun.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	tex, err := nt3d.NewTexture(img)
	if err != nil {
		return nil, err
	}

	originX := float64(int(math.Floor(cx)) - w/2)
	originY := float64(int(math.Floor(cy)) - h/2)
	clamp01 := func(v float64) float32 { return float32(max(0, min(1, v))) }
	uWest := clamp01((xWest - originX) / float64(w))
	uEast := clamp01((xEast - originX) / float64(w))
	vNorth := clamp01((yNorth - originY) / float64(h))
	vSouth := clamp01((ySouth - originY) / float64(h))

	lbl := strings.TrimSpace(label)
	if lbl == "" {
		lbl = info.Name
		if lbl == "" {
			lbl = "map"
		}
	}
	return &GroundDrape{
		Texture: tex,
		UV: [4]nt3d.UV{
			{U: uWest, V: vSouth}, // SW
			{U: uEast, V: vSouth}, // SE
			{U: uEast, V: vNorth}, // NE
			{U: uWest, V: vNorth}, // NW
		},
		Label:       lbl,
		Attribution: strings.TrimSpace(info.Attribution),
		Zoom:        zoom,
	}, nil
}

// BuildGroundGeometry constructs a flat quad or curved-Earth N×N DEM terrain
// mesh in local coordinates around plan.Origin().
func BuildGroundGeometry(plan GroundPlan, dem *tile.DEMGrid, grid int, drape *GroundDrape) nt3d.Geometry {
	textured := drape != nil && drape.Texture != nil
	e := float32(plan.Extent)
	if dem == nil || !plan.ValidGeo {
		var mat *nt3d.Material
		var uv []nt3d.UV
		col := groundSlateColor
		if textured {
			col = color.RGBA{255, 255, 255, 255}
			mat = &nt3d.Material{Shading: nt3d.ShadeUnlit, Texture: drape.Texture}
			uv = append([]nt3d.UV(nil), drape.UV[:]...)
		} else {
			mat = &nt3d.Material{Shading: nt3d.ShadePhong}
		}
		up := nt3dmath.Vec3{Z: 1}
		return nt3d.Geometry{
			WireGrid: [2]int{2, 2},
			Material: mat,
			UV:       uv,
			Vertices: []nt3d.Vertex{
				{Position: nt3dmath.Vec3{X: -e, Y: -e, Z: 0}, Normal: up, Color: col},
				{Position: nt3dmath.Vec3{X: e, Y: -e, Z: 0}, Normal: up, Color: col},
				{Position: nt3dmath.Vec3{X: e, Y: e, Z: 0}, Normal: up, Color: col},
				{Position: nt3dmath.Vec3{X: -e, Y: e, Z: 0}, Normal: up, Color: col},
			},
			Indices: []uint32{0, 1, 2, 0, 2, 3},
		}
	}

	if grid < 1 {
		grid = 32
	}
	n := min(256, grid)
	stride := n + 1
	total := stride * stride

	datumMSL, ok := dem.Sample(plan.CenterLat, plan.CenterLon)
	if !ok {
		datumMSL = 0
	}
	// The DEM is above mean sea level and the frame above the WGS84
	// ellipsoid: the geoid's height is the difference. The terrain is
	// drawn at its true height (DEM plus geoid) or relative to
	// FootGeoHeight, by the first of these that holds, all at the centre:
	//  1. Ellipsoidal (-focus): true height.
	//  2. The root's foot is at sea level (within 1.5 m) and the DEM's
	//     ground more than 8 m above it, as for a scene exported with no
	//     DEM: relative, so its buildings stand on the terrain.
	//  3. The DEM's ground at its true height lies within the heights the
	//     root spans (give or take 8 m): true height.
	//  4. Otherwise the tileset is at heights of its own, as a fixture
	//     standing on its own zero is (SampleFS): relative.
	sea := geoid.Height(plan.CenterLat, plan.CenterLon)
	trueDatum := datumMSL + sea
	footMSL := plan.FootGeoHeight - sea
	var useTrueMSL bool
	switch {
	case plan.Ellipsoidal:
		useTrueMSL = true
	case math.Abs(footMSL) <= 1.5 && datumMSL-footMSL > 8:
		useTrueMSL = false
	default:
		useTrueMSL = trueDatum >= plan.FootGeoHeight-8 && trueDatum <= max(plan.TopGeoHeight, plan.FootGeoHeight)+8
	}

	origin := plan.Origin()
	localPos := make([]nt3dmath.Vec3, total)
	for row := 0; row <= n; row++ {
		dy := -plan.Extent + (2*plan.Extent)*float64(row)/float64(n)
		for col := 0; col <= n; col++ {
			dx := -plan.Extent + (2*plan.Extent)*float64(col)/float64(n)
			idx := row*stride + col
			g, err := plan.Frame.Geodetic(nt3dmath.Vec3d{X: plan.CenterX + dx, Y: plan.CenterY + dy, Z: plan.FootZ})
			if err == nil {
				targetH := plan.FootGeoHeight - groundSurfaceBias
				msl, sOK := dem.Sample(g.Lat, g.Lon)
				switch {
				case useTrueMSL:
					// Where the DEM has no value the ground is at
					// sea level.
					if !sOK {
						msl = 0
					}
					targetH = msl + geoid.Height(g.Lat, g.Lon) - groundSurfaceBias
				case sOK:
					targetH = plan.FootGeoHeight + (msl - datumMSL) - groundSurfaceBias
				}
				enuPt := plan.Frame.Point(nt3dgeo.Geodetic{
					Lat:    g.Lat,
					Lon:    g.Lon,
					Height: targetH,
				})
				localPos[idx] = nt3dmath.Vec3{
					X: float32(enuPt.X - origin[0]),
					Y: float32(enuPt.Y - origin[1]),
					Z: float32(enuPt.Z - origin[2]),
				}
			} else {
				localPos[idx] = nt3dmath.Vec3{X: float32(dx), Y: float32(dy), Z: 0}
			}
		}
	}

	var mat *nt3d.Material
	var uv []nt3d.UV
	var uWest, vSouth, uEast, vNorth float32
	if textured {
		mat = &nt3d.Material{Shading: nt3d.ShadeUnlit, Texture: drape.Texture, Tint: true}
		uv = make([]nt3d.UV, total)
		uWest, vSouth = drape.UV[0].U, drape.UV[0].V
		uEast, vNorth = drape.UV[2].U, drape.UV[2].V
	} else {
		mat = &nt3d.Material{Shading: nt3d.ShadePhong}
	}

	const sunX, sunY, sunZ = 0.4494, -0.3995, 0.7990
	step := (2 * plan.Extent) / float64(n)
	verts := make([]nt3d.Vertex, total)
	for row := 0; row <= n; row++ {
		ty := float32(row) / float32(n)
		for col := 0; col <= n; col++ {
			idx := row*stride + col
			var dzdx, dzdy float64
			switch col {
			case 0:
				dzdx = float64(localPos[row*stride+1].Z-localPos[row*stride].Z) / step
			case n:
				dzdx = float64(localPos[row*stride+n].Z-localPos[row*stride+n-1].Z) / step
			default:
				dzdx = float64(localPos[row*stride+col+1].Z-localPos[row*stride+col-1].Z) / (2 * step)
			}
			switch row {
			case 0:
				dzdy = float64(localPos[stride+col].Z-localPos[col].Z) / step
			case n:
				dzdy = float64(localPos[n*stride+col].Z-localPos[(n-1)*stride+col].Z) / step
			default:
				dzdy = float64(localPos[(row+1)*stride+col].Z-localPos[(row-1)*stride+col].Z) / (2 * step)
			}
			nx, ny, nz := -dzdx, -dzdy, 1.0
			inv := 1.0 / math.Sqrt(nx*nx+ny*ny+nz*nz)
			norm := nt3dmath.Vec3{X: float32(nx * inv), Y: float32(ny * inv), Z: float32(nz * inv)}

			c := groundSlateColor
			if textured {
				tx := float32(col) / float32(n)
				uv[idx] = nt3d.UV{U: uWest + tx*(uEast-uWest), V: vSouth + ty*(vNorth-vSouth)}
				ndotl := max(0, float64(norm.X)*sunX+float64(norm.Y)*sunY+float64(norm.Z)*sunZ)
				shade := max(0.72, min(1.0, 0.68+0.405*ndotl))
				v8 := uint8(math.Round(shade * 255))
				c = color.RGBA{R: v8, G: v8, B: v8, A: 255}
			}
			verts[idx] = nt3d.Vertex{Position: localPos[idx], Normal: norm, Color: c}
		}
	}

	indices := make([]uint32, 0, 6*n*n)
	for row := 0; row < n; row++ {
		for col := 0; col < n; col++ {
			v00 := uint32(row*stride + col)
			v10 := v00 + 1
			v01 := uint32((row+1)*stride + col)
			v11 := v01 + 1
			indices = append(indices, v00, v10, v11, v00, v11, v01)
		}
	}
	return nt3d.Geometry{
		WireGrid: [2]int{stride, stride},
		Material: mat,
		UV:       uv,
		Vertices: verts,
		Indices:  indices,
	}
}

// OpenGroundSource resolves -ground, -pmtiles, -wmts, or -ogc-tiles flags for tiles3dview.
// Returns showGround=false when style is "none".
func OpenGroundSource(style, archivePath, wmtsURL, wmtsLayer, ogcURL string) (src tile.Source, label string, showGround bool, styleIdx int, cleanup func(), err error) {
	nop := func() {}
	explicit := 0
	sLower := strings.ToLower(strings.TrimSpace(style))
	if sLower != "" && sLower != "slate" && sLower != "none" {
		explicit++
	}
	for _, v := range []string{archivePath, wmtsURL, ogcURL} {
		if v != "" {
			explicit++
		}
	}
	if explicit > 1 {
		return nil, "", false, -1, nop, fmt.Errorf("choose at most one of -ground, -pmtiles, -wmts, or -ogc-tiles")
	}
	if sLower == "none" && explicit == 0 {
		return nil, "", false, -1, nop, nil
	}

	switch {
	case archivePath != "":
		a, err := pmtiles.Open(archivePath, pmtiles.Options{})
		if err != nil {
			return nil, "", false, -1, nop, err
		}
		return a, "PMTiles", true, -1, func() { _ = a.Close() }, nil
	case wmtsURL != "":
		token := demorun.GeoTokenFor(wmtsURL)
		direct := tile.WMTS{
			URL:       wmtsURL,
			Layer:     wmtsLayer,
			Token:     token,
			UserAgent: demorun.UserAgent,
		}
		if strings.Contains(strings.ToLower(wmtsURL), "{tilematrix}") && direct.Valid() {
			return tile.FirstOf(direct, demorun.OpenStreetMap()), "WMTS", true, -1, nop, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		wSrc, err := tile.OpenWMTS(ctx, wmtsURL, tile.WMTSOptions{
			Layer:     wmtsLayer,
			Token:     token,
			UserAgent: demorun.UserAgent,
		})
		if err != nil {
			return nil, "", false, -1, nop, err
		}
		return tile.FirstOf(wSrc, demorun.OpenStreetMap()), "WMTS", true, -1, nop, nil
	case ogcURL != "":
		token := demorun.GeoTokenFor(ogcURL)
		direct := tile.OGCTiles{
			URL:       ogcURL,
			Token:     token,
			UserAgent: demorun.UserAgent,
		}
		if direct.Valid() {
			return tile.FirstOf(direct, demorun.OpenStreetMap()), "OGC Tiles", true, -1, nop, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		oSrc, err := tile.OpenOGCTiles(ctx, ogcURL, tile.OGCTilesOptions{
			Token:     token,
			UserAgent: demorun.UserAgent,
		})
		if err != nil {
			return nil, "", false, -1, nop, err
		}
		return tile.FirstOf(oSrc, demorun.OpenStreetMap()), "OGC Tiles", true, -1, nop, nil
	}

	switch sLower {
	case "", "slate":
		return nil, "slate", true, -1, nop, nil
	case "light", "dark":
		if err := demorun.CheckCartoKey(); err != nil {
			return nil, "", false, -1, nop, err
		}
	}
	for i, st := range Styles() {
		if st.Name == groundStyleNames[sLower] {
			return st.Source(), st.Name, true, i, nop, nil
		}
	}
	return nil, "", false, -1, nop, fmt.Errorf("ground must be none, slate, osm, light, dark, topo, satellite, or usgs")
}
