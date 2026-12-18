package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/worldtiles"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

const (
	release = "2026-11-18.0"
	// generator is what each tileset.json names, and glbGenerator what
	// each glb does: the bake version without the release.
	generator    = "ntmaps-buildings 2026-11-18.0 b6"
	glbGenerator = "ntmaps-buildings b6"
	fixtureBox   = "-73.56,41.04,-73.52,41.07"
)

// fixtureCell is the bake cell holding the Task 4 fixture's buildings in
// Stamford. The four share one tile at every level, and four are few
// enough for a leaf: fixtureLeaf, the level-12 tile holding them, where
// all four are meshes. So the cell bakes fixtureTiles tiles, levels 8 to
// 12, with one glb each: splats at 8 to 11 and the leaf's mesh.
// fixtureDeep is the level-15 tile holding all four, the leaf once a
// crowd stands with them (crowdedExtract).
var (
	fixtureCell = worldtiles.TileAt(worldtiles.BakeLevel, 41.0534, -73.5387)
	fixtureLeaf = worldtiles.TileAt(worldtiles.MinMeshLevel, 41.05305, -73.53895)
	fixtureDeep = worldtiles.TileAt(worldtiles.LeafLevel, 41.05305, -73.53895)
)

const fixtureTiles = worldtiles.MinMeshLevel - worldtiles.MinContentLevel + 1

// fixtureSources are the sources of the fixture's four buildings
// (fixtureRows): a and d are OpenStreetMap's, b is OpenStreetMap's and
// Microsoft's, and c is Esri's.
const fixtureSources = worldtiles.OSM | worldtiles.Microsoft | worldtiles.Esri

// fixtureCredit is the credit of the fixture's dataset baked with no -credit
// and no -attribution, and of each of its tiles, which all hold the four
// buildings.
var fixtureCredit = worldtiles.CreditRule{}.Credit(fixtureSources)

// testKinds are the two tilesets.
var testKinds = []worldtiles.Kind{worldtiles.Meshes, worldtiles.Splats}

// fixtureOverviewTiles is how many overview tiles stand above the fixture's
// cell: one at each of levels 0 to 7.
const fixtureOverviewTiles = worldtiles.MinContentLevel - worldtiles.MinOverviewLevel

func cli(ctx context.Context, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(ctx, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixtureRows is the fixture extract, with building c's row naming a
// source: the shared fixture's names none, which a bake with scoped credits
// refuses, and every Overture row names one.
func fixtureRows(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "city", "worldtiles", "testdata", "extract_small.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	const none = `"id":"c","type":"building","building_id":null,"is_underground":false,"has_parts":false,"sources":null`
	if bytes.Count(raw, []byte(none)) != 1 {
		t.Fatal("the fixture's building c no longer names no source")
	}
	return bytes.Replace(raw, []byte(none), []byte(strings.TrimSuffix(none, "null")+`["Esri Community Maps"]`), 1)
}

// fixtureNeeds is the extract files the fixture's bake cell needs.
var fixtureNeeds = []string{"c_-75_40.ndjson.gz", "c_-74_40.ndjson.gz", "c_-75_41.ndjson.gz", "c_-74_41.ndjson.gz"}

// inRelease is the path of the extract file name in the extract directory's
// directory for release.
func inRelease(extract, name string) string {
	return filepath.Join(extract, release, name)
}

// emptyExtract is a new extract directory holding an empty directory for
// release.
func emptyExtract(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, release), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// extractDir is a new extract directory whose directory for release holds
// the fixture, gzipped, as the extract file of the 1° cell [-74, -73) x
// [41, 42), and the other 1° cells the fixture's bake cell needs as the two
// kinds of empty file the extract writes for a cell with no rows: zero
// bytes, and a gzip of nothing.
func extractDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, inRelease(dir, "c_-74_41.ndjson.gz"), gzipped(t, fixtureRows(t)))
	writeFile(t, inRelease(dir, "c_-75_41.ndjson.gz"), nil)
	writeFile(t, inRelease(dir, "c_-75_40.ndjson.gz"), gzipped(t, nil))
	writeFile(t, inRelease(dir, "c_-74_40.ndjson.gz"), gzipped(t, nil))
	return dir
}

func bakeArgs(extract, out string, extra ...string) []string {
	return append([]string{"-extract", extract, "-out", out, "-release", release, "-bounds", fixtureBox, "-workers", "2", "-layout", "split"}, extra...)
}

func mustBake(t *testing.T, args ...string) (stdout, stderr string) {
	t.Helper()
	code, stdout, stderr := cli(context.Background(), args...)
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	return stdout, stderr
}

