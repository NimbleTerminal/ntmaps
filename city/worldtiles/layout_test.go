package worldtiles

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city/bake"
)

func TestLayouts(t *testing.T) {
	for name, want := range map[string]Layout{"single": Single, "split": Split} {
		if got, err := ParseLayout(name); err != nil || got != want {
			t.Errorf("ParseLayout(%q) = %q, %v", name, got, err)
		}
	}
	for _, bad := range []string{"", "Single", "both", "meshes"} {
		if _, err := ParseLayout(bad); err == nil || !strings.HasPrefix(err.Error(), "worldtiles: ") {
			t.Errorf("ParseLayout(%q): error %v", bad, err)
		}
	}
	if !slices.Equal(Single.Kinds(), []Kind{Tiles}) || !slices.Equal(Split.Kinds(), []Kind{Meshes, Splats}) {
		t.Errorf("kinds %v and %v", Single.Kinds(), Split.Kinds())
	}
	if Single.SplatKind() != Tiles || Split.SplatKind() != Splats {
		t.Errorf("splat kinds %q and %q", Single.SplatKind(), Split.SplatKind())
	}
	// The one tileset of a single dataset is in the dataset's directory.
	tile := Tile{Level: 13, X: 2421, Y: 5879}
	if got := ContentPath(Tiles, tile); got != "content/13/2421/5879.glb" || got != expandTemplate("content/{level}/{x}/{y}.glb", tile) {
		t.Errorf("ContentPath %q", got)
	}
	if got := SubtreePath(Tiles, tile); got != "subtrees/13/2421/5879.subtree" || got != expandTemplate("subtrees/{level}/{x}/{y}.subtree", tile) {
		t.Errorf("SubtreePath %q", got)
	}
	if got := TilesetPath(Tiles); got != "tileset.json" {
		t.Errorf("TilesetPath %q", got)
	}
}

// layoutBuildings are a cell's buildings with every kind of tile: the
// fixture's four and a crowd of 60 in its level-15 tile, so that tile's
// ancestors are splats alone at levels 8 to 12, the 60 m building d's mesh
// with the others' splats at 13 and 14, and a mesh alone at 15; five
// buildings in another level-13 tile, a leaf there; and, alone in a tile of
// its own, a building with no outline, which nothing can draw.
func layoutBuildings(t *testing.T) ([]Building, Tile) {
	t.Helper()
	fixture, cell := fixtureBuildings(t)
	deep := TileAt(LeafLevel, fixture[0].Lat, fixture[0].Lon)
	all := append(slices.Clone(fixture), crowd("n", deep, 60)...)
	east := deep.Ancestor(13)
	east.X ^= 1
	all = append(all, crowd("e", Tile{Level: LeafLevel, X: east.X << 2, Y: east.Y << 2}, 5)...)
	far := Tile{Level: MinMeshLevel, X: cell.X << 4, Y: cell.Y << 4}
	if far == deep.Ancestor(MinMeshLevel) {
		t.Fatal("the test's tiles coincide")
	}
	lat, lon := far.Center()
	broken := boxBuilding("broken", lat, lon, LeafLevel)
	broken.Footprints[0].Outer = nil
	return append(all, broken), cell
}

// meshPart are the bytes of a glb's mesh: its vertices and its indices, the
// first two buffer views.
func meshPart(t *testing.T, glb []byte) []byte {
	t.Helper()
	doc, bin := parseGLB(t, glb)
	if len(doc.BufferViews) < 2 || doc.BufferViews[0].ByteStride == 0 {
		t.Fatalf("buffer views %+v: want a mesh's vertices and indices first", doc.BufferViews)
	}
	v, ix := doc.BufferViews[0], doc.BufferViews[1]
	return slices.Concat(bin[v.ByteOffset:v.ByteOffset+v.ByteLength], bin[ix.ByteOffset:ix.ByteOffset+ix.ByteLength])
}

