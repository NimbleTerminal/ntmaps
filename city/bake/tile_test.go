package bake

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

// splatTileDoc is the part of a tile's glTF JSON the tile tests read.
type splatTileDoc struct {
	ExtensionsUsed     []string `json:"extensionsUsed"`
	ExtensionsRequired []string `json:"extensionsRequired"`
	Scene              int      `json:"scene"`
	Scenes             []struct {
		Nodes []int `json:"nodes"`
	} `json:"scenes"`
	Nodes     []splatTileNode   `json:"nodes"`
	Materials []json.RawMessage `json:"materials"`
	Meshes    []splatTileMesh   `json:"meshes"`
	Buffers   []struct {
		ByteLength int `json:"byteLength"`
	} `json:"buffers"`
	BufferViews []struct {
		Buffer     int  `json:"buffer"`
		ByteOffset int  `json:"byteOffset"`
		ByteLength int  `json:"byteLength"`
		ByteStride int  `json:"byteStride"`
		Target     *int `json:"target"`
	} `json:"bufferViews"`
	Accessors []struct {
		BufferView    *int      `json:"bufferView"`
		ComponentType int       `json:"componentType"`
		Normalized    bool      `json:"normalized"`
		Count         int       `json:"count"`
		Type          string    `json:"type"`
		Min           []float64 `json:"min"`
		Max           []float64 `json:"max"`
	} `json:"accessors"`
}

type splatTileNode struct {
	Name        string    `json:"name"`
	Mesh        *int      `json:"mesh"`
	Children    []int     `json:"children"`
	Matrix      []float64 `json:"matrix"`
	Translation []float64 `json:"translation"`
	Rotation    []float64 `json:"rotation"`
	Scale       []float64 `json:"scale"`
}

type splatTileMesh struct {
	Primitives []struct {
		Attributes map[string]int `json:"attributes"`
		Indices    *int           `json:"indices"`
		Material   *int           `json:"material"`
		Mode       *int           `json:"mode"`
		Extensions struct {
			Gaussian *struct {
				Kernel     string `json:"kernel"`
				ColorSpace string `json:"colorSpace"`
				Extensions struct {
					SPZ *struct {
						BufferView *int `json:"bufferView"`
					} `json:"KHR_gaussian_splatting_compression_spz_2"`
				} `json:"extensions"`
			} `json:"KHR_gaussian_splatting"`
		} `json:"extensions"`
	} `json:"primitives"`
}

// splatTile is a parsed tile: its JSON, raw and decoded, and its BIN chunk.
type splatTile struct {
	raw []byte
	doc splatTileDoc
	bin []byte
}

// readSplatTile checks the glb container of a tile and parses its JSON.
func readSplatTile(t *testing.T, glb []byte) splatTile {
	t.Helper()
	if len(glb) < 28 || string(glb[:4]) != "glTF" || binary.LittleEndian.Uint32(glb[4:]) != 2 {
		t.Fatal("not a glb 2.0")
	}
	if n := int(binary.LittleEndian.Uint32(glb[8:])); n != len(glb) || n%4 != 0 {
		t.Fatalf("glb header says %d bytes, file is %d", n, len(glb))
	}
	jsonLen := int(binary.LittleEndian.Uint32(glb[12:]))
	if string(glb[16:20]) != "JSON" || jsonLen%4 != 0 || 20+jsonLen+8 > len(glb) {
		t.Fatalf("bad JSON chunk: type %q, %d bytes", glb[16:20], jsonLen)
	}
	binAt := 20 + jsonLen
	binLen := int(binary.LittleEndian.Uint32(glb[binAt:]))
	if string(glb[binAt+4:binAt+8]) != "BIN\x00" || binLen%4 != 0 || binAt+8+binLen != len(glb) {
		t.Fatalf("bad BIN chunk: type %q, %d bytes", glb[binAt+4:binAt+8], binLen)
	}
	tile := splatTile{raw: glb[20:binAt], bin: glb[binAt+8:]}
	if err := json.Unmarshal(tile.raw, &tile.doc); err != nil {
		t.Fatal(err)
	}
	return tile
}

// checkViews checks that every buffer view lies inside the one buffer and
// the buffer inside the BIN chunk, and that no two views overlap.
func (s splatTile) checkViews(t *testing.T) {
	t.Helper()
	d := s.doc
	if len(d.Buffers) != 1 || d.Buffers[0].ByteLength > len(s.bin) {
		t.Fatalf("buffers %+v for a %d byte BIN chunk", d.Buffers, len(s.bin))
	}
	type span struct{ from, to int }
	var spans []span
	for i, v := range d.BufferViews {
		if v.Buffer != 0 || v.ByteOffset < 0 || v.ByteLength <= 0 || v.ByteOffset+v.ByteLength > d.Buffers[0].ByteLength {
			t.Errorf("bufferView %d %+v lies outside the %d byte buffer", i, v, d.Buffers[0].ByteLength)
		}
		for _, o := range spans {
			if v.ByteOffset < o.to && o.from < v.ByteOffset+v.ByteLength {
				t.Errorf("bufferView %d %+v overlaps bytes %d to %d", i, v, o.from, o.to)
			}
		}
		spans = append(spans, span{v.ByteOffset, v.ByteOffset + v.ByteLength})
	}
}

