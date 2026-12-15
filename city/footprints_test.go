package city

import (
	"math"
	"strings"
	"testing"
)

const footprintsDoc = `{
  "type": "FeatureCollection",
  "name": "buildings",
  "crs": {"type": "name", "properties": {"name": "urn:ogc:def:crs:OGC:1.3:CRS84"}},
  "features": [
    {"type": "Feature", "properties": {"bin": 1001, "roof_ft": 100, "ground_ft": "32.5"},
     "geometry": {"type": "Polygon", "coordinates": [[[-73.9862, 40.7570], [-73.9860, 40.7570], [-73.9860, 40.7572], [-73.9862, 40.7572], [-73.9862, 40.7570]],
       [[-73.98615, 40.75705], [-73.98605, 40.75705], [-73.98605, 40.75715], [-73.98615, 40.75705]]]}},
    {"type": "Feature", "properties": {"bin": "1002", "roof_ft": null},
     "geometry": {"type": "MultiPolygon", "coordinates": [
       [[[-73.9850, 40.7580], [-73.9848, 40.7580], [-73.9848, 40.7582]]],
       [[[-73.90, 40.70], [-73.89, 40.70], [-73.89, 40.71], [-73.90, 40.70]]]]}},
    {"type": "Feature", "properties": {"bin": 1003, "roof_ft": 50, "ground_ft": 10},
     "geometry": {"type": "Polygon", "coordinates": [[[-74.2, 40.5], [-74.1, 40.5], [-74.1, 40.6], [-74.2, 40.5]]]}},
    {"type": "Feature", "properties": {}, "geometry": {"type": "Point", "coordinates": [-73.986, 40.757]}},
    {"type": "Feature", "properties": {}, "geometry": null},
    {"type": "Feature", "properties": {"roof_ft": -4, "ground_ft": "low"},
     "geometry": {"type": "Polygon", "coordinates": [[[-73.9861, 40.7575], [-73.9860, 40.7575], [-73.9860, 40.7576], [-73.9861, 40.7575]]]}},
    {"type": "Feature", "properties": {}, "geometry": {"type": "Polygon", "coordinates": [[[-73.9861, 40.7575], [-73.9860, 400]]]}},
    {"type": "Feature", "properties": {}, "geometry": {"type": "Polygon", "coordinates": "nonsense"}}
  ],
  "trailer": [1, 2, {"deep": [3]}]
}`

var midtownBox = Bounds{South: 40.74, West: -74.01, North: 40.78, East: -73.96}

func TestReadFootprints(t *testing.T) {
	fps, rep, err := ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{
		Bounds:          midtownBox,
		HeightAttribute: "roof_ft", HeightUnit: Feet,
		GroundAttribute: "ground_ft", GroundUnit: USSurveyFeet,
		IDAttribute: "bin",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := FootprintReport{Features: 8, Kept: 3, OutsideBounds: 2, NotPolygons: 2, Invalid: 2, MissingHeight: 2, MissingGround: 2}
	if rep != want {
		t.Errorf("report %+v, want %+v", rep, want)
	}
	if len(fps) != 3 {
		t.Fatalf("%d footprints", len(fps))
	}
	a := fps[0]
	if a.ID != "1001" || len(a.Outer) != 5 || len(a.Holes) != 1 || len(a.Holes[0]) != 4 {
		t.Errorf("first footprint %+v", a)
	}
	if !a.HasHeight || math.Abs(a.Height-30.48) > 1e-9 {
		t.Errorf("height %v, want 100 ft = 30.48 m", a.Height)
	}
	if !a.HasGround || math.Abs(a.Ground-32.5*1200/3937) > 1e-9 {
		t.Errorf("ground %v, want 32.5 US survey feet", a.Ground)
	}
	// One polygon of a multipolygon, with an open ring closed.
	b := fps[1]
	if b.ID != "1002/0" || len(b.Outer) != 4 || b.Outer[0] != b.Outer[3] || b.HasHeight || b.HasGround {
		t.Errorf("second footprint %+v", b)
	}
	// No ID attribute: the feature's position. Unusable numbers: none.
	if c := fps[2]; c.ID != "feature/5" || c.HasHeight || c.HasGround {
		t.Errorf("third footprint %+v", c)
	}

	// The defaults: meters, no attributes.
	fps, rep, err = ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{Bounds: midtownBox})
	if err != nil || rep.MissingHeight != 3 || rep.MissingGround != 3 || fps[0].ID != "feature/0" {
		t.Errorf("no attributes: %+v %v", rep, err)
	}
	fps, _, err = ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{Bounds: midtownBox, HeightAttribute: "roof_ft"})
	if err != nil || fps[0].Height != 100 {
		t.Errorf("meters by default: %v %v", fps, err)
	}
}

func TestReadFootprintsErrors(t *testing.T) {
	ok := FootprintOptions{Bounds: midtownBox}
	for name, doc := range map[string]string{
		"empty":         ``,
		"array":         `[]`,
		"no features":   `{"type":"FeatureCollection"}`,
		"features type": `{"features":{}}`,
		"truncated":     footprintsDoc[:400],
		"bad feature":   `{"features":[{"type":"Feature","geometry":5}]}`,
		"unclosed":      `{"features":[]`,
	} {
		if _, _, err := ReadFootprints(strings.NewReader(doc), ok); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	if _, _, err := ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{}); err == nil {
		t.Error("read without bounds")
	}
	if _, _, err := ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{Bounds: midtownBox, HeightUnit: "yards"}); err == nil {
		t.Error("read heights in yards")
	}
	if _, _, err := ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{Bounds: midtownBox, GroundUnit: "fathoms"}); err == nil {
		t.Error("read elevations in fathoms")
	}
	if _, _, err := ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{Bounds: midtownBox, MaxFootprints: 2}); err == nil {
		t.Error("read past the limit")
	}
	for unit, want := range map[LengthUnit]float64{"": 1, Meters: 1, Feet: 0.3048, USSurveyFeet: 0.3048006096012192} {
		if got, err := unit.ToMeters(); err != nil || math.Abs(got-want) > 1e-15 {
			t.Errorf("unit %q: %v %v", unit, got, err)
		}
	}
}