// splatPart is a glb's SPZ payload and the count of its splats, by its one
// splat primitive.
func splatPart(t *testing.T, glb []byte) ([]byte, int) {
	t.Helper()
	doc, bin := parseGLB(t, glb)
	for _, m := range doc.Meshes {
		if p := m.Primitives[0]; p.Extensions.Gaussian != nil {
			v := doc.BufferViews[p.Extensions.Gaussian.Extensions.SPZ.BufferView]
			return bin[v.ByteOffset : v.ByteOffset+v.ByteLength], doc.Accessors[p.Attributes["POSITION"]].Count
		}
	}
	t.Fatal("the glb has no splat primitive")
	return nil, 0
}

// The two layouts bake the same tiles with the same counts, and hold the
// same bytes in different glbs: a single dataset's tile is one glb whose
// mesh is the split dataset's mesh glb's, byte for byte, and whose SPZ
// payload is its splat glb's. A tile of a mesh alone is the same glb in
// both. A tile with buildings that nothing can draw has no glb in either.
// The layout BakeOptions leaves unnamed is the single one.
func TestBakeCellLayouts(t *testing.T) {
	buildings, cell := layoutBuildings(t)
	ctx := context.Background()
	o := BakeOptions{Generator: "g", Copyright: "c"}
	single, singleRep, err := BakeCell(ctx, cell, buildings, o)
	if err != nil {
		t.Fatal(err)
	}
	o.Layout = Single
	named, _, err := BakeCell(ctx, cell, buildings, o)
	if err != nil || !reflect.DeepEqual(named, single) {
		t.Fatalf("a bake with the layout named single differs from one with none named (%v)", err)
	}
	o.Layout = Split
	split, splitRep, err := BakeCell(ctx, cell, buildings, o)
	if err != nil {
		t.Fatal(err)
	}
	o.Layout = "both"
	if _, _, err := BakeCell(ctx, cell, buildings, o); err == nil || !strings.Contains(err.Error(), `"both"`) {
		t.Errorf("layout \"both\": error %v", err)
	}
	if !slices.Equal(tileNames(single), tileNames(split)) {
		t.Fatalf("single tiles %v, split tiles %v", tileNames(single), tileNames(split))
	}
	largest := 0
	for _, r := range single {
		largest = max(largest, len(r.GLB))
	}
	wantRep := splitRep
	wantRep.LargestTileBytes = largest
	if singleRep != wantRep {
		t.Errorf("single report %+v, want the split one's with its own largest glb, %d bytes: %+v", singleRep, largest, wantRep)
	}

	kinds := map[string]int{}
	for i, s := range single {
		p := split[i]
		name := tileName(s.Tile)
		if s.MeshGLB != nil || s.SplatGLB != nil || p.GLB != nil {
			t.Fatalf("tile %s: a single tile has a glb of a split one, or a split tile the single one's", name)
		}
		if s.Buildings != p.Buildings || s.Meshed != p.Meshed || s.Splats != p.Splats || s.Leaf != p.Leaf || !reflect.DeepEqual(s.Squares, p.Squares) {
			t.Errorf("tile %s: single %+v, split %+v", name, s.ManifestTile(), p.ManifestTile())
		}
		if (s.GLB != nil) != (p.MeshGLB != nil || p.SplatGLB != nil) {
			t.Errorf("tile %s: single glb %v, split mesh %v and splats %v", name, s.GLB != nil, p.MeshGLB != nil, p.SplatGLB != nil)
		}
		if got, want := s.Content(Tiles), s.GLB; !bytes.Equal(got, want) || !bytes.Equal(p.Content(Meshes), p.MeshGLB) || !bytes.Equal(p.Content(Splats), p.SplatGLB) || p.Content(Tiles) != nil {
			t.Errorf("tile %s: Content does not return each tileset's glb", name)
		}
		if mt := s.ManifestTile(); mt.Bytes != len(s.GLB) || mt.MeshBytes != 0 || mt.SplatBytes != 0 || mt.GLBBytes(Tiles) != len(s.GLB) || mt.Splats != s.Splats {
			t.Errorf("tile %s: manifest tile %+v for a glb of %d bytes", name, mt, len(s.GLB))
		}
		if mt := p.ManifestTile(); mt.Bytes != 0 || mt.MeshBytes != len(p.MeshGLB) || mt.SplatBytes != len(p.SplatGLB) {
			t.Errorf("tile %s: manifest tile %+v", name, mt)
		}
		if s.GLB == nil {
			kinds["nothing"]++
			if s.Buildings != 1 || s.Splats != 0 {
				t.Errorf("tile %s has no glb: %+v; want the building with no outline alone", name, s.ManifestTile())
			}
			continue
		}
		doc, _ := parseGLB(t, s.GLB)
		root := doc.Nodes[doc.Scenes[doc.Scene].Nodes[0]]
		if doc.Asset.Generator != "g" || doc.Asset.Copyright != "c" || root.Name != "ecef" || len(root.Matrix) != 16 {
			t.Errorf("tile %s: asset %+v under root node %+v", name, doc.Asset, root)
		}
		var nodes []string
		for _, c := range root.Children {
			nodes = append(nodes, doc.Nodes[c].Name)
		}
		quant, splat := bake.QuantizedTileExtensions(), bake.SplatTileExtensions()
		meshUses := slices.Concat(quant, bake.FeatureExtensions())
		wantNodes, used, required := []string{"tile", "splats"}, slices.Concat(meshUses, splat), quant
		switch {
		case p.MeshGLB != nil && p.SplatGLB != nil:
			kinds["mixed"]++
			if s.Tile.Level < MinMeshLevel || s.Tile.Level > MaxSplatLevel || s.Leaf {
				t.Errorf("tile %s holds a mesh and splats", name)
			}
		case p.MeshGLB != nil:
			kinds["mesh"]++
			wantNodes, used = wantNodes[:1], meshUses
			// A tile of a mesh alone is the same file in both layouts.
			if !bytes.Equal(s.GLB, p.MeshGLB) {
				t.Errorf("tile %s: a tile of a mesh alone differs from the split dataset's mesh glb", name)
			}
		default:
			kinds["splats"]++
			wantNodes, used, required = wantNodes[1:], splat, splat
		}
		if !slices.Equal(nodes, wantNodes) || len(doc.Nodes) != 1+len(wantNodes) || !slices.Equal(doc.ExtensionsUsed, used) || !slices.Equal(doc.ExtensionsRequired, required) {
			t.Errorf("tile %s: nodes %v, extensionsUsed %v, extensionsRequired %v; want %v, %v, %v", name, nodes, doc.ExtensionsUsed, doc.ExtensionsRequired, wantNodes, used, required)
		}
		if p.MeshGLB != nil && !bytes.Equal(meshPart(t, s.GLB), meshPart(t, p.MeshGLB)) {
			t.Errorf("tile %s: the mesh's bytes differ between the layouts", name)
		}
		if p.SplatGLB != nil {
			got, n := splatPart(t, s.GLB)
			want, m := splatPart(t, p.SplatGLB)
			if !bytes.Equal(got, want) || n != m || n != s.Splats {
				t.Errorf("tile %s: the SPZ payload differs between the layouts, or holds %d and %d splats of %d", name, n, m, s.Splats)
			}
		}
	}
	if kinds["mixed"] != 2 || kinds["mesh"] < 2 || kinds["splats"] < 5 || kinds["nothing"] == 0 {
		t.Errorf("tiles by kind %v: want two with a mesh and splats, and some of each other kind", kinds)
	}
}

