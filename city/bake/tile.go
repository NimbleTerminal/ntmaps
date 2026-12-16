package bake

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"nimbleterminal.dev/ntmaps/city"
)

// The extensions a tile's splats use. A tile of splats alone requires them:
// a reader that knows neither has nothing of the tile to draw.
const (
	gaussianSplattingExtension = "KHR_gaussian_splatting"
	spzCompressionExtension    = "KHR_gaussian_splatting_compression_spz_2"
)

// SplatTileExtensions are the glTF extensions every splat tile
// (EncodeSplatTile) uses and requires, for a tileset to declare.
func SplatTileExtensions() []string {
	return []string{gaussianSplattingExtension, spzCompressionExtension}
}

// QuantizedTileExtensions are the glTF extensions every mesh tile
// (EncodeQuantizedTile) uses and requires, for a tileset to declare.
func QuantizedTileExtensions() []string { return slices.Clone(quantizationExtensions) }

// TileExtensions are the glTF extensions the tiles of EncodeTile use between
// them, the mesh's and then the splats', for a tileset to declare. A tile
// with a mesh requires the first, a tile of splats alone the other two.
func TileExtensions() []string {
	return append(QuantizedTileExtensions(), SplatTileExtensions()...)
}

// tileDocument is a tile's glTF JSON. Meshes and Accessors hold a quantized
// mesh's entries (quantizedMesh, quantizedAccessor), the splats'
// (splatMesh, splatAccessor), or, in a tile of EncodeTile, both.
type tileDocument struct {
	Asset              gltfAsset             `json:"asset"`
	ExtensionsUsed     []string              `json:"extensionsUsed"`
	ExtensionsRequired []string              `json:"extensionsRequired,omitempty"`
	Extensions         map[string]any        `json:"extensions,omitempty"`
	Scene              int                   `json:"scene"`
	Scenes             []gltfScene           `json:"scenes"`
	Nodes              []quantizedNode       `json:"nodes"`
	Materials          []gltfMaterial        `json:"materials,omitempty"`
	Meshes             []any                 `json:"meshes"`
	Buffers            []gltfBuffer          `json:"buffers"`
	BufferViews        []quantizedBufferView `json:"bufferViews"`
	Accessors          []any                 `json:"accessors"`
}

type splatMesh struct {
	Name       string           `json:"name"`
	Primitives []splatPrimitive `json:"primitives"`
}

// splatPrimitive is a POINTS primitive (mode 0) whose splats are all in the
// SPZ payload its extension names.
type splatPrimitive struct {
	Attributes splatAttributes `json:"attributes"`
	Mode       int             `json:"mode"`
	Extensions struct {
		GaussianSplatting gaussianSplatting `json:"KHR_gaussian_splatting"`
	} `json:"extensions"`
}

// splatAttributes are the attributes a splat primitive declares: the ones
// the SPZ payload fills, each naming an accessor with no buffer view.
//
// CesiumJS, the reader this set is shaped for, copies a payload's arrays
// only onto attributes the primitive declares, and takes the harmonics'
// degree from how many attributes name SH_DEGREE_: exactly three is degree
// 1. So the three degree-1 coefficients are declared, and neither
// KHR_gaussian_splatting:SH_DEGREE_0_COEF_0 nor
// KHR_gaussian_splatting:OPACITY is: either would be counted or looked up
// wrongly, and CesiumJS reads the colour at rest and the opacity through
// COLOR_0 instead. That is a known departure from the ratified
// KHR_gaussian_splatting, which asks for both; revisit it when CesiumJS is
// upgraded past 1.148.
type splatAttributes struct {
	Position int `json:"POSITION"`
	Color    int `json:"COLOR_0"`
	Scale    int `json:"KHR_gaussian_splatting:SCALE"`
	Rotation int `json:"KHR_gaussian_splatting:ROTATION"`
	SH1      int `json:"KHR_gaussian_splatting:SH_DEGREE_1_COEF_0"`
	SH2      int `json:"KHR_gaussian_splatting:SH_DEGREE_1_COEF_1"`
	SH3      int `json:"KHR_gaussian_splatting:SH_DEGREE_1_COEF_2"`
}

type gaussianSplatting struct {
	Kernel     string `json:"kernel"`
	ColorSpace string `json:"colorSpace"`
	Extensions struct {
		SPZ struct {
			BufferView int `json:"bufferView"`
		} `json:"KHR_gaussian_splatting_compression_spz_2"`
	} `json:"extensions"`
}

