package main

import (
	"bytes"
	"context"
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

// overviewTiles reads the dataset's overview record, which must exist.
func overviewTiles(t *testing.T, out string) []worldtiles.OverviewTile {
	t.Helper()
	tiles, _, ok, err := worldtiles.ReadOverview(out)
	if err != nil || !ok {
		t.Fatalf("overview record: present %v, err %v", ok, err)
	}
	return tiles
}

// fixtureOverview are the overview tiles above the fixture's cell, as the
// record lists them: levels 0 to 7.
func fixtureOverview() []worldtiles.Tile {
	var tiles []worldtiles.Tile
	for level := worldtiles.MinOverviewLevel; level < worldtiles.MinContentLevel; level++ {
		tiles = append(tiles, fixtureCell.Ancestor(level))
	}
	return tiles
}

// rootSubtree is the root subtree of a tileset of the dataset in out.
func rootSubtree(t *testing.T, out string, kind worldtiles.Kind) []byte {
	t.Helper()
	return subtrees(t, out)[worldtiles.SubtreePath(kind, worldtiles.Tile{})]
}

// tileSet is a set of the tiles.
func tileSet(tiles ...worldtiles.Tile) map[worldtiles.Tile]bool {
	set := map[worldtiles.Tile]bool{}
	for _, tile := range tiles {
		set[tile] = true
	}
	return set
}

// A bake keeps each cell's squares, builds the overview tiles above the
// cells from them, in the splat tileset, records them, and marks them in
// the tilesets.
func TestOverviewBaked(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	stdout, _ := mustBake(t, bakeArgs(extract, out)...)

	state := files(t, out, "state")
	if got, want := slices.Sorted(maps.Keys(state)), []string{"state/cells/8-75-186.json", "state/overview.json", "state/overview/8-75-186.squares.gz"}; !slices.Equal(got, want) {
		t.Fatalf("state files %v, want %v", got, want)
	}
	squares, err := worldtiles.ReadSquares(out, fixtureCell)
	if err != nil {
		t.Fatal(err)
	}
	m := manifests(t, out)[0]
	if m.Tiles[0].Tile() != fixtureCell || len(squares) != m.Tiles[0].Splats {
		t.Fatalf("%d squares kept for a level-8 tile of %d splats", len(squares), m.Tiles[0].Splats)
	}

	tiles := overviewTiles(t, out)
	glbs := content(t, out)
	if len(tiles) != fixtureOverviewTiles || len(glbs) != fixtureTiles+fixtureOverviewTiles {
		t.Fatalf("%d overview tiles and %d content files, want %d and %d", len(tiles), len(glbs), fixtureOverviewTiles, fixtureTiles+fixtureOverviewTiles)
	}
	bytesTotal, splats := 0, 0
	for i, want := range fixtureOverview() {
		ot := tiles[i]
		p := worldtiles.ContentPath(worldtiles.Splats, want)
		glb := glbs[p]
		if ot.Tile() != want || ot.Bytes != len(glb) || ot.Bytes == 0 || ot.Splats < 1 || ot.Splats > len(squares) {
			t.Errorf("overview tile %+v: want %v, a %d byte glb, 1 to %d splats", ot, want, len(glb), len(squares))
		}
		if gen, cr := glbAsset(t, glb); gen != glbGenerator || cr != defaultAttribution {
			t.Errorf("%s: generator %q, copyright %q", p, gen, cr)
		}
		if _, mesh := glbs[worldtiles.ContentPath(worldtiles.Meshes, want)]; mesh || !strings.HasPrefix(p, fmt.Sprintf("splats/content/%d/", want.Level)) {
			t.Errorf("overview tile %v: its glb is %s, and one is in the mesh tileset: %v", want, p, mesh)
		}
		bytesTotal += ot.Bytes
		splats += ot.Splats
		wantContains(t, "report", stdout, fmt.Sprintf("\nsplats L%-4d1 tile, %d bytes, %d splats\n", ot.Level, ot.Bytes, ot.Splats))
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor(fixtureCell)) {
		t.Fatalf("subtrees %v", got)
	}
	// Both root subtrees mark the cell and the tiles above it; the splat
	// tileset's alone has the overview tiles as content.
	overview := tileSet(fixtureOverview()...)
	if want := worldtiles.EncodeSubtree(worldtiles.Tile{}, tileSet(fixtureCell), overview); !bytes.Equal(rootSubtree(t, out, worldtiles.Splats), want) {
		t.Error("the splat tileset's root subtree does not mark the cell and the overview tiles above it")
	}
	if want := worldtiles.EncodeSubtree(worldtiles.Tile{}, tileSet(fixtureCell), nil); !bytes.Equal(rootSubtree(t, out, worldtiles.Meshes), want) {
		t.Error("the mesh tileset's root subtree does not mark the cell, and no content")
	}
	if exists(filepath.Join(out, ".tmp")) {
		t.Error(".tmp left behind")
	}

	// The dataset's totals are what is uploaded: the cells' glbs and the
	// overview's.
	cellBytes, meshBytes, splatBytes := 0, 0, 0
	for _, mt := range m.Tiles {
		cellBytes += mt.MeshBytes + mt.SplatBytes
		meshBytes += mt.MeshBytes
		splatBytes += mt.SplatBytes
	}
	dataset := fmt.Sprintf("\ndataset     1 cells, 4 buildings; meshes: 1 tile, %d bytes; splats: 12 tiles, %d bytes\n", meshBytes, splatBytes+bytesTotal)
	wantContains(t, "report", stdout,
		fmt.Sprintf("\noverview    8 tiles, %d bytes, %d splats at levels 0 to 7\n", bytesTotal, splats),
		fmt.Sprintf("\nthis run    4 buildings in 5 tiles, %d bytes", cellBytes),
		dataset, uploadLine(t, out, 4))
	if i, j := strings.Index(stdout, "\nsplats L0 "), strings.Index(stdout, "\nsplats L8 "); i < 0 || j < i {
		t.Errorf("the splat tileset's levels are not listed from 0:\n%s", stdout)
	}

	// A rerun bakes no cell and keeps the overview as it is.
	before := files(t, out, "")
	stdout, _ = mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "second report", stdout,
		fmt.Sprintf("\noverview    8 tiles, %d bytes, %d splats at levels 0 to 7 (kept: no cell was baked)\n", bytesTotal, splats),
		dataset, uploadLine(t, out, 4))
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the rerun changed the dataset's files")
	}

	// -tileset-only builds the overview again, to the same bytes.
	for _, name := range []string{"state/overview.json", worldtiles.ContentPath(worldtiles.Splats, fixtureCell.Ancestor(5))} {
		if err := os.Remove(filepath.Join(out, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	stray := worldtiles.Tile{Level: 6, X: 1, Y: 2}
	writeFile(t, filepath.Join(out, filepath.FromSlash(worldtiles.ContentPath(worldtiles.Splats, stray))), []byte("old overview tile"))
	note := filepath.Join(out, "splats", "content", "6", "notes.txt")
	writeFile(t, note, []byte("not a tile"))
	stdout, _ = mustBake(t, "-out", out, "-release", release, "-tileset-only")
	wantContains(t, "tileset-only report", stdout,
		fmt.Sprintf("\noverview    8 tiles, %d bytes, %d splats at levels 0 to 7\n", bytesTotal, splats), dataset)
	if !exists(note) {
		t.Error("a file that is not a tile was removed")
	}
	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("-tileset-only did not put the overview back as it was")
	}

	// A record of a baker that made levels 4 to 7 alone does not count as
	// the overview: the next run builds it in full, without baking a cell.
	short, layout, _, err := worldtiles.ReadOverview(out)
	if err != nil {
		t.Fatal(err)
	}
	short = slices.DeleteFunc(short, func(ot worldtiles.OverviewTile) bool { return ot.Level < 4 })
	if err := worldtiles.WriteOverview(out, layout, short); err != nil {
		t.Fatal(err)
	}
	stdout, _ = mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "report over an older overview", stdout, "0 baked", "1 skipped",
		fmt.Sprintf("\noverview    8 tiles, %d bytes, %d splats at levels 0 to 7\n", bytesTotal, splats))
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the older overview was not built up to level 0")
	}

	// A run that stopped before the overview was built (no record) builds
	// it on the next run, without baking a cell.
	if err := os.Remove(filepath.Join(out, "state", "overview.json")); err != nil {
		t.Fatal(err)
	}
	stdout, _ = mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "resumed report", stdout, "0 baked", "1 skipped",
		fmt.Sprintf("\noverview    8 tiles, %d bytes, %d splats at levels 0 to 7\n", bytesTotal, splats), "\nsplats L4 ")
	if strings.Contains(stdout, "\nsplats L8 ") {
		t.Errorf("a run that baked no cell reports level 8:\n%s", stdout)
	}
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("the resumed run did not put the overview back as it was")
	}
}

