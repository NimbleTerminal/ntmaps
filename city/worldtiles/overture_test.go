package worldtiles

import (
	"errors"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

func TestResolveHeight(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	n := func(v int) *int { return &v }
	for _, c := range []struct {
		name string
		f    Feature
		want float64
		rule HeightRule
	}{
		{"recorded", Feature{Height: f(12)}, 12, HeightRecorded},
		{"recorded lower bound", Feature{Height: f(1)}, 1, HeightRecorded},
		{"recorded upper bound", Feature{Height: f(1000)}, 1000, HeightRecorded},
		{"recorded wins over floors", Feature{Height: f(20), NumFloors: n(4)}, 20, HeightRecorded},
		{"height below 1 falls to floors", Feature{Height: f(0.5), NumFloors: n(4)}, 12, HeightFloors},
		{"floors only", Feature{NumFloors: n(1)}, 3, HeightFloors},
		{"floors up to 1000 m", Feature{NumFloors: n(333)}, 999, HeightFloors},
		{"floors above 1000 m is default", Feature{NumFloors: n(334)}, 8, HeightDefault},
		{"height above 1000 is default", Feature{Height: f(1001)}, 8, HeightDefault},
		{"negative height is default", Feature{Height: f(-3)}, 8, HeightDefault},
		{"NaN height is default", Feature{Height: f(math.NaN())}, 8, HeightDefault},
		{"zero floors is default", Feature{NumFloors: n(0)}, 8, HeightDefault},
		{"negative floors is default", Feature{NumFloors: n(-2)}, 8, HeightDefault},
		{"nothing is default", Feature{}, 8, HeightDefault},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, rule := ResolveHeight(c.f)
			if got != c.want || rule != c.rule {
				t.Fatalf("ResolveHeight = %v, rule %v; want %v, rule %v", got, rule, c.want, c.rule)
			}
		})
	}
}

