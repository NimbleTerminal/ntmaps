package city

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedBoundsAndCompaction(t *testing.T) {
	source := `{"bounds":{"south":0,"west":0,"north":0.01,"east":0.01},"elements":[
 {"type":"node","id":1,"lat":0.001,"lon":0.001,"version":9,"user":"editor"},
 {"type":"node","id":2,"lat":0.002,"lon":0.002},
 {"type":"node","id":99,"lat":0.003,"lon":0.003},
 {"type":"way","id":10,"nodes":[1,2],"tags":{"highway":"residential","name":"Main","width":"20 ft","oneway":"-1"}},
 {"type":"way","id":99,"nodes":[99],"tags":{"landuse":"grass"}},
 {"type":"relation","id":20,"members":[{"type":"way","ref":11,"role":"outer"}],"tags":{"building":"yes"}},
 {"type":"way","id":11,"nodes":[1,2,1]}
 ]}`
	d, err := Decode(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	r := d.Roads[0]
	if r.ID != "way/10" || r.Name != "Main" || !r.OneWay || math.Abs(r.Width-6.096) > 1e-8 || r.NodeIDs[0] != 2 || r.Points[0].Lat != .002 {
		t.Fatalf("road semantics: %+v", r)
	}
	compact, err := CompactJSON(strings.NewReader(source), d.Bounds)
	if err != nil {
		t.Fatal(err)
	}
	for _, drop := range []string{`"version"`, `"user"`, `"id":99`, "landuse"} {
		if bytes.Contains(compact, []byte(drop)) {
			t.Fatalf("retained %s: %s", drop, compact)
		}
	}
	if !bytes.Contains(compact, []byte(`"role":"outer"`)) {
		t.Fatal("lost relation role")
	}
	back, err := Decode(bytes.NewReader(compact))
	if err != nil || len(back.Roads) != 1 || back.SkippedRelations != 1 || back.Bounds != d.Bounds {
		t.Fatalf("roundtrip: %+v %v", back, err)
	}
	override := Bounds{1, 1, 2, 2}
	back, err = DecodeWithBounds(bytes.NewReader(compact), override)
	if err != nil || back.Bounds != override {
		t.Fatal("override", err)
	}
	for _, bad := range []string{`{}`, `{"bounds":{"south":1,"west":0,"north":0,"east":1}}`, `{"remark":"timeout"}`} {
		if _, err := Decode(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid source", bad)
		}
	}
	if _, err := DecodeWithBounds(bytes.NewReader(compact), Bounds{}); err == nil {
		t.Fatal("invalid override accepted")
	}
}

func TestFootprintsClearanceAndBuildBudgets(t *testing.T) {
	b, _ := Around(Coordinate{}, 2000)
	p := Projection{b.Center()}
	ring := []Coordinate{p.Unproject(0, 0), p.Unproject(10, 0), p.Unproject(10, 10), p.Unproject(0, 10), p.Unproject(0, 0)}
	tags := map[string]string{"name": "Tower", "height": "100", "min_height": "50"}
	d := Dataset{Bounds: b, Buildings: []Building{{ID: "tower", Footprint: ring, Tags: tags}}}
	s, err := BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{MaxHeight: 30})
	if err != nil {
		t.Fatal(err)
	}
	v := s.Buildings[0]
	if v.Name != "Tower" || len(v.Footprint) != 4 || v.Max.Z != 30 || v.Min.Z != 0 {
		t.Fatalf("volume %+v", v)
	}
	tags["name"] = "changed"
	if v.Tags["name"] != "Tower" {
		t.Fatal("scene aliases source tags")
	}
	for _, c := range []struct {
		p      Vec3
		margin float64
		want   bool
	}{
		{Vec3{5, 5, 100}, 0, true}, {Vec3{0, 5, 0}, 0, true},
		{Vec3{-1, 5, 0}, 1.1, true}, {Vec3{-1, 5, 0}, .9, false},
		{Vec3{-1, -1, 0}, 1.1, false}, {Vec3{100, 100, 0}, 0, false},
	} {
		if got := s.InsideBuilding(c.p, c.margin); got != c.want {
			t.Fatalf("%+v: %v", c, got)
		}
	}
	if PolygonContains(nil, Vec3{}) || PolygonContains([]Vec3{{}, {X: 1}}, Vec3{}) {
		t.Fatal("degenerate polygon")
	}
	if _, err := BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{MaxTriangles: 11}); err == nil {
		t.Fatal("triangle budget ignored")
	}
	for _, o := range []BuildOptions{{MaxBuildings: -1}, {MaxRoads: -1}, {MaxTriangles: -1}, {MaxHeight: math.NaN()}} {
		if _, err := BuildWithOptions(d, DefaultHeightPolicy(), o); err == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
	d.Buildings = append(d.Buildings, d.Buildings[0])
	if _, err := BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{MaxBuildings: 1}); err == nil {
		t.Fatal("building budget ignored")
	}
	d.Buildings = nil
	d.Roads = make([]Road, 4001)
	if _, err := Build(d, DefaultHeightPolicy()); err == nil {
		t.Fatal("default road budget ignored")
	}
	if _, err := BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{MaxRoads: 4001}); err != nil {
		t.Fatal(err)
	}
}

