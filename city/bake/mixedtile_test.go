package bake

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

// wideSplats are testSplats with one too wide for an SPZ scale byte, so the
// tile's splats are stored divided by a scale.
func wideSplats() []Splat {
	splats := testSplats()
	splats[2].Sigma = [3]float64{900, 12, 30}
	return splats
}

// viewBytes are the bytes of buffer view i of a tile.
func (s splatTile) viewBytes(t *testing.T, i int) []byte {
	t.Helper()
	if i < 0 || i >= len(s.doc.BufferViews) {
		t.Fatalf("buffer view %d of %d", i, len(s.doc.BufferViews))
	}
	v := s.doc.BufferViews[i]
	return s.bin[v.ByteOffset : v.ByteOffset+v.ByteLength]
}

// splatPrimitiveOf checks the splat primitive of mesh i of a tile, whose
// accessors start at first, against the splat tile of the same splats, and
// returns its payload's buffer view: the same declared attributes, each the
// same accessor with no buffer view, and the same KHR_gaussian_splatting
// object.
func (s splatTile) splatPrimitiveOf(t *testing.T, i, first int, alone splatTile) (view int) {
	t.Helper()
	if len(s.doc.Meshes[i].Primitives) != 1 || len(alone.doc.Meshes) != 1 {
		t.Fatalf("mesh %d has %d primitives", i, len(s.doc.Meshes[i].Primitives))
	}
	p, q := s.doc.Meshes[i].Primitives[0], alone.doc.Meshes[0].Primitives[0]
	if p.Mode == nil || *p.Mode != 0 || p.Indices != nil || p.Material != nil {
		t.Errorf("splat primitive: mode %v, indices %v, material %v; want POINTS alone", p.Mode, p.Indices, p.Material)
	}
	if len(p.Attributes) != len(wantSplatAttributes) {
		t.Errorf("attributes %v: want exactly %d", p.Attributes, len(wantSplatAttributes))
	}
	for k, want := range wantSplatAttributes {
		a, ok := p.Attributes[want.name]
		if !ok || a != first+k {
			t.Fatalf("attribute %s names accessor %d (declared %v), want %d", want.name, a, ok, first+k)
		}
		got, was := s.doc.Accessors[a], alone.doc.Accessors[q.Attributes[want.name]]
		if got.BufferView != nil || got.Count != was.Count || got.Type != was.Type || got.ComponentType != was.ComponentType ||
			got.Normalized != was.Normalized || !slices.Equal(got.Min, was.Min) || !slices.Equal(got.Max, was.Max) {
			t.Errorf("%s accessor %+v, the splat tile's %+v: want the same, with no buffer view", want.name, got, was)
		}
	}
	g := p.Extensions.Gaussian
	if g == nil || g.Kernel != "ellipse" || g.ColorSpace != "srgb_rec709_display" || g.Extensions.SPZ == nil || g.Extensions.SPZ.BufferView == nil {
		t.Fatalf("KHR_gaussian_splatting %+v", g)
	}
	return *g.Extensions.SPZ.BufferView
}

