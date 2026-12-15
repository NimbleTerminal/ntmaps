package bake

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

// glbDoc is the little of a glb a test needs to read back.
type glbDoc struct {
	Asset struct {
		Copyright string `json:"copyright"`
		Generator string `json:"generator"`
	} `json:"asset"`
	Scenes []struct {
		Name   string          `json:"name"`
		Extras json.RawMessage `json:"extras"`
	} `json:"scenes"`
	Nodes  []struct{ Name string } `json:"nodes"`
	Meshes []struct {
		Name       string `json:"name"`
		Primitives []struct {
			Attributes map[string]int `json:"attributes"`
			Indices    int            `json:"indices"`
		} `json:"primitives"`
	} `json:"meshes"`
	Accessors []struct {
		BufferView    int    `json:"bufferView"`
		ComponentType int    `json:"componentType"`
		Count         int    `json:"count"`
		Type          string `json:"type"`
	} `json:"accessors"`
	BufferViews []struct {
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
	} `json:"bufferViews"`
}

func parseGLB(t *testing.T, data []byte) (glbDoc, []byte) {
	t.Helper()
	if len(data) < 20 || string(data[:4]) != "glTF" || binary.LittleEndian.Uint32(data[8:12]) != uint32(len(data)) {
		t.Fatal("not a glb")
	}
	n := int(binary.LittleEndian.Uint32(data[12:16]))
	var doc glbDoc
	if err := json.Unmarshal(data[20:20+n], &doc); err != nil {
		t.Fatal(err)
	}
	return doc, data[20+n+8:]
}

func floats(doc glbDoc, bin []byte, accessor, per int) [][]float32 {
	a := doc.Accessors[accessor]
	v := doc.BufferViews[a.BufferView]
	out := make([][]float32, a.Count)
	for i := range out {
		out[i] = make([]float32, per)
		for k := range per {
			out[i][k] = math.Float32frombits(binary.LittleEndian.Uint32(bin[v.ByteOffset+(i*per+k)*4:]))
		}
	}
	return out
}

func ringAt(lat, lon float64) []city.Coordinate {
	const dLat, dLon = 0.0002, 0.0003
	return []city.Coordinate{{Lat: lat, Lon: lon}, {Lat: lat, Lon: lon + dLon}, {Lat: lat + dLat, Lon: lon + dLon}, {Lat: lat + dLat, Lon: lon}, {Lat: lat, Lon: lon}}
}