func readFixture(t *testing.T) ([]Feature, ReadReport) {
	t.Helper()
	file, err := os.Open("testdata/extract_small.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var features []Feature
	rep, err := ReadExtract(file, func(f Feature) error {
		features = append(features, f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return features, rep
}

func TestReadExtractFixture(t *testing.T) {
	features, rep := readFixture(t)
	// Nine lines: a, b, c, d, d-p1, d-p2, e (underground), f (null geometry),
	// orphan-p. The blank line is not a row.
	if rep.Rows != 9 || rep.Kept != 7 || rep.SkippedBadGeometry != 1 || rep.SkippedUnderground != 1 {
		t.Fatalf("report %+v", rep)
	}
	if len(features) != rep.Kept {
		t.Fatalf("callback saw %d features, report says %d kept", len(features), rep.Kept)
	}
	// OpenStreetMap: a, d, d-p1, d-p2, orphan-p, b; Microsoft: b.
	if rep.Sources["OpenStreetMap"] != 6 || rep.Sources["Microsoft ML Buildings"] != 1 || len(rep.Sources) != 2 {
		t.Fatalf("sources %v", rep.Sources)
	}
	byID := map[string]Feature{}
	for _, f := range features {
		byID[f.ID] = f
	}
	if a := byID["a"]; a.Type != "building" || a.Height == nil || *a.Height != 12 || a.NumFloors != nil || a.MinHeight != nil || a.HasParts {
		t.Fatalf("a: %+v", a)
	}
	if b := byID["b"]; b.NumFloors == nil || *b.NumFloors != 4 || b.Height != nil || len(b.Sources) != 2 {
		t.Fatalf("b: %+v", b)
	}
	if c := byID["c"]; c.Height != nil || c.NumFloors != nil || c.Sources != nil {
		t.Fatalf("c: %+v", c)
	}
	d := byID["d"]
	if !d.HasParts || len(d.Polygons) != 1 || len(d.Polygons[0]) != 1 || len(d.Polygons[0][0]) != 5 {
		t.Fatalf("d: %+v", d)
	}
	// GeoJSON is [lon, lat].
	if first := d.Polygons[0][0][0]; first != (city.Coordinate{Lat: 41.0534, Lon: -73.5390}) {
		t.Fatalf("d first point %+v", first)
	}
	p2 := byID["d-p2"]
	if p2.Type != "building_part" || p2.BuildingID != "d" || p2.MinHeight == nil || *p2.MinHeight != 40 {
		t.Fatalf("d-p2: %+v", p2)
	}
	if _, ok := byID["e"]; ok {
		t.Fatal("underground row reached the callback")
	}
}

func TestReadExtractTruncated(t *testing.T) {
	data, err := os.ReadFile("testdata/extract_small.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	// Cut in the middle of the second row.
	cut := strings.Index(string(data), "\n") + 40
	_, err = ReadExtract(strings.NewReader(string(data[:cut])), func(Feature) error { return nil })
	if err == nil {
		t.Fatal("want an error for input cut mid-row")
	}
}

func TestReadExtractBadJSON(t *testing.T) {
	_, err := ReadExtract(strings.NewReader("not json\n"), func(Feature) error { return nil })
	if err == nil {
		t.Fatal("want an error for a row that is not JSON")
	}
}

func TestReadExtractCallbackError(t *testing.T) {
	stop := errors.New("stop")
	file, err := os.Open("testdata/extract_small.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	calls := 0
	rep, err := ReadExtract(file, func(Feature) error { calls++; return stop })
	if !errors.Is(err, stop) || calls != 1 || rep.Kept != 1 {
		t.Fatalf("err %v, calls %d, report %+v", err, calls, rep)
	}
}

func row(id, geometry string) string {
	return `{"id":"` + id + `","type":"building","geometry":` + geometry + "}\n"
}

func TestReadExtractOddGeometry(t *testing.T) {
	const square = `[[0,0],[0.001,0],[0.001,0.001],[0,0.001],[0,0]]`
	input := row("point", `{"type":"Point","coordinates":[1,2]}`) +
		row("short", `{"type":"Polygon","coordinates":[[[0,0],[1,1]]]}`) +
		row("no-rings", `{"type":"Polygon","coordinates":[]}`) +
		row("lon-range", `{"type":"Polygon","coordinates":[[[181,0],[181,1],[182,1],[181,0]]]}`) +
		row("lat-range", `{"type":"Polygon","coordinates":[[[0,91],[1,91],[1,92],[0,91]]]}`) +
		row("bad-hole", `{"type":"Polygon","coordinates":[`+square+`,[[0,0],[1,1]]]}`) +
		row("garbled", `{"type":"Polygon","coordinates":"x"}`) +
		row("empty-multi", `{"type":"MultiPolygon","coordinates":[]}`) +
		row("multi", `{"type":"MultiPolygon","coordinates":[[`+square+`],[[[1,1],[1.001,1],[1.001,1.001],[1,1]]]]}`) +
		row("unclosed", `{"type":"Polygon","coordinates":[[[0,0],[0.001,0],[0.001,0.001]]]}`) +
		row("three-dim", `{"type":"Polygon","coordinates":[[[0,0,5],[0.001,0,5],[0.001,0.001,5],[0,0,5]]]}`) +
		row("holes", `{"type":"Polygon","coordinates":[`+square+`,[[0.0002,0.0002],[0.0004,0.0002],[0.0004,0.0004],[0.0002,0.0002]]]}`) +
		row("half-bad-multi", `{"type":"MultiPolygon","coordinates":[[`+square+`],[[[0,0],[1,1]]]]}`)
	got := map[string]Feature{}
	rep, err := ReadExtract(strings.NewReader(input), func(f Feature) error { got[f.ID] = f; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if rep.Rows != 13 || rep.Kept != 5 || rep.SkippedBadGeometry != 8 {
		t.Fatalf("report %+v", rep)
	}
	for _, id := range []string{"point", "short", "no-rings", "lon-range", "lat-range", "bad-hole", "garbled", "empty-multi"} {
		if _, ok := got[id]; ok {
			t.Errorf("%s: kept, want skipped", id)
		}
	}
	if m := got["multi"]; len(m.Polygons) != 2 {
		t.Errorf("multi: %d polygons, want 2", len(m.Polygons))
	}
	// The second polygon of "multi" is unclosed (3 points) and gets closed.
	if r := got["multi"].Polygons[1][0]; len(r) != 4 || r[0] != r[3] {
		t.Errorf("multi second ring %v", r)
	}
	// An unclosed ring is closed.
	if u := got["unclosed"]; len(u.Polygons) != 1 || len(u.Polygons[0][0]) != 4 || u.Polygons[0][0][0] != u.Polygons[0][0][3] {
		t.Errorf("unclosed: %+v", u.Polygons)
	}
	// A third number is ignored.
	if th := got["three-dim"]; len(th.Polygons) != 1 || th.Polygons[0][0][1] != (city.Coordinate{Lat: 0, Lon: 0.001}) {
		t.Errorf("three-dim: %+v", th.Polygons)
	}
	if h := got["holes"]; len(h.Polygons) != 1 || len(h.Polygons[0]) != 2 {
		t.Errorf("holes: %+v", h.Polygons)
	}
	// A multipolygon with one degenerate polygon keeps the good one.
	if m := got["half-bad-multi"]; len(m.Polygons) != 1 {
		t.Errorf("half-bad-multi: %d polygons, want 1", len(m.Polygons))
	}
}

func TestReadExtractLongLine(t *testing.T) {
	// One polygon with a ring far longer than a default bufio.Scanner token.
	var b strings.Builder
	b.WriteString(`{"id":"big","type":"building","geometry":{"type":"Polygon","coordinates":[[[0,0]`)
	const points = 200000
	for i := 1; i <= points; i++ {
		x := float64(i) / points * 0.001
		b.WriteString(`,[` + strconv.FormatFloat(x, 'f', 9, 64) + `,0.0005]`)
	}
	b.WriteString(`,[0,0]]]}}` + "\n")
	if b.Len() < 2*1024*1024 {
		t.Fatalf("line only %d bytes", b.Len())
	}
	var n int
	rep, err := ReadExtract(strings.NewReader(b.String()), func(f Feature) error { n = len(f.Polygons[0][0]); return nil })
	if err != nil || rep.Kept != 1 || n != points+2 {
		t.Fatalf("err %v, report %+v, ring %d", err, rep, n)
	}
}

func TestReadExtractNumberShapes(t *testing.T) {
	input := `{"id":"x","type":"building","height":null,"min_height":2.5,"num_floors":3.0,"geometry":{"type":"Polygon","coordinates":[[[0,0],[0.001,0],[0.001,0.001],[0,0]]]}}` + "\n" +
		`{"id":"y","type":"building","num_floors":2.5,"geometry":{"type":"Polygon","coordinates":[[[0,0],[0.001,0],[0.001,0.001],[0,0]]]}}` + "\n"
	got := map[string]Feature{}
	if _, err := ReadExtract(strings.NewReader(input), func(f Feature) error { got[f.ID] = f; return nil }); err != nil {
		t.Fatal(err)
	}
	if x := got["x"]; x.Height != nil || x.MinHeight == nil || *x.MinHeight != 2.5 || x.NumFloors == nil || *x.NumFloors != 3 {
		t.Fatalf("x: %+v", x)
	}
	// A fractional floor count is not a floor count.
	if y := got["y"]; y.NumFloors != nil {
		t.Fatalf("y: %+v", y)
	}
}

func TestAssembleParts(t *testing.T) {
	features, _ := readFixture(t)
	buildings, orphans := Assemble(features)
	if orphans != 1 {
		t.Fatalf("orphanParts = %d, want 1", orphans)
	}
	if len(buildings) != 4 {
		t.Fatalf("%d buildings, want 4 (a, b, c, d)", len(buildings))
	}
	byID := map[string]Building{}
	var order []string
	for _, b := range buildings {
		id := b.Footprints[0].ID
		order = append(order, id)
		byID[id] = b
	}
	if strings.Join(order, ",") != "a,b,c,d-p1" {
		t.Fatalf("order %v", order)
	}

	a, b, c, d := byID["a"], byID["b"], byID["c"], byID["d-p1"]
	// A building's ID is its own, also when its parts stand for it.
	if a.ID != "a" || b.ID != "b" || c.ID != "c" || d.ID != "d" {
		t.Fatalf("building IDs %q, %q, %q, %q; want a, b, c, d", a.ID, b.ID, c.ID, d.ID)
	}
	if len(a.Footprints) != 1 || a.Footprints[0].Height != 12 || !a.Footprints[0].HasHeight || a.Rule != HeightRecorded {
		t.Fatalf("a: %+v", a)
	}
	if b.Footprints[0].Height != 12 || b.Rule != HeightFloors {
		t.Fatalf("b: %+v", b)
	}
	if c.Footprints[0].Height != DefaultHeight || !c.Footprints[0].HasHeight || c.Rule != HeightDefault {
		t.Fatalf("c: %+v", c)
	}
	for _, x := range []Building{a, b, c, d} {
		for _, fp := range x.Footprints {
			if fp.HasGround || len(fp.Holes) != 0 || len(fp.Outer) != 5 {
				t.Fatalf("footprint %+v", fp)
			}
		}
	}
	if len(a.Footprints) != 1 || a.Footprints[0].MinHeight != 0 {
		t.Fatalf("a footprints %+v", a.Footprints)
	}

	if len(d.Footprints) != 2 {
		t.Fatalf("d has %d footprints, want 2", len(d.Footprints))
	}
	p1, p2 := d.Footprints[0], d.Footprints[1]
	if p1.ID != "d-p1" || p1.Height != 40 || p1.MinHeight != 0 || p2.ID != "d-p2" || p2.Height != 60 || p2.MinHeight != 40 {
		t.Fatalf("d footprints %+v", d.Footprints)
	}
	if d.Rule != HeightRecorded {
		t.Fatalf("d rule %v", d.Rule)
	}
	// The level uses the parent outline: 0.0005 x 0.0004 degrees at 41.05 N.
	area := 0.0004 * metersPerDegree * 0.0005 * metersPerDegree * math.Cos(41.0536*math.Pi/180)
	if got := d.Level; got != LevelFor(60, area) || got != 13 {
		t.Fatalf("d.Level = %d, want %d", got, LevelFor(60, area))
	}
	// The centre is the parent outline's box centre.
	if math.Abs(d.Lat-41.0536) > 1e-9 || math.Abs(d.Lon-(-73.53875)) > 1e-9 {
		t.Fatalf("d centre %v, %v", d.Lat, d.Lon)
	}
	for _, id := range []string{"e", "f", "orphan-p", "d-p2"} {
		if _, ok := byID[id]; ok {
			t.Errorf("%s should not start a building", id)
		}
	}
	if a.Level != 15 {
		t.Fatalf("a.Level = %d, want 15", a.Level)
	}
}

func square(lat, lon, side float64) []city.Coordinate {
	return []city.Coordinate{{Lat: lat, Lon: lon}, {Lat: lat, Lon: lon + side}, {Lat: lat + side, Lon: lon + side}, {Lat: lat + side, Lon: lon}, {Lat: lat, Lon: lon}}
}

func TestAssembleEdgeCases(t *testing.T) {
	h := func(v float64) *float64 { return &v }
	const u = 0.0001 // ~ 11 m
	features := []Feature{
		// has_parts but no part present: represented by its own outline.
		{ID: "lonely", Type: "building", HasParts: true, Height: h(30), Polygons: [][][]city.Coordinate{{square(10, 10, u)}}},
		// Parts of a building that does not say it has parts are not used.
		{ID: "plain", Type: "building", Height: h(10), Polygons: [][][]city.Coordinate{{square(11, 10, u)}}},
		{ID: "plain-p", Type: "building_part", BuildingID: "plain", Height: h(99), Polygons: [][][]city.Coordinate{{square(11, 10, u)}}},
		// Raised standalone outline keeps its min_height.
		{ID: "raised", Type: "building", Height: h(20), MinHeight: h(5), Polygons: [][][]city.Coordinate{{square(12, 10, u)}}},
		{ID: "flat", Type: "building", Height: h(20), MinHeight: h(-1), Polygons: [][][]city.Coordinate{{square(12.5, 10, u)}}},
		// A part with min_height >= height is kept as is.
		{ID: "odd", Type: "building", HasParts: true, Polygons: [][][]city.Coordinate{{square(13, 10, u)}}},
		{ID: "odd-p", Type: "building_part", BuildingID: "odd", Height: h(10), MinHeight: h(15), Polygons: [][][]city.Coordinate{{square(13, 10, u)}}},
		// Multipolygon with a hole: pieces get "#n" ids, the first is the hole carrier.
		{ID: "multi", Type: "building", Height: h(10), Polygons: [][][]city.Coordinate{
			{square(14, 10, 4*u), square(14+u, 10+u, u)},
			{square(14, 10.01, u)},
		}},
		// Underground features never survive, and parts of an underground building are orphans.
		{ID: "deep", Type: "building", IsUnderground: true, HasParts: true, Polygons: [][][]city.Coordinate{{square(15, 10, u)}}},
		{ID: "deep-p", Type: "building_part", BuildingID: "deep", Polygons: [][][]city.Coordinate{{square(15, 10, u)}}},
		{ID: "gone", Type: "building", IsUnderground: true, Polygons: [][][]city.Coordinate{{square(16, 10, u)}}},
		// A building with a footprint-less row is ignored.
		{ID: "empty", Type: "building"},
		// A tall part decides the rule.
		{ID: "mix", Type: "building", HasParts: true, Polygons: [][][]city.Coordinate{{square(17, 10, u)}}},
		{ID: "mix-1", Type: "building_part", BuildingID: "mix", Polygons: [][][]city.Coordinate{{square(17, 10, u)}}},
		{ID: "mix-2", Type: "building_part", BuildingID: "mix", Height: h(30), Polygons: [][][]city.Coordinate{{square(17, 10, u)}}},
	}
	// Input order must not matter.
	rev := make([]Feature, len(features))
	for i, f := range features {
		rev[len(features)-1-i] = f
	}
	b1, o1 := Assemble(features)
	b2, o2 := Assemble(rev)
	if o1 != 1 || o2 != 1 {
		t.Fatalf("orphans %d, %d; want 1 (deep-p)", o1, o2)
	}
	if len(b1) != len(b2) {
		t.Fatalf("%d vs %d buildings", len(b1), len(b2))
	}
	byID := map[string]Building{}
	for i := range b1 {
		if b1[i].Footprints[0].ID != b2[i].Footprints[0].ID {
			t.Fatalf("order differs at %d", i)
		}
		byID[b1[i].Footprints[0].ID] = b1[i]
	}
	var ids []string
	for _, b := range b1 {
		ids = append(ids, b.Footprints[0].ID)
	}
	if got := strings.Join(ids, ","); got != "flat,lonely,mix-1,multi#0,odd-p,plain,raised" {
		t.Fatalf("ids %s", got)
	}

	if l := byID["lonely"]; l.Footprints[0].Height != 30 || l.Rule != HeightRecorded {
		t.Fatalf("lonely %+v", l)
	}
	if p := byID["plain"]; len(p.Footprints) != 1 || p.Footprints[0].Height != 10 {
		t.Fatalf("plain %+v", p)
	}
	if r := byID["raised"]; r.Footprints[0].MinHeight != 5 {
		t.Fatalf("raised %+v", r)
	}
	if f := byID["flat"]; f.Footprints[0].MinHeight != 0 {
		t.Fatalf("flat %+v", f)
	}
	if o := byID["odd-p"]; o.Footprints[0].Height != 10 || o.Footprints[0].MinHeight != 15 {
		t.Fatalf("odd %+v", o)
	}
	m := byID["multi#0"]
	if len(m.Footprints) != 2 || m.Footprints[0].ID != "multi#0" || m.Footprints[1].ID != "multi#1" {
		t.Fatalf("multi %+v", m.Footprints)
	}
	if m.ID != "multi" || byID["mix-1"].ID != "mix" || byID["odd-p"].ID != "odd" {
		t.Fatalf("building IDs %q, %q, %q; want multi, mix, odd", m.ID, byID["mix-1"].ID, byID["odd-p"].ID)
	}
	if len(m.Footprints[0].Holes) != 1 || len(m.Footprints[1].Holes) != 0 {
		t.Fatalf("multi holes %+v", m.Footprints)
	}
	if x := byID["mix-1"]; len(x.Footprints) != 2 || x.Rule != HeightRecorded || x.Level != 14 {
		t.Fatalf("mix %+v", x)
	}
}

// A part with no usable height of its own takes its building's height, when
// the building has a recorded height or a floor count, and counts under the
// building's rule.
func TestAssemblePartHeights(t *testing.T) {
	h := func(v float64) *float64 { return &v }
	n := func(v int) *int { return &v }
	const u = 0.0001 // ~ 11 m
	outline := func(lat float64) [][][]city.Coordinate { return [][][]city.Coordinate{{square(lat, 10, u)}} }
	parent := func(id string, lat float64, height *float64, floors *int) Feature {
		return Feature{ID: id, Type: "building", HasParts: true, Height: height, NumFloors: floors, Polygons: outline(lat)}
	}
	part := func(id, building string, lat float64, height, minHeight *float64, floors *int) Feature {
		return Feature{ID: id, Type: "building_part", BuildingID: building, Height: height, MinHeight: minHeight, NumFloors: floors, Polygons: outline(lat)}
	}
	features := []Feature{
		// The building's recorded height.
		parent("rec", 10, h(60), nil),
		part("rec-p", "rec", 10, nil, nil, nil),
		// The building's floors: 5 x 3 m.
		parent("flo", 11, nil, n(5)),
		part("flo-p", "flo", 11, nil, nil, nil),
		// A building with no height of its own: the default, as before.
		parent("def", 12, nil, nil),
		part("def-p", "def", 12, nil, nil, nil),
		// A raised part under a 60 m building: 20 to 60 m, not dropped for
		// starting above the 8 m default.
		parent("raised", 13, h(60), nil),
		part("raised-p", "raised", 13, nil, h(20), nil),
		// A height that is not usable (below 1 m) falls through to the
		// building's too.
		parent("low", 14, h(30), nil),
		part("low-p", "low", 14, h(0.5), nil, nil),
		// A part's own height or floors win over the building's.
		parent("own", 15, h(60), nil),
		part("own-1", "own", 15, h(25), nil, nil),
		part("own-2", "own", 15, nil, nil, n(4)),
		// The tallest footprint is the inheriting part, so the building
		// counts under its building's rule, floors, not the other part's
		// recorded height.
		parent("mixed", 16, nil, n(15)),
		part("mixed-1", "mixed", 16, h(30), nil, nil),
		part("mixed-2", "mixed", 16, nil, nil, nil),
	}
	buildings, orphans := Assemble(features)
	if orphans != 0 || len(buildings) != 7 {
		t.Fatalf("%d buildings, %d orphans; want 7 and 0", len(buildings), orphans)
	}
	type fp struct{ height, minHeight float64 }
	byID := map[string]Building{}
	for _, b := range buildings {
		byID[b.Footprints[0].ID] = b
	}
	for _, c := range []struct {
		first string
		want  []fp
		rule  HeightRule
		max   float64
	}{
		{"rec-p", []fp{{60, 0}}, HeightRecorded, 60},
		{"flo-p", []fp{{15, 0}}, HeightFloors, 15},
		{"def-p", []fp{{DefaultHeight, 0}}, HeightDefault, DefaultHeight},
		{"raised-p", []fp{{60, 20}}, HeightRecorded, 60},
		{"low-p", []fp{{30, 0}}, HeightRecorded, 30},
		{"own-1", []fp{{25, 0}, {12, 0}}, HeightRecorded, 25},
		{"mixed-1", []fp{{30, 0}, {45, 0}}, HeightFloors, 45},
	} {
		b, ok := byID[c.first]
		if !ok {
			t.Errorf("no building starting with %s", c.first)
			continue
		}
		var got []fp
		for _, f := range b.Footprints {
			if !f.HasHeight {
				t.Errorf("%s: footprint %s has no height", c.first, f.ID)
			}
			got = append(got, fp{f.Height, f.MinHeight})
		}
		if !reflect.DeepEqual(got, c.want) || b.Rule != c.rule {
			t.Errorf("%s: footprints %v, rule %v; want %v, rule %v", c.first, got, b.Rule, c.want, c.rule)
		}
		if want := LevelFor(c.max, u*metersPerDegree*u*metersPerDegree*math.Cos(b.Lat*math.Pi/180)); b.Level != want {
			t.Errorf("%s: level %d, want %d for %v m", c.first, b.Level, want, c.max)
		}
	}
	// The raised part is meshed from 20 to 60 m, not dropped.
	raised := byID["raised-p"]
	d, err := city.BuildDistrict(raised.Footprints, city.DistrictOptions{
		Origin: city.Geodetic{Lat: raised.Lat, Lon: raised.Lon}, DefaultHeight: DefaultHeight, CellSize: districtCellSize,
	})
	if err != nil || d.Report.DroppedInvalid != 0 || len(d.Cells) == 0 {
		t.Fatalf("raised part: err %v, report %+v", err, d.Report)
	}
}

func TestPolygonAreaM2(t *testing.T) {
	// 0.001 degrees of latitude is about 111.2 m; of longitude at 60 N half that.
	outer := square(60, 20, 0.001)
	got := polygonsAreaM2([][][]city.Coordinate{{outer}})
	want := 0.001 * metersPerDegree * 0.001 * metersPerDegree * math.Cos(60.0005*math.Pi/180)
	if math.Abs(got-want)/want > 1e-6 {
		t.Fatalf("area %v, want %v", got, want)
	}
	// A hole subtracts, and winding direction does not matter.
	hole := square(60.0002, 20.0002, 0.0002)
	reversed := make([]city.Coordinate, len(hole))
	for i, p := range hole {
		reversed[len(hole)-1-i] = p
	}
	holeArea := polygonsAreaM2([][][]city.Coordinate{{hole}})
	withHole := polygonsAreaM2([][][]city.Coordinate{{outer, reversed}})
	if math.Abs(withHole-(got-holeArea)) > 1e-6*got {
		t.Fatalf("with hole %v, want %v", withHole, got-holeArea)
	}
}

// A building carries every dataset of its own row and of every part that
// stands for it: distinct and sorted. A part of a building that does not stand
// for it, and a part with no building, add nothing.
func TestAssembleSources(t *testing.T) {
	const u = 0.0001
	outline := func(lat float64) [][][]city.Coordinate { return [][][]city.Coordinate{{square(lat, 10, u)}} }
	features := []Feature{
		{ID: "parts", Type: "building", HasParts: true, Sources: []string{"OpenStreetMap"}, Polygons: outline(10)},
		{ID: "parts-1", Type: "building_part", BuildingID: "parts", Sources: []string{"Microsoft ML Buildings"}, Polygons: outline(10)},
		{ID: "parts-2", Type: "building_part", BuildingID: "parts", Sources: []string{"OpenStreetMap", "USGS Lidar"}, Polygons: outline(10)},
		{ID: "plain", Type: "building", Sources: []string{"Google Open Buildings", "Google Open Buildings"}, Polygons: outline(11)},
		{ID: "none", Type: "building", Polygons: outline(12)},
		// Not HasParts: its part is ignored, so its sources are too.
		{ID: "ignored", Type: "building", Sources: []string{"OpenStreetMap"}, Polygons: outline(13)},
		{ID: "ignored-1", Type: "building_part", BuildingID: "ignored", Sources: []string{"Esri Community Maps"}, Polygons: outline(13)},
	}
	buildings, _ := Assemble(features)
	got := map[string][]string{}
	for _, b := range buildings {
		got[b.ID] = b.Sources
	}
	want := map[string][]string{
		"parts":   {"Microsoft ML Buildings", "OpenStreetMap", "USGS Lidar"},
		"plain":   {"Google Open Buildings"},
		"none":    nil,
		"ignored": {"OpenStreetMap"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sources %#v, want %#v", got, want)
	}
}