// wantSplatAttributes are the attributes a splat primitive declares, with the
// accessor each must name: what CesiumJS maps an SPZ payload onto.
var wantSplatAttributes = []struct {
	name          string
	kind          string
	componentType int
	normalized    bool
}{
	{"POSITION", "VEC3", 5126, false},
	{"COLOR_0", "VEC4", 5121, true},
	{"KHR_gaussian_splatting:SCALE", "VEC3", 5126, false},
	{"KHR_gaussian_splatting:ROTATION", "VEC4", 5126, false},
	{"KHR_gaussian_splatting:SH_DEGREE_1_COEF_0", "VEC3", 5126, false},
	{"KHR_gaussian_splatting:SH_DEGREE_1_COEF_1", "VEC3", 5126, false},
	{"KHR_gaussian_splatting:SH_DEGREE_1_COEF_2", "VEC3", 5126, false},
}

// splatNode checks the shape CesiumJS reads a splat tile by and returns the
// POSITION accessor, the payload's buffer view and the node's matrix: the
// scene's first node is the only node, with a matrix, a mesh and no other
// transform, parent or child; its mesh has one POINTS primitive with no
// indices or material, declaring exactly wantSplatAttributes, each an accessor
// of count splats with no buffer view; and KHR_gaussian_splatting names the
// kernel, the colour space and an SPZ payload in a buffer view.
func (s splatTile) splatNode(t *testing.T, count int) (accessor, view int, matrix []float64) {
	t.Helper()
	d := s.doc
	if d.Scene != 0 || len(d.Scenes) != 1 || !slices.Equal(d.Scenes[0].Nodes, []int{0}) || len(d.Nodes) != 1 {
		t.Fatalf("scene %d of %+v with %d nodes: want one scene whose one node is node 0", d.Scene, d.Scenes, len(d.Nodes))
	}
	n := d.Nodes[0]
	if len(n.Matrix) != 16 || n.Mesh == nil || n.Translation != nil || n.Rotation != nil || n.Scale != nil || n.Children != nil {
		t.Fatalf("node 0 %+v: want a matrix and a mesh, no other transform and no children", n)
	}
	for _, key := range []string{`"scale"`, `"translation"`, `"rotation"`, `"children"`} {
		if bytes.Contains(s.raw, []byte(key)) {
			t.Errorf("the glTF JSON has %s", key)
		}
	}
	if len(d.Meshes) != 1 || len(d.Meshes[*n.Mesh].Primitives) != 1 {
		t.Fatalf("%d meshes: want one, of one primitive", len(d.Meshes))
	}
	p := d.Meshes[*n.Mesh].Primitives[0]
	if p.Mode == nil || *p.Mode != 0 {
		t.Errorf("splat primitive mode %v, want 0 (POINTS)", p.Mode)
	}
	if p.Indices != nil || p.Material != nil {
		t.Errorf("splat primitive has indices %v, material %v", p.Indices, p.Material)
	}
	if len(p.Attributes) != len(wantSplatAttributes) || len(d.Accessors) != len(wantSplatAttributes) {
		t.Errorf("%d attributes %v over %d accessors: want exactly %d", len(p.Attributes), p.Attributes, len(d.Accessors), len(wantSplatAttributes))
	}
	seen := map[int]bool{}
	for _, want := range wantSplatAttributes {
		i, ok := p.Attributes[want.name]
		if !ok || i < 0 || i >= len(d.Accessors) || seen[i] {
			t.Fatalf("attribute %s names accessor %d (declared %v) of %d", want.name, i, ok, len(d.Accessors))
		}
		seen[i] = true
		a := d.Accessors[i]
		if a.BufferView != nil || a.Count != count || a.Type != want.kind || a.ComponentType != want.componentType || a.Normalized != want.normalized {
			t.Errorf("%s accessor %+v: want %d %s of component type %d (normalized %v) with no buffer view", want.name, a, count, want.kind, want.componentType, want.normalized)
		}
		if (want.name == "POSITION") != (a.Min != nil || a.Max != nil) {
			t.Errorf("%s accessor has min %v and max %v: only POSITION has bounds", want.name, a.Min, a.Max)
		}
	}
	// CesiumJS takes the harmonics' degree from how many attributes name
	// SH_DEGREE_: three, and neither a degree 0 one nor an opacity.
	harmonics := 0
	for name := range p.Attributes {
		if strings.Contains(name, "SH_DEGREE_") {
			harmonics++
		}
		if strings.Contains(name, "OPACITY") || strings.Contains(name, "SH_DEGREE_0") {
			t.Errorf("attribute %s is declared", name)
		}
	}
	if harmonics != 3 {
		t.Errorf("%d SH_DEGREE_ attributes, want 3: degree 1", harmonics)
	}
	g := p.Extensions.Gaussian
	if g == nil || g.Kernel != "ellipse" || g.ColorSpace != "srgb_rec709_display" {
		t.Fatalf("KHR_gaussian_splatting %+v", g)
	}
	spz := g.Extensions.SPZ
	if spz == nil || spz.BufferView == nil || *spz.BufferView < 0 || *spz.BufferView >= len(d.BufferViews) {
		t.Fatalf("KHR_gaussian_splatting_compression_spz_2 %+v names no buffer view", spz)
	}
	return p.Attributes["POSITION"], *spz.BufferView, n.Matrix
}

