package bake

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

// tileDoc is the part of a quantized tile's glTF JSON the tests read.
type tileDoc struct {
	Asset struct {
		Version   string `json:"version"`
		Generator string `json:"generator"`
		Copyright string `json:"copyright"`
	} `json:"asset"`
	ExtensionsUsed     []string `json:"extensionsUsed"`
	ExtensionsRequired []string `json:"extensionsRequired"`
	Scene              int      `json:"scene"`
	Scenes             []struct {
		Nodes []int `json:"nodes"`
	} `json:"scenes"`
	Nodes []struct {
		Mesh        *int      `json:"mesh"`
		Children    []int     `json:"children"`
		Matrix      []float64 `json:"matrix"`
		Translation []float64 `json:"translation"`
		Rotation    []float64 `json:"rotation"`
		Scale       []float64 `json:"scale"`
	} `json:"nodes"`
	Meshes []struct {
		Primitives []struct {
			Attributes map[string]int `json:"attributes"`
			Indices    *int           `json:"indices"`
			Mode       *int           `json:"mode"`
		} `json:"primitives"`
	} `json:"meshes"`
	Buffers []struct {
		ByteLength int `json:"byteLength"`
	} `json:"buffers"`
	BufferViews []struct {
		Buffer     int `json:"buffer"`
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
		ByteStride int `json:"byteStride"`
		Target     int `json:"target"`
	} `json:"bufferViews"`
	Accessors []tileAccessor `json:"accessors"`
}

type tileAccessor struct {
	BufferView    int       `json:"bufferView"`
	ByteOffset    int       `json:"byteOffset"`
	ComponentType int       `json:"componentType"`
	Normalized    bool      `json:"normalized"`
	Count         int       `json:"count"`
	Type          string    `json:"type"`
	Min           []float64 `json:"min"`
	Max           []float64 `json:"max"`
}

// tileGLB is a parsed quantized tile: its JSON, its BIN chunk, the root
// node that places it and the leaf node that holds its mesh.
type tileGLB struct {
	doc        tileDoc
	bin        []byte
	root, leaf int
}

// readTile parses a quantized tile and checks the glb container and the
// two-node shape every tile has.
func readTile(t *testing.T, glb []byte) tileGLB {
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
	var tile tileGLB
	if err := json.Unmarshal(glb[20:binAt], &tile.doc); err != nil {
		t.Fatal(err)
	}
	tile.bin = glb[binAt+8:]
	d := tile.doc
	if len(d.Buffers) != 1 || d.Buffers[0].ByteLength > binLen {
		t.Fatalf("buffers %+v for a %d byte BIN chunk", d.Buffers, binLen)
	}
	if d.Scene >= len(d.Scenes) || len(d.Scenes[d.Scene].Nodes) != 1 {
		t.Fatalf("scene %d of %+v: want one root node", d.Scene, d.Scenes)
	}
	tile.root = d.Scenes[d.Scene].Nodes[0]
	root := d.Nodes[tile.root]
	if len(root.Matrix) != 16 || root.Mesh != nil || len(root.Children) != 1 {
		t.Fatalf("root node %+v: want a matrix and one child", root)
	}
	tile.leaf = root.Children[0]
	leaf := d.Nodes[tile.leaf]
	if leaf.Mesh == nil || len(leaf.Translation) != 3 || len(leaf.Scale) != 3 || leaf.Rotation != nil || leaf.Matrix != nil || leaf.Children != nil {
		t.Fatalf("leaf node %+v: want a mesh, translation and scale", leaf)
	}
	if len(d.Meshes[*leaf.Mesh].Primitives) != 1 {
		t.Fatalf("mesh has %d primitives", len(d.Meshes[*leaf.Mesh].Primitives))
	}
	return tile
}

func (g tileGLB) attribute(t *testing.T, name string) tileAccessor {
	t.Helper()
	i, ok := g.doc.Meshes[*g.doc.Nodes[g.leaf].Mesh].Primitives[0].Attributes[name]
	if !ok {
		t.Fatalf("no %s attribute", name)
	}
	return g.doc.Accessors[i]
}

// element returns the BIN bytes of element i of an accessor.
func (g tileGLB) element(a tileAccessor, i, size int) []byte {
	v := g.doc.BufferViews[a.BufferView]
	stride := v.ByteStride
	if stride == 0 {
		stride = size
	}
	at := v.ByteOffset + a.ByteOffset + i*stride
	return g.bin[at : at+size]
}

