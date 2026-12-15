package main

import (
	"bytes"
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

// crowdRows are n small buildings, n0 to n<n-1>, 10 m tall and about 10 m
// on a side, ten to a row in the fixture's level-15 tile, fixtureDeep.
func crowdRows(n int) []byte {
	var b bytes.Buffer
	for i := range n {
		lon, lat := fixtureDeep.West()+0.0005+float64(i%10)*0.0003, fixtureDeep.South()+0.0005+float64(i/10)*0.0003
		fmt.Fprintf(&b, `{"id":"n%d","type":"building","building_id":null,"height":10.0,"is_underground":false,"has_parts":false,"sources":["OpenStreetMap"],"geometry":{"type":"Polygon","coordinates":[[[%.6f,%.6f],[%.6f,%.6f],[%.6f,%.6f],[%.6f,%.6f],[%.6f,%.6f]]]}}`+"\n",
			i, lon, lat, lon+0.0001, lat, lon+0.0001, lat+0.0001, lon, lat+0.0001, lon, lat)
	}
	return b.Bytes()
}

// crowdedExtract is extractDir with a crowd of 60 buildings in the
// fixture's level-15 tile: 64 buildings in one tile at every level, too
// many for a leaf above level 15. So the cell bakes eight tiles, levels 8
// to 15: splats alone at 8 to 12, the 60 m building d as a mesh beside the
// others' splats at 13 and 14, and all 64 as meshes in the leaf at 15.
func crowdedExtract(t *testing.T) string {
	t.Helper()
	dir := extractDir(t)
	writeFile(t, inRelease(dir, "c_-74_41.ndjson.gz"), gzipped(t, append(fixtureRows(t), crowdRows(60)...)))
	return dir
}

// glbJSON is a glb's glTF JSON.
func glbJSON(t *testing.T, glb []byte) []byte {
	t.Helper()
	if len(glb) < 20 || string(glb[:4]) != "glTF" || string(glb[16:20]) != "JSON" {
		t.Fatal("not a glb")
	}
	return glb[20 : 20+binary.LittleEndian.Uint32(glb[12:])]
}

// A cell with a crowd in one tile is baked down to level 15, into the two
// tilesets: meshes at the levels where a building is one, splats at the
// others, never both in a glb, and the leaf in the splat tileset with no
// content. A rerun skips it and changes nothing; a -force rebake removes
// what an earlier bake left in either tileset; -tileset-only puts the
// three tileset.json files and both tilesets' subtrees back.
func TestCrowdedBake(t *testing.T) {
	extract, out := crowdedExtract(t), t.TempDir()
	stdout, _ := mustBake(t, bakeArgs(extract, out)...)
	ms := manifests(t, out)
	if len(ms) != 1 || len(ms[0].Tiles) != 8 || ms[0].Report.Buildings != 64 || ms[0].Report.Footprints != 65 {
		t.Fatalf("manifests %+v, want one of eight tiles, 64 buildings and 65 footprints", ms)
	}
	m := ms[0]
	var wantFiles []string
	for i, mt := range m.Tiles {
		level := worldtiles.MinContentLevel + i
		mesh, splats, leaf := level >= 13, level <= worldtiles.MaxSplatLevel, level == worldtiles.LeafLevel
		if mt.Tile() != fixtureDeep.Ancestor(level) || mt.Buildings != 64 || mt.Leaf != leaf || (mt.MeshBytes > 0) != mesh || (mt.SplatBytes > 0) != splats || (mt.Splats > 0) != splats {
			t.Errorf("level %d: %+v; want 64 buildings, leaf %v, a mesh %v, splats %v", level, mt, leaf, mesh, splats)
		}
		if mesh {
			wantFiles = append(wantFiles, worldtiles.ContentPath(worldtiles.Meshes, mt.Tile()))
		}
		if splats {
			wantFiles = append(wantFiles, worldtiles.ContentPath(worldtiles.Splats, mt.Tile()))
		}
	}
	for _, tile := range fixtureOverview() {
		wantFiles = append(wantFiles, worldtiles.ContentPath(worldtiles.Splats, tile))
	}
	wantFiles = append(wantFiles, subtreesFor(fixtureCell)...)
	wantFiles = append(wantFiles, "tileset.json", "meshes/tileset.json", "splats/tileset.json",
		"state/cells/8-75-186.json", "state/overview.json", "state/overview/8-75-186.squares.gz")
	slices.Sort(wantFiles)
	before := files(t, out, "")
	if got := slices.Sorted(maps.Keys(before)); !slices.Equal(got, wantFiles) {
		t.Fatalf("files\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantFiles, "\n"))
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor(fixtureCell)) {
		t.Fatalf("subtrees %v", got)
	}

	// No glb holds the other tileset's kind, and each names the bake
	// version alone. A splat glb is one node with a matrix, the scene's
	// first, and requires both splat extensions.
	for name, glb := range content(t, out) {
		doc := glbJSON(t, glb)
		if gen, _ := glbAsset(t, glb); gen != glbGenerator {
			t.Errorf("%s: generator %q, want %q", name, gen, glbGenerator)
		}
		var shape struct {
			ExtensionsRequired []string
			Scenes             []struct{ Nodes []int }
			Nodes              []struct {
				Matrix []float64
				Mesh   *int
			}
		}
		if err := json.Unmarshal(doc, &shape); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(name, "meshes/") {
			if bytes.Contains(doc, []byte("gaussian")) || !slices.Equal(shape.ExtensionsRequired, []string{"KHR_mesh_quantization"}) {
				t.Errorf("%s: a mesh glb names splats, or requires %v", name, shape.ExtensionsRequired)
			}
			continue
		}
		if bytes.Contains(doc, []byte("KHR_mesh_quantization")) || bytes.Contains(doc, []byte(`"indices"`)) || bytes.Contains(doc, []byte(`"scale"`)) ||
			!slices.Equal(shape.ExtensionsRequired, []string{"KHR_gaussian_splatting", "KHR_gaussian_splatting_compression_spz_2"}) ||
			len(shape.Nodes) != 1 || len(shape.Nodes[0].Matrix) != 16 || shape.Nodes[0].Mesh == nil || !slices.Equal(shape.Scenes[0].Nodes, []int{0}) {
			t.Errorf("%s: a splat glb holds a mesh, or is not one node with a matrix: %s", name, doc)
		}
	}

	wantContains(t, "report", stdout, "1 baked", "64 buildings in 8 tiles",
		"\nleaves      0 at level 12, 0 at level 13, 0 at level 14, 1 at level 15\n",
		"\nmeshes L13  1 tile, ", "\nmeshes L14  1 tile, ", "\nmeshes L15  1 tile, ", "\nmeshes all  3 tiles, ",
		"\nsplats L4   1 tile, ", "\nsplats L14  1 tile, ", "\nsplats all  15 tiles, ",
		fmt.Sprintf("\nlargest     meshes 15/%d/%d, %d bytes; splats ", fixtureDeep.X, fixtureDeep.Y, m.Tiles[7].MeshBytes),
		"\nfootprints  65 meshed, 0 dropped as invalid\n",
		"\ndataset     1 cells, 64 buildings; meshes: 3 tiles, ", "; splats: 15 tiles, ", uploadLine(t, out, 64))
	if strings.Contains(stdout, "meshes L12 ") || strings.Contains(stdout, "splats L15 ") {
		t.Errorf("the report lists a level a tileset has nothing at:\n%s", stdout)
	}

	// A rerun skips the cell and leaves every file as it is.
	stdout, _ = mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "second report", stdout, "0 baked", "1 skipped", uploadLine(t, out, 64))
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the rerun changed the dataset's files")
	}

	// -force over the fixture alone: the crowd's tiles, 13 to 15 in both
	// tilesets and the level-12 splats, are stale and go; the leaf moves up
	// to level 12.
	mustBake(t, bakeArgs(extractDir(t), out, "-force")...)
	after := files(t, out, "")
	for name := range before {
		if _, kept := after[name]; kept {
			continue
		}
		if !strings.HasSuffix(name, ".glb") {
			t.Errorf("%s is gone", name)
		}
	}
	plain := t.TempDir()
	mustBake(t, bakeArgs(extractDir(t), plain)...)
	if want := files(t, plain, ""); !reflect.DeepEqual(after, want) {
		t.Errorf("after -force over other data the dataset is not what that data bakes alone: files %v, want %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(want)))
	}
	for _, gone := range []string{
		worldtiles.ContentPath(worldtiles.Meshes, fixtureDeep), worldtiles.ContentPath(worldtiles.Meshes, fixtureDeep.Ancestor(13)),
		worldtiles.ContentPath(worldtiles.Splats, fixtureDeep.Ancestor(14)), worldtiles.ContentPath(worldtiles.Splats, fixtureLeaf),
	} {
		if _, was := before[gone]; !was || exists(filepath.Join(out, filepath.FromSlash(gone))) {
			t.Errorf("%s: baked before %v, still there after -force", gone, was)
		}
	}

	// And back: the crowd's dataset again, byte for byte.
	mustBake(t, bakeArgs(extract, out, "-force")...)
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("baking the crowd again did not put the dataset back")
	}

	// -tileset-only rebuilds the three tileset.json files, both tilesets'
	// subtrees and the overview.
	for name := range before {
		if strings.HasSuffix(name, "tileset.json") || strings.HasSuffix(name, ".subtree") || name == "state/overview.json" {
			if err := os.Remove(filepath.Join(out, filepath.FromSlash(name))); err != nil {
				t.Fatal(err)
			}
		}
	}
	mustBake(t, "-out", out, "-release", release, "-tileset-only")
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("-tileset-only did not put the tilesets back as they were")
	}
}