func TestFootprintsBuildAndDatasetFallback(t *testing.T) {
	fps, _, err := ReadFootprints(strings.NewReader(footprintsDoc), FootprintOptions{
		Bounds: midtownBox, HeightAttribute: "roof_ft", HeightUnit: Feet, GroundAttribute: "ground_ft", GroundUnit: Feet,
	})
	if err != nil {
		t.Fatal(err)
	}
	d, err := BuildDistrict(fps, DistrictOptions{Origin: midtown, GeoidOffset: -32.6})
	if err != nil {
		t.Fatal(err)
	}
	if d.Report.Built != 3 || d.Report.DefaultHeights != 2 {
		t.Errorf("report %+v", d.Report)
	}
	// The first building's roof: 32.5 ft of ground, 100 ft of height,
	// and the geoid offset, as an ellipsoidal height.
	want := (32.5+100)*0.3048 - 32.6
	top := math.Inf(-1)
	for _, c := range d.Cells {
		for _, v := range c.Mesh.Vertices {
			g, _ := (ENU{Origin: midtown}).Unproject(v.Position)
			top = max(top, g.Height)
		}
	}
	if math.Abs(top-want) > 0.01 {
		t.Errorf("highest roof at %.3f m above the ellipsoid, want %.3f", top, want)
	}

	ds := Dataset{Buildings: []Building{
		{ID: "way/1", Footprint: boxRing(40.757, -73.986, 20, 20, 0), Tags: map[string]string{"height": "45"}},
		{ID: "way/2", Footprint: boxRing(40.758, -73.986, 20, 20, 0), Tags: map[string]string{"building:levels": "4"}},
		{ID: "way/3", Footprint: boxRing(40.759, -73.986, 20, 20, 0), Tags: map[string]string{"building": "yes"}},
		{ID: "way/4", Footprint: boxRing(40.757, -73.986, 5, 5, 0), Tags: map[string]string{"height": "60"}, Part: true},
	}}
	out := DatasetFootprints(ds, DefaultHeightPolicy())
	if len(out) != 3 || !out[0].HasHeight || out[0].Height != 45 || !out[1].HasHeight || out[2].HasHeight || out[0].HasGround {
		t.Errorf("dataset footprints %+v", out)
	}
}

// A building drawn the Simple 3D Buildings way, an outline way and its
// building:part ways grouped by a type=building relation, is one footprint,
// the outline's, and in a scene its parts.
func TestBuildingRelationKeepsItsOutline(t *testing.T) {
	// The outline is the outline whether or not it is also tagged as a
	// part, as some are.
	for _, outlineTags := range []string{`"building":"yes"`, `"building":"yes","building:part":"yes"`} {
		testBuildingRelationOutline(t, outlineTags)
	}
}

func testBuildingRelationOutline(t *testing.T, outlineTags string) {
	doc := `{"bounds":{"south":48.8560,"west":2.3510,"north":48.8572,"east":2.3534},"elements":[
 {"type":"node","id":1,"lat":48.8562,"lon":2.3514},{"type":"node","id":2,"lat":48.8562,"lon":2.3530},
 {"type":"node","id":3,"lat":48.8570,"lon":2.3530},{"type":"node","id":4,"lat":48.8570,"lon":2.3514},
 {"type":"node","id":5,"lat":48.8562,"lon":2.3522},{"type":"node","id":6,"lat":48.8570,"lon":2.3522},
 {"type":"way","id":10,"nodes":[1,2,3,4,1],"tags":{` + outlineTags + `,"height":"30"}},
 {"type":"way","id":11,"nodes":[1,5,6,4,1],"tags":{"building:part":"yes","height":"30"}},
 {"type":"way","id":12,"nodes":[5,2,3,6,5],"tags":{"building:part":"yes","height":"12"}},
 {"type":"relation","id":20,"tags":{"type":"building","building":"yes"},"members":[
  {"type":"way","ref":10,"role":"outline"},{"type":"way","ref":11,"role":"part"},{"type":"way","ref":12,"role":"part"}]}
]}`
	d, err := Decode(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	parts := 0
	for _, b := range d.Buildings {
		if b.Part {
			parts++
		}
		if b.Outline != (b.ID == "way/10") {
			t.Errorf("%s: outline %v", b.ID, b.Outline)
		}
	}
	if len(d.Buildings) != 3 || parts != 2 {
		t.Fatalf("%d buildings of which %d parts, want the outline and its two parts", len(d.Buildings), parts)
	}
	fps := DatasetFootprints(d, DefaultHeightPolicy())
	if len(fps) != 1 || !fps[0].HasHeight || fps[0].Height != 30 || len(fps[0].Outer) != 5 {
		t.Fatalf("footprints %+v, want the outline at 30 m", fps)
	}
	// A scene draws the parts in place of the outline that holds them.
	s, err := Build(d, DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Buildings) != 2 || s.Stats.Superseded != 1 || len(s.Issues) != 0 {
		t.Errorf("scene: %d buildings, %d superseded, issues %v; want the two parts and the outline superseded", len(s.Buildings), s.Stats.Superseded, s.Issues)
	}
}