// A tile of a mesh and splats is one glb: the root node "ecef" places the
// tile, and under it the node "tile" is the mesh a mesh tile holds and the
// node "splats" the primitive a splat tile holds. The mesh's bytes and the
// SPZ payload are the bytes the two glbs of a split dataset hold for the
// same tile. A reader that knows no splat extension still draws the mesh:
// only KHR_mesh_quantization is required. A needed scale is on the splats
// node as a matrix.
func TestEncodeTileMixed(t *testing.T) {
	m := testTileMesh()
	for _, c := range []struct {
		name   string
		splats []Splat
		scale  float64
	}{
		{"metres", testSplats(), 1},
		{"a scaled node", wideSplats(), 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			glb, err := EncodeTile(m, c.splats, testTileOrigin, "ntmaps test", "© test")
			if err != nil {
				t.Fatal(err)
			}
			again, err := EncodeTile(m, c.splats, testTileOrigin, "ntmaps test", "© test")
			if err != nil || !bytes.Equal(glb, again) {
				t.Fatalf("two encodings differ (%v)", err)
			}
			meshGLB, err := EncodeQuantizedTile(m, testTileOrigin, "ntmaps test", "© test")
			if err != nil {
				t.Fatal(err)
			}
			splatGLB, err := EncodeSplatTile(c.splats, testTileOrigin, "ntmaps test", "© test")
			if err != nil {
				t.Fatal(err)
			}
			tile, mesh, alone := readSplatTile(t, glb), readSplatTile(t, meshGLB), readSplatTile(t, splatGLB)
			tile.checkViews(t)
			d := tile.doc

			all := []string{"KHR_mesh_quantization", "KHR_gaussian_splatting", "KHR_gaussian_splatting_compression_spz_2"}
			if !slices.Equal(d.ExtensionsUsed, all) || !slices.Equal(d.ExtensionsRequired, all[:1]) || !slices.Equal(TileExtensions(), all) {
				t.Errorf("extensionsUsed %v, extensionsRequired %v, TileExtensions %v: want %v used and the first required", d.ExtensionsUsed, d.ExtensionsRequired, TileExtensions(), all)
			}

			// The nodes: ecef, with the tile's place, over tile and splats.
			if d.Scene != 0 || len(d.Scenes) != 1 || !slices.Equal(d.Scenes[0].Nodes, []int{0}) || len(d.Nodes) != 3 {
				t.Fatalf("scene %d of %+v with %d nodes: want one scene, root node 0 of three", d.Scene, d.Scenes, len(d.Nodes))
			}
			root, meshNode, splatNode := d.Nodes[0], d.Nodes[1], d.Nodes[2]
			if e := enuToECEFGLTF(testTileOrigin); root.Name != "ecef" || !slices.Equal(root.Matrix, e[:]) || !slices.Equal(root.Children, []int{1, 2}) || root.Mesh != nil {
				t.Errorf("node 0 %+v: want ecef, with the tile's matrix, over nodes 1 and 2", root)
			}
			was := mesh.doc.Nodes[1]
			if meshNode.Name != "tile" || meshNode.Mesh == nil || *meshNode.Mesh != 0 || meshNode.Matrix != nil ||
				!slices.Equal(meshNode.Translation, was.Translation) || !slices.Equal(meshNode.Scale, was.Scale) || len(meshNode.Scale) != 3 {
				t.Errorf("node 1 %+v: want the mesh tile's node %+v", meshNode, was)
			}
			if splatNode.Name != "splats" || splatNode.Mesh == nil || *splatNode.Mesh != 1 || splatNode.Children != nil ||
				splatNode.Translation != nil || splatNode.Rotation != nil || splatNode.Scale != nil {
				t.Fatalf("node 2 %+v: want splats, mesh 1, with no TRS transform", splatNode)
			}
			s := c.scale
			if want := []float64{s, 0, 0, 0, 0, s, 0, 0, 0, 0, s, 0, 0, 0, 0, 1}; s == 1 && splatNode.Matrix != nil || s != 1 && !slices.Equal(splatNode.Matrix, want) {
				t.Errorf("node 2's matrix %v: want a uniform scale of %v as a matrix, or none for 1", splatNode.Matrix, s)
			}

			// The mesh: the mesh tile's material, primitive, views, accessors
			// and bytes, first in the buffer.
			if len(d.Materials) != 1 || len(d.Meshes) != 2 || len(d.BufferViews) != 3 || len(d.Accessors) != 4+len(wantSplatAttributes) {
				t.Fatalf("%d materials, %d meshes, %d buffer views, %d accessors", len(d.Materials), len(d.Meshes), len(d.BufferViews), len(d.Accessors))
			}
			for i := range 2 {
				got, was := d.BufferViews[i], mesh.doc.BufferViews[i]
				if got.ByteOffset != was.ByteOffset || got.ByteLength != was.ByteLength || got.ByteStride != was.ByteStride ||
					got.Target == nil || *got.Target != *was.Target || !bytes.Equal(tile.viewBytes(t, i), mesh.viewBytes(t, i)) {
					t.Errorf("buffer view %d %+v does not hold the mesh tile's %+v, byte for byte", i, d.BufferViews[i], mesh.doc.BufferViews[i])
				}
			}
			if !bytes.Equal(tile.bin[:len(mesh.bin)], mesh.bin) {
				t.Error("the buffer does not start with the mesh tile's")
			}
			p := d.Meshes[0].Primitives[0]
			if len(p.Attributes) != 3 || p.Attributes["POSITION"] != 0 ||
				p.Attributes["NORMAL"] != 1 || p.Attributes["COLOR_0"] != 2 || p.Indices == nil || *p.Indices != 3 || p.Material == nil || *p.Material != 0 {
				t.Errorf("mesh primitive %+v: want the mesh tile's", p)
			}

			// The splats: the splat tile's primitive and payload.
			view := tile.splatPrimitiveOf(t, 1, 4, alone)
			if v := d.BufferViews[view]; view != 2 || v.ByteOffset%4 != 0 || v.ByteOffset != len(mesh.bin) || v.ByteStride != 0 || v.Target != nil {
				t.Errorf("SPZ buffer view %d %+v: want view 2, after the mesh, 4-byte aligned", view, v)
			}
			if !bytes.Equal(tile.viewBytes(t, view), spzPayload(alone)) {
				t.Error("the SPZ payload is not the splat tile's, byte for byte")
			}
		})
	}
}

