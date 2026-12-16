package bake

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

// featureMesh is n triangles of three vertices each.
func featureMesh(n int) city.Mesh {
	var m city.Mesh
	for i := range n {
		x := float64(i)
		for _, p := range []city.Vec3{{X: x}, {X: x + 1}, {X: x, Y: 1}} {
			m.Indices = append(m.Indices, uint32(len(m.Vertices)))
			m.Vertices = append(m.Vertices, city.Vertex{Position: p, Normal: city.Vec3{Z: 1}})
		}
	}
	return m
}

type featureDoc struct {
	ExtensionsUsed, ExtensionsRequired []string
	Extensions                         map[string]json.RawMessage
	Meshes                             []struct {
		Primitives []struct {
			Attributes map[string]int
			Extensions map[string]json.RawMessage
		}
	}
	BufferViews []struct{ ByteOffset, ByteLength, ByteStride int }
	Accessors   []struct {
		BufferView, ComponentType, Count int
		Type                             string
	}
}

func readFeatureDoc(t *testing.T, glb []byte) (doc featureDoc, view func(i int) []byte) {
	t.Helper()
	n := binary.LittleEndian.Uint32(glb[12:])
	if err := json.Unmarshal(glb[20:20+n], &doc); err != nil {
		t.Fatal(err)
	}
	bin := glb[28+n:]
	return doc, func(i int) []byte {
		v := doc.BufferViews[i]
		return bin[v.ByteOffset : v.ByteOffset+v.ByteLength]
	}
}

func TestTileFeatures(t *testing.T) {
	origin := city.Geodetic{Lat: 41, Lon: -73}
	m := featureMesh(3)
	f := &Features{
		Vertex: []uint32{0, 0, 0, 1, 1, 1, 0, 0, 0}, Count: 2, Class: "building",
		Properties: []FeatureProperty{
			{Name: "id", UUIDs: [][16]byte{{1, 2}, {3}}},
			{Name: "name", Strings: []string{"", "Café"}},
			{Name: "class", Strings: []string{"", ""}},
			{Name: "height", Numbers: []float32{8, 12.5}},
		},
	}
	glb, err := EncodeTileFeatures(m, f, nil, origin, "g", "c")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := EncodeQuantizedTileFeatures(m, f, origin, "g", "c"); err != nil || !bytes.Equal(again, glb) {
		t.Errorf("EncodeQuantizedTileFeatures differs from a tile of the mesh alone (err %v)", err)
	}
	doc, view := readFeatureDoc(t, glb)
	if want := []string{"KHR_mesh_quantization", "EXT_mesh_features", "EXT_structural_metadata"}; !slices.Equal(doc.ExtensionsUsed, want) || !slices.Equal(doc.ExtensionsRequired, want[:1]) {
		t.Errorf("extensions used %v, required %v", doc.ExtensionsUsed, doc.ExtensionsRequired)
	}
	p := doc.Meshes[0].Primitives[0]
	if got := string(p.Extensions["EXT_mesh_features"]); got != `{"featureIds":[{"attribute":0,"featureCount":2,"propertyTable":0}]}` {
		t.Errorf("EXT_mesh_features: %s", got)
	}
	a := doc.Accessors[p.Attributes["_FEATURE_ID_0"]]
	if a.ComponentType != 5123 || a.Count != 9 || a.Type != "SCALAR" || doc.BufferViews[a.BufferView].ByteStride != 4 {
		t.Errorf("_FEATURE_ID_0: %+v in %+v", a, doc.BufferViews[a.BufferView])
	}
	for i, want := range f.Vertex {
		if got := binary.LittleEndian.Uint16(view(a.BufferView)[4*i:]); uint32(got) != want {
			t.Errorf("vertex %d is of feature %d, want %d", i, got, want)
		}
	}
	var meta struct {
		Schema struct {
			Classes map[string]struct{ Properties map[string]json.RawMessage }
		}
		PropertyTables []struct {
			Class      string
			Count      int
			Properties map[string]struct {
				Values           int
				StringOffsets    *int
				StringOffsetType string
			}
		}
	}
	if err := json.Unmarshal(doc.Extensions["EXT_structural_metadata"], &meta); err != nil {
		t.Fatal(err)
	}
	table, schema := meta.PropertyTables[0], meta.Schema.Classes["building"].Properties
	// No feature has a class: the column says nothing and is left out.
	if len(table.Properties) != 3 || len(schema) != 3 || table.Class != "building" || table.Count != 2 || schema["class"] != nil {
		t.Fatalf("table %+v of schema %v", table, schema)
	}
	if got := view(table.Properties["id"].Values); len(got) != 32 || got[1] != 2 || got[16] != 3 {
		t.Errorf("ids %v", got)
	}
	if got := view(table.Properties["height"].Values); math.Float32frombits(binary.LittleEndian.Uint32(got[4:])) != 12.5 {
		t.Errorf("heights %v", got)
	}
	name := table.Properties["name"]
	if got := view(*name.StringOffsets); string(view(name.Values)) != "Café" || name.StringOffsetType != "UINT16" || !bytes.Equal(got, []byte{0, 0, 0, 0, 5, 0}) {
		t.Errorf("names %q, offsets %v of %s", view(name.Values), got, name.StringOffsetType)
	}
	for i, v := range doc.BufferViews[2:] {
		if v.ByteOffset%8 != 0 {
			t.Errorf("buffer view %d starts at %d, not a multiple of 8", i+2, v.ByteOffset)
		}
	}

	// Without features the tile is what it was.
	plain, err := EncodeTile(m, nil, origin, "g", "c")
	if err != nil {
		t.Fatal(err)
	}
	if none, err := EncodeTileFeatures(m, nil, nil, origin, "g", "c"); err != nil || !bytes.Equal(none, plain) || bytes.Contains(plain, []byte("FEATURE")) {
		t.Errorf("nil features change the tile (err %v)", err)
	}
}

