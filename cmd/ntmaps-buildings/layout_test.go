package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// singleArgs are bakeArgs with no -layout: a new dataset is single.
func singleArgs(extract, out string, extra ...string) []string {
	return append([]string{"-extract", extract, "-out", out, "-release", release, "-bounds", fixtureBox, "-workers", "2"}, extra...)
}

// glbShape is the glTF JSON of a tile's glb, as far as the layout tests
// read it.
type glbShape struct {
	ExtensionsUsed     []string
	ExtensionsRequired []string
	Scenes             []struct{ Nodes []int }
	Nodes              []struct {
		Name                       string
		Children                   []int
		Mesh                       *int
		Matrix, Translation, Scale []float64
	}
	Meshes []struct {
		Primitives []struct {
			Attributes map[string]int
			Extensions struct {
				Gaussian *struct {
					Extensions struct {
						SPZ struct{ BufferView int } `json:"KHR_gaussian_splatting_compression_spz_2"`
					}
				} `json:"KHR_gaussian_splatting"`
			}
		}
	}
	BufferViews []struct{ ByteOffset, ByteLength, ByteStride int }
	Accessors   []struct {
		BufferView *int
		Count      int
	}
}

// glbParts reads a glb: its shape, the bytes of its mesh (the vertices and
// the indices, nil with none) and its SPZ payload (nil with none).
func glbParts(t *testing.T, glb []byte) (shape glbShape, mesh, spz []byte) {
	t.Helper()
	doc := glbJSON(t, glb)
	if err := json.Unmarshal(doc, &shape); err != nil {
		t.Fatal(err)
	}
	bin := glb[20+len(doc)+8:]
	if string(glb[20+len(doc)+4:20+len(doc)+8]) != "BIN\x00" || int(binary.LittleEndian.Uint32(glb[20+len(doc):])) != len(bin) {
		t.Fatal("the glb's second chunk is not its BIN chunk")
	}
	view := func(i int) []byte {
		v := shape.BufferViews[i]
		return bin[v.ByteOffset : v.ByteOffset+v.ByteLength]
	}
	for _, m := range shape.Meshes {
		p := m.Primitives[0]
		if g := p.Extensions.Gaussian; g != nil {
			spz = view(g.Extensions.SPZ.BufferView)
			continue
		}
		// The vertices' view, and the indices' after it.
		at := *shape.Accessors[p.Attributes["POSITION"]].BufferView
		mesh = slices.Concat(view(at), view(at+1))
	}
	return shape, mesh, spz
}

// singleUploadLine is the report's line for what is uploaded of a single
// dataset: tileset.json, the glbs and the subtrees in out.
func singleUploadLine(t *testing.T, out string, buildings int) string {
	t.Helper()
	n, bytes, glbs, trees := 0, 0, 0, 0
	for name, data := range files(t, out, "") {
		switch {
		case strings.HasPrefix(name, "state/"):
			continue
		case strings.HasPrefix(name, "content/") && strings.HasSuffix(name, ".glb"):
			glbs++
		case strings.HasPrefix(name, "subtrees/") && strings.HasSuffix(name, ".subtree"):
			trees++
		case name != "tileset.json":
			t.Fatalf("%s is neither state nor something to upload", name)
		}
		n++
		bytes += len(data)
	}
	per := ""
	if buildings > 0 {
		per = fmt.Sprintf(", %d bytes per building", bytes/buildings)
	}
	return fmt.Sprintf("\nupload      %d files, %d bytes%s: tileset.json, content/ and subtrees/ (1 tileset.json, %d glbs, %d subtrees)\n", n, bytes, per, glbs, trees)
}