func (g tileGLB) quantized(t *testing.T, i int) [3]int16 {
	b := g.element(g.attribute(t, "POSITION"), i, 6)
	var q [3]int16
	for k := range q {
		q[k] = int16(binary.LittleEndian.Uint16(b[2*k:]))
	}
	return q
}

// gltfPosition dequantizes vertex i with the leaf node's scale and
// translation, on glTF axes.
func (g tileGLB) gltfPosition(t *testing.T, i int) [3]float64 {
	leaf := g.doc.Nodes[g.leaf]
	q := g.quantized(t, i)
	var p [3]float64
	for k := range p {
		p[k] = float64(q[k])*leaf.Scale[k] + leaf.Translation[k]
	}
	return p
}

// ecef places vertex i as a 3D Tiles runtime does: dequantize, apply the
// root matrix (column-major), then turn glTF Y-up into Z-up, (x, y, z) to
// (x, -z, y).
func (g tileGLB) ecef(t *testing.T, i int) city.Vec3 {
	m := g.doc.Nodes[g.root].Matrix
	p := g.gltfPosition(t, i)
	var w [3]float64
	for r := range w {
		w[r] = m[r]*p[0] + m[4+r]*p[1] + m[8+r]*p[2] + m[12+r]
	}
	return city.Vec3{X: w[0], Y: -w[2], Z: w[1]}
}

func (g tileGLB) normal(t *testing.T, i int) [3]int8 {
	b := g.element(g.attribute(t, "NORMAL"), i, 3)
	return [3]int8{int8(b[0]), int8(b[1]), int8(b[2])}
}

func (g tileGLB) indices(t *testing.T) []uint32 {
	t.Helper()
	a := g.doc.Accessors[*g.doc.Meshes[*g.doc.Nodes[g.leaf].Mesh].Primitives[0].Indices]
	out := make([]uint32, a.Count)
	for i := range out {
		switch a.ComponentType {
		case 5123:
			out[i] = uint32(binary.LittleEndian.Uint16(g.element(a, i, 2)))
		case 5125:
			out[i] = binary.LittleEndian.Uint32(g.element(a, i, 4))
		default:
			t.Fatalf("index componentType %d", a.ComponentType)
		}
	}
	return out
}

func distance(a, b city.Vec3) float64 {
	return math.Sqrt((a.X-b.X)*(a.X-b.X) + (a.Y-b.Y)*(a.Y-b.Y) + (a.Z-b.Z)*(a.Z-b.Z))
}

// encodeTile encodes m or fails the test.
func encodeTile(t *testing.T, m city.Mesh, origin city.Geodetic) []byte {
	t.Helper()
	glb, err := EncodeQuantizedTile(m, origin, "ntmaps test", "© test")
	if err != nil {
		t.Fatal(err)
	}
	return glb
}