// Past 65,536 features the attribute is float32s, and past 65,535 bytes of
// strings the offsets are 32-bit.
func TestTileFeaturesWide(t *testing.T) {
	const n = 1<<16 + 1
	m := featureMesh(n)
	f := &Features{Count: n, Class: "c", Properties: []FeatureProperty{{Name: "s", Strings: slices.Repeat([]string{"ab"}, n)}}}
	for i := range m.Vertices {
		f.Vertex = append(f.Vertex, uint32(i/3))
	}
	glb, err := EncodeTileFeatures(m, f, nil, city.Geodetic{}, "g", "c")
	if err != nil {
		t.Fatal(err)
	}
	doc, view := readFeatureDoc(t, glb)
	a := doc.Accessors[doc.Meshes[0].Primitives[0].Attributes["_FEATURE_ID_0"]]
	ids := view(a.BufferView)
	if last := math.Float32frombits(binary.LittleEndian.Uint32(ids[len(ids)-4:])); a.ComponentType != 5126 || last != n-1 {
		t.Errorf("component type %d, last feature %v; want 5126 and %d", a.ComponentType, last, n-1)
	}
	if !strings.Contains(string(doc.Extensions["EXT_structural_metadata"]), `"stringOffsetType":"UINT32"`) {
		t.Error("the string offsets are not UINT32")
	}
}

func TestTileFeaturesRejected(t *testing.T) {
	m := featureMesh(1)
	one := []uint32{0, 0, 0}
	for name, f := range map[string]*Features{
		"too few vertices":   {Vertex: one[:2], Count: 1},
		"a feature too many": {Vertex: []uint32{0, 0, 1}, Count: 1},
		"no features":        {Vertex: one},
		"a bad class":        {Vertex: one, Count: 1, Class: "a b", Properties: []FeatureProperty{{Name: "x", Numbers: []float32{1}}}},
		"a bad name":         {Vertex: one, Count: 1, Class: "c", Properties: []FeatureProperty{{Name: "1x", Numbers: []float32{1}}}},
		"a name twice":       {Vertex: one, Count: 1, Class: "c", Properties: []FeatureProperty{{Name: "x", Numbers: []float32{1}}, {Name: "x", Numbers: []float32{1}}}},
		"too many values":    {Vertex: one, Count: 1, Class: "c", Properties: []FeatureProperty{{Name: "x", Numbers: []float32{1, 2}}}},
		"two kinds":          {Vertex: one, Count: 1, Class: "c", Properties: []FeatureProperty{{Name: "x", Numbers: []float32{1}, Strings: []string{"a"}}}},
		"no values":          {Vertex: one, Count: 1, Class: "c", Properties: []FeatureProperty{{Name: "x"}}},
	} {
		if _, err := EncodeTileFeatures(m, f, nil, city.Geodetic{}, "g", "c"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := EncodeTileFeatures(city.Mesh{}, &Features{Count: 1}, []Splat{{Sigma: [3]float64{1, 1, 1}}}, city.Geodetic{}, "g", "c"); err == nil {
		t.Error("features without a mesh: no error")
	}
}