func manifests(t *testing.T, out string) []worldtiles.Manifest {
	t.Helper()
	ms, err := worldtiles.ReadManifests(out)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// files maps every regular file under dir/sub to its bytes, keyed by its
// slash path relative to dir.
func files(t *testing.T, dir, sub string) map[string][]byte {
	t.Helper()
	got := map[string][]byte{}
	err := filepath.WalkDir(filepath.Join(dir, sub), func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		got[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// content maps every content file of both tilesets in out to its bytes,
// keyed by its slash path relative to out.
func content(t *testing.T, out string) map[string][]byte {
	t.Helper()
	got := map[string][]byte{}
	for _, kind := range testKinds {
		maps.Copy(got, files(t, out, filepath.Join(string(kind), "content")))
	}
	return got
}

// subtrees maps every subtree file of both tilesets in out to its bytes,
// keyed by its slash path relative to out.
func subtrees(t *testing.T, out string) map[string][]byte {
	t.Helper()
	got := map[string][]byte{}
	for _, kind := range testKinds {
		maps.Copy(got, files(t, out, filepath.Join(string(kind), "subtrees")))
	}
	return got
}

// checkTileset checks that out holds the three tileset.json files, each
// naming the generator and the dataset's credit, that of the sources its
// manifests record with no -credit: the root, which names
// the two tilesets as external tilesets, and each tileset's, an implicit
// quadtree refined by replacement that declares its glbs' extensions. It
// checks that every subtree file is a subtree and returns the subtree
// files' paths, of both tilesets, sorted.
func checkTileset(t *testing.T, out string) []string {
	t.Helper()
	type asset struct{ Version, Copyright, Generator string }
	read := func(name string, v any) {
		raw, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var sources worldtiles.Sources
	for _, m := range manifests(t, out) {
		sources |= m.Report.Sources
	}
	wantAsset := asset{"1.1", worldtiles.CreditRule{}.Credit(sources), generator}
	var root struct {
		Asset asset
		Root  struct {
			Refine   string
			Content  *struct{ URI string }
			Children []struct{ Content struct{ URI string } }
		}
	}
	read("tileset.json", &root)
	if root.Asset != wantAsset || root.Root.Refine != "ADD" || root.Root.Content != nil || len(root.Root.Children) != 2 ||
		root.Root.Children[0].Content.URI != "meshes/tileset.json" || root.Root.Children[1].Content.URI != "splats/tileset.json" {
		t.Fatalf("tileset.json: %+v", root)
	}
	for _, kind := range testKinds {
		var ts struct {
			Asset          asset
			ExtensionsUsed []string
			Extensions     struct {
				GLTF struct{ ExtensionsUsed, ExtensionsRequired []string } `json:"3DTILES_content_gltf"`
			}
			Root struct {
				Refine         string
				Content        struct{ URI string }
				ImplicitTiling struct{ SubdivisionScheme string }
			}
		}
		read(worldtiles.TilesetPath(kind), &ts)
		want := []string{"KHR_mesh_quantization"}
		used := []string{"KHR_mesh_quantization", "EXT_mesh_features", "EXT_structural_metadata"}
		if kind == worldtiles.Splats {
			want = []string{"KHR_gaussian_splatting", "KHR_gaussian_splatting_compression_spz_2"}
			used = want
		}
		if ts.Asset != wantAsset || ts.Root.Refine != "REPLACE" || ts.Root.Content.URI != "content/{level}/{x}/{y}.glb" || ts.Root.ImplicitTiling.SubdivisionScheme != "QUADTREE" ||
			!slices.Equal(ts.ExtensionsUsed, []string{"3DTILES_content_gltf"}) || !slices.Equal(ts.Extensions.GLTF.ExtensionsUsed, used) || !slices.Equal(ts.Extensions.GLTF.ExtensionsRequired, want) {
			t.Fatalf("%s: %+v", worldtiles.TilesetPath(kind), ts)
		}
	}
	var names []string
	for name, data := range subtrees(t, out) {
		if len(data) < 24 || string(data[:4]) != "subt" || binary.LittleEndian.Uint32(data[4:]) != 1 {
			t.Fatalf("%s is not a subtree", name)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// subtreesFor is the subtree files of a dataset with tiles in the cells:
// in each tileset, the root's and each cell's.
func subtreesFor(cells ...worldtiles.Tile) []string {
	var names []string
	for _, kind := range testKinds {
		names = append(names, worldtiles.SubtreePath(kind, worldtiles.Tile{}))
		for _, c := range cells {
			names = append(names, worldtiles.SubtreePath(kind, c))
		}
	}
	slices.Sort(names)
	return names
}

// glbPaths lists the glbs a manifest's tiles have, in both tilesets, with
// the size the manifest gives each.
func glbPaths(m worldtiles.Manifest) map[string]int {
	paths := map[string]int{}
	for _, mt := range m.Tiles {
		for _, kind := range testKinds {
			if n := mt.GLBBytes(kind); n > 0 {
				paths[worldtiles.ContentPath(kind, mt.Tile())] = n
			}
		}
	}
	return paths
}

// uploadLine is the report's line for what is uploaded: the three
// tileset.json files, the glbs and the subtrees in out.
func uploadLine(t *testing.T, out string, buildings int) string {
	t.Helper()
	all := files(t, out, "")
	n, bytes, glbs, trees := 0, 0, 0, 0
	for name, data := range all {
		switch {
		case strings.HasPrefix(name, "state/"):
			continue
		case strings.HasSuffix(name, ".glb"):
			glbs++
		case strings.HasSuffix(name, ".subtree"):
			trees++
		case name != "tileset.json" && name != "meshes/tileset.json" && name != "splats/tileset.json":
			t.Fatalf("%s is neither state nor something to upload", name)
		}
		n++
		bytes += len(data)
	}
	per := ""
	if buildings > 0 {
		per = fmt.Sprintf(", %d bytes per building", bytes/buildings)
	}
	return fmt.Sprintf("\nupload      %d files, %d bytes%s: tileset.json, meshes/ and splats/ (3 tileset.json, %d glbs, %d subtrees)\n", n, bytes, per, glbs, trees)
}

// glbAsset reads a glb's asset generator and copyright.
func glbAsset(t *testing.T, glb []byte) (generator, copyright string) {
	t.Helper()
	if len(glb) < 20 || string(glb[:4]) != "glTF" || string(glb[16:20]) != "JSON" {
		t.Fatal("not a glb")
	}
	var doc struct {
		Asset struct{ Generator, Copyright string }
	}
	if err := json.Unmarshal(glb[20:20+binary.LittleEndian.Uint32(glb[12:])], &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Asset.Generator, doc.Asset.Copyright
}

func wantContains(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

func TestBakeAndResume(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	stdout, stderr := mustBake(t, bakeArgs(extract, out)...)

	ms := manifests(t, out)
	if len(ms) != 1 {
		t.Fatalf("%d manifests, want 1", len(ms))
	}
	m := ms[0]
	if m.Release != release || m.BakeVersion != 6 || m.Attribution != "" || !reflect.DeepEqual(m.Credit, &worldtiles.ManifestCredit{Table: 1, Extra: []string{}}) ||
		m.Cell != fixtureCell || m.RoofsSHA256 != "" || m.Report.Sources != fixtureSources {
		t.Fatalf("manifest %+v", m)
	}
	if len(m.Tiles) != fixtureTiles {
		t.Fatalf("manifest tiles %+v, want %d", m.Tiles, fixtureTiles)
	}
	// Splats at levels 8 to 11, and the four buildings' meshes in the leaf
	// at level 12.
	for i, mt := range m.Tiles {
		level := worldtiles.MinContentLevel + i
		leaf := level == worldtiles.MinMeshLevel
		if mt.Tile() != fixtureLeaf.Ancestor(level) || mt.Buildings != 4 || mt.Leaf != leaf || (mt.MeshBytes > 0) != leaf || (mt.SplatBytes > 0) == leaf || (mt.Splats > 0) == leaf {
			t.Fatalf("manifest tiles %+v, want %v's ancestor at level %d with 4 buildings at %d, splats above the leaf and a mesh in it", m.Tiles, fixtureLeaf, level, i)
		}
	}
	r := m.Report
	if r.Buildings != 4 || r.Footprints != 5 || r.GroundDefaults != 4 || r.DroppedInvalid != 0 || r.SkippedPolar ||
		r.ByRule != [3]int{worldtiles.HeightRecorded: 2, worldtiles.HeightFloors: 1, worldtiles.HeightDefault: 1} {
		t.Fatalf("manifest report %+v", r)
	}

	// The cell's glbs, each in its tileset, and the four overview tiles
	// above it (TestOverviewBaked) in the splat tileset; nothing else but
	// the tileset.json files, the subtrees and the state.
	glbs := content(t, out)
	if len(glbs) != fixtureTiles+fixtureOverviewTiles {
		t.Fatalf("content files %v, want %d", slices.Sorted(maps.Keys(glbs)), fixtureTiles+fixtureOverviewTiles)
	}
	total := 0
	for p, size := range glbPaths(m) {
		glb, ok := glbs[p]
		if !ok || len(glb) != size {
			t.Fatalf("%s: present %v, %d bytes, manifest says %d", p, ok, len(glb), size)
		}
		// A glb names the bake version and not the release.
		if gen, cr := glbAsset(t, glb); gen != glbGenerator || cr != fixtureCredit {
			t.Errorf("%s: generator %q, copyright %q", p, gen, cr)
		}
		total += size
	}
	if got, want := worldtiles.ContentPath(worldtiles.Meshes, fixtureLeaf), fmt.Sprintf("meshes/content/12/%d/%d.glb", fixtureLeaf.X, fixtureLeaf.Y); got != want || glbs[got] == nil {
		t.Errorf("the leaf's mesh is %s (present %v), want %s", got, glbs[got] != nil, want)
	}
	for name := range files(t, out, "") {
		if top, _, _ := strings.Cut(name, "/"); top != "tileset.json" && top != "meshes" && top != "splats" && top != "state" {
			t.Errorf("%s is outside the layout", name)
		}
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor(fixtureCell)) {
		t.Fatalf("subtrees %v", got)
	}
	if exists(filepath.Join(out, ".tmp")) {
		t.Error(".tmp left behind")
	}

	wantContains(t, "report", stdout,
		"generator   "+generator+"\n",
		"1 baked", "0 skipped", "0 failed",
		"4 buildings in 5 tiles, "+strconv.Itoa(total)+" bytes, "+strconv.Itoa(total/4)+" bytes per building", "2 recorded, 1 from floors, 1 default",
		"ground      4 buildings on ground 0 m (no DEM value at their centres)\n", "3 OpenStreetMap", "1 Microsoft ML Buildings",
		"4 files read, 0 absent", "buildings per second", "\ncredit      "+fixtureCredit+"\n",
		"1 rows with bad geometry, 1 rows underground", "1 orphan parts",
		"\nleaves      1 at level 12, 0 at level 13, 0 at level 14, 0 at level 15\n")
	// Each tileset's levels and total, the splats written and the largest
	// glb of each tileset, by name, from the manifest.
	splats, splatBytes := 0, 0
	var leaf, largest worldtiles.ManifestTile
	for _, mt := range m.Tiles {
		if mt.Leaf {
			leaf = mt
			continue
		}
		splats += mt.Splats
		splatBytes += mt.SplatBytes
		wantContains(t, "report", stdout, fmt.Sprintf("\nsplats L%-4d1 tile, %d bytes, %d splats\n", mt.Level, mt.SplatBytes, mt.Splats))
		if mt.SplatBytes > largest.SplatBytes {
			largest = mt
		}
	}
	// The overview's tiles are the splat tileset's too.
	overview, overviewSplats, largestSplat := 0, 0, largestTile{largest.Tile(), largest.SplatBytes}
	for _, ot := range overviewTiles(t, out) {
		overview += ot.Bytes
		overviewSplats += ot.Splats
		if ot.Bytes > largestSplat.bytes {
			largestSplat = largestTile{ot.Tile(), ot.Bytes}
		}
	}
	if splats == 0 || m.Report.Splats != splats || m.Report.LargestTileBytes != max(largest.SplatBytes, leaf.MeshBytes) {
		t.Errorf("manifest: %d splats in its tiles, report %+v", splats, m.Report)
	}
	wantContains(t, "report", stdout,
		"\nroofs       0 buildings with a sampled roof colour, 0 roof sidecar files read\n",
		fmt.Sprintf("\nsplats      %d written\n", splats),
		fmt.Sprintf("\nmeshes L12  1 tile, %d bytes\nmeshes all  1 tile, %d bytes\nsplats L0 ", leaf.MeshBytes, leaf.MeshBytes),
		fmt.Sprintf("\nsplats all  12 tiles, %d bytes, %d splats\n", splatBytes+overview, splats+overviewSplats),
		fmt.Sprintf("\nlargest     meshes %d/%d/%d, %d bytes; splats %s, %d bytes\n", leaf.Level, leaf.X, leaf.Y, leaf.MeshBytes, tileName(largestSplat.tile), largestSplat.bytes),
		fmt.Sprintf("\ndataset     1 cells, 4 buildings; meshes: 1 tile, %d bytes; splats: 12 tiles, %d bytes\n", leaf.MeshBytes, splatBytes+overview),
		uploadLine(t, out, 4))
	if strings.Contains(stdout, "meshes L8 ") || strings.Contains(stdout, "splats L12 ") {
		t.Errorf("the report lists a level a tileset has nothing at:\n%s", stdout)
	}
	if needs := "needs       4 extract files in " + filepath.Join(extract, release) + ": " + strings.Join(fixtureNeeds, ", ") + "\n"; !strings.HasPrefix(stdout, needs) {
		t.Errorf("output does not start with %q:\n%s", needs, stdout)
	}
	wantContains(t, "stderr", stderr, "no -dem", "8-75-186", "4 buildings, 5 tiles, "+strconv.Itoa(total)+" bytes")

	// A rerun does no work: the cell is skipped and nothing is rewritten.
	old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	before := files(t, out, "")
	for name := range before {
		if err := os.Chtimes(filepath.Join(out, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	stdout, _ = mustBake(t, bakeArgs(extract, out)...)
	// The dataset's totals are the same: everything there is to upload.
	wantContains(t, "second report", stdout, "0 baked", "1 skipped", "0 buildings in 0 tiles",
		fmt.Sprintf("\ndataset     1 cells, 4 buildings; meshes: 1 tile, %d bytes; splats: 12 tiles, %d bytes\n", leaf.MeshBytes, splatBytes+overview),
		uploadLine(t, out, 4), "\ncredit      "+fixtureCredit+"\n",
		"\nsplats      0 written\n", "\nlargest     none\n", "\nmeshes all  0 tiles, 0 bytes\n", "\nsplats all  0 tiles, 0 bytes, 0 splats\n",
		"\nleaves      0 at level 12, 0 at level 13, 0 at level 14, 0 at level 15\n")
	if strings.Contains(stdout, "\nsplats L") || strings.Contains(stdout, "\nmeshes L") {
		t.Errorf("a run that baked no tiles reports levels:\n%s", stdout)
	}
	after := files(t, out, "")
	for name, data := range before {
		if strings.HasSuffix(name, "tileset.json") || strings.Contains(name, "/subtrees/") {
			continue // regenerated on every run, to the same bytes
		}
		info, err := os.Stat(filepath.Join(out, name))
		if err != nil || !info.ModTime().Equal(old) || !bytes.Equal(after[name], data) {
			t.Errorf("%s was rewritten (%v)", name, err)
		}
	}
	if !reflect.DeepEqual(after, before) {
		t.Error("the rerun changed the dataset's files")
	}
}

func TestInterruptedCellIsRedone(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	junk := filepath.Join(out, ".tmp", cellName(fixtureCell), "junk")
	writeFile(t, junk, []byte("left by a killed run"))
	leaf := filepath.Join(out, filepath.FromSlash(worldtiles.ContentPath(worldtiles.Meshes, fixtureLeaf)))
	writeFile(t, leaf, []byte("half a tile"))

	mustBake(t, bakeArgs(extract, out)...)
	if exists(filepath.Join(out, ".tmp")) {
		t.Error(".tmp left behind")
	}
	ms := manifests(t, out)
	if len(ms) != 1 || ms[0].Cell != fixtureCell || len(ms[0].Tiles) != fixtureTiles {
		t.Fatalf("manifests %+v", ms)
	}
	glb, err := os.ReadFile(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if string(glb[:4]) != "glTF" || len(glb) != ms[0].Tiles[fixtureTiles-1].MeshBytes {
		t.Fatalf("%s holds %d bytes starting %q, not the baked tile", leaf, len(glb), glb[:4])
	}
}

// southRow is one building in the bake cell south of the fixture's, in the
// 1° cell [-74, -73) x [40, 41).
const southRow = `{"id":"s","type":"building","building_id":null,"height":10.0,"is_underground":false,"has_parts":false,"sources":["OpenStreetMap"],"geometry":{"type":"Polygon","coordinates":[[[-73.5400,40.7000],[-73.5399,40.7000],[-73.5399,40.7001],[-73.5400,40.7001],[-73.5400,40.7000]]]}}` + "\n"

func TestTruncatedExtractFailsCell(t *testing.T) {
	extract, out := t.TempDir(), t.TempDir()
	full := gzipped(t, fixtureRows(t))
	writeFile(t, inRelease(extract, "c_-74_41.ndjson.gz"), full[:len(full)/2])
	writeFile(t, inRelease(extract, "c_-74_40.ndjson.gz"), gzipped(t, []byte(southRow)))
	writeFile(t, inRelease(extract, "c_-75_40.ndjson.gz"), nil)
	writeFile(t, inRelease(extract, "c_-75_41.ndjson.gz"), nil)
	south := worldtiles.TileAt(worldtiles.BakeLevel, 40.70005, -73.53995)
	if south != (worldtiles.Tile{Level: 8, X: fixtureCell.X, Y: fixtureCell.Y - 1}) {
		t.Fatalf("south cell %v", south)
	}

	code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, "-bounds", "-73.56,40.70,-73.52,41.07")...)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	if exists(worldtiles.ManifestPath(out, fixtureCell)) {
		t.Error("the failed cell has a manifest")
	}
	ms := manifests(t, out)
	// One building is one tile at each level down to its leaf, as many as the fixture's.
	if len(ms) != 1 || ms[0].Cell != south || ms[0].Report.Buildings != 1 || len(ms[0].Tiles) != fixtureTiles {
		t.Fatalf("manifests %+v, want the south cell's with one building", ms)
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor(south)) {
		t.Fatalf("subtrees %v", got)
	}
	if exists(filepath.Join(out, ".tmp")) {
		t.Error(".tmp left behind")
	}
	wantContains(t, "report", stdout, "1 baked", "1 failed", "1 buildings in 5 tiles")
	wantContains(t, "stderr", stderr, "8-75-186", "c_-74_41.ndjson.gz", "1 cells failed")
}

func TestEmptyRegion(t *testing.T) {
	extract, out := t.TempDir(), t.TempDir()
	// The extract writes an empty file for each 1° cell with no rows.
	needs := []string{"c_-41_29.ndjson.gz", "c_-40_29.ndjson.gz", "c_-41_30.ndjson.gz", "c_-40_30.ndjson.gz"}
	for _, name := range needs {
		writeFile(t, inRelease(extract, name), nil)
	}
	stdout, _ := mustBake(t, bakeArgs(extract, out, "-bounds", "-40,30,-39.5,30.5")...)
	cells := worldtiles.TilesCovering(worldtiles.BakeLevel, -40, 30, -39.5, 30.5)
	ms := manifests(t, out)
	if len(ms) != len(cells) {
		t.Fatalf("%d manifests for %d cells", len(ms), len(cells))
	}
	for _, m := range ms {
		if len(m.Tiles) != 0 || m.Report.Buildings != 0 {
			t.Errorf("manifest %+v has content", m)
		}
	}
	if got := content(t, out); len(got) != 0 {
		t.Errorf("content files %v", got)
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor()) {
		t.Fatalf("subtrees %v, want the roots' only", got)
	}
	wantContains(t, "report", stdout, strconv.Itoa(len(cells))+" baked", "0 buildings in 0 tiles", "4 files read, 0 absent", "needs       4 extract files in "+filepath.Join(extract, release)+": "+strings.Join(needs, ", "))
}

func TestMissingDEM(t *testing.T) {
	notDEM := filepath.Join(t.TempDir(), "notdem.pmtiles")
	writeFile(t, notDEM, []byte("this is not a PMTiles archive, just some bytes to read past the header length of one hundred and twenty-seven bytes."))
	for name, dem := range map[string]string{"missing": "/nonexistent.pmtiles", "not pmtiles": notDEM} {
		t.Run(name, func(t *testing.T) {
			extract, out := extractDir(t), t.TempDir()
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, "-dem", dem)...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, dem)
			if got := files(t, out, ""); len(got) != 0 {
				t.Errorf("wrote %v before failing", got)
			}
		})
	}
}

func TestReleaseMismatch(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	before := files(t, out, "")
	for _, c := range []struct {
		name  string
		args  []string
		wants []string
	}{
		{"release", []string{"-release", "2026-12-17.0"}, []string{release, "2026-12-17.0", "new -out"}},
		{"bake version", []string{"-bake-version", "7"}, []string{"bake version 6", "bake version 7", "new -out"}},
		{"tileset only", []string{"-release", "2026-12-17.0", "-tileset-only"}, []string{"new -out"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, c.args...)...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, c.wants...)
			if !reflect.DeepEqual(files(t, out, ""), before) {
				t.Error("the refused run changed the dataset")
			}
		})
	}
}

// The credit is in every glb, so a dataset is not mixed: a run with an
// -attribution on a dataset of scoped credits, or the other way round, is
// refused unless it rebakes, with -force, every cell baked the other way.
func TestAttributionMismatch(t *testing.T) {
	const other = "© Other Mapmakers; roof | elevation"
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	before := files(t, out, "")
	// The cell south of the fixture's, which needs the same extract files.
	southBox := "-73.56,40.70,-73.52,40.75"
	for _, c := range []struct {
		name string
		args []string
	}{
		{"bake", []string{"-attribution", other}},
		{"tileset only", []string{"-attribution", other, "-tileset-only"}},
		{"another cell with -force", []string{"-attribution", other, "-force", "-bounds", southBox}},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, c.args...)...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, "baked with scoped credits, credit table 1, and no -credit", "not this run's -attribution "+strconv.Quote(other),
				worldtiles.ManifestPath(out, fixtureCell), "-force", "new -out")
			if !reflect.DeepEqual(files(t, out, ""), before) {
				t.Error("the refused run changed the dataset")
			}
		})
	}

	// -force over the cell rebakes it with the new attribution.
	mustBake(t, bakeArgs(extract, out, "-attribution", other, "-force")...)
	ms := manifests(t, out)
	if len(ms) != 1 || ms[0].Attribution != other || ms[0].Credit != nil || ms[0].Report.Sources != 0 || len(ms[0].Tiles) != fixtureTiles {
		t.Fatalf("manifests %+v", ms)
	}
	if len(glbPaths(ms[0])) != fixtureTiles {
		t.Fatalf("glbs %v", glbPaths(ms[0]))
	}
	for p := range glbPaths(ms[0]) {
		glb, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		if _, cr := glbAsset(t, glb); cr != other {
			t.Errorf("%s: copyright %q, want %q", p, cr, other)
		}
	}
	for _, name := range []string{"tileset.json", "meshes/tileset.json", "splats/tileset.json"} {
		var ts struct{ Asset struct{ Copyright string } }
		if err := json.Unmarshal(files(t, out, "")[name], &ts); err != nil || ts.Asset.Copyright != other {
			t.Errorf("%s copyright %q, %v; want %q", name, ts.Asset.Copyright, err, other)
		}
	}
	// Omission preserves the recorded credit on resume and metadata rebuild.
	mustBake(t, bakeArgs(extract, out)...)
	stdout, _ := mustBake(t, "-out", out, "-release", release, "-tileset-only")
	wantContains(t, "report", stdout, "\ncredit      "+other+"\n")
	// Asking for scoped credits, with a -credit or an empty -attribution, is
	// a mismatch now.
	before = files(t, out, "")
	for name, args := range map[string][]string{
		"-credit":            {"-credit", "Roof colours: USDA NAIP"},
		"empty -attribution": {"-attribution", ""},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, args...)...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, "baked with -attribution "+strconv.Quote(other), "not this run's scoped credits, credit table 1, and ", "-force", "new -out")
			if !reflect.DeepEqual(files(t, out, ""), before) {
				t.Error("the refused run changed the dataset")
			}
		})
	}
	// -force with an empty -attribution goes back to scoped credits.
	mustBake(t, bakeArgs(extract, out, "-attribution", "", "-force")...)
	if ms := manifests(t, out); len(ms) != 1 || ms[0].Attribution != "" || ms[0].Credit == nil || ms[0].Report.Sources != fixtureSources {
		t.Fatalf("manifests %+v", ms)
	}
	checkTileset(t, out)
}