// The dataset does not depend on how many cells are baked at once.
func TestWorkersDeterministic(t *testing.T) {
	extract := crowdedExtract(t)
	// The cell west of the fixture's, with one building, baked beside it.
	writeFile(t, inRelease(extract, "c_-75_41.ndjson.gz"), gzipped(t, []byte(westRow)))
	writeFile(t, inRelease(extract, "c_-76_41.ndjson.gz"), nil)
	writeFile(t, inRelease(extract, "c_-76_40.ndjson.gz"), nil)
	var first map[string][]byte
	for _, workers := range []string{"1", "2", "8"} {
		out := t.TempDir()
		stdout, _ := mustBake(t, bakeArgs(extract, out, "-bounds", "-74.6,41.04,-73.52,41.07", "-workers", workers)...)
		wantContains(t, "report", stdout, "2 baked", "65 buildings in 13 tiles",
			"\nleaves      1 at level 12, 0 at level 13, 0 at level 14, 1 at level 15\n")
		got := files(t, out, "")
		if first == nil {
			first = got
			continue
		}
		if !reflect.DeepEqual(got, first) {
			t.Errorf("-workers %s: the dataset differs from -workers 1's", workers)
		}
	}
}

// A glb names the bake version and not the release, so the same buildings
// in another release bake the same glbs, byte for byte; the tileset.json
// files and the manifests name the release.
func TestGeneratorNamesRelease(t *testing.T) {
	const next = "2026-12-17.0"
	extract := crowdedExtract(t)
	for _, name := range fixtureNeeds {
		data, err := os.ReadFile(inRelease(extract, name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(extract, next, name), data)
	}
	a, b := t.TempDir(), t.TempDir()
	mustBake(t, bakeArgs(extract, a)...)
	mustBake(t, "-extract", extract, "-out", b, "-release", next, "-bounds", fixtureBox, "-layout", "split")
	if got, want := content(t, b), content(t, a); len(want) == 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("the glbs of release %s differ from those of %s: %d and %d files", next, release, len(got), len(want))
	}
	for name, data := range content(t, a) {
		if gen, _ := glbAsset(t, data); gen != "ntmaps-buildings b4" || bytes.Contains(data, []byte(release)) {
			t.Errorf("%s: generator %q, or the glb names the release", name, gen)
		}
	}
	for out, rel := range map[string]string{a: release, b: next} {
		for _, name := range []string{"tileset.json", "meshes/tileset.json", "splats/tileset.json"} {
			var ts struct{ Asset struct{ Generator string } }
			if err := json.Unmarshal(files(t, out, "")[name], &ts); err != nil || ts.Asset.Generator != "ntmaps-buildings "+rel+" b4" {
				t.Errorf("release %s: %s generator %q (%v)", rel, name, ts.Asset.Generator, err)
			}
		}
		if ms := manifests(t, out); len(ms) != 1 || ms[0].Release != rel || ms[0].BakeVersion != 4 {
			t.Errorf("release %s: manifests %+v", rel, ms)
		}
	}
}