// With no -layout a new dataset is single: one tileset.json, one content
// tree and one subtree tree in the dataset's directory, and no meshes/ or
// splats/. A tile's one glb holds what the split dataset's two hold for it,
// the mesh and the SPZ payload byte for byte; a tile has content in the
// subtrees where it has a glb. The layout is in the manifest and in the
// overview's record. A rerun changes nothing, -force removes what an
// earlier bake left, and -tileset-only puts tileset.json and the subtrees
// back.
func TestSingleLayout(t *testing.T) {
	extract, out := crowdedExtract(t), t.TempDir()
	stdout, _ := mustBake(t, singleArgs(extract, out)...)
	ms := manifests(t, out)
	if len(ms) != 1 || ms[0].Layout != worldtiles.Single || len(ms[0].Tiles) != 8 || ms[0].Report.Buildings != 64 {
		t.Fatalf("manifests %+v, want one of the single layout with eight tiles", ms)
	}
	m := ms[0]
	if _, layout, ok, err := worldtiles.ReadOverview(out); err != nil || !ok || layout != worldtiles.Single {
		t.Fatalf("the overview's record: layout %q, present %v, err %v", layout, ok, err)
	}

	// The same buildings as a split dataset, to compare with.
	other := t.TempDir()
	mustBake(t, bakeArgs(extract, other)...)
	split := files(t, other, "")
	splitTiles := manifests(t, other)[0].Tiles

	var wantFiles []string
	available, withContent := map[worldtiles.Tile]bool{}, map[worldtiles.Tile]bool{}
	for i, mt := range m.Tiles {
		level := worldtiles.MinContentLevel + i
		was := splitTiles[i]
		if mt.Tile() != fixtureDeep.Ancestor(level) || mt.Bytes == 0 || mt.MeshBytes != 0 || mt.SplatBytes != 0 ||
			mt.Buildings != was.Buildings || mt.Splats != was.Splats || mt.Leaf != was.Leaf {
			t.Errorf("level %d: %+v; want one glb, and the split dataset's counts %+v", level, mt, was)
		}
		wantFiles = append(wantFiles, worldtiles.ContentPath(worldtiles.Tiles, mt.Tile()))
		available[mt.Tile()], withContent[mt.Tile()] = true, true
	}
	for _, tile := range fixtureOverview() {
		wantFiles = append(wantFiles, worldtiles.ContentPath(worldtiles.Tiles, tile))
	}
	wantFiles = append(wantFiles, "subtrees/0/0/0.subtree", "subtrees/8/75/186.subtree", "tileset.json",
		"state/cells/8-75-186.json", "state/overview.json", "state/overview/8-75-186.squares.gz")
	slices.Sort(wantFiles)
	before := files(t, out, "")
	if got := slices.Sorted(maps.Keys(before)); !slices.Equal(got, wantFiles) {
		t.Fatalf("files\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantFiles, "\n"))
	}
	for _, dir := range []string{"meshes", "splats", ".tmp"} {
		if exists(filepath.Join(out, dir)) {
			t.Errorf("a single dataset has %s/", dir)
		}
	}

	// tileset.json: one implicit quadtree, refined by replacement, that
	// names the release and declares every extension a glb may need.
	var ts struct {
		Asset          struct{ Version, Copyright, Generator string }
		ExtensionsUsed []string
		Extensions     struct {
			GLTF struct{ ExtensionsUsed, ExtensionsRequired []string } `json:"3DTILES_content_gltf"`
		}
		Root struct {
			Refine         string
			Content        struct{ URI string }
			Children       []json.RawMessage
			ImplicitTiling struct {
				SubdivisionScheme              string
				SubtreeLevels, AvailableLevels int
				Subtrees                       struct{ URI string }
			}
		}
	}
	if err := json.Unmarshal(before["tileset.json"], &ts); err != nil {
		t.Fatal(err)
	}
	all := []string{"KHR_mesh_quantization", "KHR_gaussian_splatting", "KHR_gaussian_splatting_compression_spz_2"}
	features := []string{"EXT_mesh_features", "EXT_structural_metadata"}
	if ts.Asset.Version != "1.1" || ts.Asset.Copyright != defaultAttribution || ts.Asset.Generator != generator ||
		!slices.Equal(ts.ExtensionsUsed, []string{"3DTILES_content_gltf"}) || !slices.Equal(ts.Extensions.GLTF.ExtensionsUsed, slices.Concat(all, features)) || !slices.Equal(ts.Extensions.GLTF.ExtensionsRequired, all) ||
		ts.Root.Refine != "REPLACE" || ts.Root.Children != nil || ts.Root.Content.URI != "content/{level}/{x}/{y}.glb" ||
		ts.Root.ImplicitTiling.SubdivisionScheme != "QUADTREE" || ts.Root.ImplicitTiling.SubtreeLevels != 8 || ts.Root.ImplicitTiling.AvailableLevels != 16 ||
		ts.Root.ImplicitTiling.Subtrees.URI != "subtrees/{level}/{x}/{y}.subtree" {
		t.Errorf("tileset.json: %s", before["tileset.json"])
	}

	// The subtrees: a tile has content where it has a glb.
	if got, want := before["subtrees/8/75/186.subtree"], worldtiles.EncodeSubtree(fixtureCell, available, withContent); !bytes.Equal(got, want) {
		t.Error("the cell's subtree does not mark as content the tiles with a glb, and those alone")
	}
	overview := tileSet(fixtureOverview()...)
	if got, want := before["subtrees/0/0/0.subtree"], worldtiles.EncodeSubtree(worldtiles.Tile{}, tileSet(append(fixtureOverview(), fixtureCell)...), overview); !bytes.Equal(got, want) {
		t.Error("the root subtree does not mark the overview's tiles as content and the cell as a child subtree")
	}

	// The glbs: splats alone to level 12, the big building's mesh beside
	// the others' splats at 13 and 14, a mesh alone at 15; each part the
	// bytes of the split dataset's glb for the tile.
	for name, glb := range before {
		if !strings.HasSuffix(name, ".glb") {
			continue
		}
		var level int
		if _, err := fmt.Sscanf(name, "content/%d/", &level); err != nil {
			t.Fatal(err)
		}
		if gen, credit := glbAsset(t, glb); gen != glbGenerator || credit != defaultAttribution {
			t.Errorf("%s: generator %q, copyright %q", name, gen, credit)
		}
		shape, mesh, spz := glbParts(t, glb)
		root := shape.Nodes[shape.Scenes[0].Nodes[0]]
		var nodes []string
		for _, c := range root.Children {
			if n := shape.Nodes[c]; n.Scale != nil && n.Name == "splats" || n.Mesh == nil {
				t.Errorf("%s: node %+v", name, n)
			}
			nodes = append(nodes, shape.Nodes[c].Name)
		}
		wantNodes, used, required := []string{"tile", "splats"}, slices.Concat(all[:1], features, all[1:]), all[:1]
		switch {
		case level < 13:
			wantNodes, used, required = wantNodes[1:], all[1:], all[1:]
		case level == worldtiles.LeafLevel:
			wantNodes, used = wantNodes[:1], slices.Concat(all[:1], features)
		}
		if root.Name != "ecef" || len(root.Matrix) != 16 || !slices.Equal(nodes, wantNodes) || !slices.Equal(shape.ExtensionsUsed, used) || !slices.Equal(shape.ExtensionsRequired, required) {
			t.Errorf("%s: root %q over %v, extensionsUsed %v, extensionsRequired %v; want ecef over %v, %v, %v", name, root.Name, nodes, shape.ExtensionsUsed, shape.ExtensionsRequired, wantNodes, used, required)
		}
		meshGLB, splatGLB := split["meshes/"+name], split["splats/"+name]
		if (mesh != nil) != (meshGLB != nil) || (spz != nil) != (splatGLB != nil) {
			t.Errorf("%s: a mesh %v and splats %v; the split dataset has a mesh %v and splats %v", name, mesh != nil, spz != nil, meshGLB != nil, splatGLB != nil)
			continue
		}
		if meshGLB != nil {
			if _, want, _ := glbParts(t, meshGLB); !bytes.Equal(mesh, want) {
				t.Errorf("%s: the mesh's bytes differ from the split dataset's", name)
			}
			if spz == nil && !bytes.Equal(glb, meshGLB) {
				t.Errorf("%s: a tile of a mesh alone differs from the split dataset's mesh glb", name)
			}
		}
		if splatGLB != nil {
			if _, _, want := glbParts(t, splatGLB); !bytes.Equal(spz, want) {
				t.Errorf("%s: the SPZ payload differs from the split dataset's", name)
			}
		}
	}

	wantContains(t, "report", stdout, "\ngenerator   "+generator+"\n", "1 baked", "64 buildings in 8 tiles",
		"\noverview    8 tiles, ",
		"\nleaves      0 at level 12, 0 at level 13, 0 at level 14, 1 at level 15\n",
		"\nL4          1 tile, ", "\nL12         1 tile, ", fmt.Sprintf("\nL13         1 tile, %d bytes, %d splats\n", m.Tiles[5].Bytes, m.Tiles[5].Splats),
		fmt.Sprintf("\nL15         1 tile, %d bytes, 0 splats\n", m.Tiles[7].Bytes), "\nall         16 tiles, ",
		fmt.Sprintf("\nlargest     15/%d/%d, %d bytes\n", fixtureDeep.X, fixtureDeep.Y, m.Tiles[7].Bytes),
		"\ndataset     1 cells, 64 buildings; 16 tiles, ", singleUploadLine(t, out, 64))
	if strings.Contains(stdout, "meshes") || strings.Contains(stdout, "splats L") {
		t.Errorf("the report of a single dataset names the tilesets of a split one:\n%s", stdout)
	}

	// A rerun skips the cell and leaves every file as it is, with -layout
	// named or not.
	for _, extra := range [][]string{nil, {"-layout", "single"}} {
		stdout, _ = mustBake(t, singleArgs(extract, out, extra...)...)
		wantContains(t, "second report", stdout, "0 baked", "1 skipped", "(kept: no cell was baked)", singleUploadLine(t, out, 64))
		if !reflect.DeepEqual(files(t, out, ""), before) {
			t.Errorf("the rerun with %v changed the dataset's files", extra)
		}
	}

	// -force removes what is no longer baked: here a glb the cell owns and
	// an overview glb that no bake wrote.
	stale := []string{
		worldtiles.ContentPath(worldtiles.Tiles, worldtiles.Tile{Level: 15, X: fixtureDeep.X ^ 1, Y: fixtureDeep.Y}),
		worldtiles.ContentPath(worldtiles.Tiles, worldtiles.Tile{Level: 5, X: fixtureCell.X>>3 ^ 1, Y: fixtureCell.Y >> 3}),
	}
	for _, name := range stale {
		writeFile(t, filepath.Join(out, filepath.FromSlash(name)), []byte("stale"))
	}
	mustBake(t, singleArgs(extract, out, "-force")...)
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("-force did not put the dataset back as it was, without the stale glbs")
	}
	// Over the fixture alone the crowd's tiles go, and the dataset is what
	// the fixture bakes on its own.
	mustBake(t, singleArgs(extractDir(t), out, "-force")...)
	plain := t.TempDir()
	mustBake(t, singleArgs(extractDir(t), plain)...)
	if got, want := files(t, out, ""), files(t, plain, ""); !reflect.DeepEqual(got, want) {
		t.Errorf("after -force over other data: files %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	if exists(filepath.Join(out, filepath.FromSlash(worldtiles.ContentPath(worldtiles.Tiles, fixtureDeep)))) {
		t.Error("the crowd's level-15 glb is still there")
	}
	mustBake(t, singleArgs(extract, out, "-force")...)
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("baking the crowd again did not put the dataset back")
	}

	// -tileset-only rebuilds tileset.json, the subtrees and the overview.
	for name := range before {
		if name == "tileset.json" || strings.HasSuffix(name, ".subtree") || name == "state/overview.json" {
			if err := os.Remove(filepath.Join(out, filepath.FromSlash(name))); err != nil {
				t.Fatal(err)
			}
		}
	}
	stdout, _ = mustBake(t, "-out", out, "-release", release, "-tileset-only")
	wantContains(t, "report", stdout, "tileset     tileset.json and the subtrees rewritten from 1 manifests\n", "\noverview    8 tiles, ",
		"\ndataset     1 cells, 64 buildings; 16 tiles, ", singleUploadLine(t, out, 64))
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("-tileset-only did not put the tileset back as it was")
	}
}

