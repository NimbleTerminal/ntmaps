package bake

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"nimbleterminal.dev/ntmaps/city"
)

// A quantized tile's vertices are interleaved, 16 bytes each: POSITION as
// int16 x3 and 2 pad bytes, NORMAL as int8 x3 and 1 pad byte, COLOR_0 as
// uint8 x4. Every offset is a multiple of 4.
const (
	quantizedStride       = 16
	quantizedNormalOffset = 8
	quantizedColorOffset  = 12
)

var quantizationExtensions = []string{"KHR_mesh_quantization"}

type quantizedNode struct {
	Name        string       `json:"name,omitempty"`
	Children    []int        `json:"children,omitempty"`
	Mesh        *int         `json:"mesh,omitempty"`
	Matrix      *[16]float64 `json:"matrix,omitempty"`
	Translation *[3]float64  `json:"translation,omitempty"`
	Scale       *[3]float64  `json:"scale,omitempty"`
}

type quantizedAttributes struct {
	Position int  `json:"POSITION"`
	Normal   int  `json:"NORMAL"`
	Color    int  `json:"COLOR_0"`
	Feature  *int `json:"_FEATURE_ID_0,omitempty"`
}

type quantizedPrimitive struct {
	Attributes quantizedAttributes `json:"attributes"`
	Indices    int                 `json:"indices"`
	Material   int                 `json:"material"`
	Extensions map[string]any      `json:"extensions,omitempty"`
}

type quantizedMesh struct {
	Name       string               `json:"name"`
	Primitives []quantizedPrimitive `json:"primitives"`
}

type quantizedBufferView struct {
	Buffer     int `json:"buffer"`
	ByteOffset int `json:"byteOffset"`
	ByteLength int `json:"byteLength"`
	ByteStride int `json:"byteStride,omitempty"`
	Target     int `json:"target,omitempty"`
}

type quantizedAccessor struct {
	BufferView    int     `json:"bufferView"`
	ByteOffset    int     `json:"byteOffset"`
	ComponentType int     `json:"componentType"`
	Normalized    bool    `json:"normalized,omitempty"`
	Count         int     `json:"count"`
	Type          string  `json:"type"`
	Min           *[3]int `json:"min,omitempty"`
	Max           *[3]int `json:"max,omitempty"`
}

// EncodeQuantizedTile writes one mesh as a glb for a 3D Tiles tile with no tile transform.
// origin is the geodetic point the mesh's local east/north/up frame sits at.
//
// The glb uses KHR_mesh_quantization: positions are int16 over the mesh's
// own bounding box on glTF's axes (x = east, y = up, z = -north), normals
// int8, colors linear uint8. The mesh's node dequantizes positions with its
// translation and a scale that is the same on every axis, so normals keep
// their direction under it; the root node's matrix, C⁻¹·E·C, where E takes
// east, north, up to ECEF and C is the Y-up to Z-up turn a 3D Tiles runtime
// gives glb content, puts the result in ECEF. Output is deterministic.
//
// The glb holds the mesh and nothing else: the root node "ecef" with that
// matrix, and under it the node "tile". KHR_mesh_quantization is used and
// required.
func EncodeQuantizedTile(m city.Mesh, origin city.Geodetic, generator, copyright string) ([]byte, error) {
	return EncodeQuantizedTileFeatures(m, nil, origin, generator, copyright)
}

// EncodeQuantizedTileFeatures is EncodeQuantizedTile for a mesh whose
// vertices belong to features, which a reader can pick and look up: see
// Features. With nil features the glb is EncodeQuantizedTile's.
func EncodeQuantizedTileFeatures(m city.Mesh, features *Features, origin city.Geodetic, generator, copyright string) ([]byte, error) {
	if err := checkQuantizedMesh(m); err != nil {
		return nil, err
	}
	if !origin.Valid() {
		return nil, fmt.Errorf("bake: quantized tile: invalid origin %+v", origin)
	}
	if err := features.check(len(m.Vertices)); err != nil {
		return nil, fmt.Errorf("bake: quantized tile: %w", err)
	}
	return encodeTileParts(&m, features, nil, origin, generator, copyright)
}