// A tile has no tile transform: its glb alone must put each vertex where
// city/geo.go puts the same east/north/up point, once a 3D Tiles runtime
// has turned glTF's Y up into Z up.
func TestQuantizedTilePlacement(t *testing.T) {
	origin := city.Geodetic{Lat: 41.0534, Lon: -73.5387}
	m := city.Mesh{
		Vertices: []city.Vertex{
			{Position: city.Vec3{X: 100, Y: 200, Z: 30}, Normal: city.Vec3{Z: 1}},
			{Position: city.Vec3{X: 140, Y: 200, Z: 30}, Normal: city.Vec3{Z: 1}},
			{Position: city.Vec3{X: 100, Y: 260, Z: 42}, Normal: city.Vec3{Z: 1}},
		},
		Indices: []uint32{0, 1, 2},
	}
	tile := readTile(t, encodeTile(t, m, origin))
	frame := city.ENU{Origin: origin}
	for i, v := range m.Vertices {
		got, want := tile.ecef(t, i), frame.ToECEF(v.Position)
		for _, d := range []float64{got.X - want.X, got.Y - want.Y, got.Z - want.Z} {
			if math.Abs(d) > 0.02 {
				t.Errorf("vertex %d at %+v, want %+v", i, got, want)
				break
			}
		}
	}

	// The root matrix is C⁻¹·E·C, its 6,400 km translation kept at full
	// float64 precision (a float32 there steps by half a metre).
	e := frame.Matrix()
	o := frame.ToECEF(city.Vec3{})
	turn := func(local city.Vec3) [3]float64 { // C⁻¹·E·C on a glTF direction
		d := frame.ToECEF(local)
		d = city.Vec3{X: d.X - o.X, Y: d.Y - o.Y, Z: d.Z - o.Z}
		return [3]float64{d.X, d.Z, -d.Y}
	}
	cols := [4][3]float64{
		turn(city.Vec3{X: 1}),  // glTF +x is east
		turn(city.Vec3{Z: 1}),  // glTF +y is up
		turn(city.Vec3{Y: -1}), // glTF +z is south
		{e[12], e[14], -e[13]},
	}
	got := tile.doc.Nodes[tile.root].Matrix
	for c, col := range cols {
		tol := 1e-8
		if c == 3 {
			tol = 1e-6
		}
		for r, want := range col {
			if math.Abs(got[4*c+r]-want) > tol {
				t.Errorf("root matrix [%d] = %v, want %v", 4*c+r, got[4*c+r], want)
			}
		}
		wantW := 0.0
		if c == 3 {
			wantW = 1
		}
		if got[4*c+3] != wantW {
			t.Errorf("root matrix [%d] = %v, want %v", 4*c+3, got[4*c+3], wantW)
		}
	}
}