// A dataset keeps the layout it was first baked in: a run that names none
// keeps it, and a run that names the other is refused, before it writes
// anything, with -force and -tileset-only too.
func TestLayoutRecorded(t *testing.T) {
	extract := crowdedExtract(t)
	for _, c := range []struct {
		first []string
		is    worldtiles.Layout
		other string
	}{
		{nil, worldtiles.Single, "split"},
		{[]string{"-layout", "single"}, worldtiles.Single, "split"},
		{[]string{"-layout", "split"}, worldtiles.Split, "single"},
	} {
		t.Run(fmt.Sprint(c.first, " then ", c.other), func(t *testing.T) {
			out := t.TempDir()
			mustBake(t, singleArgs(extract, out, c.first...)...)
			before := files(t, out, "")
			if ms := manifests(t, out); len(ms) != 1 || ms[0].Layout != c.is || !bytes.Contains(before["state/cells/8-75-186.json"], []byte(`"layout": "`+string(c.is)+`"`)) ||
				!bytes.Contains(before["state/overview.json"], []byte(`"layout": "`+string(c.is)+`"`)) {
				t.Fatalf("the manifest and the overview's record do not name the %s layout", c.is)
			}
			if split := exists(filepath.Join(out, "meshes")) && exists(filepath.Join(out, "splats")); split != (c.is == worldtiles.Split) || exists(filepath.Join(out, "content")) == split {
				t.Fatalf("the dataset's directories are not those of the %s layout: %v", c.is, slices.Sorted(maps.Keys(before)))
			}
			for name, args := range map[string][]string{
				"a bake":        singleArgs(extract, out, "-layout", c.other),
				"-force":        singleArgs(extract, out, "-layout", c.other, "-force"),
				"-tileset-only": {"-out", out, "-release", release, "-tileset-only", "-layout", c.other},
			} {
				code, stdout, stderr := cli(context.Background(), args...)
				if code != 1 {
					t.Fatalf("%s with -layout %s: exit %d\n%s%s", name, c.other, code, stdout, stderr)
				}
				wantContains(t, "stderr", stderr, out, "of the "+string(c.is)+" layout", "-layout "+c.other, "omit -layout", "new -out")
				if !reflect.DeepEqual(files(t, out, ""), before) {
					t.Errorf("%s with -layout %s changed the dataset", name, c.other)
				}
			}
			// With none named, and with its own, the dataset goes on as it is.
			for _, args := range [][]string{
				singleArgs(extract, out),
				singleArgs(extract, out, "-layout", string(c.is)),
				{"-out", out, "-release", release, "-tileset-only"},
				singleArgs(extract, out, "-force"),
			} {
				mustBake(t, args...)
				if !reflect.DeepEqual(files(t, out, ""), before) {
					t.Errorf("%v changed the %s dataset", args[len(args)-1], c.is)
				}
			}
		})
	}

	out := t.TempDir()
	code, _, stderr := cli(context.Background(), singleArgs(extract, out, "-layout", "both")...)
	if code != 2 || !strings.Contains(stderr, `-layout "both"`) || len(files(t, out, "")) != 0 {
		t.Errorf("-layout both: exit %d, stderr %q", code, stderr)
	}
}