// With no splats a tile is the mesh tile, byte for byte.
func TestEncodeTileMeshOnly(t *testing.T) {
	glb, err := EncodeTile(testTileMesh(), nil, testTileOrigin, "ntmaps test", "© test")
	if err != nil {
		t.Fatal(err)
	}
	want, err := EncodeQuantizedTile(testTileMesh(), testTileOrigin, "ntmaps test", "© test")
	if err != nil || !bytes.Equal(glb, want) {
		t.Fatalf("a tile of a mesh alone is not EncodeQuantizedTile's glb (%v)", err)
	}
	tile := readSplatTile(t, glb)
	if q := []string{"KHR_mesh_quantization"}; !slices.Equal(tile.doc.ExtensionsUsed, q) || !slices.Equal(tile.doc.ExtensionsRequired, q) ||
		len(tile.doc.Nodes) != 2 || bytes.Contains(tile.raw, []byte("gaussian")) {
		t.Errorf("extensionsUsed %v, extensionsRequired %v, %d nodes", tile.doc.ExtensionsUsed, tile.doc.ExtensionsRequired, len(tile.doc.Nodes))
	}
}

// With no mesh a tile is splats under the root node, and a reader that
// knows no splat extension has nothing to draw: both are required. The
// payload is the splat tile's.
func TestEncodeTileSplatsOnly(t *testing.T) {
	for _, c := range []struct {
		name   string
		splats []Splat
		scale  float64
	}{
		{"metres", testSplats(), 1},
		{"a scaled node", wideSplats(), 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			glb, err := EncodeTile(city.Mesh{}, c.splats, testTileOrigin, "ntmaps test", "© test")
			if err != nil {
				t.Fatal(err)
			}
			splatGLB, err := EncodeSplatTile(c.splats, testTileOrigin, "ntmaps test", "© test")
			if err != nil {
				t.Fatal(err)
			}
			tile, alone := readSplatTile(t, glb), readSplatTile(t, splatGLB)
			tile.checkViews(t)
			d := tile.doc
			want := SplatTileExtensions()
			if !slices.Equal(d.ExtensionsUsed, want) || !slices.Equal(d.ExtensionsRequired, want) {
				t.Errorf("extensionsUsed %v, extensionsRequired %v: want %v in each", d.ExtensionsUsed, d.ExtensionsRequired, want)
			}
			if d.Materials != nil || bytes.Contains(tile.raw, []byte("materials")) || bytes.Contains(tile.raw, []byte("quantization")) {
				t.Error("a tile of splats alone has a material or names KHR_mesh_quantization")
			}
			if len(d.Nodes) != 2 || len(d.Meshes) != 1 || len(d.BufferViews) != 1 || len(d.Accessors) != len(wantSplatAttributes) {
				t.Fatalf("%d nodes, %d meshes, %d buffer views, %d accessors", len(d.Nodes), len(d.Meshes), len(d.BufferViews), len(d.Accessors))
			}
			root, node := d.Nodes[0], d.Nodes[1]
			if e := enuToECEFGLTF(testTileOrigin); root.Name != "ecef" || !slices.Equal(root.Matrix, e[:]) || !slices.Equal(root.Children, []int{1}) {
				t.Errorf("node 0 %+v: want ecef over node 1", root)
			}
			s := c.scale
			if want := []float64{s, 0, 0, 0, 0, s, 0, 0, 0, 0, s, 0, 0, 0, 0, 1}; node.Name != "splats" || node.Mesh == nil || node.Scale != nil ||
				s == 1 && node.Matrix != nil || s != 1 && !slices.Equal(node.Matrix, want) {
				t.Errorf("node 1 %+v: want splats, with a uniform scale of %v as a matrix, or none for 1", node, s)
			}
			for _, key := range []string{`"scale"`, `"translation"`, `"rotation"`} {
				if bytes.Contains(tile.raw, []byte(key)) {
					t.Errorf("the glTF JSON has %s", key)
				}
			}
			view := tile.splatPrimitiveOf(t, 0, 0, alone)
			if !bytes.Equal(tile.viewBytes(t, view), spzPayload(alone)) {
				t.Error("the SPZ payload is not the splat tile's, byte for byte")
			}
		})
	}
}

func TestEncodeTileInvalid(t *testing.T) {
	bad := testSplats()
	bad[1].Sigma[2] = 0
	half := testTileMesh()
	half.Indices = half.Indices[:4]
	for _, c := range []struct {
		name   string
		mesh   city.Mesh
		splats []Splat
		origin city.Geodetic
	}{
		{"neither a mesh nor splats", city.Mesh{}, nil, testTileOrigin},
		{"an invalid origin", testTileMesh(), testSplats(), city.Geodetic{Lat: 91, Lon: -73}},
		{"a splat the format cannot hold", testTileMesh(), bad, testTileOrigin},
		{"indices that are not whole triangles", half, testSplats(), testTileOrigin},
	} {
		_, err := EncodeTile(c.mesh, c.splats, c.origin, "g", "c")
		if err == nil || !strings.HasPrefix(err.Error(), "bake: ") {
			t.Errorf("%s: error %v", c.name, err)
		}
	}
}
