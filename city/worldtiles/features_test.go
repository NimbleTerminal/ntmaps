package worldtiles

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

const testUUID = "0e8abfe5-a7f3-4e8e-b6f0-db1fb0bb5b0c"

// A row's name, class and sources reach the building, the parts of a
// building answering for its height alone.
func TestAssembleFeatureProperties(t *testing.T) {
	const ring = `"geometry":{"type":"Polygon","coordinates":[[[-73.539,41.053],[-73.538,41.053],[-73.538,41.054],[-73.539,41.054],[-73.539,41.053]]]}`
	rows := strings.Join([]string{
		`{"id":"a","type":"building","height":20,"class":"office","subtype":"commercial","name":" Tower\u001b[31m One ","sources":["USGS Lidar","OpenStreetMap"],"outline_source":"OpenStreetMap","height_source":"USGS Lidar",` + ring + `}`,
		`{"id":"b","type":"building","num_floors":3,"subtype":"residential","sources":["Microsoft ML Buildings"],` + ring + `}`,
		`{"id":"c","type":"building","height":9,"has_parts":true,"name":"Hall","sources":["OpenStreetMap"],"outline_source":"OpenStreetMap",` + ring + `}`,
		`{"id":"c1","type":"building_part","building_id":"c","height":30,"name":"Spire","sources":["OpenStreetMap","Survey"],"outline_source":"OpenStreetMap","height_source":"Survey",` + ring + `}`,
		`{"id":"c2","type":"building_part","building_id":"c","sources":["OpenStreetMap"],` + ring + `}`,
		`{"id":"d","type":"building","height":7,"sources":["USGS Lidar","OpenStreetMap"],` + ring + `}`,
	}, "\n")
	var features []Feature
	if _, err := ReadExtract(strings.NewReader(rows), func(f Feature) error { features = append(features, f); return nil }); err != nil {
		t.Fatal(err)
	}
	buildings, _ := Assemble(features)
	var got []string
	for _, b := range buildings {
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%s|%s", b.ID, b.Name, b.Class, b.Rule, b.HeightSource, b.OutlineSource))
	}
	want := []string{
		"a|Tower[31m One|office|recorded|USGS Lidar|OpenStreetMap", // the escape character is gone
		"b||residential|floors||Microsoft ML Buildings",
		"c|Hall||recorded|Survey|OpenStreetMap",
		"d|||recorded||", // an old extract, with two sources: neither is known to be the outline's
	}
	if !slices.Equal(got, want) {
		t.Errorf("buildings\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Features are numbered as the mesh meets them, one per building whatever
// its footprints, and a building with no vertex is none.
func TestMeshFeatures(t *testing.T) {
	fp := func(h float64) city.Footprint { return city.Footprint{Height: h, HasHeight: true} }
	buildings := []Building{
		{ID: "not a uuid", Name: "first", Footprints: []city.Footprint{fp(10)}},
		{ID: "unbuilt", Name: "unbuilt", Footprints: []city.Footprint{fp(1)}},
		{ID: testUUID, Class: "office", Rule: HeightFloors, Footprints: []city.Footprint{fp(12), fp(31.26)}},
	}
	f := meshFeatures(buildings, []uint32{2, 2, 0, 2, 0})
	if !slices.Equal(f.Vertex, []uint32{0, 0, 1, 0, 1}) || f.Count != 2 || f.Class != FeatureClass {
		t.Fatalf("features %v of %d, class %q", f.Vertex, f.Count, f.Class)
	}
	byName := map[string]string{}
	for _, p := range f.Properties {
		switch {
		case p.Numbers != nil:
			byName[p.Name] = fmt.Sprint(p.Numbers)
		case p.UUIDs != nil:
			byName[p.Name] = fmt.Sprintf("%x", p.UUIDs)
		default:
			byName[p.Name] = strings.Join(p.Strings, ",")
		}
	}
	for name, want := range map[string]string{
		PropertyID:     "[" + strings.ReplaceAll(testUUID, "-", "") + " " + strings.Repeat("0", 32) + "]",
		PropertyName:   ",first",
		PropertyClass:  "office,",
		PropertyHeight: "[31.3 10]", PropertyHeightFrom: "floors,recorded",
	} {
		if byName[name] != want {
			t.Errorf("%s = %s, want %s", name, byName[name], want)
		}
	}
}