// A tile over the size limit is named, in the single layout as a tile.
func TestBakeCellSingleTooLarge(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	_, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{MaxTileBytes: 100})
	if err == nil || !strings.Contains(err.Error(), "bake cell: tile 8/") || !strings.Contains(err.Error(), "over the 100 byte limit") {
		t.Errorf("error %v", err)
	}
}

// The overview of a single dataset is tiles of its one tileset: splats
// alone under the root node, the SPZ payload a split dataset's overview
// tile holds.
func TestBuildOverviewLayouts(t *testing.T) {
	squares := overviewCity()
	run := func(layout Layout) map[Tile]TileResult {
		out := map[Tile]TileResult{}
		err := BuildOverview(context.Background(), slices.Collect(maps.Keys(squares)),
			func(c Tile) ([]Square, error) { return squares[c], nil },
			func(r TileResult) error { out[r.Tile] = r; return nil },
			OverviewOptions{Layout: layout, Generator: "test", Copyright: "© test", Workers: 2})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	single, unnamed, split := run(Single), run(""), run(Split)
	if !reflect.DeepEqual(single, unnamed) {
		t.Error("an overview with the layout named single differs from one with none named")
	}
	if len(single) == 0 || len(single) != len(split) {
		t.Fatalf("%d single tiles, %d split", len(single), len(split))
	}
	scaled := 0
	for tile, s := range single {
		p := split[tile]
		if s.GLB == nil || s.SplatGLB != nil || s.MeshGLB != nil || p.GLB != nil || s.Splats != p.Splats || s.Buildings != 0 || s.Leaf {
			t.Fatalf("tile %s: single %+v, split %+v", tileName(tile), s.ManifestTile(), p.ManifestTile())
		}
		got, n := splatPart(t, s.GLB)
		want, _ := splatPart(t, p.SplatGLB)
		if !bytes.Equal(got, want) || n != s.Splats {
			t.Errorf("tile %s: the SPZ payload differs between the layouts", tileName(tile))
		}
		doc, _ := parseGLB(t, s.GLB)
		root := doc.Nodes[0]
		if len(doc.Nodes) != 2 || root.Name != "ecef" || !slices.Equal(root.Children, []int{1}) || !slices.Equal(doc.ExtensionsRequired, bake.SplatTileExtensions()) {
			t.Fatalf("tile %s: %d nodes under %+v, extensionsRequired %v", tileName(tile), len(doc.Nodes), root, doc.ExtensionsRequired)
		}
		// A scale is a matrix on the splats node, the one a split tile's
		// node multiplies its place by.
		node, was := doc.Nodes[1], readSplitScale(t, p.SplatGLB)
		if node.Scale != nil || node.Translation != nil || (was == 1) != (node.Matrix == nil) || was != 1 && (len(node.Matrix) != 16 || node.Matrix[0] != was || node.Matrix[5] != was || node.Matrix[10] != was || node.Matrix[15] != 1) {
			t.Errorf("tile %s: splats node %+v, want a matrix for the split tile's scale of %v, or none for 1", tileName(tile), node, was)
		}
		if was != 1 {
			scaled++
		}
	}
	if scaled == 0 {
		t.Error("no overview tile carries a scale")
	}
	if err := BuildOverview(context.Background(), nil, nil, nil, OverviewOptions{Layout: "both"}); err == nil {
		t.Error("layout \"both\": no error")
	}
}

// readSplitScale is the uniform scale in a split dataset's splat glb's one
// node's matrix.
func readSplitScale(t *testing.T, glb []byte) float64 {
	t.Helper()
	doc, _ := parseGLB(t, glb)
	m := doc.Nodes[0].Matrix
	if len(m) != 16 {
		t.Fatalf("node %+v", doc.Nodes[0])
	}
	return roundScale(m[0]*m[0] + m[1]*m[1] + m[2]*m[2])
}

// roundScale is the power of two whose square is nearest sq.
func roundScale(sq float64) float64 {
	s := 1.0
	for s*s*2 < sq {
		s *= 2
	}
	return s
}

// singleManifest is testManifest's cell as a single dataset records it:
// each tile's one glb, the size of its two.
func singleManifest(leaves ...Tile) Manifest {
	m := testManifest(leaves...)
	m.Layout = Single
	for i, mt := range m.Tiles {
		m.Tiles[i].Bytes, m.Tiles[i].MeshBytes, m.Tiles[i].SplatBytes = mt.MeshBytes+mt.SplatBytes, 0, 0
	}
	return m
}

const wantSingleTileset = `{
  "asset": {
    "version": "1.1",
    "copyright": "© test contributors",
    "generator": "worldtiles test"
  },
  "extensionsUsed": [
    "3DTILES_content_gltf"
  ],
  "extensions": {
    "3DTILES_content_gltf": {
      "extensionsUsed": [
        "KHR_mesh_quantization",
        "KHR_gaussian_splatting",
        "KHR_gaussian_splatting_compression_spz_2",
        "EXT_mesh_features",
        "EXT_structural_metadata"
      ],
      "extensionsRequired": [
        "KHR_mesh_quantization",
        "KHR_gaussian_splatting",
        "KHR_gaussian_splatting_compression_spz_2"
      ]
    }
  },
  "geometricError": 409600,
  "root": {
    "boundingVolume": {
      "region": [
        -3.141592653589793,
        -1.5707963267948966,
        3.141592653589793,
        1.5707963267948966,
        -500,
        9000
      ]
    },
    "geometricError": 409600,
    "refine": "REPLACE",
    "content": {
      "uri": "content/{level}/{x}/{y}.glb"
    },
    "implicitTiling": {
      "subdivisionScheme": "QUADTREE",
      "subtreeLevels": 8,
      "availableLevels": 16,
      "subtrees": {
        "uri": "subtrees/{level}/{x}/{y}.subtree"
      }
    }
  }
}
`

// A single dataset is one tileset.json and one tree of subtrees, in the
// dataset's directory, with no meshes/ or splats/: a tile has content where
// it has a glb, the overview's tiles among them, and is available with no
// content where it has buildings and nothing to draw. Writing it again
// changes nothing, and a subtree no cell needs any more is removed.
func TestWriteTilesetSingle(t *testing.T) {
	deep := TileAt(15, 41.0534, -73.5387)
	early := deep.Ancestor(13)
	early.X ^= 1
	m := singleManifest(deep, early)
	// The level-14 tile's buildings could not be drawn.
	bare := deep.Ancestor(14)
	for i, mt := range m.Tiles {
		if mt.Tile() == bare {
			m.Tiles[i].Bytes, m.Tiles[i].Splats = 0, 0
		}
	}
	other := singleManifest(TileAt(14, 51.5074, -0.1278))
	overview := overviewOf(m.Cell, other.Cell)
	meta := TilesetMeta{Copyright: "© test contributors", Generator: "worldtiles test"}
	dir := t.TempDir()
	for _, w := range []Manifest{m, other} {
		if err := WriteManifest(dir, w); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := ReadManifests(dir)
	if err != nil || len(ms) != 2 || ms[0].Layout != Single || !reflect.DeepEqual(ms[0], m) {
		t.Fatalf("manifests %+v, err %v", ms, err)
	}
	if !bytes.Contains(readFile(t, ManifestPath(dir, m.Cell)), []byte("\n  \"layout\": \"single\",\n")) {
		t.Error("the manifest does not name its layout")
	}
	if err := WriteTileset(dir, Single, ms, overview, meta); err != nil {
		t.Fatal(err)
	}
	if got := string(readFile(t, filepath.Join(dir, "tileset.json"))); got != wantSingleTileset {
		t.Errorf("tileset.json:\n%s\nwant:\n%s", got, wantSingleTileset)
	}
	files := snapshot(t, dir)
	var got []string
	for name := range files {
		if !strings.HasPrefix(name, "state/") {
			got = append(got, name)
		}
		if strings.HasPrefix(name, "meshes/") || strings.HasPrefix(name, "splats/") {
			t.Errorf("a single dataset has %s", name)
		}
	}
	slices.Sort(got)
	want := []string{SubtreePath(Tiles, Tile{}), SubtreePath(Tiles, m.Cell), SubtreePath(Tiles, other.Cell), "tileset.json"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}

	tiles, content := readTree(t, dir, Tiles)
	wantTiles, wantContent := map[Tile]bool{}, map[Tile]bool{}
	for _, w := range ms {
		for _, mt := range w.Tiles {
			for level := range mt.Level + 1 {
				wantTiles[mt.Tile().Ancestor(level)] = true
			}
			if mt.Bytes > 0 {
				wantContent[mt.Tile()] = true
			}
		}
	}
	for _, ot := range overview {
		wantContent[ot.Tile()] = true
	}
	if !slices.Equal(names(tiles), names(wantTiles)) || !slices.Equal(names(content), names(wantContent)) {
		t.Errorf("available %v\nwant %v\ncontent %v\nwant %v", names(tiles), names(wantTiles), names(content), names(wantContent))
	}
	if content[bare] || !tiles[bare] || !content[deep] || !content[early] || !content[m.Cell.Ancestor(4)] || !content[Tile{}] {
		t.Errorf("content %v: want the tile with nothing to draw available with no content, between its parent and its child", names(content))
	}

	// Again, in the other order: the same bytes.
	reversed := slices.Clone(overview)
	slices.Reverse(reversed)
	if err := WriteTileset(dir, Single, []Manifest{ms[1], ms[0]}, reversed, meta); err != nil {
		t.Fatal(err)
	}
	if again := snapshot(t, dir); !reflect.DeepEqual(again, files) {
		t.Error("writing the tileset again changed a file")
	}
	// Without the second cell its subtree goes.
	if err := WriteTileset(dir, Single, ms[:1], overviewOf(m.Cell), meta); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(SubtreePath(Tiles, other.Cell)))); !os.IsNotExist(err) {
		t.Errorf("the subtree of a cell that is gone stays: %v", err)
	}
}