// splatAccessor is one of a splat primitive's attributes: the count of
// splats and the attribute's type, and no buffer view, the values being in
// the SPZ payload. POSITION alone has bounds.
type splatAccessor struct {
	ComponentType int         `json:"componentType"`
	Normalized    bool        `json:"normalized,omitempty"`
	Count         int         `json:"count"`
	Type          string      `json:"type"`
	Min           *[3]float64 `json:"min,omitempty"`
	Max           *[3]float64 `json:"max,omitempty"`
}

// EncodeSplatTile writes Gaussian splats as a glb for a 3D Tiles tile with
// no tile transform, in the shape CesiumJS reads. origin is the geodetic
// point the tile's local frame sits at; the splats are on glTF's axes in it
// (x = east, y = up, z = south).
//
// The glb has one node, "splats", the first and only node of its scene. It
// carries the whole transform as a matrix, C⁻¹·E·C, which places the tile
// in ECEF as a mesh tile's root does (EncodeQuantizedTile), and no
// translation, rotation or scale: CesiumJS reads a splat tile's first scene
// node, its matrix and nothing above or beside it. Its mesh is one POINTS
// primitive with KHR_gaussian_splatting (kernel "ellipse", color space
// "srgb_rec709_display"), whose data is an SPZ payload (EncodeSPZ) in the
// buffer view named by KHR_gaussian_splatting_compression_spz_2. The
// primitive declares the attributes the payload fills (splatAttributes),
// each an accessor that counts the splats and has no buffer view; POSITION
// gives the bounds of the positions as the payload stores them. Both
// extensions are used and required.
//
// The payload's values are in the node's frame as they stand: SPZ stores
// right, up, back, which is glTF's x, y, z, and a reader applies no turn to
// them. Every splat carries degree-1 harmonics.
//
// The payload holds a sigma of up to about 379 (spzMaxSigma). When a splat
// is too wide for its scale byte, as the merged splats of a tile that spans
// a country are, the payload holds every position and sigma divided by a
// power of two (splatNodeScale) and the matrix is C⁻¹·E·C times that
// uniform scale, which a reader applies to places and sizes alike; the
// POSITION bounds are then in the node's units, as stored. Otherwise the
// matrix is C⁻¹·E·C alone and the payload is in metres.
//
// It is an error to pass no splats. Output is deterministic.
func EncodeSplatTile(splats []Splat, origin city.Geodetic, generator, copyright string) ([]byte, error) {
	if len(splats) == 0 {
		return nil, errors.New("bake: splat tile: no splats")
	}
	if !origin.Valid() {
		return nil, fmt.Errorf("bake: splat tile: invalid origin %+v", origin)
	}
	part, err := packSplats(splats)
	if err != nil {
		return nil, err
	}
	matrix := enuToECEFGLTF(origin)
	// The scale is a power of two, so the products are exact.
	for i := range 12 {
		matrix[i] *= part.scale
	}
	doc := tileDocument{
		Asset: gltfAsset{
			Version:   "2.0",
			Generator: generator,
			Copyright: copyright,
		},
		ExtensionsUsed:     SplatTileExtensions(),
		ExtensionsRequired: SplatTileExtensions(),
		Scene:              0,
		Scenes:             []gltfScene{{Nodes: []int{0}}},
	}
	bin, mesh := addSplatMesh(&doc, nil, part)
	doc.Nodes = []quantizedNode{{Name: "splats", Mesh: &mesh, Matrix: &matrix}}
	doc.Buffers = []gltfBuffer{{ByteLength: len(bin)}}
	return encodeGLBContainer(doc, bin)
}

// EncodeTile writes a glb for a 3D Tiles tile with no tile transform that
// holds a mesh, Gaussian splats, or both: the one glb of a tile in a
// dataset whose tiles carry both kinds together. origin is the geodetic
// point the tile's local frame sits at; the mesh is east, north, up in it
// and the splats are on glTF's axes (x = east, y = up, z = south).
//
// Both hang under one root node, "ecef", whose matrix C⁻¹·E·C places the
// tile in ECEF. The mesh is the node "tile", written as EncodeQuantizedTile
// writes it: with no splats the glb is EncodeQuantizedTile's, byte for
// byte, and with splats the mesh's vertices and indices are the same bytes
// at the same place, the start of the buffer. The splats are the node
// "splats", after it: the POINTS primitive EncodeSplatTile writes, with the
// same declared attributes, each an accessor with no buffer view, and the
// same SPZ payload, byte for byte, in a 4-byte aligned buffer view of its
// own after the mesh's.
//
// When a splat is too wide for its scale byte the payload holds every
// position and sigma divided by a power of two (splatNodeScale), as in
// EncodeSplatTile, and the node "splats" carries that uniform scale as a
// 16-element matrix, never as a TRS scale; otherwise the node has no
// transform of its own and the payload is in metres.
//
// With a mesh, KHR_mesh_quantization is used and required, and the two
// splat extensions, when there are splats, are used and not required: a
// reader that knows neither still draws the tile's mesh. With no mesh a
// reader that knows neither has nothing to draw, so both are required, and
// there is no material.
//
// A mesh with no vertices and no indices is no mesh. It is an error to pass
// neither a mesh nor splats. Output is deterministic.
func EncodeTile(m city.Mesh, splats []Splat, origin city.Geodetic, generator, copyright string) ([]byte, error) {
	return EncodeTileFeatures(m, nil, splats, origin, generator, copyright)
}