func TestPartialAttributionRebake(t *testing.T) {
	for _, layout := range []string{"single", "split"} {
		t.Run(layout, func(t *testing.T) {
			extract, out := extractDir(t), t.TempDir()
			writeFile(t, inRelease(extract, "c_-74_40.ndjson.gz"), gzipped(t, []byte(southRow)))
			args := bakeArgs(extract, out, "-layout", layout, "-bounds", "-73.56,40.70,-73.52,41.07")
			mustBake(t, args...)
			before := files(t, out, "")

			// Only the northern cell needs the file we truncate.
			path := inRelease(extract, "c_-74_41.ndjson.gz")
			full := gzipped(t, fixtureRows(t))
			writeFile(t, path, full[:len(full)/2])
			args = append(args, "-force", "-attribution", "New credit")
			code, stdout, stderr := cli(context.Background(), args...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "report", stdout, "1 baked", "1 failed")
			wantContains(t, "stderr", stderr, "c_-74_41.ndjson.gz", "-attribution", "-force")
			if exists(worldtiles.OverviewPath(out)) || strings.Contains(stdout, "upload ") {
				t.Error("mixed credits produced a new overview or an upload report")
			}
			after := files(t, out, "")
			for name, data := range before {
				if strings.HasSuffix(name, "tileset.json") && !bytes.Equal(data, after[name]) {
					t.Errorf("%s changed during a partial rebake", name)
				}
			}

			writeFile(t, path, full)
			mustBake(t, args...)
			for _, m := range manifests(t, out) {
				if m.Attribution != "New credit" {
					t.Errorf("cell %v kept %q after retry", m.Cell, m.Attribution)
				}
			}
			if !exists(worldtiles.OverviewPath(out)) {
				t.Error("retry did not rebuild the overview")
			}
		})
	}
}

// The -credit parts the tests give.
const (
	roofsCredit     = "Roof colours: USDA NAIP"
	elevationCredit = "Elevation: © Mapterhorn (mapterhorn.com/attribution)"
)

// datasetCopyrights reads the asset.copyright of each of the three
// tileset.json files of a split dataset, by name.
func datasetCopyrights(t *testing.T, out string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, name := range []string{"tileset.json", "meshes/tileset.json", "splats/tileset.json"} {
		var ts struct{ Asset struct{ Copyright string } }
		raw, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &ts); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got[name] = ts.Asset.Copyright
	}
	return got
}

// wantCopyrights checks that each tileset.json of the split dataset in out
// says credit.
func wantCopyrights(t *testing.T, out, credit string) {
	t.Helper()
	for name, got := range datasetCopyrights(t, out) {
		if got != credit {
			t.Errorf("%s copyright %q, want %q", name, got, credit)
		}
	}
}

// glbCopyrights maps each glb of the split dataset in out to its copyright.
func glbCopyrights(t *testing.T, out string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for name, glb := range content(t, out) {
		_, got[name] = glbAsset(t, glb)
	}
	return got
}

// Without -attribution a dataset credits exactly its buildings' sources,
// then the -credit parts in order: each tile the buildings centred in it,
// each overview tile the cells under it, and the dataset all its cells. The
// manifests record the rule and each cell's sources, and no attribution.
func TestRunScopedCredit(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	// The cell west of the fixture's holds one building, Google's alone
	// (TestResumeRebakesOnSidecarChange); both cells are under the same
	// overview tiles.
	west := worldtiles.Tile{Level: worldtiles.BakeLevel, X: fixtureCell.X - 1, Y: fixtureCell.Y}
	writeFile(t, inRelease(extract, "c_-75_41.ndjson.gz"), gzipped(t, []byte(strings.Replace(westRow, `["OpenStreetMap"]`, `["Google Open Buildings"]`, 1))))
	writeFile(t, inRelease(extract, "c_-76_41.ndjson.gz"), nil)
	writeFile(t, inRelease(extract, "c_-76_40.ndjson.gz"), nil)
	stdout, _ := mustBake(t, bakeArgs(extract, out, "-bounds", "-74.6,41.04,-73.52,41.07", "-credit", roofsCredit)...)

	rule := worldtiles.CreditRule{Extra: []string{roofsCredit}}
	fixture, google, all := rule.Credit(fixtureSources), rule.Credit(worldtiles.Google), rule.Credit(fixtureSources|worldtiles.Google)
	if want := "© OpenStreetMap contributors; Overture Maps Foundation; Global ML Building Footprints, licensed by Microsoft under ODbL; Esri Community Maps contributors (CC BY 4.0); Buildings: ODbL; " + roofsCredit; fixture != want {
		t.Fatalf("the fixture's credit %q, want %q", fixture, want)
	}
	if want := "Overture Maps Foundation; Google Open Buildings (CC BY 4.0); Buildings: ODbL; " + roofsCredit; google != want {
		t.Fatalf("the west cell's credit %q, want %q", google, want)
	}
	wantCopyrights(t, out, all)
	wantContains(t, "report", stdout, "\ncredit      "+all+"\n")

	ms := manifests(t, out)
	if len(ms) != 2 || ms[0].Cell != west || ms[1].Cell != fixtureCell {
		t.Fatalf("manifests %+v", ms)
	}
	cellCredit := map[worldtiles.Tile]string{}
	for i, src := range []worldtiles.Sources{worldtiles.Google, fixtureSources} {
		m := ms[i]
		if m.Attribution != "" || !reflect.DeepEqual(m.Credit, &worldtiles.ManifestCredit{Table: 1, Extra: []string{roofsCredit}}) || m.Report.Sources != src {
			t.Errorf("manifest %+v", m)
		}
		cellCredit[m.Cell] = rule.Credit(src)
		raw, err := os.ReadFile(worldtiles.ManifestPath(out, m.Cell))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(`"attribution"`)) {
			t.Errorf("%s records an attribution:\n%s", worldtiles.ManifestPath(out, m.Cell), raw)
		}
	}
	// A cell's tiles credit its buildings alone; the overview tiles, above
	// both cells, credit both.
	glbs := glbCopyrights(t, out)
	if len(glbs) != 2*fixtureTiles+fixtureOverviewTiles {
		t.Fatalf("glbs %v", slices.Sorted(maps.Keys(glbs)))
	}
	for _, m := range ms {
		for p := range glbPaths(m) {
			if glbs[p] != cellCredit[m.Cell] {
				t.Errorf("%s: copyright %q, want %q", p, glbs[p], cellCredit[m.Cell])
			}
			delete(glbs, p)
		}
	}
	for _, ot := range overviewTiles(t, out) {
		p := worldtiles.ContentPath(worldtiles.Splats, ot.Tile())
		if glbs[p] != all {
			t.Errorf("overview %s: copyright %q, want %q", p, glbs[p], all)
		}
		delete(glbs, p)
	}
	if len(glbs) != 0 {
		t.Errorf("glbs of no cell or overview tile: %v", glbs)
	}
}