// checkSplats checks the splat primitive's POSITION bounds and its SPZ
// payload against splats, which fit their scale bytes as they are: float
// VEC3 bounds of the positions as stored, and the payload's bytes, 4-byte
// aligned, which are EncodeSPZ's.
func (s splatTile) checkSplats(t *testing.T, accessor, view int, splats []Splat) {
	t.Helper()
	a := s.doc.Accessors[accessor]
	if len(a.Min) != 3 || len(a.Max) != 3 {
		t.Fatalf("POSITION min %v max %v", a.Min, a.Max)
	}
	for k := range 3 {
		lo, hi := math.Inf(1), math.Inf(-1)
		for _, sp := range splats {
			lo, hi = min(lo, sp.Position[k]), max(hi, sp.Position[k])
		}
		// Stored positions are on a 1/4096 m grid here.
		if math.Abs(a.Min[k]-lo) > 1.0/8192 || math.Abs(a.Max[k]-hi) > 1.0/8192 {
			t.Errorf("axis %d: POSITION spans %v to %v, splats %v to %v", k, a.Min[k], a.Max[k], lo, hi)
		}
		if a.Min[k]*4096 != math.Round(a.Min[k]*4096) || a.Max[k]*4096 != math.Round(a.Max[k]*4096) {
			t.Errorf("axis %d: POSITION bounds %v, %v are not the stored 1/4096 m grid", k, a.Min[k], a.Max[k])
		}
	}
	v := s.doc.BufferViews[view]
	if v.ByteOffset%4 != 0 || v.ByteStride != 0 || v.Target != nil {
		t.Errorf("SPZ bufferView %+v: want 4-byte aligned, no stride, no target", v)
	}
	want, err := EncodeSPZ(splats)
	if err != nil {
		t.Fatal(err)
	}
	if v.ByteOffset+v.ByteLength > len(s.bin) || !bytes.Equal(s.bin[v.ByteOffset:v.ByteOffset+v.ByteLength], want) {
		t.Errorf("SPZ bufferView %+v does not hold EncodeSPZ's %d bytes", v, len(want))
	}
}

// testSplats are three splats in a tile's glTF frame, the first at the origin.
func testSplats() []Splat {
	return []Splat{
		{Position: [3]float64{0, 0, 0}, Sigma: [3]float64{1, 2, 3}, Opacity: 0.95},
		{Position: [3]float64{120.25, 18, -340.5}, Yaw: 0.7, Sigma: [3]float64{6, 4, 9}, Opacity: 0.5,
			SH: [4][3]float64{{0.7, 0.6, 0.5}, {0.2, 0.2, 0.25}, {-0.2, -0.2, -0.15}, {-0.1, -0.1, -0.1}}},
		{Position: [3]float64{-75.5, 3, 210}, Yaw: -2, Sigma: [3]float64{30, 12, 30}, Opacity: 0.3},
	}
}

// testTileMesh is a two-triangle mesh, east/north/up.
func testTileMesh() city.Mesh {
	return city.Mesh{
		Vertices: []city.Vertex{
			{Position: city.Vec3{X: 0, Y: 0, Z: 0}, Normal: city.Vec3{Z: 1}, Color: color.RGBA{200, 100, 50, 255}},
			{Position: city.Vec3{X: 30, Y: 0, Z: 0}, Normal: city.Vec3{Z: 1}, Color: color.RGBA{10, 20, 30, 0}},
			{Position: city.Vec3{X: 30, Y: 20, Z: 12}, Normal: city.Vec3{X: 1}, Color: color.RGBA{255, 255, 255, 128}},
			{Position: city.Vec3{X: 0, Y: 20, Z: 12}, Color: color.RGBA{0, 128, 64, 255}},
		},
		Indices: []uint32{0, 1, 2, 0, 2, 3},
	}
}