// addQuantizedMesh adds m, which checkQuantizedMesh has passed, to doc as
// the node "tile", a child of the root node, with one material, and appends
// its interleaved vertices and its indices to bin, which it leaves a
// multiple of 4 bytes long.
func addQuantizedMesh(doc *tileDocument, bin []byte, m city.Mesh) []byte {
	n := len(m.Vertices)

	// glTF axes: x = east, y = up, z = -north.
	gltf := make([][3]float64, n)
	lo := [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}
	hi := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	for i, v := range m.Vertices {
		p := [3]float64{v.Position.X, v.Position.Z, -v.Position.Y}
		gltf[i] = p
		for k := range p {
			lo[k], hi[k] = min(lo[k], p[k]), max(hi[k], p[k])
		}
	}
	scale, translation := quantizationGrid(lo, hi)

	bin = slices.Grow(pad4(bin), n*quantizedStride+4*len(m.Indices)+3)
	vertexOff := len(bin)
	bin = append(bin, make([]byte, n*quantizedStride)...)
	qMin := [3]int{math.MaxInt16, math.MaxInt16, math.MaxInt16}
	qMax := [3]int{math.MinInt16, math.MinInt16, math.MinInt16}
	for i, v := range m.Vertices {
		at := vertexOff + i*quantizedStride
		for k := range 3 {
			q := int(math.Round((gltf[i][k] - translation[k]) / scale[k]))
			q = min(math.MaxInt16, max(math.MinInt16, q))
			qMin[k], qMax[k] = min(qMin[k], q), max(qMax[k], q)
			binary.LittleEndian.PutUint16(bin[at+2*k:], uint16(int16(q)))
		}
		nq := quantizedNormal(v.Normal)
		for k, c := range nq {
			bin[at+quantizedNormalOffset+k] = byte(c)
		}
		c := linearVertexColor(v.Color)
		copy(bin[at+quantizedColorOffset:], c[:])
	}

	idxOff := len(bin)
	idxType := 5123 // UNSIGNED_SHORT; glTF reserves 65535, so up to 65,535 vertices
	if n > 65535 {
		idxType = 5125 // UNSIGNED_INT
	}
	for _, ix := range m.Indices {
		if idxType == 5123 {
			bin = binary.LittleEndian.AppendUint16(bin, uint16(ix))
		} else {
			bin = binary.LittleEndian.AppendUint32(bin, ix)
		}
	}
	idxLen := len(bin) - idxOff
	bin = pad4(bin)

	node, mesh, material := len(doc.Nodes), len(doc.Meshes), len(doc.Materials)
	view, accessor := len(doc.BufferViews), len(doc.Accessors)
	doc.Nodes[0].Children = append(doc.Nodes[0].Children, node)
	doc.Nodes = append(doc.Nodes, quantizedNode{Name: "tile", Mesh: &mesh, Translation: &translation, Scale: &scale})
	doc.Materials = append(doc.Materials, architecturalMaterial)
	doc.Meshes = append(doc.Meshes, quantizedMesh{
		Name: "tile",
		Primitives: []quantizedPrimitive{{
			Attributes: quantizedAttributes{Position: accessor, Normal: accessor + 1, Color: accessor + 2},
			Indices:    accessor + 3,
			Material:   material,
		}},
	})
	doc.BufferViews = append(doc.BufferViews,
		quantizedBufferView{Buffer: 0, ByteOffset: vertexOff, ByteLength: idxOff - vertexOff, ByteStride: quantizedStride, Target: 34962},
		quantizedBufferView{Buffer: 0, ByteOffset: idxOff, ByteLength: idxLen, Target: 34963},
	)
	doc.Accessors = append(doc.Accessors,
		quantizedAccessor{BufferView: view, ByteOffset: 0, ComponentType: 5122, Count: n, Type: "VEC3", Min: &qMin, Max: &qMax},
		quantizedAccessor{BufferView: view, ByteOffset: quantizedNormalOffset, ComponentType: 5120, Normalized: true, Count: n, Type: "VEC3"},
		quantizedAccessor{BufferView: view, ByteOffset: quantizedColorOffset, ComponentType: 5121, Normalized: true, Count: n, Type: "VEC4"},
		quantizedAccessor{BufferView: view + 1, ByteOffset: 0, ComponentType: idxType, Count: len(m.Indices), Type: "SCALAR"},
	)
	return bin
}