// A run that names neither -credit nor -attribution keeps a dataset's
// recorded -credit parts, in order: a resume, a -tileset-only run and a
// -force rebake all give the same credits.
func TestRunCreditInherited(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out, "-credit", roofsCredit, "-credit", elevationCredit)...)
	want := worldtiles.CreditRule{Extra: []string{roofsCredit, elevationCredit}}.Credit(fixtureSources)
	wantCopyrights(t, out, want)
	before := files(t, out, "")

	stdout, _ := mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "resume report", stdout, "1 skipped", "\ncredit      "+want+"\n")
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the resumed run changed the dataset")
	}

	for _, name := range []string{"tileset.json", "meshes/tileset.json", "splats/tileset.json"} {
		if err := os.Remove(filepath.Join(out, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	stdout, _ = mustBake(t, "-out", out, "-release", release, "-tileset-only")
	wantContains(t, "-tileset-only report", stdout, "\ncredit      "+want+"\n")
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("-tileset-only did not rebuild the same dataset")
	}

	mustBake(t, bakeArgs(extract, out, "-force")...)
	wantCopyrights(t, out, want)
	for name, cr := range glbCopyrights(t, out) {
		if cr != want {
			t.Errorf("%s: copyright %q after -force, want %q", name, cr, want)
		}
	}
	if ms := manifests(t, out); len(ms) != 1 || !reflect.DeepEqual(ms[0].Credit, &worldtiles.ManifestCredit{Table: 1, Extra: []string{roofsCredit, elevationCredit}}) {
		t.Fatalf("manifests %+v", ms)
	}
}

// Other -credit parts, or another credit table, are refused as another
// -attribution is, unless the run rebakes every cell with -force.
func TestRunCreditMismatch(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out, "-credit", roofsCredit)...)
	before := files(t, out, "")
	southBox := "-73.56,40.70,-73.52,40.75"
	for _, c := range []struct {
		name, want string
		args       []string
	}{
		{"another -credit", `scoped credits, credit table 1, and -credit "Other"`, []string{"-credit", "Other"}},
		{"tileset only", `scoped credits, credit table 1, and -credit "Other"`, []string{"-credit", "Other", "-tileset-only"}},
		{"one more -credit", `scoped credits, credit table 1, and -credit "Roof colours: USDA NAIP" -credit "Other"`, []string{"-credit", roofsCredit, "-credit", "Other"}},
		{"another cell with -force", `scoped credits, credit table 1, and -credit "Other"`, []string{"-credit", "Other", "-force", "-bounds", southBox}},
		{"-attribution", `-attribution "© Test"`, []string{"-attribution", "© Test"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, c.args...)...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, out+" holds cells baked with scoped credits, credit table 1, and -credit "+strconv.Quote(roofsCredit)+" ("+worldtiles.ManifestPath(out, fixtureCell)+")",
				"not this run's "+c.want, "-force", "new -out")
			if !reflect.DeepEqual(files(t, out, ""), before) {
				t.Error("the refused run changed the dataset")
			}
		})
	}

	// A cell baked with another credit table.
	path := worldtiles.ManifestPath(out, fixtureCell)
	raw := before["state/cells/"+cellName(fixtureCell)+".json"]
	writeFile(t, path, bytes.Replace(raw, []byte(`"table": 1,`), []byte(`"table": 2,`), 1))
	code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out)...)
	if code != 1 {
		t.Fatalf("another table: exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	wantContains(t, "stderr", stderr, "baked with scoped credits, credit table 2, and -credit "+strconv.Quote(roofsCredit), "not this run's scoped credits, credit table 1, and -credit "+strconv.Quote(roofsCredit))
	writeFile(t, path, raw)

	// -force over the cell rebakes it with the new parts.
	mustBake(t, bakeArgs(extract, out, "-credit", "Other", "-force")...)
	want := worldtiles.CreditRule{Extra: []string{"Other"}}.Credit(fixtureSources)
	wantCopyrights(t, out, want)
	for name, cr := range glbCopyrights(t, out) {
		if cr != want {
			t.Errorf("%s: copyright %q, want %q", name, cr, want)
		}
	}
	if ms := manifests(t, out); len(ms) != 1 || !reflect.DeepEqual(ms[0].Credit, &worldtiles.ManifestCredit{Table: 1, Extra: []string{"Other"}}) {
		t.Fatalf("manifests %+v", ms)
	}
}

// A dataset whose first manifest records neither scoped credits nor an
// attribution (a hand edit, or damage) is not inherited as an empty fixed
// credit: a run that names no credit is refused, and writes nothing.
func TestRunCreditEmptyNotInherited(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out, "-attribution", "© Test")...)
	path := worldtiles.ManifestPath(out, fixtureCell)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"attribution": "© Test"`)) {
		t.Fatalf("manifest does not record the attribution:\n%s", raw)
	}
	writeFile(t, path, bytes.Replace(raw, []byte(`"attribution": "© Test",`), nil, 1))
	if m := manifests(t, out)[0]; m.Credit != nil || m.Attribution != "" {
		t.Fatalf("edited manifest %+v", m)
	}
	before := files(t, out, "")
	for name, args := range map[string][]string{
		"resume":       bakeArgs(extract, out),
		"tileset only": {"-out", out, "-release", release, "-tileset-only"},
		"force":        bakeArgs(extract, out, "-force"),
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), args...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, out+" records no credit (manifest "+path+"): give -credit parts or -attribution, and rebake with -force")
			if !reflect.DeepEqual(files(t, out, ""), before) {
				t.Error("the refused run changed the dataset")
			}
		})
	}
	// The way out the error names: give the credit and rebake with -force.
	mustBake(t, bakeArgs(extract, out, "-credit", roofsCredit, "-force")...)
	wantCopyrights(t, out, worldtiles.CreditRule{Extra: []string{roofsCredit}}.Credit(fixtureSources))
}

// A -credit part that is not one credit part, or a -credit beside an
// -attribution, which is the whole credit, is a usage error, before
// anything is written.
func TestRunCreditFlags(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"separator":          {[]string{"-credit", "a; b"}, `"a; b"`},
		"blank":              {[]string{"-credit", "  "}, "-credit"},
		"empty":              {[]string{"-credit", ""}, "-credit"},
		"two lines":          {[]string{"-credit", "a\nb"}, "-credit"},
		"leading space":      {[]string{"-credit", " a"}, "-credit"},
		"trailing space":     {[]string{"-credit", "a "}, "-credit"},
		"one bad of two":     {[]string{"-credit", roofsCredit, "-credit", "a;b"}, `"a;b"`},
		"with -attribution":  {[]string{"-credit", "X", "-attribution", "Y"}, "-attribution"},
		"tileset only":       {[]string{"-credit", "a; b", "-tileset-only"}, `"a; b"`},
		"-attribution first": {[]string{"-attribution", "Y", "-credit", "X", "-tileset-only"}, "-credit"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, c.args...)...)
			if code != 2 {
				t.Fatalf("exit %d, want 2\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, c.want)
		})
	}
	if got := files(t, out, ""); len(got) != 0 {
		t.Errorf("usage errors wrote %v", slices.Sorted(maps.Keys(got)))
	}
}

// -attribution is one fixed credit for every glb and each tileset.json,
// checked against nothing, as before scoped credits.
func TestRunAttributionOverride(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	stdout, _ := mustBake(t, bakeArgs(extract, out, "-attribution", "© Test")...)
	wantCopyrights(t, out, "© Test")
	wantContains(t, "report", stdout, "\ncredit      © Test\n")
	glbs := glbCopyrights(t, out)
	if len(glbs) != fixtureTiles+fixtureOverviewTiles {
		t.Fatalf("glbs %v", slices.Sorted(maps.Keys(glbs)))
	}
	for name, cr := range glbs {
		if cr != "© Test" {
			t.Errorf("%s: copyright %q, want %q", name, cr, "© Test")
		}
	}
	if ms := manifests(t, out); len(ms) != 1 || ms[0].Attribution != "© Test" || ms[0].Credit != nil || ms[0].Report.Sources != 0 {
		t.Fatalf("manifests %+v", ms)
	}
	// Override mode checks no source: a building that names none bakes.
	raw, err := os.ReadFile(filepath.Join("..", "..", "city", "worldtiles", "testdata", "extract_small.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, inRelease(extract, "c_-74_41.ndjson.gz"), gzipped(t, raw))
	mustBake(t, bakeArgs(extract, out, "-force")...)
	if code, stdout, stderr := cli(context.Background(), bakeArgs(extract, t.TempDir())...); code != 1 || !strings.Contains(stderr, `"c"`) {
		t.Errorf("scoped credits with a building naming no source: exit %d, want 1 naming it\n%s%s", code, stdout, stderr)
	}
}

func TestTilesetOnly(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	before := files(t, out, "")
	// All three tileset.json files and both tilesets' subtrees are gone.
	for _, name := range []string{"tileset.json", "meshes/tileset.json", "splats/tileset.json"} {
		if err := os.Remove(filepath.Join(out, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range testKinds {
		if err := os.RemoveAll(filepath.Join(out, string(kind), "subtrees")); err != nil {
			t.Fatal(err)
		}
	}
	// -tileset-only reads no extract and bakes no area.
	stdout, _ := mustBake(t, "-out", out, "-release", release, "-tileset-only")
	if after := files(t, out, ""); !reflect.DeepEqual(after, before) {
		t.Fatalf("files after -tileset-only differ: %d before, %d after", len(before), len(after))
	}
	wantContains(t, "report", stdout, "the three tileset.json files and both tilesets' subtrees rewritten from 1 manifests",
		"\ndataset     1 cells, 4 buildings; meshes: 1 tile, ", "; splats: 12 tiles, ", uploadLine(t, out, 4))
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if !strings.HasPrefix(lines[len(lines)-2], "dataset ") || !strings.HasPrefix(lines[len(lines)-1], "upload ") {
		t.Errorf("expected report to end with dataset totals:\n%s", stdout)
	}
}

func TestForce(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	before := files(t, out, "")
	// Glbs of the cell that this bake does not make, as a bake of other
	// data left them, in both tilesets: below the leaf, and elsewhere.
	other := worldtiles.TileAt(14, 41.2, -74.0)
	if other.Ancestor(worldtiles.BakeLevel) != fixtureCell {
		t.Fatalf("pick a tile inside %v", fixtureCell)
	}
	var stale []string
	for _, tile := range []worldtiles.Tile{other, fixtureDeep, fixtureDeep.Ancestor(13), fixtureLeaf, fixtureCell} {
		for _, kind := range testKinds {
			p := worldtiles.ContentPath(kind, tile)
			if _, baked := before[p]; baked {
				continue
			}
			stale = append(stale, p)
			writeFile(t, filepath.Join(out, filepath.FromSlash(p)), []byte("old tile"))
		}
	}
	if len(stale) != 8 {
		t.Fatalf("stale files %v, want eight: five tiles in both tilesets, less the two glbs the bake makes", stale)
	}

	stdout, _ := mustBake(t, bakeArgs(extract, out, "-force")...)
	wantContains(t, "report", stdout, "1 baked", "0 skipped")
	for _, p := range stale {
		if exists(filepath.Join(out, filepath.FromSlash(p))) {
			t.Errorf("the stale %s was not deleted", p)
		}
	}
	if got := manifests(t, out); len(got) != 1 || len(got[0].Tiles) != fixtureTiles {
		t.Fatalf("manifests %+v", got)
	}
	if got := content(t, out); len(got) != fixtureTiles+fixtureOverviewTiles {
		t.Fatalf("%d content files, want %d", len(got), fixtureTiles+fixtureOverviewTiles)
	}
	// The same input bakes the same dataset.
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the -force rebake of the same input changed the dataset")
	}
}

func TestCancelledRun(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, stdout, stderr := cli(ctx, bakeArgs(extract, out)...)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	wantContains(t, "stderr", stderr, "interrupted", "same command")
	if len(manifests(t, out)) != 0 {
		t.Error("a cell was finished after the interrupt")
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor()) {
		t.Fatalf("subtrees %v", got)
	}
	if exists(filepath.Join(out, ".tmp")) {
		t.Error(".tmp left behind")
	}
	stdout, _ = mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "resumed report", stdout, "1 baked")

	// Interrupting a -force run says how to finish it either way.
	before := files(t, out, "")
	code, _, stderr = cli(ctx, bakeArgs(extract, out, "-force")...)
	if code != 1 {
		t.Fatalf("-force: exit %d, want 1", code)
	}
	wantContains(t, "-force stderr", stderr, "interrupted", "with -force restarts every cell", "without -force resumes")
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the interrupted -force run changed the dataset")
	}
}

func TestUsage(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	// The extract directory holds a directory per release; here one
	// release is a file instead.
	writeFile(t, filepath.Join(extract, "2026-12-18.0"), nil)
	common := []string{"-extract", extract, "-out", out, "-release", release}
	with := func(extra ...string) []string { return append(slices.Clone(common), extra...) }
	for name, c := range map[string]struct {
		args []string
		code int
		want string
	}{
		"no -extract":     {[]string{"-out", out, "-release", release, "-bounds", fixtureBox}, 2, "-extract"},
		"no -out":         {[]string{"-extract", extract, "-release", release, "-bounds", fixtureBox}, 2, "-out"},
		"no -release":     {[]string{"-extract", extract, "-out", out, "-bounds", fixtureBox}, 2, "-release"},
		"no -bounds":      {with(), 2, "-bounds"},
		"three numbers":   {with("-bounds", "-73.56,41.04,-73.52"), 2, "-bounds"},
		"not a number":    {with("-bounds", "-73.56,north,-73.52,41.07"), 2, "-bounds"},
		"NaN":             {with("-bounds", "NaN,41.04,-73.52,41.07"), 2, "-bounds"},
		"infinite":        {with("-bounds", "-73.56,41.04,+Inf,41.07"), 2, "-bounds"},
		"west not west":   {with("-bounds", "-73.52,41.04,-73.56,41.07"), 2, "-bounds"},
		"empty":           {with("-bounds", "-73.52,41.04,-73.52,41.07"), 2, "-bounds"},
		"south not south": {with("-bounds", "-73.56,41.07,-73.52,41.04"), 2, "-bounds"},
		"longitude 181":   {with("-bounds", "-73.56,41.04,181,41.07"), 2, "-bounds"},
		"latitude 91":     {with("-bounds", "-73.56,41.04,-73.52,91"), 2, "-bounds"},
		"no workers":      {with("-bounds", fixtureBox, "-workers", "0"), 2, "-workers"},
		"bake version 0":  {with("-bounds", fixtureBox, "-bake-version", "0"), 2, "-bake-version"},
		"extra argument":  {with("-bounds", fixtureBox, "now"), 2, "now"},
		"unknown flag":    {with("-bounds", fixtureBox, "-colour"), 2, "colour"},
		"no extract dir":  {[]string{"-extract", filepath.Join(extract, "nope"), "-out", out, "-release", release, "-bounds", fixtureBox}, 1, filepath.Join(extract, "nope", release)},
		"no release dir":  {[]string{"-extract", extract, "-out", out, "-release", "2026-12-17.0", "-bounds", fixtureBox}, 1, filepath.Join(extract, "2026-12-17.0")},
		"release file":    {[]string{"-extract", extract, "-out", out, "-release", "2026-12-18.0", "-bounds", fixtureBox}, 1, filepath.Join(extract, "2026-12-18.0") + " is not a directory"},
		"help":            {[]string{"-h"}, 0, "-tileset-only"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), c.args...)
			if code != c.code {
				t.Fatalf("exit %d, want %d\n%s%s", code, c.code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, c.want)
		})
	}
	if got := files(t, out, ""); len(got) != 0 {
		t.Errorf("usage errors wrote %v", got)
	}
}

// flatPNG is a tile of Terrarium pixels all saying meters.
func flatPNG(t *testing.T, meters float64) []byte {
	t.Helper()
	img := flatImage(meters)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func flatImage(meters float64) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	px := tile.EncodeTerrariumPixel(meters)
	for y := range 256 {
		for x := range 256 {
			img.SetNRGBA(x, y, px)
		}
	}
	return img
}

// demArchive is a PMTiles archive of flat 50 m Terrarium tiles at zoom 12
// covering the box.
func demArchive(t *testing.T, south, west, north, east float64) []byte {
	t.Helper()
	const z = 12
	x0, y0, _ := tile.Project(north, west, z, 256)
	x1, y1, _ := tile.Project(south, east, z, 256)
	tiles := map[tile.ID][]byte{}
	flat := flatPNG(t, 50)
	for y := int(y0) / 256; y <= int(y1)/256; y++ {
		for x := int(x0) / 256; x <= int(x1)/256; x++ {
			tiles[tile.ID{Z: z, X: x, Y: y}] = flat
		}
	}
	var b bytes.Buffer
	if err := pmtiles.Write(&b, tiles, pmtiles.WriteOptions{Name: "dem", Attribution: "test elevation"}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestBakeWithDEM(t *testing.T) {
	stamford := demArchive(t, 40.9, -73.7, 41.2, -73.4)
	for _, c := range []struct {
		name     string
		archive  []byte
		http     bool
		defaults int
	}{
		{"file", stamford, false, 0},
		{"over http", stamford, true, 0},
		// An archive with no tiles here is not an error: ground 0.
		{"no tiles here", demArchive(t, 50, 10, 50.2, 10.3), false, 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			extract, out := extractDir(t), t.TempDir()
			dem := filepath.Join(t.TempDir(), "dem.pmtiles")
			writeFile(t, dem, c.archive)
			var mu sync.Mutex
			agents := map[string]bool{}
			if c.http {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					agents[r.UserAgent()] = true
					mu.Unlock()
					http.ServeContent(w, r, "dem.pmtiles", time.Time{}, bytes.NewReader(c.archive))
				}))
				defer srv.Close()
				dem = srv.URL + "/dem.pmtiles"
			}
			stdout, stderr := mustBake(t, bakeArgs(extract, out, "-dem", dem)...)
			ms := manifests(t, out)
			if len(ms) != 1 || len(ms[0].Tiles) != fixtureTiles || ms[0].Report.GroundDefaults != c.defaults {
				t.Fatalf("manifests %+v, want %d tiles and %d ground defaults", ms, fixtureTiles, c.defaults)
			}
			wantContains(t, "report", stdout, strconv.Itoa(c.defaults)+" buildings on ground 0 m")
			if strings.Contains(stderr, "no -dem") {
				t.Errorf("warned about a missing DEM:\n%s", stderr)
			}
			if c.http && !reflect.DeepEqual(agents, map[string]bool{"ntmaps-buildings": true}) {
				t.Errorf("user agents %v", agents)
			}
		})
	}
}

// fakeDEM serves a flat 50 m tile for every request, or err, and records
// what it was asked for.
type fakeDEM struct {
	err error
	mu  sync.Mutex
	ids []tile.ID
}

func (f *fakeDEM) Info() tile.Info { return tile.Info{Name: "fake-dem", TileSize: 256, MaxZoom: 15} }

func (f *fakeDEM) Tile(_ context.Context, id tile.ID) (image.Image, error) {
	f.mu.Lock()
	f.ids = append(f.ids, id)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return flatImage(50), nil
}

func TestDEMGround(t *testing.T) {
	area := worldtiles.TileAt(worldtiles.MinMeshLevel, 41.0534, -73.5387) // a level-12 area, as BakeCell asks
	b := city.Bounds{South: area.South(), West: area.West(), North: area.North(), East: area.East()}
	midLat, midLon := (b.South+b.North)/2, (b.West+b.East)/2

	src := &fakeDEM{}
	sample, err := demGround(src, tile.NewLoader(tile.Options{}))(context.Background(), b)
	if err != nil || sample == nil {
		t.Fatalf("sampler %v, err %v", sample != nil, err)
	}
	// The grid reaches 0.01° past the area, so a building centre on its
	// edge is well inside.
	for _, p := range []city.Coordinate{
		{Lat: midLat, Lon: midLon},
		{Lat: midLat, Lon: b.West - 0.009}, {Lat: midLat, Lon: b.East + 0.009},
		{Lat: b.South - 0.009, Lon: midLon}, {Lat: b.North + 0.009, Lon: midLon},
	} {
		if m, ok := sample(p); !ok || math.Abs(m-50) > 1e-6 {
			t.Errorf("ground at %v: %v %v, want 50 m", p, m, ok)
		}
	}
	// The tiles fetched are at the deepest zoom where the grown area fits
	// in 64 tiles (at zoom 15 it needs about 11 by 9), and reach 0.01° past
	// every side.
	var west, east, north, south = math.Inf(1), math.Inf(-1), math.Inf(-1), math.Inf(1)
	for _, id := range src.ids {
		if id.Z != 14 {
			t.Fatalf("fetched %v, want zoom 14", id)
		}
		n, w := tile.Unproject(float64(id.X*256), float64(id.Y*256), id.Z, 256)
		s, e := tile.Unproject(float64((id.X+1)*256), float64((id.Y+1)*256), id.Z, 256)
		west, east, north, south = min(west, w), max(east, e), max(north, n), min(south, s)
	}
	if len(src.ids) > 64 || west > b.West-0.01 || east < b.East+0.01 || south > b.South-0.01 || north < b.North+0.01 {
		t.Errorf("%d tiles covering %.4f,%.4f,%.4f,%.4f; want at most 64 covering %v grown by 0.01°", len(src.ids), west, south, east, north, b)
	}

	t.Run("no tiles", func(t *testing.T) {
		sample, err := demGround(&fakeDEM{err: tile.ErrNotFound}, nil)(context.Background(), b)
		if err != nil || sample != nil {
			t.Fatalf("sampler %v, err %v; want none and no error", sample != nil, err)
		}
	})
	t.Run("broken", func(t *testing.T) {
		broken := errors.New("disk on fire")
		sample, err := demGround(&fakeDEM{err: broken}, nil)(context.Background(), b)
		if !errors.Is(err, broken) || sample != nil {
			t.Fatalf("sampler %v, err %v; want %v", sample != nil, err, broken)
		}
	})
}

func TestBuildingSources(t *testing.T) {
	const rows = `{"id":"m","type":"building","sources":["Esri"],"geometry":{"type":"MultiPolygon","coordinates":[[[[-73.5400,41.0500],[-73.5399,41.0500],[-73.5399,41.0501],[-73.5400,41.0500]]],[[[-73.5398,41.0500],[-73.5397,41.0500],[-73.5397,41.0501],[-73.5398,41.0500]]]]}}
{"id":"p","type":"building","has_parts":true,"sources":["OpenStreetMap"],"geometry":{"type":"Polygon","coordinates":[[[-73.5400,41.0510],[-73.5399,41.0510],[-73.5399,41.0511],[-73.5400,41.0510]]]}}
{"id":"p-1","type":"building_part","building_id":"p","sources":["Microsoft ML Buildings","OpenStreetMap"],"geometry":{"type":"Polygon","coordinates":[[[-73.5400,41.0510],[-73.5399,41.0510],[-73.5399,41.0511],[-73.5400,41.0510]]]}}
{"id":"far","type":"building","sources":["Google Open Buildings"],"geometry":{"type":"Polygon","coordinates":[[[-72.0000,41.0500],[-71.9999,41.0500],[-71.9999,41.0501],[-72.0000,41.0500]]]}}
`
	var features []worldtiles.Feature
	if _, err := worldtiles.ReadExtract(strings.NewReader(rows), func(f worldtiles.Feature) error {
		features = append(features, f)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	buildings, _ := worldtiles.Assemble(features)
	// Sorted by ID: far, m (two pieces), p (its part).
	if len(buildings) != 3 || len(buildings[1].Footprints) != 2 || buildings[1].Footprints[1].ID != "m#1" || buildings[2].Footprints[0].ID != "p-1" {
		t.Fatalf("buildings %+v", buildings)
	}
	// m counts by its pieces' row; p by its part's row and its own, once
	// each; far is in another cell.
	got := buildingSources(fixtureCell, buildings, features)
	want := map[string]int{"Esri": 1, "OpenStreetMap": 1, "Microsoft ML Buildings": 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sources %v, want %v", got, want)
	}
}

func TestMissingExtractFailsCell(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	for _, name := range []string{"c_-75_40.ndjson.gz", "c_-74_40.ndjson.gz"} {
		if err := os.Remove(inRelease(extract, name)); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out)...)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	if len(manifests(t, out)) != 0 {
		t.Error("the cell has a manifest")
	}
	if got := content(t, out); len(got) != 0 {
		t.Errorf("content files %v", got)
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor()) {
		t.Fatalf("subtrees %v", got)
	}
	wantContains(t, "stderr", stderr, "8-75-186", "c_-75_40.ndjson.gz, c_-74_40.ndjson.gz", "run the extract", "-allow-missing", "1 cells failed")
	wantContains(t, "report", stdout, "0 baked", "1 failed", "0 files read, 2 absent", "the cells needing them failed")
}

func TestAllowMissing(t *testing.T) {
	extract, out := t.TempDir(), t.TempDir()
	writeFile(t, inRelease(extract, "c_-74_41.ndjson.gz"), gzipped(t, fixtureRows(t)))
	stdout, _ := mustBake(t, bakeArgs(extract, out, "-allow-missing")...)
	if ms := manifests(t, out); len(ms) != 1 || len(ms[0].Tiles) != fixtureTiles {
		t.Fatalf("manifests %+v", ms)
	}
	wantContains(t, "report", stdout, "1 baked", "4 buildings in 5 tiles", "1 file read, 3 absent", "treated as empty", "c_-75_40.ndjson.gz")
}

// A large area's needs are given as ranges, not a name per file.
func TestExtractNeeds(t *testing.T) {
	cover := func(w, s, e, n float64) []worldtiles.Tile {
		return worldtiles.TilesCovering(worldtiles.BakeLevel, w, s, e, n)
	}
	// The directory is named once, before the files.
	const dir = "extract/2026-11-18.0"
	for _, c := range []struct {
		name  string
		cells []worldtiles.Tile
		want  string
	}{
		{"fixture", cover(-73.56, 41.04, -73.52, 41.07), "4 extract files in extract/2026-11-18.0: " + strings.Join(fixtureNeeds, ", ")},
		// New York and Stamford: bake cells 8-75-185 and 8-75-186.
		{"first run", cover(-74.30, 40.45, -73.45, 41.15), "4 extract files in extract/2026-11-18.0: " + strings.Join(fixtureNeeds, ", ")},
		// Polar cells are not baked, so they need nothing: bake-cell rows 8
		// to 247 reach 84.375° and need 1° rows -85 to 84.
		{"world", cover(-180, -90, 180, 90), "61200 extract files in extract/2026-11-18.0: c_<lon>_<lat>.ndjson.gz for every lon from -180 to 179 and lat from -85 to 84"},
		{"reaching the pole", cover(-73.56, 84.0, -73.52, 85.6), "4 extract files in extract/2026-11-18.0: c_-75_83.ndjson.gz, c_-74_83.ndjson.gz, c_-75_84.ndjson.gz, c_-74_84.ndjson.gz"},
		{"polar only", cover(-73.56, 85.5, -73.52, 85.6), "0 extract files"},
	} {
		if got := extractNeeds(dir, c.cells); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// setBakeCell replaces the bake for one test.
func setBakeCell(t *testing.T, f func(context.Context, worldtiles.Tile, []worldtiles.Building, worldtiles.BakeOptions) ([]worldtiles.TileResult, worldtiles.CellReport, error)) {
	t.Helper()
	old := bakeCell
	bakeCell = f
	t.Cleanup(func() { bakeCell = old })
}

// A -force rebake that fails leaves the cell's old output as it was.
func TestForceFailureKeepsCell(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, extract string){
		"missing extract": func(t *testing.T, extract string) {
			if err := os.Remove(inRelease(extract, "c_-75_40.ndjson.gz")); err != nil {
				t.Fatal(err)
			}
		},
		"truncated extract": func(t *testing.T, extract string) {
			full := gzipped(t, fixtureRows(t))
			writeFile(t, inRelease(extract, "c_-74_41.ndjson.gz"), full[:len(full)/2])
		},
		"malformed roof sidecar": func(t *testing.T, extract string) {
			writeFile(t, roofsPath(extract, "c_-74_41.ndjson.gz"), gzipped(t, []byte(`{"id":"a","rgb":[1,2]}`+"\n")))
		},
		"panic": func(t *testing.T, _ string) {
			setBakeCell(t, func(context.Context, worldtiles.Tile, []worldtiles.Building, worldtiles.BakeOptions) ([]worldtiles.TileResult, worldtiles.CellReport, error) {
				panic("mesher exploded")
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			extract, out := extractDir(t), t.TempDir()
			mustBake(t, bakeArgs(extract, out)...)
			before := files(t, out, "")
			spoil(t, extract)
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out, "-force")...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "report", stdout, "1 failed")
			// The manifest, every content file, tileset.json and the
			// subtrees are as they were.
			if after := files(t, out, ""); !reflect.DeepEqual(after, before) {
				t.Errorf("files changed: %d before, %d after", len(before), len(after))
			}
			if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor(fixtureCell)) {
				t.Errorf("subtrees %v", got)
			}
		})
	}
}

// Baking a cell makes its content area in each tileset hold exactly the
// new glbs: those left in it by an earlier crashed run go, in both, and
// other cells' stay.
func TestRebakeRemovesOrphans(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	x, y := fixtureCell.X, fixtureCell.Y
	inside := []worldtiles.Tile{
		worldtiles.TileAt(14, 41.2, -74.0),
		{Level: 12, X: x << 4, Y: y << 4},
		{Level: 10, X: x << 2, Y: y << 2},
		{Level: 15, X: (x+1)<<7 - 1, Y: (y+1)<<7 - 1}, // the cell's last leaf
		fixtureDeep, // below the fixture's leaf
	}
	outside := []worldtiles.Tile{
		{Level: 15, X: x << 7, Y: (y + 1) << 7}, // the cell to the north, same column of directories
		{Level: 15, X: (x + 1) << 7, Y: y << 7}, // the cell to the east
		{Level: 12, X: x << 4, Y: (y << 4) - 1}, // the cell to the south
	}
	path := func(kind worldtiles.Kind, tl worldtiles.Tile) string {
		return filepath.Join(out, filepath.FromSlash(worldtiles.ContentPath(kind, tl)))
	}
	var notes []string
	for _, kind := range testKinds {
		for _, tl := range append(slices.Clone(inside), outside...) {
			if (tl.Ancestor(worldtiles.BakeLevel) == fixtureCell) != slices.Contains(inside, tl) {
				t.Fatalf("tile %v is on the wrong side", tl)
			}
			writeFile(t, path(kind, tl), []byte("orphan"))
		}
		note := filepath.Join(out, string(kind), "content", "15", strconv.Itoa(x<<7), "notes.txt")
		writeFile(t, note, []byte("not a tile"))
		notes = append(notes, note)
	}

	mustBake(t, bakeArgs(extract, out)...)
	for _, kind := range testKinds {
		for _, tl := range inside {
			if exists(path(kind, tl)) {
				t.Errorf("%s: orphan %v inside the cell is still there", kind, tl)
			}
		}
		for _, tl := range outside {
			if data, err := os.ReadFile(path(kind, tl)); err != nil || string(data) != "orphan" {
				t.Errorf("%s: %v in another cell: %q, %v", kind, tl, data, err)
			}
		}
	}
	for _, note := range notes {
		if !exists(note) {
			t.Error("a file that is not a tile was removed")
		}
	}
	if ms := manifests(t, out); len(ms) != 1 || len(ms[0].Tiles) != fixtureTiles {
		t.Fatalf("manifests %+v", ms)
	}
	if got := content(t, out); len(got) != fixtureTiles+fixtureOverviewTiles+2*len(outside)+2 {
		t.Errorf("%d content files, want the %d baked, the %d of the overview, the %d other cells' in each tileset and the two notes", len(got), fixtureTiles, fixtureOverviewTiles, len(outside))
	}
}

// A polar cell reads nothing, so a missing extract file does not fail it.
func TestPolarCell(t *testing.T) {
	extract, out := emptyExtract(t), t.TempDir()
	stdout, _ := mustBake(t, bakeArgs(extract, out, "-bounds", "-73.56,85.5,-73.52,85.6")...)
	ms := manifests(t, out)
	if len(ms) != 1 || !ms[0].Report.SkippedPolar || len(ms[0].Tiles) != 0 {
		t.Fatalf("manifests %+v", ms)
	}
	wantContains(t, "report", stdout, "needs       0 extract files\n", "0 baked, 1 polar", "0 failed", "0 files read, 0 absent")
}

func TestPanicFailsCell(t *testing.T) {
	setBakeCell(t, func(context.Context, worldtiles.Tile, []worldtiles.Building, worldtiles.BakeOptions) ([]worldtiles.TileResult, worldtiles.CellReport, error) {
		panic("mesher exploded")
	})
	extract, out := extractDir(t), t.TempDir()
	code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out)...)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	wantContains(t, "stderr", stderr, "[1/1] cell 8-75-186: failed: panic: mesher exploded\n", "goroutine")
	if strings.Contains(stdout, "goroutine") {
		t.Errorf("stack on stdout:\n%s", stdout)
	}
	wantContains(t, "report", stdout, "1 failed")
	if len(manifests(t, out)) != 0 {
		t.Error("the cell has a manifest")
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor()) {
		t.Errorf("subtrees %v", got)
	}
}

// A cell's result is classed by its error, not by when it arrives: a real
// failure that comes back after an interrupt is still a failure.
//
// A context error is an interruption only when the run was interrupted: a
// DEM read over HTTP that times out is a context.DeadlineExceeded too.
func TestErrorAfterInterrupt(t *testing.T) {
	for _, c := range []struct {
		name      string
		interrupt bool
		err       func(ctx context.Context) error
		failed    string // the error printed for a failed cell; empty for an interrupted one
	}{
		{"real error", true, func(context.Context) error { return errors.New("disk full") }, "failed: bake: disk full"},
		{"cancelled", true, func(ctx context.Context) error { return ctx.Err() }, ""},
		{"timeout without a signal", false, func(context.Context) error { return fmt.Errorf("ground: %w", context.DeadlineExceeded) },
			"failed: bake: ground: context deadline exceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			setBakeCell(t, func(ctx context.Context, _ worldtiles.Tile, _ []worldtiles.Building, _ worldtiles.BakeOptions) ([]worldtiles.TileResult, worldtiles.CellReport, error) {
				if c.interrupt {
					cancel()
				}
				return nil, worldtiles.CellReport{}, fmt.Errorf("bake: %w", c.err(ctx))
			})
			extract, out := extractDir(t), t.TempDir()
			code, stdout, stderr := cli(ctx, bakeArgs(extract, out)...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			if c.failed != "" {
				wantContains(t, "stderr", stderr, c.failed, "1 cells failed")
				wantContains(t, "report", stdout, "1 failed")
				if strings.Contains(stderr, "interrupted with") || strings.Contains(stdout, "not finished") {
					t.Errorf("a failure reported as an interruption:\n%s%s", stdout, stderr)
				}
			} else {
				wantContains(t, "stderr", stderr, "interrupted with 1 cells not finished")
				wantContains(t, "report", stdout, "0 failed, 1 not finished")
			}
		})
	}
}

// roofsPath is the roof sidecar of the extract file name, in the extract
// directory's directory for release.
func roofsPath(extract, name string) string {
	return filepath.Join(extract, release, "roofs", name)
}

// roofRow is one sidecar row: a building's sampled sRGB roof colour, from
// npix pixels with a mean vegetation index ndvi.
func roofRow(id string, rgb [3]uint8, npix int, ndvi float64) string {
	return fmt.Sprintf(`{"id":%q,"rgb":[%d,%d,%d],"npix":%d,"ndvi":%g,"image":"m_4107363_ne_18_060_20220815","date":"2022-08-15"}`+"\n",
		id, rgb[0], rgb[1], rgb[2], npix, ndvi)
}

// wantRoofsSHA256 is the hash a manifest records for these sidecars, by
// name: SHA-256 over them in name order, each as its name, a zero byte and
// its bytes; empty for none.
func wantRoofsSHA256(sidecars map[string][]byte) string {
	if len(sidecars) == 0 {
		return ""
	}
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(sidecars)) {
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write(sidecars[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// linear is a colour as a baked mesh's COLOR_0 holds it: sRGB to linear,
// opaque.
func linear(c color.RGBA) [4]byte {
	f := func(u uint8) byte {
		v := float64(u) / 255
		if v <= 0.04045 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		return byte(math.Round(v * 255))
	}
	return [4]byte{f(c.R), f(c.G), f(c.B), 255}
}

// linearSet is the colours as a mesh's COLOR_0 holds them.
func linearSet(cs ...color.RGBA) map[[4]byte]bool {
	set := map[[4]byte]bool{}
	for _, c := range cs {
		set[linear(c)] = true
	}
	return set
}

// meshColors is the set of vertex colours (COLOR_0) of a glb's mesh.
func meshColors(t *testing.T, glb []byte) map[[4]byte]bool {
	t.Helper()
	if len(glb) < 28 || string(glb[:4]) != "glTF" || string(glb[16:20]) != "JSON" {
		t.Fatal("not a glb")
	}
	binAt := 20 + int(binary.LittleEndian.Uint32(glb[12:]))
	var doc struct {
		Nodes []struct {
			Name string
			Mesh *int
		}
		Meshes []struct {
			Primitives []struct{ Attributes map[string]int }
		}
		BufferViews []struct{ ByteOffset, ByteStride int }
		Accessors   []struct {
			BufferView        *int
			ByteOffset, Count int
		}
	}
	if err := json.Unmarshal(glb[20:binAt], &doc); err != nil {
		t.Fatal(err)
	}
	bin := glb[binAt+8:]
	got := map[[4]byte]bool{}
	for _, n := range doc.Nodes {
		if n.Name != "tile" || n.Mesh == nil {
			continue
		}
		acc := doc.Accessors[doc.Meshes[*n.Mesh].Primitives[0].Attributes["COLOR_0"]]
		view := doc.BufferViews[*acc.BufferView]
		for i := range acc.Count {
			at := view.ByteOffset + acc.ByteOffset + i*view.ByteStride
			got[[4]byte(bin[at:at+4])] = true
		}
	}
	if len(got) == 0 {
		t.Fatal("the glb has no mesh vertex colours")
	}
	return got
}

// leafColors is the vertex colours of the fixture's leaf in out, the mesh
// of all four buildings.
func leafColors(t *testing.T, out string) map[[4]byte]bool {
	t.Helper()
	glb, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(worldtiles.ContentPath(worldtiles.Meshes, fixtureLeaf))))
	if err != nil {
		t.Fatal(err)
	}
	return meshColors(t, glb)
}

// A cell reads the roof sidecar of each extract file it reads, merged into
// one set of colours, and its manifest records their hash.
func TestBakeWithRoofSidecar(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	red, teal := [3]uint8{200, 60, 40}, [3]uint8{40, 160, 150}
	// a's row is in the sidecar of its own extract file; b's has too few
	// pixels and d's is under trees, so they keep the defaults. c's row is
	// in another file's sidecar. The empty sidecars, zero bytes and a gzip
	// of nothing, hold no rows.
	sidecars := map[string][]byte{
		"c_-74_41.ndjson.gz": gzipped(t, []byte(roofRow("a", red, 40, 0.05)+roofRow("b", red, 3, 0.05)+roofRow("d", red, 400, 0.6))),
		"c_-75_41.ndjson.gz": gzipped(t, []byte(roofRow("c", teal, 25, 0.1))),
		"c_-75_40.ndjson.gz": nil,
		"c_-74_40.ndjson.gz": gzipped(t, nil),
	}
	for name, data := range sidecars {
		writeFile(t, roofsPath(extract, name), data)
	}
	// A sidecar of a file the cell does not read is neither used nor hashed.
	writeFile(t, roofsPath(extract, "c_-80_41.ndjson.gz"), gzipped(t, []byte(roofRow("b", teal, 40, 0.05))))

	stdout, _ := mustBake(t, bakeArgs(extract, out)...)
	ms := manifests(t, out)
	if len(ms) != 1 || len(ms[0].Tiles) != fixtureTiles {
		t.Fatalf("manifests %+v", ms)
	}
	if want := wantRoofsSHA256(sidecars); ms[0].RoofsSHA256 != want || len(want) != 64 {
		t.Errorf("manifest roofs_sha256 %q, want %q", ms[0].RoofsSHA256, want)
	}
	if ms[0].Report.RoofSampled != 2 {
		t.Errorf("manifest report %+v, want 2 buildings with a sampled roof", ms[0].Report)
	}
	roofs := worldtiles.Roofs{"a": {R: red[0], G: red[1], B: red[2]}, "c": {R: teal[0], G: teal[1], B: teal[2]}}
	aRoof, aWall, _ := roofs.Colors("a", "", 12)
	cRoof, cWall, _ := roofs.Colors("c", "", worldtiles.DefaultHeight)
	defRoof, defWall := worldtiles.DefaultColors()
	if got, want := leafColors(t, out), linearSet(aRoof, aWall, cRoof, cWall, defRoof, defWall); !maps.Equal(got, want) {
		t.Errorf("leaf vertex colours %v, want %v", slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
	}
	// Two sampled footprints are too few for a fallback colour.
	if ms[0].Report.HasFallbackRoof {
		t.Errorf("manifest report %+v, want no fallback roof", ms[0].Report)
	}
	wantContains(t, "report", stdout, "\nroofs       2 buildings with a sampled roof colour, 4 roof sidecar files read\n"+
		"fallback    0 baked cells coloured unsampled roofs with their median sampled roof colour, 1 kept the defaults\n")
}

// A cell with no sidecars bakes in the default colours and records no hash.
func TestMissingSidecarIsDefault(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, extract string){
		"no roofs directory": func(*testing.T, string) {},
		// a's row is in the sidecar of a file the cell does not read.
		"no sidecar of the cell's files": func(t *testing.T, extract string) {
			writeFile(t, roofsPath(extract, "c_-80_41.ndjson.gz"), gzipped(t, []byte(roofRow("a", [3]uint8{200, 60, 40}, 40, 0.05))))
		},
	} {
		t.Run(name, func(t *testing.T) {
			extract, out := extractDir(t), t.TempDir()
			setup(t, extract)
			stdout, _ := mustBake(t, bakeArgs(extract, out)...)
			ms := manifests(t, out)
			if len(ms) != 1 || len(ms[0].Tiles) != fixtureTiles || ms[0].RoofsSHA256 != "" || ms[0].Report.RoofSampled != 0 {
				t.Fatalf("manifests %+v", ms)
			}
			if got, want := leafColors(t, out), linearSet(worldtiles.DefaultColors()); !maps.Equal(got, want) {
				t.Errorf("leaf vertex colours %v, want the defaults %v", slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
			}
			wantContains(t, "report", stdout, "1 baked", "\nroofs       0 buildings with a sampled roof colour, 0 roof sidecar files read\n")
		})
	}
}

// A sidecar that exists but does not read fails its cell, naming the file.
func TestBadSidecarFailsCell(t *testing.T) {
	full := gzipped(t, []byte(roofRow("a", [3]uint8{200, 60, 40}, 40, 0.05)+roofRow("b", [3]uint8{200, 60, 40}, 40, 0.05)))
	for name, data := range map[string][]byte{
		"not gzip":     []byte(roofRow("a", [3]uint8{200, 60, 40}, 40, 0.05)),
		"truncated":    full[:len(full)-6],
		"bad row":      gzipped(t, []byte(`{"id":"a","rgb":[1,2]}`+"\n")),
		"not a row":    gzipped(t, []byte("roofs\n")),
		"bad checksum": append(slices.Clone(full[:len(full)-8]), 0, 0, 0, 0, 0, 0, 0, 0),
	} {
		t.Run(name, func(t *testing.T) {
			extract, out := extractDir(t), t.TempDir()
			bad := roofsPath(extract, "c_-75_41.ndjson.gz")
			writeFile(t, bad, data)
			code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out)...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, "cell 8-75-186: failed: "+bad+": ", "1 cells failed")
			wantContains(t, "report", stdout, "0 baked", "1 failed")
			if len(manifests(t, out)) != 0 {
				t.Error("the cell has a manifest")
			}
			if got := content(t, out); len(got) != 0 {
				t.Errorf("content files %v", slices.Sorted(maps.Keys(got)))
			}
		})
	}
}

// westRow is one building in the bake cell west of the fixture's, in the 1°
// cell [-75, -74) x [41, 42).
const westRow = `{"id":"w","type":"building","building_id":null,"height":10.0,"is_underground":false,"has_parts":false,"sources":["OpenStreetMap"],"geometry":{"type":"Polygon","coordinates":[[[-75.0000,41.0500],[-74.9999,41.0500],[-74.9999,41.0501],[-75.0000,41.0501],[-75.0000,41.0500]]]}}` + "\n"

// A cell whose roof sidecars have changed since its bake (added, rewritten
// or removed) is baked again; the others are skipped.
func TestResumeRebakesOnSidecarChange(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	// The cell west of the fixture's reads the 1° cells -76 and -75, the
	// fixture's -75 and -74, so only the fixture's cell reads c_-74_41.
	west := worldtiles.Tile{Level: worldtiles.BakeLevel, X: fixtureCell.X - 1, Y: fixtureCell.Y}
	writeFile(t, inRelease(extract, "c_-75_41.ndjson.gz"), gzipped(t, []byte(westRow)))
	writeFile(t, inRelease(extract, "c_-76_41.ndjson.gz"), nil)
	writeFile(t, inRelease(extract, "c_-76_40.ndjson.gz"), nil)
	args := bakeArgs(extract, out, "-bounds", "-74.6,41.04,-73.52,41.07")
	if got := worldtiles.TilesCovering(worldtiles.BakeLevel, -74.6, 41.04, -73.52, 41.07); !slices.Equal(got, []worldtiles.Tile{west, fixtureCell}) {
		t.Fatalf("cells %v", got)
	}
	stdout, _ := mustBake(t, args...)
	wantContains(t, "first report", stdout, "2 baked, 0 polar (beyond 85°, not baked), 0 skipped")
	westManifest := manifests(t, out)[0]
	if westManifest.Cell != west || westManifest.Report.Buildings != 1 || len(westManifest.Tiles) != fixtureTiles {
		t.Fatalf("west manifest %+v", westManifest)
	}
	// The west cell's files: its manifest and its glbs.
	westFiles := []string{"state/cells/" + cellName(west) + ".json"}
	westFiles = append(westFiles, slices.Collect(maps.Keys(glbPaths(westManifest)))...)
	if len(westFiles) != 1+fixtureTiles {
		t.Fatalf("the west cell's files %v", westFiles)
	}

	sidecar := roofsPath(extract, "c_-74_41.ndjson.gz")
	red, blue := [3]uint8{200, 60, 40}, [3]uint8{40, 60, 200}
	coloured := func(rgb [3]uint8) map[[4]byte]bool {
		roof, wall, _ := worldtiles.Roofs{"a": {R: rgb[0], G: rgb[1], B: rgb[2]}}.Colors("a", "", 12)
		defRoof, defWall := worldtiles.DefaultColors()
		return linearSet(roof, wall, defRoof, defWall)
	}
	old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	for _, step := range []struct {
		name   string
		change func(t *testing.T) []byte // the sidecar's bytes now, nil if none
		colors map[[4]byte]bool
	}{
		{"added", func(t *testing.T) []byte {
			data := gzipped(t, []byte(roofRow("a", red, 40, 0.05)))
			writeFile(t, sidecar, data)
			return data
		}, coloured(red)},
		{"rewritten", func(t *testing.T) []byte {
			data := gzipped(t, []byte(roofRow("a", blue, 40, 0.05)))
			writeFile(t, sidecar, data)
			return data
		}, coloured(blue)},
		{"removed", func(t *testing.T) []byte {
			if err := os.Remove(sidecar); err != nil {
				t.Fatal(err)
			}
			return nil
		}, linearSet(worldtiles.DefaultColors())},
	} {
		t.Run(step.name, func(t *testing.T) {
			before := files(t, out, "")
			for name := range before {
				if err := os.Chtimes(filepath.Join(out, name), old, old); err != nil {
					t.Fatal(err)
				}
			}
			data := step.change(t)
			stdout, _ := mustBake(t, args...)
			wantContains(t, "report", stdout, "1 baked (1 for changed roof sidecars), 0 polar (beyond 85°, not baked), 1 skipped")
			for _, name := range westFiles {
				info, err := os.Stat(filepath.Join(out, name))
				if err != nil || !info.ModTime().Equal(old) {
					t.Errorf("%s of the skipped cell was rewritten (%v)", name, err)
				}
			}
			ms := manifests(t, out)
			want := ""
			if data != nil {
				want = wantRoofsSHA256(map[string][]byte{"c_-74_41.ndjson.gz": data})
			}
			if len(ms) != 2 || ms[1].Cell != fixtureCell || ms[1].RoofsSHA256 != want || len(ms[1].Tiles) != fixtureTiles {
				t.Fatalf("manifests %+v, want the fixture cell's with roofs_sha256 %q", ms, want)
			}
			if got := leafColors(t, out); !maps.Equal(got, step.colors) {
				t.Errorf("leaf vertex colours %v, want %v", slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(step.colors)))
			}
		})
	}

	// With the sidecars unchanged, a rerun bakes nothing.
	stdout, _ = mustBake(t, args...)
	wantContains(t, "rerun report", stdout, "0 baked, 0 polar (beyond 85°, not baked), 2 skipped")

	// A cell rebaked for its sidecars keeps its attribution: another one
	// still needs -force.
	writeFile(t, sidecar, gzipped(t, []byte(roofRow("a", red, 40, 0.05))))
	before := files(t, out, "")
	code, stdout, stderr := cli(context.Background(), append(slices.Clone(args), "-attribution", "© Other Mapmakers")...)
	if code != 1 {
		t.Fatalf("another attribution: exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	wantContains(t, "stderr", stderr, "-force", "new -out")
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the refused run changed the dataset")
	}
}

// A sidecar that cannot be read when the run plans its cells sends the cell
// to be baked again, whose failure names it and leaves the cell as it was.
func TestUnreadableSidecarOnResume(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	before := files(t, out, "")
	bad := roofsPath(extract, "c_-74_41.ndjson.gz")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := cli(context.Background(), bakeArgs(extract, out)...)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	wantContains(t, "stderr", stderr, "cell 8-75-186: failed: "+bad+": ", "1 cells failed")
	wantContains(t, "report", stdout, "0 baked, 0 polar (beyond 85°, not baked), 0 skipped (already baked), 1 failed")
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the failed rebake changed the dataset")
	}
}

// The largest glb of a tileset is the first by level, x and y of those
// the same size, whatever order the cells finish in; each tileset has its
// own.
func TestRunStatsLargest(t *testing.T) {
	a := worldtiles.ManifestTile{Level: 15, X: 9690, Y: 23857, MeshBytes: 500, Leaf: true}
	b := worldtiles.ManifestTile{Level: 14, X: 4845, Y: 11928, MeshBytes: 500, SplatBytes: 300, Splats: 2}
	c := worldtiles.ManifestTile{Level: 13, X: 2422, Y: 5964, SplatBytes: 300, Splats: 3}
	small := worldtiles.ManifestTile{Level: 8, X: 75, Y: 186, SplatBytes: 100, Splats: 1}
	for _, order := range [][]worldtiles.ManifestTile{{a, b, c, small}, {small, c, b, a}, {b, a, c}} {
		s := newRunStats(worldtiles.Split)
		for _, mt := range order {
			s.add(cellResult{tileList: []worldtiles.ManifestTile{mt}})
		}
		want := map[worldtiles.Kind]largestTile{worldtiles.Meshes: {b.Tile(), 500}, worldtiles.Splats: {c.Tile(), 300}}
		if !reflect.DeepEqual(s.largest, want) {
			t.Errorf("order %v: largest %+v, want %+v", order, s.largest, want)
		}
		if got, want := largestLine(s.layout, s.largest), "meshes 14/4845/11928, 500 bytes; splats 13/2422/5964, 300 bytes"; got != want {
			t.Errorf("largest line %q, want %q", got, want)
		}
		if s.leaves != [4]int{3: 1} {
			t.Errorf("leaves %v, want the one at level 15", s.leaves)
		}
	}
	if got := largestLine(worldtiles.Split, nil); got != "none" {
		t.Errorf("largest line of nothing %q", got)
	}
	s := newRunStats(worldtiles.Split)
	s.add(cellResult{tileList: []worldtiles.ManifestTile{small}})
	if got := largestLine(s.layout, s.largest); got != "splats 8/75/186, 100 bytes" {
		t.Errorf("largest line %q, want the splat tileset's alone", got)
	}
}

// After the roofs line the report says how many baked cells coloured their
// unsampled roofs with a fallback colour and how many kept the defaults;
// polar and failed cells are neither.
func TestReportFallbackLine(t *testing.T) {
	fallback := worldtiles.CellReport{RoofSampled: 60, HasFallbackRoof: true, FallbackRoof: [3]uint8{29, 120, 110}}
	for _, c := range []struct {
		cells []cellResult
		want  string
	}{
		{
			[]cellResult{
				{report: fallback},
				{report: worldtiles.CellReport{RoofSampled: 50, HasFallbackRoof: true, FallbackRoof: [3]uint8{90, 90, 90}}},
				{report: worldtiles.CellReport{RoofSampled: 7}},
				{report: worldtiles.CellReport{SkippedPolar: true}},
				{report: fallback, err: errors.New("bake: failed")},
			},
			"\nroofs       117 buildings with a sampled roof colour, 0 roof sidecar files read\n" +
				"fallback    2 baked cells coloured unsampled roofs with their median sampled roof colour, 1 kept the defaults\n",
		},
		{
			[]cellResult{{report: fallback}},
			"\nfallback    1 baked cell coloured unsampled roofs with their median sampled roof colour, 0 kept the defaults\n",
		},
		{
			nil,
			"\nfallback    0 baked cells coloured unsampled roofs with their median sampled roof colour, 0 kept the defaults\n",
		},
	} {
		s := newRunStats(worldtiles.Split)
		for _, r := range c.cells {
			s.add(r)
		}
		var b strings.Builder
		printReport(&b, s, t.TempDir(), nil, overviewResult{}, generator, fixtureCredit, time.Second)
		wantContains(t, "report", b.String(), c.want)
	}
}

// A dataset of bake version 4 (whose meshes do not say which building is
// which) or 5 (v0.8.0's, whose tiles all carry one attribution), which this
// code no longer writes, is not mixed with version 6 tiles, with or without
// credit flags: the bake version is checked before the credits.
func TestVersionMismatchRefused(t *testing.T) {
	for _, version := range []int{4, 5} {
		t.Run(strconv.Itoa(version), func(t *testing.T) {
			extract, out := extractDir(t), t.TempDir()
			if err := worldtiles.WriteManifest(out, worldtiles.Manifest{Release: release, BakeVersion: version, Layout: worldtiles.Split, Attribution: "© OpenStreetMap contributors, Overture Maps Foundation", Cell: fixtureCell}); err != nil {
				t.Fatal(err)
			}
			before := files(t, out, "")
			for name, args := range map[string][]string{
				"bake":         bakeArgs(extract, out),
				"tileset only": {"-out", out, "-release", release, "-tileset-only"},
				"-credit":      bakeArgs(extract, out, "-credit", "Roof colours: USDA NAIP"),
				"-attribution": bakeArgs(extract, out, "-attribution", "© Test"),
			} {
				t.Run(name, func(t *testing.T) {
					code, stdout, stderr := cli(context.Background(), args...)
					if code != 1 {
						t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
					}
					want := fmt.Sprintf("ntmaps-buildings: %s holds cells baked for release %s bake version %d (%s), not release %s bake version 6: use a new -out for a new release or bake version\n",
						out, release, version, worldtiles.ManifestPath(out, fixtureCell), release)
					if stderr != want {
						t.Errorf("stderr %q, want %q", stderr, want)
					}
					if !reflect.DeepEqual(files(t, out, ""), before) {
						t.Error("the refused run changed the dataset")
					}
				})
			}
		})
	}
}

// -bake-version is at least the format this code writes, so an old command
// line cannot write the new format under an old version's label.
func TestBakeVersionBelowFormatRefused(t *testing.T) {
	if worldtiles.FormatVersion != 6 {
		t.Fatalf("FormatVersion %d, want 6", worldtiles.FormatVersion)
	}
	extract, out := extractDir(t), t.TempDir()
	for name, args := range map[string][]string{
		"bake":         bakeArgs(extract, out, "-bake-version", "5"),
		"tileset only": {"-out", out, "-release", release, "-tileset-only", "-bake-version", "5"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), args...)
			if code != 2 {
				t.Fatalf("exit %d, want 2\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, "-bake-version 5", "want 6 or more")
			if got := files(t, out, ""); len(got) != 0 {
				t.Errorf("the refused run wrote %v", slices.Sorted(maps.Keys(got)))
			}
		})
	}
	// The default is the format version.
	mustBake(t, bakeArgs(extract, out)...)
	if ms := manifests(t, out); len(ms) != 1 || ms[0].BakeVersion != worldtiles.FormatVersion {
		t.Fatalf("manifests %+v, want one of bake version %d", ms, worldtiles.FormatVersion)
	}
}

// A cell keeps only the sidecar rows of the features it loaded, by their
// ids and their parent buildings' ids; the hash is still over every byte
// of the sidecars.
func TestLoadRoofsKeepsCellRows(t *testing.T) {
	dir := t.TempDir()
	red := [3]uint8{200, 60, 40}
	sidecars := map[string][]byte{
		"c_-74_41.ndjson.gz": gzipped(t, []byte(roofRow("a", red, 40, 0.05)+roofRow("x", red, 40, 0.05)+roofRow("p", red, 40, 0.05))),
		"c_-75_41.ndjson.gz": gzipped(t, []byte(roofRow("p1", red, 40, 0.05)+roofRow("y", red, 40, 0.05))),
	}
	for name, data := range sidecars {
		writeFile(t, filepath.Join(dir, name), data)
	}
	features := []worldtiles.Feature{
		{ID: "a", Type: "building"},
		{ID: "p1", Type: "building_part", BuildingID: "p"},
		{ID: "q1", Type: "building_part", BuildingID: "q"}, // no row
	}
	roofs, read, sum, err := loadRoofs(dir, slices.Collect(maps.Keys(sidecars)), featureIDs(features))
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(roofs)); !slices.Equal(got, []string{"a", "p", "p1"}) {
		t.Errorf("rows kept for %v, want a, p and p1", got)
	}
	if want := []string{"c_-74_41.ndjson.gz", "c_-75_41.ndjson.gz"}; !slices.Equal(read, want) {
		t.Errorf("read %v, want %v", read, want)
	}
	if want := wantRoofsSHA256(sidecars); sum != want {
		t.Errorf("sum %q, want %q over the raw bytes", sum, want)
	}
}

// Before it hashes the roof sidecars of the cells already baked, a run says
// so; a first run and a -force run hash none.
func TestCheckingSidecarsLine(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	const line = "checking roof sidecars for "
	if _, stderr := mustBake(t, bakeArgs(extract, out)...); strings.Contains(stderr, line) {
		t.Errorf("first run:\n%s", stderr)
	}
	_, stderr := mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "stderr", stderr, line+"1 cells\n")
	if _, stderr := mustBake(t, bakeArgs(extract, out, "-force")...); strings.Contains(stderr, line) {
		t.Errorf("-force run:\n%s", stderr)
	}
}

// A box that ends exactly on a cell boundary takes in the cells it reaches
// into and none beyond its east or north edge.
func TestCellsInEndsAtItsEastAndNorthEdges(t *testing.T) {
	name := func(ts []worldtiles.Tile) []string {
		var out []string
		for _, c := range ts {
			out = append(out, fmt.Sprintf("%d-%d-%d", c.Level, c.X, c.Y))
		}
		return out
	}
	for _, tc := range []struct {
		b    box
		want []string
	}{
		// Longitude 0 and latitude 0 are cell boundaries.
		{box{west: -1, south: -0.5, east: 0, north: 0}, []string{"8-127-127"}},
		{box{west: 0, south: 0, east: 1, north: 0.5}, []string{"8-128-128"}},
		// Across the boundary, both sides.
		{box{west: -1, south: 0.1, east: 1, north: 0.5}, []string{"8-127-128", "8-128-128"}},
		// Whole cells: 1.40625 degrees wide, 0.703125 tall.
		{box{west: 0, south: 0, east: 2.8125, north: 0.703125}, []string{"8-128-128", "8-129-128"}},
		// The world's own edges are no cell's boundary to fall beyond.
		{box{west: 179, south: 89.5, east: 180, north: 90}, []string{"8-255-255"}},
	} {
		if got := name(cellsIn(tc.b)); !slices.Equal(got, tc.want) {
			t.Errorf("%+v: cells %v, want %v", tc.b, got, tc.want)
		}
	}
}

// A cell baked with -allow-missing while an extract file was not there
// names the file in its manifest, and is baked again, without -force, once
// the file exists; until then it is skipped as any baked cell is.
func TestCellBakedWithoutAFileIsBakedAgainWhenItArrives(t *testing.T) {
	extract, out := t.TempDir(), t.TempDir()
	// Only an empty corner is extracted yet: the cell is baked as if the
	// rest were ocean.
	writeFile(t, inRelease(extract, "c_-75_40.ndjson.gz"), gzipped(t, nil))
	stdout, _ := mustBake(t, bakeArgs(extract, out, "-allow-missing")...)
	ms := manifests(t, out)
	if len(ms) != 1 || len(ms[0].Tiles) != 0 || len(ms[0].ExtractAbsent) != 3 || !slices.IsSorted(ms[0].ExtractAbsent) {
		t.Fatalf("manifests %+v, want one empty cell naming the three absent files", ms)
	}
	wantContains(t, "report", stdout, "1 baked", "3 absent")
	stdout, _ = mustBake(t, bakeArgs(extract, out, "-allow-missing")...)
	wantContains(t, "report", stdout, "0 baked", "1 skipped")

	// The file with the buildings arrives.
	writeFile(t, inRelease(extract, "c_-74_41.ndjson.gz"), gzipped(t, fixtureRows(t)))
	stdout, _ = mustBake(t, bakeArgs(extract, out, "-allow-missing")...)
	ms = manifests(t, out)
	if len(ms) != 1 || len(ms[0].Tiles) != fixtureTiles || len(ms[0].ExtractAbsent) != 2 {
		t.Fatalf("after the file arrived: manifests %+v, want the cell baked with its buildings", ms)
	}
	wantContains(t, "report", stdout, "1 baked", "4 buildings in 5 tiles")
	// Nothing new: skipped again.
	stdout, _ = mustBake(t, bakeArgs(extract, out, "-allow-missing")...)
	wantContains(t, "report", stdout, "0 baked", "1 skipped")

	// A cell baked with every file there names none.
	full := t.TempDir()
	mustBake(t, bakeArgs(extractDir(t), full)...)
	if ms := manifests(t, full); len(ms) != 1 || ms[0].ExtractAbsent != nil {
		t.Errorf("a cell baked with all its files names %v as absent", ms[0].ExtractAbsent)
	}
}