var testTileOrigin = city.Geodetic{Lat: 41.0534, Lon: -73.5387, Height: 12}

// A splat tile is one node CesiumJS can read: the scene's first node holds
// the splat primitive and the whole transform as a matrix, the primitive
// declares the attributes the SPZ payload fills, and both splat extensions
// are required as well as used. A tile whose splats fit their scale bytes
// holds EncodeSPZ's payload for them, the bytes a format version 3 tile
// held, under the matrix a mesh tile at the same origin has on its root.
func TestEncodeSplatTile(t *testing.T) {
	splats := testSplats()
	glb, err := EncodeSplatTile(splats, testTileOrigin, "ntmaps test", "© test")
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeSplatTile(splats, testTileOrigin, "ntmaps test", "© test")
	if err != nil || !bytes.Equal(glb, again) {
		t.Fatalf("two encodings differ (%v)", err)
	}
	tile := readSplatTile(t, glb)
	d := tile.doc
	want := []string{"KHR_gaussian_splatting", "KHR_gaussian_splatting_compression_spz_2"}
	if !slices.Equal(d.ExtensionsUsed, want) || !slices.Equal(d.ExtensionsRequired, want) || !slices.Equal(SplatTileExtensions(), want) {
		t.Errorf("extensionsUsed %v, extensionsRequired %v, SplatTileExtensions %v: want %v in each", d.ExtensionsUsed, d.ExtensionsRequired, SplatTileExtensions(), want)
	}
	// Every splat carries degree-1 harmonics: byte 12 of the SPZ header.
	if raw := gunzipSPZ(t, spzPayload(tile)); raw[12] != 1 {
		t.Errorf("the payload's harmonics are of degree %d, want 1", raw[12])
	}
	if d.Materials != nil || strings.Contains(string(tile.raw), "materials") {
		t.Errorf("materials %s: want none", d.Materials)
	}
	if len(d.BufferViews) != 1 {
		t.Errorf("%d buffer views: want the payload's alone", len(d.BufferViews))
	}
	var asset struct {
		Asset struct{ Version, Generator, Copyright string }
	}
	if err := json.Unmarshal(tile.raw, &asset); err != nil || asset.Asset.Version != "2.0" || asset.Asset.Generator != "ntmaps test" || asset.Asset.Copyright != "© test" {
		t.Errorf("asset %+v (%v)", asset.Asset, err)
	}
	tile.checkViews(t)

	accessor, view, matrix := tile.splatNode(t, len(splats))
	tile.checkSplats(t, accessor, view, splats)
	if m := enuToECEFGLTF(testTileOrigin); !slices.Equal(matrix, m[:]) {
		t.Errorf("node 0's matrix %v, want a mesh tile's root matrix %v", matrix, m)
	}
}

// A mesh tile holds no splats: it does not name the splat extensions.
func TestEncodeQuantizedTileHasNoSplats(t *testing.T) {
	glb, err := EncodeQuantizedTile(testTileMesh(), testTileOrigin, "ntmaps test", "© test")
	if err != nil {
		t.Fatal(err)
	}
	tile := readSplatTile(t, glb)
	want := []string{"KHR_mesh_quantization"}
	if !slices.Equal(tile.doc.ExtensionsUsed, want) || !slices.Equal(tile.doc.ExtensionsRequired, want) || !slices.Equal(QuantizedTileExtensions(), want) {
		t.Errorf("extensionsUsed %v, extensionsRequired %v, QuantizedTileExtensions %v: want %v in each", tile.doc.ExtensionsUsed, tile.doc.ExtensionsRequired, QuantizedTileExtensions(), want)
	}
	if bytes.Contains(tile.raw, []byte("gaussian")) || len(tile.doc.BufferViews) != 2 {
		t.Errorf("a mesh tile names splats, or has %d buffer views", len(tile.doc.BufferViews))
	}
}

func TestEncodeSplatTileEmpty(t *testing.T) {
	for _, splats := range [][]Splat{nil, {}} {
		_, err := EncodeSplatTile(splats, testTileOrigin, "g", "c")
		if err == nil || !strings.HasPrefix(err.Error(), "bake: ") {
			t.Errorf("splats %#v: error %v", splats, err)
		}
	}
}

func TestEncodeSplatTileInvalid(t *testing.T) {
	bad := testSplats()
	bad[1].Sigma[2] = 0
	for _, c := range []struct {
		name   string
		splats []Splat
		origin city.Geodetic
	}{
		{"splats at an invalid origin", testSplats(), city.Geodetic{Lat: 91, Lon: -73}},
		{"a splat the format cannot hold", bad, testTileOrigin},
	} {
		_, err := EncodeSplatTile(c.splats, c.origin, "g", "c")
		if err == nil || !strings.HasPrefix(err.Error(), "bake: ") {
			t.Errorf("%s: error %v", c.name, err)
		}
	}
}