// A dataset has one layout: WriteTileset refuses a manifest of the other,
// and a layout that is not one, and writes nothing.
func TestWriteTilesetRefusesAnotherLayout(t *testing.T) {
	c := TileAt(15, 41.0534, -73.5387)
	unnamed := testManifest(c)
	unnamed.Layout = ""
	for _, tc := range []struct {
		name   string
		layout Layout
		m      Manifest
	}{
		{"a single manifest in a split dataset", Split, singleManifest(c)},
		{"a split manifest in a single dataset", Single, testManifest(c)},
		{"a split manifest with the zero layout, which is single, in a single dataset", Single, unnamed},
		{"a split manifest in a dataset with the zero layout, which is single", "", testManifest(c)},
		{"an unknown layout", "both", testManifest(c)},
	} {
		dir := t.TempDir()
		err := WriteTileset(dir, tc.layout, []Manifest{tc.m}, nil, TilesetMeta{})
		if err == nil || !strings.HasPrefix(err.Error(), "worldtiles: write tileset: ") {
			t.Errorf("%s: error %v", tc.name, err)
		}
		if files := snapshot(t, dir); len(files) != 0 {
			t.Errorf("%s: wrote %v", tc.name, slices.Sorted(maps.Keys(files)))
		}
	}
	// A manifest file written before there was a choice names no layout and
	// is a split dataset's. Only the reader says so.
	dir := t.TempDir()
	if err := WriteManifest(dir, testManifest(c)); err != nil {
		t.Fatal(err)
	}
	path := ManifestPath(dir, testManifest(c).Cell)
	old := strings.Replace(string(readFile(t, path)), "  \"layout\": \"split\",\n", "", 1)
	if strings.Contains(old, "layout") {
		t.Fatalf("the manifest still names a layout:\n%s", old)
	}
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	ms, err := ReadManifests(dir)
	if err != nil || len(ms) != 1 || ms[0].Layout != Split {
		t.Fatalf("a manifest file with no layout reads back as %+v (%v), want split", ms, err)
	}
	if err := WriteTileset(dir, Split, ms, nil, TilesetMeta{}); err != nil {
		t.Errorf("a manifest file with no layout in a split dataset: %v", err)
	}
	// A zero Layout handed in is the default, Single, in every call.
	zero := singleManifest(c)
	zero.Layout = ""
	dir = t.TempDir()
	if err := WriteManifest(dir, zero); err != nil {
		t.Fatalf("a single manifest with the zero layout: %v", err)
	}
	if ms, err := ReadManifests(dir); err != nil || len(ms) != 1 || ms[0].Layout != Single {
		t.Errorf("the zero layout reads back as %+v (%v), want single", ms, err)
	}
	if err := WriteTileset(dir, "", []Manifest{zero}, nil, TilesetMeta{}); err != nil {
		t.Errorf("the zero layout for the dataset and its manifest: %v", err)
	}
	bad := testManifest(c)
	bad.Layout = "both"
	if err := WriteManifest(dir, bad); err == nil {
		t.Error("a manifest of an unknown layout is written")
	}
}

