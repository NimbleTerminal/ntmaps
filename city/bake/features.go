package bake

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
)

// The extensions a mesh with features uses. Neither is required: a reader
// that knows neither draws the same mesh.
const (
	meshFeaturesExtension       = "EXT_mesh_features"
	structuralMetadataExtension = "EXT_structural_metadata"
)

// FeatureExtensions are the glTF extensions a tile whose mesh has features
// (EncodeTileFeatures, EncodeQuantizedTileFeatures) uses besides its own,
// for a tileset to declare. No tile requires them.
func FeatureExtensions() []string {
	return []string{meshFeaturesExtension, structuralMetadataExtension}
}

// Features divide a mesh into things a reader can pick, such as buildings,
// and say something of each. Vertex has a value for every vertex of the
// mesh, the number of the feature it is of, under Count. Properties are
// columns of a table with a row for each feature, all of class Class.
//
// The tile's mesh gets the attribute _FEATURE_ID_0 and EXT_mesh_features,
// and, with any property, the glb a property table of
// EXT_structural_metadata with an inline schema of one class. A column that
// says nothing (FeatureProperty) is left out of the tile, schema and all.
type Features struct {
	Vertex     []uint32
	Count      int
	Class      string
	Properties []FeatureProperty
}

// FeatureProperty is one column of a feature table: a name of letters,
// digits and underscores, and one value per feature in one of the slices.
// Strings with nothing in any of them say nothing, and the column is left
// out.
type FeatureProperty struct {
	Name    string
	Numbers []float32  // SCALAR FLOAT32
	Strings []string   // STRING
	UUIDs   [][16]byte // SCALAR UINT8, fixed-length arrays of 16
}

// maxShortFeatures is how many features are numbered with 16 bits. More
// are numbered with float32s, the only wider type a glTF attribute may
// have, which count exactly to maxFeatures.
const (
	maxShortFeatures = 1 << 16
	maxFeatures      = 1 << 24
)

// check reports features that do not fit a mesh of n vertices. Nil fits.
func (f *Features) check(n int) error {
	if f == nil {
		return nil
	}
	if n == 0 {
		return errors.New("features without a mesh")
	}
	if len(f.Vertex) != n {
		return fmt.Errorf("features for %d vertices of %d", len(f.Vertex), n)
	}
	if f.Count < 1 || f.Count > maxFeatures {
		return fmt.Errorf("%d features, want 1 to %d", f.Count, maxFeatures)
	}
	for i, v := range f.Vertex {
		if int64(v) >= int64(f.Count) {
			return fmt.Errorf("vertex %d is of feature %d of %d", i, v, f.Count)
		}
	}
	if len(f.Properties) > 0 && !metadataName(f.Class) {
		return fmt.Errorf("feature class %q is not a name of letters, digits and underscores", f.Class)
	}
	seen := map[string]bool{}
	for _, p := range f.Properties {
		if !metadataName(p.Name) || seen[p.Name] {
			return fmt.Errorf("feature property %q is not a name of letters, digits and underscores of its own", p.Name)
		}
		seen[p.Name] = true
		kinds, values := 0, 0
		for _, n := range []int{len(p.Numbers), len(p.Strings), len(p.UUIDs)} {
			if n > 0 {
				kinds, values = kinds+1, n
			}
		}
		if kinds != 1 || values != f.Count {
			return fmt.Errorf("feature property %q has %d values of %d kinds, want %d of one", p.Name, values, kinds, f.Count)
		}
		total := 0
		for _, s := range p.Strings {
			if total += len(s); total > math.MaxInt32 {
				return fmt.Errorf("feature property %q is over 2 GiB", p.Name)
			}
		}
	}
	return nil
}