func TestQuantizedTileFormat(t *testing.T) {
	m := city.Mesh{
		Vertices: []city.Vertex{
			{Position: city.Vec3{X: 0, Y: 0, Z: 0}, Normal: city.Vec3{Z: 1}, Color: color.RGBA{200, 100, 50, 255}},
			{Position: city.Vec3{X: 30, Y: 0, Z: 0}, Normal: city.Vec3{Z: 1}, Color: color.RGBA{10, 20, 30, 0}},
			{Position: city.Vec3{X: 30, Y: 20, Z: 12}, Normal: city.Vec3{X: 1}, Color: color.RGBA{255, 255, 255, 128}},
			{Position: city.Vec3{X: 0, Y: 20, Z: 12}, Color: color.RGBA{0, 128, 64, 255}},
		},
		Indices: []uint32{0, 1, 2, 0, 2, 3},
	}
	origin := city.Geodetic{Lat: 41.0534, Lon: -73.5387, Height: 12}
	glb := encodeTile(t, m, origin)
	if !bytes.Equal(glb, encodeTile(t, m, origin)) {
		t.Fatal("two encodings differ")
	}
	if len(glb)%4 != 0 {
		t.Errorf("glb is %d bytes", len(glb))
	}
	tile := readTile(t, glb)
	d := tile.doc
	if d.Asset.Version != "2.0" || d.Asset.Generator != "ntmaps test" || d.Asset.Copyright != "© test" {
		t.Errorf("asset %+v", d.Asset)
	}
	want := []string{"KHR_mesh_quantization"}
	if !slices.Equal(d.ExtensionsUsed, want) || !slices.Equal(d.ExtensionsRequired, want) {
		t.Errorf("extensionsUsed %v, extensionsRequired %v", d.ExtensionsUsed, d.ExtensionsRequired)
	}
	if mode := d.Meshes[*d.Nodes[tile.leaf].Mesh].Primitives[0].Mode; mode != nil && *mode != 4 {
		t.Errorf("primitive mode %d", *mode)
	}

	pos := tile.attribute(t, "POSITION")
	for _, c := range []struct {
		name       string
		compType   int
		typ        string
		normalized bool
		offset     int
	}{
		{"POSITION", 5122, "VEC3", false, 0},
		{"NORMAL", 5120, "VEC3", true, 8},
		{"COLOR_0", 5121, "VEC4", true, 12},
	} {
		a := tile.attribute(t, c.name)
		if a.ComponentType != c.compType || a.Type != c.typ || a.Normalized != c.normalized || a.ByteOffset != c.offset || a.Count != len(m.Vertices) || a.BufferView != pos.BufferView {
			t.Errorf("%s accessor %+v", c.name, a)
		}
	}
	vv := d.BufferViews[pos.BufferView]
	if vv.ByteStride != 16 || vv.ByteLength != 16*len(m.Vertices) || vv.Target != 34962 || vv.ByteOffset%4 != 0 {
		t.Errorf("vertex bufferView %+v", vv)
	}

	// min and max are the quantized integers' own bounds. The scale is the
	// same on every axis: the largest extent (east, 30 m) spans the whole
	// int16 range, and up (12 m) and south (20 m) start at -32768 and use
	// their share of it.
	if len(pos.Min) != 3 || len(pos.Max) != 3 {
		t.Fatalf("POSITION min %v max %v", pos.Min, pos.Max)
	}
	lo, hi := [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}, [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	for i := range m.Vertices {
		for k, q := range tile.quantized(t, i) {
			lo[k], hi[k] = min(lo[k], float64(q)), max(hi[k], float64(q))
		}
	}
	if !slices.Equal(pos.Min, lo[:]) || !slices.Equal(pos.Max, hi[:]) {
		t.Errorf("POSITION min %v max %v, data spans %v to %v", pos.Min, pos.Max, lo, hi)
	}
	if s := d.Nodes[tile.leaf].Scale; s[0] != s[1] || s[1] != s[2] {
		t.Errorf("scale %v is not uniform", s)
	}
	for k, extent := range []float64{30, 12, 20} {
		wantHi := -32768 + math.Round(extent/30*65535)
		if lo[k] != -32768 || math.Abs(hi[k]-wantHi) > 1 {
			t.Errorf("axis %d spans %v to %v, want -32768 to %v", k, lo[k], hi[k], wantHi)
		}
	}
	text := string(glb[20:])
	for _, want := range []string{
		fmt.Sprintf(`"min":[%d,%d,%d]`, int(lo[0]), int(lo[1]), int(lo[2])),
		fmt.Sprintf(`"max":[%d,%d,%d]`, int(hi[0]), int(hi[1]), int(hi[2])),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("JSON has no %s: POSITION min/max are not written as integers", want)
		}
	}

	ia := d.Accessors[*d.Meshes[*d.Nodes[tile.leaf].Mesh].Primitives[0].Indices]
	iv := d.BufferViews[ia.BufferView]
	if ia.ComponentType != 5123 || ia.Type != "SCALAR" || iv.Target != 34963 || iv.ByteStride != 0 || (iv.ByteOffset+ia.ByteOffset)%4 != 0 {
		t.Errorf("index accessor %+v, bufferView %+v", ia, iv)
	}
	if got := tile.indices(t); !slices.Equal(got, m.Indices) {
		t.Errorf("indices %v, want %v", got, m.Indices)
	}

	col := tile.attribute(t, "COLOR_0")
	for i, v := range m.Vertices {
		alpha := v.Color.A
		if alpha == 0 {
			alpha = 255
		}
		want := []byte{sRGBToLinearByte(v.Color.R), sRGBToLinearByte(v.Color.G), sRGBToLinearByte(v.Color.B), alpha}
		if got := tile.element(col, i, 4); !bytes.Equal(got, want) {
			t.Errorf("vertex %d color %v, want %v", i, got, want)
		}
		// Pad bytes after POSITION and NORMAL are zero.
		if b := tile.element(pos, i, 16); b[6] != 0 || b[7] != 0 || b[11] != 0 {
			t.Errorf("vertex %d pad bytes %v", i, b)
		}
	}
	// glTF y is up and x is east; a zero normal stays zero.
	for i, want := range [][3]int8{{0, 127, 0}, {0, 127, 0}, {127, 0, 0}, {0, 0, 0}} {
		if got := tile.normal(t, i); got != want {
			t.Errorf("vertex %d normal %v, want %v", i, got, want)
		}
	}
}

// Indices are 16-bit while every vertex fits below 65,535 (the value
// glTF reserves), 32-bit after.
func TestQuantizedTileIndexType(t *testing.T) {
	for _, c := range []struct{ vertices, compType int }{{3, 5123}, {65535, 5123}, {65536, 5125}} {
		m := city.Mesh{Vertices: make([]city.Vertex, c.vertices)}
		for i := range m.Vertices {
			m.Vertices[i].Position = city.Vec3{X: float64(i % 256), Y: float64(i / 256), Z: float64(i % 3)}
		}
		last := uint32(c.vertices - 1)
		m.Indices = []uint32{0, last / 2, last}
		tile := readTile(t, encodeTile(t, m, city.Geodetic{Lat: 10, Lon: 20}))
		a := tile.doc.Accessors[*tile.doc.Meshes[*tile.doc.Nodes[tile.leaf].Mesh].Primitives[0].Indices]
		if a.ComponentType != c.compType {
			t.Errorf("%d vertices: index componentType %d, want %d", c.vertices, a.ComponentType, c.compType)
		}
		if got := tile.indices(t); !slices.Equal(got, m.Indices) {
			t.Errorf("%d vertices: indices %v, want %v", c.vertices, got, m.Indices)
		}
	}
}