// A manifest's tiles are checked by its layout.
func TestManifestCheckSingle(t *testing.T) {
	c := TileAt(15, 41.0534, -73.5387)
	at := func(level int, f func(mt *ManifestTile)) Manifest {
		m := singleManifest(c)
		f(&m.Tiles[level-BakeLevel])
		return m
	}
	for _, tc := range []struct {
		name string
		m    Manifest
	}{
		{"the size of a mesh glb", at(13, func(mt *ManifestTile) { mt.MeshBytes = 10 })},
		{"the size of a splat glb", at(9, func(mt *ManifestTile) { mt.SplatBytes = 10 })},
		{"splats in no glb", at(9, func(mt *ManifestTile) { mt.Bytes = 0 })},
		{"a glb of no splats at level 9", at(9, func(mt *ManifestTile) { mt.Splats = 0 })},
		{"splats at level 15", at(15, func(mt *ManifestTile) { mt.Splats = 1 })},
		{"a leaf with splats", at(14, func(mt *ManifestTile) { mt.Leaf = true })},
		{"a leaf at level 11", at(11, func(mt *ManifestTile) { mt.Leaf, mt.Splats = true, 0 })},
		{"a level-15 tile that is not a leaf", at(15, func(mt *ManifestTile) { mt.Leaf = false })},
		{"a negative size", at(13, func(mt *ManifestTile) { mt.Bytes = -1 })},
		{"a tile below a leaf", at(13, func(mt *ManifestTile) { mt.Leaf, mt.Splats = true, 0 })},
	} {
		if err := WriteManifest(t.TempDir(), tc.m); err == nil || !strings.HasPrefix(err.Error(), "worldtiles: write manifest: ") {
			t.Errorf("%s: error %v", tc.name, err)
		}
	}
	split := testManifest(c)
	split.Tiles[5].Bytes = 10
	if err := WriteManifest(t.TempDir(), split); err == nil {
		t.Error("a split manifest with the size of a single tile's glb is written")
	}
	// What a bake writes: a mesh alone from level 12, and a tile with
	// buildings and nothing to draw at any level.
	for _, m := range []Manifest{
		singleManifest(c), singleManifest(c.Ancestor(12)),
		at(13, func(mt *ManifestTile) { mt.Splats = 0 }),
		at(10, func(mt *ManifestTile) { mt.Bytes, mt.Splats = 0, 0 }),
		at(14, func(mt *ManifestTile) { mt.Bytes, mt.Splats = 0, 0 }),
	} {
		if err := WriteManifest(t.TempDir(), m); err != nil {
			t.Errorf("a bake's manifest is refused: %v", err)
		}
	}
}

