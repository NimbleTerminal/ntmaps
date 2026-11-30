package city

import (
	"context"
	"fmt"
	"image/color"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHeightSelectionAndUnits(t *testing.T) {
	for _, tt := range []struct {
		name      string
		tags      map[string]string
		top, base float64
		source    HeightSource
	}{
		{"explicit", map[string]string{"height": "24 m", "building:levels": "3"}, 24, 0, HeightTag},
		{"feet", map[string]string{"height": "100 ft", "min_height": "10 feet"}, 30.48, 3.048, HeightTag},
		{"floors", map[string]string{"building:levels": "5", "roof:height": "2"}, 17, 0, HeightLevels},
		{"roof floors", map[string]string{"building:levels": "5", "roof:levels": "1"}, 18, 0, HeightLevels},
		{"invalid explicit", map[string]string{"height": "NaN", "building:levels": "4", "building:min_level": "1"}, 12, 3, HeightLevels},
		{"invalid everything", map[string]string{"height": "Inf", "building:levels": "-2"}, 9, 0, HeightDefault},
		{"inverted", map[string]string{"height": "5", "min_height": "10"}, 5, 0, HeightTag},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := DefaultHeightPolicy().Resolve(tt.tags)
			if math.Abs(got.Top-tt.top) > 1e-6 || math.Abs(got.Base-tt.base) > 1e-6 || got.Source != tt.source {
				t.Fatalf("got %+v", got)
			}
		})
	}
}
func TestProjectionPreservesLocalMeterScale(t *testing.T) {
	for _, origin := range []Coordinate{{0, 0}, {40.74, -73.99}, {-33.9, 151.2}} {
		b, err := Around(origin, 100)
		if err != nil {
			t.Fatal(err)
		}
		p := Projection{origin}
		x, y := p.Project(origin)
		if math.Abs(x)+math.Abs(y) > 1e-6 {
			t.Fatal("origin displaced")
		}
		x, y = p.Project(Coordinate{b.North, b.East})
		if math.Abs(x-100) > .02 || math.Abs(y-100) > .02 {
			t.Fatalf("meter scale lost: %g %g", x, y)
		}
	}
	if _, err := Around(Coordinate{Lat: 90}, 100); err == nil {
		t.Fatal("polar origin accepted")
	}
}

func TestDecodeAcceptsOSMMapAPIMinMaxBounds(t *testing.T) {
	const osm06 = `{
		"version":"0.6",
		"bounds":{"minlat":41.0445,"minlon":-73.5444,"maxlat":41.0485,"maxlon":-73.5392},
		"elements":[
			{"type":"node","id":1,"lat":41.0460,"lon":-73.5420},
			{"type":"node","id":2,"lat":41.0460,"lon":-73.5418},
			{"type":"node","id":3,"lat":41.0462,"lon":-73.5418},
			{"type":"node","id":4,"lat":41.0462,"lon":-73.5420},
			{"type":"way","id":10,"nodes":[1,2,3,4,1],"tags":{"building":"yes","height":"18"}}
		]
	}`
	d, err := Decode(strings.NewReader(osm06))
	if err != nil {
		t.Fatal(err)
	}
	want := Bounds{South: 41.0445, West: -73.5444, North: 41.0485, East: -73.5392}
	if d.Bounds != want || len(d.Buildings) != 1 {
		t.Fatalf("got bounds=%+v buildings=%d, want %+v", d.Bounds, len(d.Buildings), want)
	}
}