func TestQuantizedTilePrecision(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 7))
	var wide city.Mesh
	for i := range 3000 {
		p := city.Vec3{X: -3500 + 7000*r.Float64(), Y: -3500 + 7000*r.Float64(), Z: 300 * r.Float64()}
		switch i { // the box's corners
		case 0:
			p = city.Vec3{X: -3500, Y: -3500, Z: 0}
		case 1:
			p = city.Vec3{X: 3500, Y: 3500, Z: 300}
		}
		wide.Vertices = append(wide.Vertices, city.Vertex{Position: p, Normal: city.Vec3{Z: 1}})
		wide.Indices = append(wide.Indices, uint32(i))
	}
	flat := city.Mesh{ // no extent up
		Vertices: []city.Vertex{{Position: city.Vec3{X: 5, Y: 5, Z: 30}}, {Position: city.Vec3{X: 15, Y: 5, Z: 30}}, {Position: city.Vec3{X: 5, Y: 25, Z: 30}}},
		Indices:  []uint32{0, 1, 2},
	}
	point := city.Mesh{ // no extent at all
		Vertices: []city.Vertex{{Position: city.Vec3{X: -7, Y: 3, Z: 2}}, {Position: city.Vec3{X: -7, Y: 3, Z: 2}}, {Position: city.Vec3{X: -7, Y: 3, Z: 2}}},
		Indices:  []uint32{0, 1, 2},
	}
	origin := city.Geodetic{Lat: -33.8688, Lon: 151.2093, Height: 25}
	frame := city.ENU{Origin: origin}
	for _, c := range []struct {
		name string
		mesh city.Mesh
		tol  float64
	}{
		{"7 km wide", wide, 0.12},
		{"flat", flat, 0.001},
		{"one point", point, 0.001},
	} {
		tile := readTile(t, encodeTile(t, c.mesh, origin))
		scale := tile.doc.Nodes[tile.leaf].Scale
		for k, s := range scale {
			if !(s > 0) || math.IsInf(s, 0) {
				t.Errorf("%s: scale[%d] = %v", c.name, k, s)
			}
		}
		if scale[0] != scale[1] || scale[1] != scale[2] {
			t.Errorf("%s: scale %v is not uniform", c.name, scale)
		}
		worst, worstAxis := 0.0, [3]float64{}
		for i, v := range c.mesh.Vertices {
			worst = max(worst, distance(tile.ecef(t, i), frame.ToECEF(v.Position)))
			g := tile.gltfPosition(t, i) // x = east, y = up, z = south
			for k, d := range []float64{g[0] - v.Position.X, -g[2] - v.Position.Y, g[1] - v.Position.Z} {
				worstAxis[k] = max(worstAxis[k], math.Abs(d))
			}
		}
		if worst > c.tol {
			t.Errorf("%s: a vertex is %.4f m from its input, want <= %v", c.name, worst, c.tol)
		}
		for k, axis := range []string{"east", "north", "up"} {
			if worstAxis[k] > c.tol {
				t.Errorf("%s: a vertex is %.4f m off %s, want <= %v", c.name, worstAxis[k], axis, c.tol)
			}
		}
	}
}

