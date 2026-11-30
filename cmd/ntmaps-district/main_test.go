package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city/bake"
)

const footprints = `{"type":"FeatureCollection","features":[
 {"type":"Feature","properties":{"id":"a","roof":100,"ground":30},"geometry":{"type":"Polygon","coordinates":[[[-73.9862,40.7570],[-73.9860,40.7570],[-73.9860,40.7572],[-73.9862,40.7572],[-73.9862,40.7570]]]}},
 {"type":"Feature","properties":{"id":"b"},"geometry":{"type":"Polygon","coordinates":[[[-73.9852,40.7580],[-73.9850,40.7580],[-73.9850,40.7582],[-73.9852,40.7582],[-73.9852,40.7580]]]}},
 {"type":"Feature","properties":{"id":"far","roof":10},"geometry":{"type":"Polygon","coordinates":[[[-73.90,40.70],[-73.89,40.70],[-73.89,40.71],[-73.90,40.70]]]}}]}`

func cli(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestBakeADistrict(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "buildings.geojson")
	if err := os.WriteFile(in, []byte(footprints), 0o644); err != nil {
		t.Fatal(err)
	}
	glb := filepath.Join(dir, "out", "midtown.glb")
	args := []string{
		"-footprints", in, "-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "40.7570,-73.9862,-22.5",
		"-height-attr", "roof", "-height-unit", "ft", "-ground-attr", "ground", "-ground-unit", "ft", "-id-attr", "id",
		"-geoid-offset", "-32.6", "-vertical-datum", "NAVD88", "-max-triangles", "1000",
		"-name", "midtown", "-attribution", "A City, public domain", "-o", glb,
	}
	code, out, errOut := cli(args...)
	if code != 0 {
		t.Fatalf("code %d\n%s%s", code, out, errOut)
	}
	for _, want := range []string{"3 features read, 2 inside the bounds, 1 outside", "1 without a height, 1 without a ground elevation", "built       2 buildings, 20 triangles", "defaults    1 heights, 1 ground"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	first, err := os.ReadFile(glb)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out", "midtown.district.json"))
	if err != nil {
		t.Fatal(err)
	}
	var info bake.DistrictInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatal(err)
	}
	if info.Frame != "enu" || info.Origin.Height != -22.5 || info.SourceVerticalDatum != "NAVD88" || info.GeoidOffsetMin != -32.6 ||
		info.Attribution != "A City, public domain" || info.Source != "buildings.geojson" || info.Report.Built != 2 {
		t.Errorf("sidecar %+v", info)
	}
	if code, _, _ := cli(args...); code != 0 {
		t.Fatal("second run failed")
	}
	if again, _ := os.ReadFile(glb); !bytes.Equal(first, again) {
		t.Error("two runs wrote different glbs")
	}

	for name, c := range map[string]struct {
		args []string
		code int
	}{
		"nothing":      {nil, 2},
		"no source":    {[]string{"-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "40.757,-73.9862,0"}, 2},
		"two sources":  {[]string{"-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "40.757,-73.9862,0", "-footprints", in, "-osm", in}, 2},
		"bad bounds":   {[]string{"-bounds", "1,2,3", "-origin", "40.757,-73.9862,0", "-footprints", in}, 2},
		"flipped":      {[]string{"-bounds", "40.78,-74.01,40.74,-73.96", "-origin", "40.757,-73.9862,0", "-footprints", in}, 2},
		"bad origin":   {[]string{"-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "north,-73.9862,0", "-footprints", in}, 2},
		"extra arg":    {[]string{"-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "40.757,-73.9862,0", "-footprints", in, "x"}, 2},
		"missing file": {[]string{"-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "40.757,-73.9862,0", "-footprints", filepath.Join(dir, "no.geojson")}, 1},
		"bad unit":     {[]string{"-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "40.757,-73.9862,0", "-footprints", in, "-height-unit", "yd"}, 1},
		"none inside":  {[]string{"-bounds", "10,10,11,11", "-origin", "10.5,10.5,0", "-footprints", in, "-o", filepath.Join(dir, "x.glb")}, 1},
		"not osm":      {[]string{"-bounds", "40.74,-74.01,40.78,-73.96", "-origin", "40.757,-73.9862,0", "-osm", filepath.Join(dir, "no.json")}, 1},
		"help":         {[]string{"-h"}, 0},
	} {
		if code, _, _ := cli(c.args...); code != c.code {
			t.Errorf("%s: exit code %d, want %d", name, code, c.code)
		}
	}
}