// The overview's record names the layout its tiles were built in; one that
// names none is a split dataset's.
func TestOverviewFileLayout(t *testing.T) {
	dir := t.TempDir()
	tiles := []OverviewTile{{Level: 4, X: 4, Y: 11, Bytes: 900, Splats: 7}}
	if err := WriteOverview(dir, Single, tiles); err != nil {
		t.Fatal(err)
	}
	if data := string(readFile(t, OverviewPath(dir))); !strings.HasPrefix(data, "{\n  \"layout\": \"single\",\n  \"tiles\": [") {
		t.Errorf("overview.json:\n%s", data)
	}
	if got, layout, ok, err := ReadOverview(dir); err != nil || !ok || layout != Single || !slices.Equal(got, tiles) {
		t.Errorf("read back %v, %q, %v, %v", got, layout, ok, err)
	}
	if err := WriteOverview(dir, "both", tiles); err == nil {
		t.Error("layout \"both\": no error")
	}
	// The zero layout is the default, Single.
	if err := WriteOverview(dir, "", tiles); err != nil {
		t.Fatal(err)
	}
	if _, layout, ok, err := ReadOverview(dir); err != nil || !ok || layout != Single {
		t.Errorf("the zero layout reads back as %q, %v, %v; want single", layout, ok, err)
	}
	if err := os.WriteFile(OverviewPath(dir), []byte(`{"tiles": []}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, layout, ok, err := ReadOverview(dir); err != nil || !ok || layout != Split {
		t.Errorf("a record with no layout: %q, %v, %v; want split", layout, ok, err)
	}
}