// A renderer turns normals by the inverse transpose of the node transform,
// diag(1/scale), which only leaves their direction alone when the scale is
// uniform. Normals, sloped ones included, must come out of that within 1°
// of the mesh's own on a 7 km × 300 m mesh, where a per-axis scale would
// differ about 23 times between east and up.
func TestQuantizedTileNormals(t *testing.T) {
	sin53, cos53 := math.Sincos(53 * math.Pi / 180)
	normals := []city.Vec3{
		{Y: sin53, Z: cos53}, // a roof sloped 53° from vertical, facing north
		{Z: 1}, {Z: -1}, {X: 1}, {Y: -1},
		{X: 0.6, Y: 0.8}, {X: 0.48, Y: -0.64, Z: 0.6},
		{X: 0.999, Z: 0.045}, // nearly horizontal
		{Z: 5},               // not unit length
		{},                   // zero stays zero
	}
	m := city.Mesh{}
	for i, n := range normals {
		p := city.Vec3{X: float64(i * 700), Y: float64(i * 700), Z: float64(i * 30)}
		m.Vertices = append(m.Vertices, city.Vertex{Position: p, Normal: n})
		m.Indices = append(m.Indices, uint32(i))
	}
	m.Vertices = append(m.Vertices, city.Vertex{Position: city.Vec3{X: 7000, Y: 7000, Z: 300}, Normal: city.Vec3{Z: 1}})
	last := uint32(len(m.Vertices) - 1)
	m.Indices = append(m.Indices, last)
	for len(m.Indices)%3 != 0 {
		m.Indices = append(m.Indices, last)
	}

	tile := readTile(t, encodeTile(t, m, city.Geodetic{Lat: 41.0534, Lon: -73.5387}))
	s := tile.doc.Nodes[tile.leaf].Scale
	if s[0] != s[1] || s[1] != s[2] {
		t.Errorf("scale %v is not uniform", s)
	}
	unit := func(v [3]float64) [3]float64 {
		l := math.Sqrt(v[0]*v[0] + v[1]*v[1] + v[2]*v[2])
		return [3]float64{v[0] / l, v[1] / l, v[2] / l}
	}
	for i, n := range normals {
		q := tile.normal(t, i)
		if n == (city.Vec3{}) {
			if q != [3]int8{} {
				t.Errorf("zero normal stored as %v", q)
			}
			continue
		}
		got := unit([3]float64{float64(q[0]) / 127 / s[0], float64(q[1]) / 127 / s[1], float64(q[2]) / 127 / s[2]})
		want := unit([3]float64{n.X, n.Z, -n.Y})
		dot := got[0]*want[0] + got[1]*want[1] + got[2]*want[2]
		if deg := math.Acos(min(1, dot)) * 180 / math.Pi; deg > 1 {
			t.Errorf("normal %+v renders as %v, want %v (%.2f° off)", n, got, want, deg)
		}
	}
}

func TestQuantizedTileEmpty(t *testing.T) {
	tri := []city.Vertex{{Position: city.Vec3{}}, {Position: city.Vec3{X: 1}}, {Position: city.Vec3{Y: 1}}}
	for _, c := range []struct {
		name string
		mesh city.Mesh
	}{
		{"nothing", city.Mesh{}},
		{"no indices", city.Mesh{Vertices: tri}},
		{"no vertices", city.Mesh{Indices: []uint32{0, 0, 0}}},
	} {
		if _, err := EncodeQuantizedTile(c.mesh, city.Geodetic{Lat: 41, Lon: -73}, "g", "c"); err == nil {
			t.Errorf("%s: no error", c.name)
		}
	}
}

func TestQuantizedTileInvalid(t *testing.T) {
	tri := []city.Vertex{{Position: city.Vec3{}}, {Position: city.Vec3{X: 1}}, {Position: city.Vec3{Y: 1}}}
	bad := slices.Clone(tri)
	bad[1].Position.Z = math.NaN()
	origin := city.Geodetic{Lat: 41, Lon: -73}
	for _, c := range []struct {
		name   string
		mesh   city.Mesh
		origin city.Geodetic
	}{
		{"index out of range", city.Mesh{Vertices: tri, Indices: []uint32{0, 1, 3}}, origin},
		{"index count not a multiple of 3", city.Mesh{Vertices: tri, Indices: []uint32{0, 1, 2, 0}}, origin},
		{"non-finite position", city.Mesh{Vertices: bad, Indices: []uint32{0, 1, 2}}, origin},
		{"invalid origin", city.Mesh{Vertices: tri, Indices: []uint32{0, 1, 2}}, city.Geodetic{Lat: 91, Lon: -73}},
	} {
		_, err := EncodeQuantizedTile(c.mesh, c.origin, "g", "c")
		if err == nil || !strings.HasPrefix(err.Error(), "bake: ") {
			t.Errorf("%s: error %v", c.name, err)
		}
	}
}