// A cell baked again with no buildings loses its squares, and the
// overview tiles above it go.
func TestOverviewRemovedWithBuildings(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	if !exists(worldtiles.SquaresPath(out, fixtureCell)) || len(overviewTiles(t, out)) != fixtureOverviewTiles {
		t.Fatal("no overview to remove")
	}
	stdout, _ := mustBake(t, bakeArgs(emptyExtract(t), out, "-force", "-allow-missing")...)
	if exists(worldtiles.SquaresPath(out, fixtureCell)) {
		t.Error("the cell's squares are still there")
	}
	if got := content(t, out); len(got) != 0 {
		t.Errorf("content files %v, want none", slices.Sorted(maps.Keys(got)))
	}
	if tiles := overviewTiles(t, out); len(tiles) != 0 {
		t.Errorf("overview tiles %+v, want none", tiles)
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor()) {
		t.Errorf("subtrees %v, want the roots' only", got)
	}
	for _, kind := range testKinds {
		if !bytes.Equal(rootSubtree(t, out, kind), worldtiles.EncodeSubtree(worldtiles.Tile{}, nil, nil)) {
			t.Errorf("%s: the root subtree still marks something", kind)
		}
	}
	wantContains(t, "report", stdout, "\noverview    0 tiles, 0 bytes, 0 splats at levels 0 to 7\n",
		"\ndataset     1 cells, 0 buildings; meshes: 0 tiles, 0 bytes; splats: 0 tiles, 0 bytes\n", uploadLine(t, out, 0))
}