// EncodeTileFeatures is EncodeTile for a mesh whose vertices belong to
// features, which a reader can pick and look up: see Features. With nil
// features the glb is EncodeTile's. It is an error to pass features without
// a mesh.
func EncodeTileFeatures(m city.Mesh, features *Features, splats []Splat, origin city.Geodetic, generator, copyright string) ([]byte, error) {
	hasMesh := len(m.Vertices) > 0 || len(m.Indices) > 0
	if !hasMesh && len(splats) == 0 {
		return nil, errors.New("bake: tile: no mesh and no splats")
	}
	if hasMesh {
		if err := checkQuantizedMesh(m); err != nil {
			return nil, err
		}
	}
	if err := features.check(len(m.Vertices)); err != nil {
		return nil, fmt.Errorf("bake: tile: %w", err)
	}
	if !origin.Valid() {
		return nil, fmt.Errorf("bake: tile: invalid origin %+v", origin)
	}
	var mesh *city.Mesh
	if hasMesh {
		mesh = &m
	}
	var part *splatPart
	if len(splats) > 0 {
		p, err := packSplats(splats)
		if err != nil {
			return nil, err
		}
		part = &p
	}
	return encodeTileParts(mesh, features, part, origin, generator, copyright)
}

// encodeTileParts is the glb of EncodeTile and EncodeQuantizedTile: the root
// node "ecef" and under it the mesh, which checkQuantizedMesh has passed,
// with its features if it has any, the splats, or both; at least one is not nil.
func encodeTileParts(m *city.Mesh, features *Features, part *splatPart, origin city.Geodetic, generator, copyright string) ([]byte, error) {
	root := enuToECEFGLTF(origin)
	doc := tileDocument{
		Asset: gltfAsset{
			Version:   "2.0",
			Generator: generator,
			Copyright: copyright,
		},
		Scene:  0,
		Scenes: []gltfScene{{Nodes: []int{0}}},
		Nodes:  []quantizedNode{{Name: "ecef", Matrix: &root}},
	}
	var bin []byte
	if m != nil {
		doc.ExtensionsUsed = append(doc.ExtensionsUsed, quantizationExtensions...)
		doc.ExtensionsRequired = append(doc.ExtensionsRequired, quantizationExtensions...)
		bin = addQuantizedMesh(&doc, bin, *m)
		if features != nil {
			bin = addFeatures(&doc, bin, *features)
		}
	}
	if part != nil {
		doc.ExtensionsUsed = append(doc.ExtensionsUsed, gaussianSplattingExtension, spzCompressionExtension)
		if m == nil {
			doc.ExtensionsRequired = append(doc.ExtensionsRequired, gaussianSplattingExtension, spzCompressionExtension)
		}
		var mesh int
		bin, mesh = addSplatMesh(&doc, bin, *part)
		node := quantizedNode{Name: "splats", Mesh: &mesh}
		if s := part.scale; s != 1 {
			node.Matrix = &[16]float64{s, 0, 0, 0, 0, s, 0, 0, 0, 0, s, 0, 0, 0, 0, 1}
		}
		doc.Nodes[0].Children = append(doc.Nodes[0].Children, len(doc.Nodes))
		doc.Nodes = append(doc.Nodes, node)
	}
	doc.Buffers = []gltfBuffer{{ByteLength: len(bin)}}
	return encodeGLBContainer(doc, bin)
}

// splatPart is a tile's splats as a glb holds them: the SPZ payload, the
// uniform scale its node carries (1 for none), the count of splats and the
// bounds of their positions as the payload stores them.
type splatPart struct {
	payload []byte
	scale   float64
	count   int
	lo, hi  [3]float64
}