func TestMultipolygonCourtyardExtrusionAndSpatialClearance(t *testing.T) {
	// Outer 40x40m square stitched from two open ways, with a 20x20m inner courtyard hole.
	b, _ := Around(Coordinate{Lat: 41.0465, Lon: -73.5418}, 200)
	p := Projection{Origin: b.Center()}
	pt := func(x, y float64) string {
		c := p.Unproject(x, y)
		return fmt.Sprintf(`"lat":%.7f,"lon":%.7f`, c.Lat, c.Lon)
	}
	raw := fmt.Sprintf(`{"bounds":{"south":%.7f,"west":%.7f,"north":%.7f,"east":%.7f},"elements":[
		{"type":"node","id":1,%s},{"type":"node","id":2,%s},{"type":"node","id":3,%s},{"type":"node","id":4,%s},
		{"type":"node","id":5,%s},{"type":"node","id":6,%s},{"type":"node","id":7,%s},{"type":"node","id":8,%s},
		{"type":"way","id":10,"nodes":[1,2,3]},
		{"type":"way","id":11,"nodes":[3,4,1]},
		{"type":"way","id":12,"nodes":[5,6,7,8,5]},
		{"type":"relation","id":100,"tags":{"type":"multipolygon","building":"apartments","height":"24"},"members":[
			{"type":"way","ref":10,"role":"outer"},
			{"type":"way","ref":11,"role":"outer"},
			{"type":"way","ref":12,"role":"inner"}
		]}
	]}`,
		b.South, b.West, b.North, b.East,
		pt(-20, -20), pt(20, -20), pt(20, 20), pt(-20, 20),
		pt(-10, -10), pt(10, -10), pt(10, 10), pt(-10, 10),
	)
	d, err := Decode(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if d.SkippedRelations != 0 || len(d.Buildings) != 1 || len(d.Buildings[0].Holes) != 1 {
		t.Fatalf("expected 1 courtyard relation building, got %+v", d)
	}
	s, err := Build(d, DefaultHeightPolicy())
	if err != nil || len(s.Buildings) != 1 || len(s.Issues) != 0 {
		t.Fatalf("build courtyard failed: buildings=%d issues=%v err=%v", len(s.Buildings), s.Issues, err)
	}
	// Roof area must equal 40*40 - 20*20 = 1200 m^2, with every triangle winding along its normal.
	m := s.Buildings[0].Mesh
	roofArea := 0.0
	for i := 0; i+2 < len(m.Indices); i += 3 {
		va, vb, vc := m.Vertices[m.Indices[i]], m.Vertices[m.Indices[i+1]], m.Vertices[m.Indices[i+2]]
		ux, uy, uz := vb.Position.X-va.Position.X, vb.Position.Y-va.Position.Y, vb.Position.Z-va.Position.Z
		wx, wy, wz := vc.Position.X-va.Position.X, vc.Position.Y-va.Position.Y, vc.Position.Z-va.Position.Z
		nx, ny, nz := uy*wz-uz*wy, uz*wx-ux*wz, ux*wy-uy*wx
		if nx*va.Normal.X+ny*va.Normal.Y+nz*va.Normal.Z <= 0 {
			t.Fatalf("triangle %d winds against normal %+v", i/3, va.Normal)
		}
		if va.Normal.Z > 0.9 {
			roofArea += 0.5 * nz
		}
	}
	if math.Abs(roofArea-1200) > 1.5 {
		t.Fatalf("courtyard roof area = %.2f m^2, want 1200", roofArea)
	}
	// Center (0,0) is open courtyard; (15,0) is inside the building wing; (9.5,0) is within 1m of inner wall.
	if s.InsideBuilding(Vec3{X: 0, Y: 0}, 0) {
		t.Fatal("courtyard center reported as inside building")
	}
	if !s.InsideBuilding(Vec3{X: 15, Y: 0}, 0) {
		t.Fatal("building wing reported as outside building")
	}
	if !s.InsideBuilding(Vec3{X: 9.5, Y: 0}, 1.0) {
		t.Fatal("clearance margin near inner courtyard wall ignored")
	}
}
func TestConcaveMeshWindingAndNormals(t *testing.T) {
	// A 10x10 L with a 6x6 corner removed. Both source windings must produce
	// exactly the footprint's area on the roof, with no triangles filling the notch.
	input := []Vec3{{X: 0, Y: 0}, {X: 10, Y: 0}, {X: 10, Y: 4}, {X: 4, Y: 4}, {X: 4, Y: 10}, {X: 0, Y: 10}}
	for _, reverse := range []bool{false, true} {
		points := make([]Coordinate, 0, len(input)+1)
		for i := range input {
			j := i
			if reverse {
				j = len(input) - 1 - i
			}
			v := input[j]
			points = append(points, (Projection{}).Unproject(v.X, v.Y))
		}
		points = append(points, points[0])
		ring, err := footprint(points, Projection{})
		if err != nil {
			t.Fatal(err)
		}
		roof, err := triangulate(ring)
		if err != nil {
			t.Fatal(err)
		}
		area := 0.0
		for i := 0; i < len(roof); i += 3 {
			a, b, c := ring[roof[i]], ring[roof[i+1]], ring[roof[i+2]]
			cross := cross(a, b, c)
			if cross <= 0 {
				t.Fatal("roof faces inward")
			}
			area += cross / 2
			mid := Vec3{X: (a.X + b.X + c.X) / 3, Y: (a.Y + b.Y + c.Y) / 3}
			if !contains(ring, mid) {
				t.Fatal("roof escaped footprint")
			}
		}
		if math.Abs(area-64) > .001 {
			t.Fatalf("roof area = %g", area)
		}
		mesh := extrude(ring, roof, Height{Top: 20, Base: 3}, color.RGBA{255, 255, 255, 255})
		for _, v := range mesh.Vertices {
			if v.Position.Z != 3 && v.Position.Z != 20 {
				t.Fatal("incorrect height")
			}
			if math.Abs(math.Sqrt(v.Normal.X*v.Normal.X+v.Normal.Y*v.Normal.Y+v.Normal.Z*v.Normal.Z)-1) > 1e-6 {
				t.Fatal("invalid normal")
			}
		}
		for _, i := range mesh.Indices {
			if int(i) >= len(mesh.Vertices) {
				t.Fatal("index outside vertices")
			}
		}
	}
}

func TestDecodeAndRejectUnsupportedSource(t *testing.T) {
	bounds := Bounds{0, 0, .01, .01}
	source := `{"elements":[
 {"type":"node","id":1,"lat":0.001,"lon":0.001},
 {"type":"node","id":2,"lat":0.001,"lon":0.002},
 {"type":"node","id":3,"lat":0.002,"lon":0.001},
 {"type":"node","id":4,"lat":0.003,"lon":0.003},
 {"type":"node","id":5,"lat":0.003,"lon":0.004},
 {"type":"node","id":6,"lat":0.004,"lon":0.003},
 {"type":"way","id":10,"nodes":[1,2,3,1],"tags":{"building":"yes","height":"12"}},
 {"type":"way","id":11,"nodes":[1,99,3,1],"tags":{"building":"yes"}},
 {"type":"way","id":12,"nodes":[4,5,6,4],"tags":{"building":"yes"}},
 {"type":"relation","id":20,"members":[{"type":"way","ref":12,"role":"outer"}],"tags":{"building":"yes","height":"18","type":"multipolygon"}},
 {"type":"relation","id":21,"members":[{"type":"way","ref":999,"role":"outer"}],"tags":{"building":"yes","type":"multipolygon"}}
 ]}`
	d, err := DecodeWithBounds(strings.NewReader(source), bounds)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Buildings) != 2 || d.Buildings[0].ID != "relation/20" || d.Buildings[1].ID != "way/10" || d.SkippedRelations != 1 || d.SkippedWays != 1 {
		t.Fatalf("unexpected decode: %+v", d)
	}
	for _, bad := range []string{`{}`, `{"remark":"query timed out","elements":[]}`, `{"elements":`} {
		_, err := DecodeWithBounds(strings.NewReader(bad), bounds)
		// Empty documents are valid but contain no buildings; partial queries aren't.
		if bad != "{}" && err == nil {
			t.Fatal("incomplete source accepted")
		}
	}
	scene, err := Build(d, DefaultHeightPolicy())
	if err != nil || len(scene.Buildings) != 2 {
		t.Fatalf("build: %v %+v", err, scene.Issues)
	}
	if scene.Buildings[0].Height.Top != 18 || scene.Buildings[1].Height.Top != 12 {
		t.Fatal("lost source height")
	}
}
func TestInvalidRingAndPartPrecedence(t *testing.T) {
	bounds := Bounds{0, 0, .01, .01}
	ring := []Coordinate{{.001, .001}, {.001, .003}, {.003, .003}, {.003, .001}, {.001, .001}}
	part := []Coordinate{{.0015, .0015}, {.0015, .002}, {.002, .002}, {.002, .0015}, {.0015, .0015}}
	bowtie := []Coordinate{{.001, .001}, {.003, .003}, {.003, .001}, {.001, .003}, {.001, .001}}
	d := Dataset{Bounds: bounds, Buildings: []Building{{ID: "outline", Footprint: ring}, {ID: "part", Footprint: part, Part: true, Tags: map[string]string{"height": "20"}}, {ID: "invalid", Footprint: bowtie}}}
	scene, err := Build(d, DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if len(scene.Buildings) != 1 || scene.Buildings[0].ID != "part" || scene.Stats.Superseded != 1 || len(scene.Issues) != 1 {
		t.Fatalf("unexpected precedence %+v %+v", scene.Stats, scene.Issues)
	}
	if _, err = Build(d, HeightPolicy{MetersPerLevel: math.NaN()}); err == nil {
		t.Fatal("invalid height policy accepted")
	}
}
func TestClientLimitsAndCancellation(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Query().Get("bbox") == "" || r.Header.Get("User-Agent") == "" {
			t.Error("missing request metadata")
		}
		fmt.Fprint(w, `{"elements":[]}`)
	}))
	defer server.Close()
	client := Client{HTTP: server.Client(), Endpoint: server.URL}
	b, _ := Around(Coordinate{40, -74}, 100)
	if _, err := client.Fetch(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Fetch(context.Background(), Bounds{0, 0, 1, 1}); err == nil || requests != 1 {
		t.Fatal("oversized area reached server")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.Fetch(ctx, b); err == nil {
		t.Fatal("cancelled request succeeded")
	}
}

func TestProjectionRoundTrip(t *testing.T) {
	p := Projection{Origin: Coordinate{40.7415, -73.989}}
	for _, c := range []Coordinate{{40.7415, -73.989}, {40.742, -73.988}, {40.740, -73.990}} {
		x, y := p.Project(c)
		back := p.Unproject(x, y)
		if math.Abs(c.Lat-back.Lat) > 1e-9 || math.Abs(c.Lon-back.Lon) > 1e-9 {
			t.Fatalf("round trip %+v -> %+v", c, back)
		}
	}
}

func TestTerrainHeightfieldAndBuildingGrounding(t *testing.T) {
	b, _ := Around(Coordinate{Lat: 41.0465, Lon: -73.5418}, 200)
	proj := Projection{Origin: b.Center()}
	ringCoords := func(x0, y0, x1, y1 float64) []Coordinate {
		return []Coordinate{
			proj.Unproject(x0, y0),
			proj.Unproject(x1, y0),
			proj.Unproject(x1, y1),
			proj.Unproject(x0, y1),
			proj.Unproject(x0, y0),
		}
	}
	d := Dataset{
		Bounds: b,
		Buildings: []Building{
			// Uphill complex: parent outline superseded by a 15m podium + raised 15..45m tower part.
			{ID: "outline", Footprint: ringCoords(40, 20, 80, 60), Tags: map[string]string{"building": "yes", "height": "45"}},
			{ID: "podium", Footprint: ringCoords(40, 20, 80, 60), Part: true, Tags: map[string]string{"building:part": "yes", "height": "15"}},
			{ID: "tower", Footprint: ringCoords(50, 30, 70, 50), Part: true, Tags: map[string]string{"building:part": "yes", "min_height": "15", "height": "45"}},
			// Downhill standalone building on the west slope.
			{ID: "valley", Footprint: ringCoords(-90, -20, -60, 10), Tags: map[string]string{"building": "yes", "height": "12"}},
		},
		Roads: []Road{
			{ID: "hill-rd", Highway: "primary", Points: []Coordinate{proj.Unproject(-150, 0), proj.Unproject(150, 0)}},
		},
	}

	// Datum 100 m at origin + 10% east slope (z = 100 + 0.1*x + 0.05*y).
	slope := func(c Coordinate) (float64, bool) {
		x, y := proj.Project(c)
		if x > 180 {
			return 0, false // test edge void propagation
		}
		return 100.0 + 0.1*x + 0.05*y, true
	}

	s, err := BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{
		Elevation:   slope,
		TerrainGrid: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !s.HasTerrain() || s.TerrainGrid != 16 || len(s.Terrain.Vertices) != 17*17 || len(s.Terrain.Indices) != 6*16*16 {
		t.Fatalf("unexpected terrain mesh: grid=%d verts=%d idx=%d", s.TerrainGrid, len(s.Terrain.Vertices), len(s.Terrain.Indices))
	}
	if math.Abs(s.Datum-100.0) > 1e-3 {
		t.Fatalf("expected Datum 100.0, got %g", s.Datum)
	}
	if math.Abs(s.GroundElevation(0, 0)) > 0.05 {
		t.Fatalf("expected ~0 grade at origin, got %g", s.GroundElevation(0, 0))
	}

	byID := map[string]Volume{}
	for _, v := range s.Buildings {
		byID[v.ID] = v
	}
	podium, tower, valley := byID["podium"], byID["tower"], byID["valley"]
	// Podium and tower share the parent outline's reference grade, so tower.Base == podium.Top.
	if math.Abs(tower.Height.Base-podium.Height.Top) > 1e-6 {
		t.Fatalf("multi-part gap on slope: podium.Top=%g tower.Base=%g", podium.Height.Top, tower.Height.Base)
	}
	// Downhill corner of podium at (40, 20) has grade ~ 4 + 1 = 5.0m (terrain mesh at 4.9m);
	// podium.Base must sit below the terrain mesh at every footprint vertex (no floating walls).
	for _, corner := range podium.Footprint {
		meshZ := s.GroundElevation(corner.X, corner.Y) - terrainSurfaceBias
		if podium.Height.Base > meshZ+1e-6 {
			t.Fatalf("podium floats above terrain at (%g,%g): base=%g terrainMesh=%g", corner.X, corner.Y, podium.Height.Base, meshZ)
		}
	}
	// Valley building sits below datum (negative local Z) with positive extrusion height.
	if valley.Height.Base >= -5.0 || valley.Height.Top <= valley.Height.Base {
		t.Fatalf("expected negative local elevation in valley, got %+v", valley.Height)
	}
	// Road across the hill must be subdivided and follow the slope.
	if len(s.Roads) < 4 || s.Roads[0][0].Z >= s.Roads[len(s.Roads)-1][1].Z {
		t.Fatalf("expected subdivided uphill road segments, got %d segments", len(s.Roads))
	}
}

func TestRoofShapesEavesSeparationAndWatertightManifold(t *testing.T) {
	policy := DefaultHeightPolicy()

	// 1. Eaves height resolution rules.
	hPyr := policy.Resolve(map[string]string{"height": "40", "roof:height": "10", "roof:shape": "pyramidal"})
	if hPyr.Top != 40 || hPyr.Eaves != 30 || hPyr.Base != 0 || hPyr.RoofShape != RoofPyramidal {
		t.Fatalf("pyramidal height = %+v", hPyr)
	}
	hGabLevels := policy.Resolve(map[string]string{"building:levels": "3", "roof:levels": "1", "roof:shape": "gabled", "roof:orientation": "across"})
	if hGabLevels.Top != 12 || hGabLevels.Eaves != 9 || !hGabLevels.RoofAcross || hGabLevels.RoofShape != RoofGabled {
		t.Fatalf("gabled levels = %+v", hGabLevels)
	}
	hGabDefault := policy.Resolve(map[string]string{"building:levels": "2", "roof:shape": "gabled"})
	if hGabDefault.Top != 9 || hGabDefault.Eaves != 6 {
		t.Fatalf("gabled implicit 1-level roof = %+v", hGabDefault)
	}
	hSkill := policy.Resolve(map[string]string{"height": "190", "roof:height": "25", "roof:shape": "skillion", "roof:direction": "WSW"})
	if hSkill.Top != 190 || hSkill.Eaves != 165 || !hSkill.HasRoofDirection || math.Abs(hSkill.RoofDirection-247.5) > 1e-6 {
		t.Fatalf("skillion compass height = %+v", hSkill)
	}
	for tag, want := range map[string]RoofShape{
		"hipped":      RoofHipped,
		"half-hipped": RoofHipped,
		"mansard":     RoofMansard,
		"dome":        RoofDome,
		"onion":       RoofDome,
		"gambrel":     RoofGambrel,
	} {
		h := policy.Resolve(map[string]string{"height": "24", "roof:height": "6", "roof:shape": tag})
		if h.RoofShape != want || h.Top != 24 || h.Eaves != 18 {
			t.Fatalf("resolve roof:shape=%s: got %+v, want shape=%s eaves=18 top=24", tag, h, want)
		}
	}

	// 2. Extrude pyramidal, gabled, skillion, hipped, mansard, dome, gambrel, and non-star U-shape fallback.
	b, _ := Around(Coordinate{Lat: 41.0465, Lon: -73.5418}, 200)
	proj := Projection{Origin: b.Center()}
	rect := func(x0, y0, x1, y1 float64) []Coordinate {
		return []Coordinate{
			proj.Unproject(x0, y0),
			proj.Unproject(x1, y0),
			proj.Unproject(x1, y1),
			proj.Unproject(x0, y1),
			proj.Unproject(x0, y0),
		}
	}
	ngon := func(cx, cy, r float64, n int) []Coordinate {
		pts := make([]Coordinate, n+1)
		for i := 0; i < n; i++ {
			a := 2 * math.Pi * float64(i) / float64(n)
			pts[i] = proj.Unproject(cx+r*math.Cos(a), cy+r*math.Sin(a))
		}
		pts[n] = pts[0]
		return pts
	}
	uShape := []Coordinate{
		proj.Unproject(-30, -30), proj.Unproject(0, -30), proj.Unproject(0, -5),
		proj.Unproject(-20, -5), proj.Unproject(-20, 5), proj.Unproject(0, 5),
		proj.Unproject(0, 30), proj.Unproject(-30, 30), proj.Unproject(-30, -30),
	}

	d := Dataset{
		Bounds: b,
		Buildings: []Building{
			{ID: "pyramid-tower", Footprint: rect(10, 10, 30, 30), Tags: map[string]string{"building": "yes", "height": "40", "roof:height": "12", "roof:shape": "pyramidal"}},
			{ID: "gable-along", Footprint: rect(40, 10, 70, 26), Tags: map[string]string{"building": "house", "height": "11", "roof:height": "4", "roof:shape": "gabled"}},
			{ID: "gable-across", Footprint: rect(40, 35, 70, 51), Tags: map[string]string{"building": "house", "height": "11", "roof:height": "4", "roof:shape": "gabled", "roof:orientation": "across"}},
			{ID: "skillion-shed", Footprint: rect(-60, 10, -40, 30), Tags: map[string]string{"building": "yes", "height": "15", "roof:height": "5", "roof:shape": "skillion", "roof:direction": "90"}},
			{ID: "hipped-hall", Footprint: rect(10, -60, 46, -42), Tags: map[string]string{"building": "yes", "height": "16", "roof:height": "5", "roof:shape": "hipped"}},
			{ID: "hipped-square", Footprint: rect(-60, -60, -44, -44), Tags: map[string]string{"building": "yes", "height": "16", "roof:height": "5", "roof:shape": "half-hipped"}},
			{ID: "mansard-townhouse", Footprint: rect(-30, 40, -6, 58), Tags: map[string]string{"building": "apartments", "height": "20", "roof:height": "4.5", "roof:shape": "mansard"}},
			{ID: "dome-cupola", Footprint: ngon(20, -25, 9, 8), Tags: map[string]string{"building:part": "yes", "min_height": "10", "height": "26", "roof:height": "9", "roof:shape": "dome"}},
			{ID: "onion-turret", Footprint: ngon(-50, 45, 6, 6), Tags: map[string]string{"building:part": "yes", "height": "22", "roof:height": "7", "roof:shape": "onion"}},
			{ID: "gambrel-barn", Footprint: rect(45, -35, 75, -17), Tags: map[string]string{"building": "barn", "height": "14", "roof:height": "5.5", "roof:shape": "gambrel"}},
			{ID: "gambrel-across", Footprint: rect(45, -62, 75, -44), Tags: map[string]string{"building": "house", "height": "14", "roof:height": "5", "roof:shape": "gambrel", "roof:orientation": "across"}},
			{ID: "u-pyramid-fallback", Footprint: uShape, Tags: map[string]string{"building": "yes", "height": "18", "roof:height": "6", "roof:shape": "pyramidal"}},
		},
	}

	scene, err := Build(d, policy)
	if err != nil || len(scene.Buildings) != 12 || len(scene.Issues) != 0 {
		t.Fatalf("build roofs: buildings=%d issues=%v err=%v", len(scene.Buildings), scene.Issues, err)
	}

	key3 := func(p Vec3) string {
		return fmt.Sprintf("%.4f,%.4f,%.4f", p.X, p.Y, p.Z)
	}
	for _, vol := range scene.Buildings {
		m := vol.Mesh
		pitchedFaces := 0
		maxZ := -1e9
		halfEdges := map[[2]string]int{}
		for i := 0; i+2 < len(m.Indices); i += 3 {
			va, vb, vc := m.Vertices[m.Indices[i]], m.Vertices[m.Indices[i+1]], m.Vertices[m.Indices[i+2]]
			for _, v := range []Vertex{va, vb, vc} {
				maxZ = max(maxZ, v.Position.Z)
				nLen := math.Sqrt(v.Normal.X*v.Normal.X + v.Normal.Y*v.Normal.Y + v.Normal.Z*v.Normal.Z)
				if math.Abs(nLen-1) > 1e-5 {
					t.Fatalf("%s non-unit normal %+v", vol.ID, v.Normal)
				}
			}
			ux, uy, uz := vb.Position.X-va.Position.X, vb.Position.Y-va.Position.Y, vb.Position.Z-va.Position.Z
			wx, wy, wz := vc.Position.X-va.Position.X, vc.Position.Y-va.Position.Y, vc.Position.Z-va.Position.Z
			nx, ny, nz := uy*wz-uz*wy, uz*wx-ux*wz, ux*wy-uy*wx
			if nx*va.Normal.X+ny*va.Normal.Y+nz*va.Normal.Z <= 0 {
				t.Fatalf("%s triangle %d winds against normal %+v", vol.ID, i/3, va.Normal)
			}
			if va.Normal.Z > 0.01 && va.Normal.Z < 0.999 {
				pitchedFaces++
			}
			ka, kb, kc := key3(va.Position), key3(vb.Position), key3(vc.Position)
			halfEdges[[2]string{ka, kb}]++
			halfEdges[[2]string{kb, kc}]++
			halfEdges[[2]string{kc, ka}]++
		}
		if math.Abs(maxZ-vol.Height.Top) > 1e-4 {
			t.Fatalf("%s peak Z = %g, want %g", vol.ID, maxZ, vol.Height.Top)
		}
		if vol.ID != "u-pyramid-fallback" && pitchedFaces == 0 {
			t.Fatalf("%s emitted no pitched roof faces", vol.ID)
		}
		// Every volume must be a closed watertight 2-manifold (every directed edge matched by its reverse).
		for edge, count := range halfEdges {
			rev := [2]string{edge[1], edge[0]}
			if halfEdges[rev] != count {
				t.Fatalf("%s non-watertight edge %v (forward=%d reverse=%d)", vol.ID, edge, count, halfEdges[rev])
			}
		}
	}
}