// The glb stores 32-bit floats on glTF's axes. A corner known as latitude,
// longitude and ellipsoidal height must still be within a centimeter of
// where city/geo.go puts it after that, 2.5 km from the origin.
func TestDistrictGLBKeepsCornersAndSaysItsFrame(t *testing.T) {
	origin := city.Geodetic{Lat: 40.7570, Lon: -73.9862, Height: -22.5}
	const geoid = -32.6
	fps := []city.Footprint{
		{ID: "near", Outer: ringAt(40.7571, -73.9861), Height: 80, HasHeight: true, Ground: 12, HasGround: true},
		{ID: "far", Outer: ringAt(40.7410, -74.0080), Height: 381, HasHeight: true, Ground: 3.5, HasGround: true},
	}
	d, err := city.BuildDistrict(fps, city.DistrictOptions{Origin: origin, GeoidOffset: geoid})
	if err != nil {
		t.Fatal(err)
	}
	meta := DistrictMeta{Name: "test district", Attribution: "Footprints © A City\nElevations: public domain", Source: "footprints.geojson", VerticalDatum: "NAVD88"}
	glb, sidecar, err := EncodeDistrict(d, meta)
	if err != nil {
		t.Fatal(err)
	}
	again, sidecar2, _ := EncodeDistrict(d, meta)
	if !bytes.Equal(glb, again) || !bytes.Equal(sidecar, sidecar2) {
		t.Fatal("two encodings differ")
	}
	doc, bin := parseGLB(t, glb)
	if doc.Asset.Copyright != "Footprints © A City Elevations: public domain" {
		t.Errorf("copyright %q", doc.Asset.Copyright)
	}
	if len(doc.Meshes) != len(d.Cells) || len(doc.Nodes) != len(d.Cells) || doc.Meshes[0].Name != d.Cells[0].Name {
		t.Errorf("%d meshes for %d cells", len(doc.Meshes), len(d.Cells))
	}

	frame := city.ENU{Origin: origin}
	var all [][]float32
	for mi, m := range doc.Meshes {
		attrs := m.Primitives[0].Attributes
		pos := floats(doc, bin, attrs["POSITION"], 3)
		rise := floats(doc, bin, attrs[RiseAttribute], 1)
		if len(rise) != len(pos) || len(pos) != len(d.Cells[mi].Mesh.Vertices) {
			t.Fatalf("mesh %s: %d positions, %d rise values", m.Name, len(pos), len(rise))
		}
		for i, r := range rise {
			if r[0] != d.Cells[mi].Rise[i] {
				t.Fatalf("mesh %s: rise %v at %d", m.Name, r[0], i)
			}
		}
		all = append(all, pos...)
	}
	for _, fp := range fps {
		for _, c := range fp.Outer[:4] {
			for _, h := range []float64{fp.Ground + geoid, fp.Ground + geoid + fp.Height} {
				want := frame.Project(city.Geodetic{Lat: c.Lat, Lon: c.Lon, Height: h})
				best := math.Inf(1)
				for _, p := range all {
					// glTF x = east, y = up, z = south.
					e, n, u := float64(p[0]), -float64(p[2]), float64(p[1])
					best = min(best, math.Sqrt((e-want.X)*(e-want.X)+(n-want.Y)*(n-want.Y)+(u-want.Z)*(u-want.Z)))
				}
				if best > 0.01 {
					t.Errorf("%s: corner %v at %.1f m is %.4f m from the nearest glb vertex", fp.ID, c, h, best)
				}
			}
		}
	}

	var info DistrictInfo
	if err := json.Unmarshal(sidecar, &info); err != nil {
		t.Fatal(err)
	}
	if info.Version != 1 || info.Frame != "enu" || info.Origin != origin || info.Units != "meters" ||
		info.GLTFAxes != (GLTFAxes{X: "east", Y: "up", Z: "south"}) || info.HeightDatum != "WGS84 ellipsoid" ||
		info.SourceVerticalDatum != "NAVD88" || info.GeoidOffsetMin != geoid || info.GeoidOffsetMax != geoid ||
		info.Attribution != doc.Asset.Copyright || info.Source != "footprints.geojson" || info.Name != "test district" {
		t.Errorf("sidecar %+v", info)
	}
	if len(info.Cells) != len(d.Cells) || info.Report.Built != 2 || info.Report.Triangles != 20 || info.Cells[0].Triangles != 10 {
		t.Errorf("sidecar cells %+v report %+v", info.Cells, info.Report)
	}
	// The glb carries the same record in its scene extras.
	var a, b any
	if json.Unmarshal(sidecar, &a) != nil || json.Unmarshal(doc.Scenes[0].Extras, &b) != nil {
		t.Fatal("extras or sidecar is not JSON")
	}
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	if !bytes.Equal(aj, bj) {
		t.Errorf("extras differ from the sidecar:\n%s\n%s", aj, bj)
	}

	if _, _, err := EncodeDistrict(city.District{}, meta); err == nil {
		t.Error("encoded an empty district")
	}
}

// The sidecar is read by other programs, so every key in it is lower case
// with underscores, the left-out footprints' among them.
func TestDistrictSidecarIssueKeys(t *testing.T) {
	fps := []city.Footprint{
		{ID: "good", Outer: ringAt(48.8566, 2.3522), Height: 20, HasHeight: true},
		{ID: "open", Outer: ringAt(48.8570, 2.3530)[:3], Height: 20, HasHeight: true},
	}
	d, err := city.BuildDistrict(fps, city.DistrictOptions{Origin: city.Geodetic{Lat: 48.8566, Lon: 2.3522}})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Report.Issues) != 1 {
		t.Fatalf("issues %+v, want the open ring's", d.Report.Issues)
	}
	_, sidecar, err := EncodeDistrict(d, DistrictMeta{Name: "keys"})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Report struct {
			Issues []map[string]string `json:"issues"`
		} `json:"report"`
	}
	if err := json.Unmarshal(sidecar, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Report.Issues) != 1 || doc.Report.Issues[0]["id"] != "open" || doc.Report.Issues[0]["reason"] == "" || len(doc.Report.Issues[0]) != 2 {
		t.Errorf("sidecar issues %v, want one with the keys id and reason", doc.Report.Issues)
	}
}