// A dataset baked before there was a choice names no layout and is split:
// a run that names none keeps it so, and a run for the single layout is
// refused.
func TestLayoutOfEarlierDataset(t *testing.T) {
	extract, out := crowdedExtract(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	for _, name := range []string{"state/cells/8-75-186.json", "state/overview.json"} {
		path := filepath.Join(out, filepath.FromSlash(name))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stripped := bytes.Replace(data, []byte("  \"layout\": \"split\",\n"), nil, 1)
		if bytes.Equal(stripped, data) {
			t.Fatalf("%s names no layout", name)
		}
		writeFile(t, path, stripped)
	}
	before := files(t, out, "")
	delete(before, "state/overview.json")
	stdout, _ := mustBake(t, singleArgs(extract, out)...)
	wantContains(t, "report", stdout, "0 baked", "1 skipped", "\ndataset     1 cells, 64 buildings; meshes: 3 tiles, ", uploadLine(t, out, 64))
	after := files(t, out, "")
	delete(after, "state/overview.json")
	if !reflect.DeepEqual(after, before) || exists(filepath.Join(out, "content")) || exists(filepath.Join(out, "subtrees")) {
		t.Error("a run with no -layout changed a dataset that names none")
	}
	if code, _, stderr := cli(context.Background(), singleArgs(extract, out, "-layout", "single")...); code != 1 || !strings.Contains(stderr, "of the split layout") {
		t.Errorf("-layout single over a dataset that names none: exit %d, stderr %q", code, stderr)
	}
}

// A dataset with no cells still has a layout, in its overview's record:
// what -tileset-only wrote into an empty directory is a single dataset.
func TestLayoutOfEmptyDataset(t *testing.T) {
	out := t.TempDir()
	stdout, _ := mustBake(t, "-out", out, "-release", release, "-tileset-only")
	wantContains(t, "report", stdout, "rewritten from 0 manifests", "\ndataset     0 cells, 0 buildings; 0 tiles, 0 bytes\n", singleUploadLine(t, out, 0))
	if got, want := slices.Sorted(maps.Keys(files(t, out, ""))), []string{"state/overview.json", "subtrees/0/0/0.subtree", "tileset.json"}; !slices.Equal(got, want) {
		t.Fatalf("files %v, want %v", got, want)
	}
	if code, _, stderr := cli(context.Background(), bakeArgs(crowdedExtract(t), out)...); code != 1 || !strings.Contains(stderr, "of the single layout") {
		t.Errorf("-layout split over an empty single dataset: exit %d, stderr %q", code, stderr)
	}
}

// A single dataset does not depend on how many cells are baked at once.
func TestSingleWorkersDeterministic(t *testing.T) {
	extract := crowdedExtract(t)
	writeFile(t, inRelease(extract, "c_-75_41.ndjson.gz"), gzipped(t, []byte(westRow)))
	writeFile(t, inRelease(extract, "c_-76_41.ndjson.gz"), nil)
	writeFile(t, inRelease(extract, "c_-76_40.ndjson.gz"), nil)
	var first map[string][]byte
	for _, workers := range []string{"1", "2", "8"} {
		out := t.TempDir()
		stdout, _ := mustBake(t, singleArgs(extract, out, "-bounds", "-74.6,41.04,-73.52,41.07", "-workers", workers)...)
		wantContains(t, "report", stdout, "2 baked", "65 buildings in 13 tiles")
		got := files(t, out, "")
		if first == nil {
			first = got
			continue
		}
		if !reflect.DeepEqual(got, first) {
			t.Errorf("-workers %s: the dataset differs from -workers 1's", workers)
		}
	}
	if len(first) == 0 || first["subtrees/8/74/186.subtree"] == nil {
		t.Errorf("files %v: want the western cell's subtree", slices.Sorted(maps.Keys(first)))
	}
}