func checkQuantizedMesh(m city.Mesh) error {
	if len(m.Vertices) == 0 || len(m.Indices) == 0 {
		return fmt.Errorf("bake: quantized tile: empty mesh")
	}
	if len(m.Indices)%3 != 0 {
		return fmt.Errorf("bake: quantized tile: %d indices are not whole triangles", len(m.Indices))
	}
	for i, ix := range m.Indices {
		if int64(ix) >= int64(len(m.Vertices)) {
			return fmt.Errorf("bake: quantized tile: index %d refers to vertex %d of %d", i, ix, len(m.Vertices))
		}
	}
	for i, v := range m.Vertices {
		if !finite64(v.Position.X) || !finite64(v.Position.Y) || !finite64(v.Position.Z) {
			return fmt.Errorf("bake: quantized tile: vertex %d has a non-finite position", i)
		}
	}
	return nil
}

// quantizationGrid returns the scale and per-axis translation that map
// int16 values onto [lo, hi]: value = q*scale + translation. The scale is
// the same on every axis, as KHR_mesh_quantization recommends so that the
// node transform does not skew normals: the largest extent spans the whole
// range -32768…32767, and each other axis starts at -32768 and uses part of
// it. A mesh with no extent at all gets scale 1.
func quantizationGrid(lo, hi [3]float64) (scale, translation [3]float64) {
	step := max(hi[0]-lo[0], hi[1]-lo[1], hi[2]-lo[2]) / 65535
	if !(step > 0) {
		step = 1
	}
	for k := range scale {
		scale[k] = step
		translation[k] = lo[k] + 32768*step
	}
	return scale, translation
}

// quantizedNormal is n on glTF axes as a normalized int8 unit vector,
// round(n × 127). The mesh node's scale is uniform, so the inverse
// transpose a renderer turns normals by leaves their direction alone. A
// zero or non-finite normal is stored as zero.
func quantizedNormal(n city.Vec3) [3]int8 {
	v := [3]float64{n.X, n.Z, -n.Y}
	l := math.Sqrt(v[0]*v[0] + v[1]*v[1] + v[2]*v[2])
	if !(l > 0) || math.IsInf(l, 0) {
		return [3]int8{}
	}
	var out [3]int8
	for k := range v {
		out[k] = int8(math.Round(v[k] / l * 127))
	}
	return out
}

// Column-major 4×4 turns between glTF's Y-up axes and 3D Tiles' Z-up ones.
var (
	// yUpToZUp is C: (x, y, z) to (x, -z, y).
	yUpToZUp = [16]float64{
		1, 0, 0, 0,
		0, 0, 1, 0,
		0, -1, 0, 0,
		0, 0, 0, 1,
	}
	// zUpToYUp is C⁻¹: (x, y, z) to (x, z, -y).
	zUpToYUp = [16]float64{
		1, 0, 0, 0,
		0, 0, -1, 0,
		0, 1, 0, 0,
		0, 0, 0, 1,
	}
)

// enuToECEFGLTF is the column-major matrix C⁻¹·E·C for a glTF node, where E
// takes east/north/up metres at origin to ECEF: content under it lands in
// ECEF once a 3D Tiles runtime applies C. C has only 0 and ±1 entries, so
// the product is exact.
func enuToECEFGLTF(origin city.Geodetic) [16]float64 {
	e := city.ENU{Origin: origin}.Matrix()
	return mul4(zUpToYUp, mul4(e, yUpToZUp))
}

// mul4 multiplies column-major 4×4 matrices.
func mul4(a, b [16]float64) [16]float64 {
	var out [16]float64
	for c := range 4 {
		for r := range 4 {
			var s float64
			for k := range 4 {
				s += a[4*k+r] * b[4*c+k]
			}
			out[4*c+r] = s
		}
	}
	return out
}