// packSplats packs a tile's splats, at least one: divided by
// splatNodeScale where that is not 1, as an SPZ payload.
func packSplats(splats []Splat) (splatPart, error) {
	// Finite sigmas, so that a scale can be chosen.
	for i, s := range splats {
		if err := s.checkFinite(); err != nil {
			return splatPart{}, fmt.Errorf("bake: spz: splat %d: %w", i, err)
		}
	}
	scale := splatNodeScale(splats)
	if scale != 1 {
		scaled := make([]Splat, len(splats))
		for i, s := range splats {
			for k := range 3 {
				s.Position[k] /= scale
				s.Sigma[k] /= scale
			}
			scaled[i] = s
		}
		splats = scaled
	}
	payload, fraction, err := encodeSPZ(splats)
	if err != nil {
		return splatPart{}, err
	}
	lo, hi := spzBounds(splats, fraction)
	return splatPart{payload: payload, scale: scale, count: len(splats), lo: lo, hi: hi}, nil
}

// addSplatMesh adds part to doc as the mesh "splats", whose index it
// returns for a node to name: one POINTS primitive, its seven accessors
// with no buffer view, and the buffer view of its SPZ payload, which is
// appended to bin at a 4-byte boundary, leaving bin a multiple of 4 bytes
// long.
func addSplatMesh(doc *tileDocument, bin []byte, part splatPart) ([]byte, int) {
	mesh, view, a := len(doc.Meshes), len(doc.BufferViews), len(doc.Accessors)
	bin = pad4(bin)
	doc.BufferViews = append(doc.BufferViews, quantizedBufferView{Buffer: 0, ByteOffset: len(bin), ByteLength: len(part.payload)})
	bin = pad4(append(bin, part.payload...))

	n := part.count
	var p splatPrimitive
	p.Attributes = splatAttributes{Position: a, Color: a + 1, Scale: a + 2, Rotation: a + 3, SH1: a + 4, SH2: a + 5, SH3: a + 6}
	p.Mode = 0 // POINTS
	p.Extensions.GaussianSplatting.Kernel = "ellipse"
	p.Extensions.GaussianSplatting.ColorSpace = "srgb_rec709_display"
	p.Extensions.GaussianSplatting.Extensions.SPZ.BufferView = view
	doc.Meshes = append(doc.Meshes, splatMesh{Name: "splats", Primitives: []splatPrimitive{p}})
	vec3 := splatAccessor{ComponentType: 5126, Count: n, Type: "VEC3"}
	doc.Accessors = append(doc.Accessors,
		splatAccessor{ComponentType: 5126, Count: n, Type: "VEC3", Min: &part.lo, Max: &part.hi},
		splatAccessor{ComponentType: 5121, Normalized: true, Count: n, Type: "VEC4"},
		vec3,
		splatAccessor{ComponentType: 5126, Count: n, Type: "VEC4"},
		vec3, vec3, vec3,
	)
	return bin, mesh
}

// splatScaleSigma is the widest sigma a scaled tile's SPZ payload is given:
// comfortably under spzMaxSigma, the widest it can hold.
const splatScaleSigma = 256

// splatNodeScale is the uniform scale in a splat tile's node matrix. It is
// 1, and the matrix carries no scale at all, when every sigma fits its
// scale byte as it is (rounds to 255 or under: up to about 391 m), so the
// payload of a tile that needs no scale is the bytes it always was.
// Otherwise it is the least
// power of two that the widest sigma divided by is splatScaleSigma or
// under.
func splatNodeScale(splats []Splat) float64 {
	widest := 0.0
	for _, s := range splats {
		widest = max(widest, s.Sigma[0], s.Sigma[1], s.Sigma[2])
	}
	if spzScale(widest) <= 255 {
		return 1
	}
	scale := 2.0
	for widest/scale > splatScaleSigma {
		scale *= 2
	}
	return scale
}

// spzBounds are the least and greatest coordinates of splats as an SPZ
// payload with fraction fractional bits stores them, which a reader
// recovers exactly.
func spzBounds(splats []Splat, fraction int) (lo, hi [3]float64) {
	factor := float64(uint64(1) << fraction)
	lo = [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}
	hi = [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	for _, s := range splats {
		for k, v := range s.Position {
			stored := math.Round(v*factor) / factor
			lo[k], hi[k] = min(lo[k], stored), max(hi[k], stored)
		}
	}
	return lo, hi
}

// pad4 appends zeros to b up to a multiple of 4 bytes.
func pad4(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}