// metadataName reports whether s can be an identifier in a schema.
func metadataName(s string) bool {
	for i, c := range []byte(s) {
		letter := c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return s != ""
}

// addFeatures gives the mesh addQuantizedMesh has just added to doc its
// features f, which check has passed: the attribute _FEATURE_ID_0 in a
// buffer view of its own, where runs of one number compress to almost
// nothing, and the property table. It leaves bin a multiple of 4 bytes long.
func addFeatures(doc *tileDocument, bin []byte, f Features) []byte {
	// Metadata is aligned to 8 bytes, which does for the attribute too.
	view := func(data []byte, stride, target int) int {
		for len(bin)%8 != 0 {
			bin = append(bin, 0)
		}
		doc.BufferViews = append(doc.BufferViews, quantizedBufferView{ByteOffset: len(bin), ByteLength: len(data), ByteStride: stride, Target: target})
		bin = append(bin, data...)
		return len(doc.BufferViews) - 1
	}

	// A vertex attribute's stride is a multiple of 4.
	numbers, component := make([]byte, 4*len(f.Vertex)), 5123 // UNSIGNED_SHORT
	if f.Count > maxShortFeatures {
		component = 5126 // FLOAT
	}
	for i, v := range f.Vertex {
		if component == 5123 {
			binary.LittleEndian.PutUint16(numbers[4*i:], uint16(v))
		} else {
			binary.LittleEndian.PutUint32(numbers[4*i:], math.Float32bits(float32(v)))
		}
	}
	accessor := len(doc.Accessors)
	doc.Accessors = append(doc.Accessors, quantizedAccessor{BufferView: view(numbers, 4, 34962), ComponentType: component, Count: len(f.Vertex), Type: "SCALAR"})
	ids := map[string]any{"featureCount": f.Count, "attribute": 0}
	doc.ExtensionsUsed = append(doc.ExtensionsUsed, meshFeaturesExtension)

	schema, columns := map[string]any{}, map[string]any{}
	for _, p := range f.Properties {
		switch {
		case p.Numbers != nil:
			var data []byte
			for _, v := range p.Numbers {
				data = binary.LittleEndian.AppendUint32(data, math.Float32bits(v))
			}
			schema[p.Name] = map[string]any{"type": "SCALAR", "componentType": "FLOAT32"}
			columns[p.Name] = map[string]any{"values": view(data, 0, 0)}
		case p.UUIDs != nil:
			schema[p.Name] = map[string]any{"type": "SCALAR", "componentType": "UINT8", "array": true, "count": 16}
			columns[p.Name] = map[string]any{"values": view(slices.Concat(uuidBytes(p.UUIDs)...), 0, 0)}
		default:
			data, offsets, kind := packStrings(p.Strings)
			if len(data) == 0 {
				continue // a buffer view cannot be empty
			}
			schema[p.Name] = map[string]any{"type": "STRING"}
			columns[p.Name] = map[string]any{"values": view(data, 0, 0), "stringOffsets": view(offsets, 0, 0), "stringOffsetType": kind}
		}
	}
	if len(columns) > 0 {
		ids["propertyTable"] = 0
		doc.ExtensionsUsed = append(doc.ExtensionsUsed, structuralMetadataExtension)
		doc.Extensions = map[string]any{structuralMetadataExtension: map[string]any{
			"schema":         map[string]any{"id": "ntmaps", "classes": map[string]any{f.Class: map[string]any{"properties": schema}}},
			"propertyTables": []any{map[string]any{"class": f.Class, "count": f.Count, "properties": columns}},
		}}
	}

	mesh := doc.Meshes[len(doc.Meshes)-1].(quantizedMesh)
	mesh.Primitives[0].Attributes.Feature = &accessor
	mesh.Primitives[0].Extensions = map[string]any{meshFeaturesExtension: map[string]any{"featureIds": []any{ids}}}
	return pad4(bin)
}

func uuidBytes(ids [][16]byte) [][]byte {
	out := make([][]byte, len(ids))
	for i := range ids {
		out[i] = ids[i][:]
	}
	return out
}

// packStrings is a STRING column: the strings end to end, and where each
// starts and the last ends in offsets of the type named.
func packStrings(values []string) (data, offsets []byte, kind string) {
	for _, s := range values {
		data = append(data, s...)
	}
	kind = "UINT16"
	if len(data) > math.MaxUint16 {
		kind = "UINT32"
	}
	put := func(at int) {
		if kind == "UINT16" {
			offsets = binary.LittleEndian.AppendUint16(offsets, uint16(at))
		} else {
			offsets = binary.LittleEndian.AppendUint32(offsets, uint32(at))
		}
	}
	at := 0
	put(0)
	for _, s := range values {
		at += len(s)
		put(at)
	}
	return data, offsets, kind
}