// A cell whose tiles are there but whose squares are not cannot be put in
// the overview: the run fails, the cells' tiles stay in the tileset, and
// baking the cell again mends it.
func TestOverviewMissingSquares(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	before := files(t, out, "")
	for _, p := range []string{worldtiles.SquaresPath(out, fixtureCell), worldtiles.OverviewPath(out)} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	for name, args := range map[string][]string{
		"bake":         bakeArgs(extract, out),
		"tileset only": {"-out", out, "-release", release, "-tileset-only"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := cli(context.Background(), args...)
			if code != 1 {
				t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
			}
			wantContains(t, "stderr", stderr, "ntmaps-buildings: overview: ", "8-75-186.squares.gz", "-force", "the cells' tiles are in the tilesets without the overview levels")
			wantContains(t, "report", stdout, "\noverview    not built: the splat tileset has no levels 0 to 7\n", "\ndataset     1 cells, 4 buildings; meshes: 1 tile, ", "; splats: 4 tiles, ")
			if exists(worldtiles.OverviewPath(out)) {
				t.Error("an overview that failed is recorded")
			}
			// The tileset is valid without the overview.
			if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor(fixtureCell)) {
				t.Errorf("subtrees %v", got)
			}
			for _, kind := range testKinds {
				if !bytes.Equal(rootSubtree(t, out, kind), worldtiles.EncodeSubtree(worldtiles.Tile{}, tileSet(fixtureCell), nil)) {
					t.Errorf("%s: the root subtree marks more than the cell", kind)
				}
			}
			for p := range glbPaths(manifests(t, out)[0]) {
				if !bytes.Equal(content(t, out)[p], before[p]) {
					t.Errorf("%s changed", p)
				}
			}
			if exists(filepath.Join(out, ".tmp")) {
				t.Error(".tmp left behind")
			}
		})
	}
	mustBake(t, bakeArgs(extract, out, "-force")...)
	if !reflect.DeepEqual(files(t, out, ""), before) {
		t.Error("baking the cell again did not mend the dataset")
	}
}

// Squares left by a bake that never wrote its manifest are not the
// dataset's: the overview is built from the cells that have manifests.
func TestOverviewIgnoresSquaresWithoutManifest(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	mustBake(t, bakeArgs(extract, out)...)
	before := files(t, out, "")
	squares, err := worldtiles.ReadSquares(out, fixtureCell)
	if err != nil {
		t.Fatal(err)
	}
	other := worldtiles.Tile{Level: 8, X: 3, Y: 100}
	if err := worldtiles.WriteSquares(out, other, squares); err != nil {
		t.Fatal(err)
	}
	mustBake(t, "-out", out, "-release", release, "-tileset-only")
	after := files(t, out, "")
	delete(after, "state/overview/8-3-100.squares.gz")
	if !reflect.DeepEqual(after, before) {
		t.Error("squares with no manifest changed the dataset")
	}
}

// A run interrupted after a cell was baked and before the overview was
// built says plainly that the tileset has no overview levels and how to
// get them; the next run builds them without baking the cell again.
func TestOverviewInterrupted(t *testing.T) {
	extract, out := extractDir(t), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setBakeCell(t, func(ctx context.Context, cell worldtiles.Tile, bs []worldtiles.Building, o worldtiles.BakeOptions) ([]worldtiles.TileResult, worldtiles.CellReport, error) {
		res, rep, err := worldtiles.BakeCell(ctx, cell, bs, o)
		cancel() // the cell is done; the overview is not started
		return res, rep, err
	})
	code, stdout, stderr := cli(ctx, bakeArgs(extract, out)...)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, stdout, stderr)
	}
	wantContains(t, "report", stdout, "1 baked", "\noverview    not built: the splat tileset has no levels 0 to 7\n", "\ndataset     1 cells, 4 buildings; meshes: 1 tile, ", "; splats: 4 tiles, ")
	wantContains(t, "stderr", stderr, "ntmaps-buildings: overview: interrupted before the overview levels (0 to 7) were built", "run the same command again", "no cell is baked again")
	if strings.Contains(stderr, "fix the cause") {
		t.Errorf("an interrupt is reported as a fault:\n%s", stderr)
	}
	if exists(worldtiles.OverviewPath(out)) || len(manifests(t, out)) != 1 {
		t.Error("want the cell's manifest and no overview record")
	}
	if got := checkTileset(t, out); !reflect.DeepEqual(got, subtreesFor(fixtureCell)) {
		t.Errorf("subtrees %v", got)
	}
	if exists(filepath.Join(out, ".tmp")) {
		t.Error(".tmp left behind")
	}

	stdout, _ = mustBake(t, bakeArgs(extract, out)...)
	wantContains(t, "resumed report", stdout, "0 baked", "1 skipped", "\noverview    8 tiles, ")
	if len(overviewTiles(t, out)) != fixtureOverviewTiles {
		t.Error("the next run did not build the overview")
	}
}