func TestRoadClippingAndCategories(t *testing.T) {
	b := Bounds{-.001, -.001, .001, .001}
	d := Dataset{Bounds: b, Roads: []Road{
		{ID: "main", Highway: "residential", Points: []Coordinate{{0, -.002}, {0, 0}, {0, .002}}, NodeIDs: []int64{1, 2, 3}},
		{ID: "join", Highway: "primary", Points: []Coordinate{{0, 0}, {.0005, 0}}, NodeIDs: []int64{2, 4}},
	}}
	for _, pair := range [][2]string{{"footway", ""}, {"footway", "sidewalk"}, {"footway", "crossing"}, {"pedestrian", ""}, {"living_street", ""}} {
		d.Roads = append(d.Roads, Road{Highway: pair[0], Tags: map[string]string{"footway": pair[1]}, Points: []Coordinate{{0, 0}, {.0001, .0001}}})
	}
	s, err := Build(d, DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Driveable) != 4 || len(s.Footways) != 2 || len(s.Sidewalks) != 1 || len(s.Crosswalks) != 1 || len(s.Plazas) != 1 {
		t.Fatalf("categories %+v", s)
	}
	for i, want := range [][2]int64{{0, 2}, {2, 0}, {2, 4}} {
		w := s.Driveable[i]
		if w.NodeIDs[0] != want[0] || w.NodeIDs[1] != want[1] {
			t.Fatalf("clipped IDs %+v", w)
		}
	}
	s, err = BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{SynthesizeSidewalks: true})
	if err != nil || len(s.Sidewalks) != 7 {
		t.Fatalf("sidewalks %d %v", len(s.Sidewalks), err)
	}
	for _, w := range s.Sidewalks {
		if w.Synthetic && (w.NodeIDs[0] != 0 || w.Width != 2) {
			t.Fatal("synthetic topology")
		}
	}
}

func TestRibbonWinding(t *testing.T) {
	m := BuildRibbonMesh([][]Vec3{{{}, {X: 10}}, {{}, {}}}, 4, .1, color.RGBA{A: 255})
	if len(m.Indices) != 6 || len(m.Vertices) != 4 {
		t.Fatalf("ribbon %+v", m)
	}
	for i := 0; i < len(m.Indices); i += 3 {
		a, b, c := m.Vertices[m.Indices[i]], m.Vertices[m.Indices[i+1]], m.Vertices[m.Indices[i+2]]
		if cross(a.Position, b.Position, c.Position) <= 0 || a.Position.Z != .1 || a.Normal.Z != 1 {
			t.Fatal("ribbon winding/lift")
		}
	}
}

func TestOverpassProvider(t *testing.T) {
	b, _ := Around(Coordinate{40, -74}, 2000)
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("User-Agent") == "" {
			t.Error("request metadata")
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		query := r.Form.Get("data")
		for _, fragment := range []string{`way["building"]`, `way["building:part"]`, `way["highway"]`, `relation["building"]`, "(._;>;);out body;", fmt.Sprintf("%.7f,%.7f,%.7f,%.7f", b.South, b.West, b.North, b.East)} {
			if !strings.Contains(query, fragment) {
				t.Errorf("missing %s in %s", fragment, query)
			}
		}
		w.WriteHeader(status)
		fmt.Fprint(w, `{"elements":[]}`)
	}))
	defer server.Close()
	c := Client{HTTP: server.Client(), OverpassEndpoint: server.URL}
	d, err := c.FetchOverpass(context.Background(), b)
	if err != nil || d.Bounds != b {
		t.Fatal("fetch", err)
	}
	status = http.StatusTooManyRequests
	if _, err := c.FetchOverpass(context.Background(), b); err == nil {
		t.Fatal("HTTP failure ignored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.FetchOverpass(ctx, b); err == nil {
		t.Fatal("cancellation ignored")
	}
}

func TestDecodeDoesNotTruncateRoads(t *testing.T) {
	doc := osmDocument{Bounds: Bounds{0, 0, 1, 1}}
	for i := range 4001 {
		doc.Elements = append(doc.Elements, osmElement{Type: "way", ID: int64(i + 1), Geometry: []Coordinate{{.1, .1}, {.2, .2}}, Tags: map[string]string{"highway": "residential"}})
	}
	raw, _ := json.Marshal(doc)
	d, err := Decode(bytes.NewReader(raw))
	if err != nil || len(d.Roads) != 4001 {
		t.Fatalf("decode silently truncated: %d %v", len(d.Roads), err)
	}
}

func TestInvalidWidthsAndRaisedHeightLimit(t *testing.T) {
	for _, width := range []string{"NaN", "Inf", "-5", "unknown"} {
		raw := fmt.Sprintf(`{"bounds":{"south":0,"west":0,"north":1,"east":1},"elements":[{"type":"way","id":1,"geometry":[{"lat":0.1,"lon":0.1},{"lat":0.2,"lon":0.2}],"tags":{"highway":"residential","width":%q}}]}`, width)
		d, err := Decode(strings.NewReader(raw))
		if err != nil || d.Roads[0].Width != 0 {
			t.Fatalf("width %s: %+v %v", width, d, err)
		}
	}
	d := Dataset{Bounds: Bounds{0, 0, 1, 1}, Buildings: []Building{{Footprint: []Coordinate{{.1, .1}, {.1, .2}, {.2, .1}, {.1, .1}}, Tags: map[string]string{"height": "1200"}}}}
	s, err := BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{MaxHeight: 1500})
	if err != nil || s.Buildings[0].Height.Top != 1200 {
		t.Fatalf("height cap: %+v %v", s, err)
	}
}
