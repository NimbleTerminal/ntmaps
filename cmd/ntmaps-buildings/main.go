// Command ntmaps-buildings bakes Overture Maps buildings, from the extract
// files scripts/overture-extract.sh writes, into a world-wide OGC 3D Tiles
// dataset on disk.
//
//	ntmaps-buildings -extract <dir> -out <dir> -release 2026-11-18.0 \
//	    -bounds west,south,east,north -dem planet.pmtiles
//
// The extract directory, the -out of scripts/overture-extract.sh, holds a
// directory per release, and the command reads the one named by -release:
// <extract>/<release> holds one c_<lon>_<lat>.ndjson.gz file per 1° cell,
// named for its west and south edges; the extract writes a file, empty if
// need be, for every 1° cell it covers. A bake cell that needs a file that
// does not exist fails, unless -allow-missing treats it as a cell with no
// rows (ocean). The command first prints the files the bounds need.
//
// Roof colours come from the sidecars scripts/naip-roofs.py writes,
// <extract>/<release>/roofs/c_<lon>_<lat>.ndjson.gz, named as the extract
// files are. A cell reads the sidecar of each extract file it reads and
// merges their rows. A sidecar that does not exist leaves its buildings in
// the default colours; one that does not read fails the cell.
//
// A building is Gaussian splats from far away and a mesh from the level its
// size gives it. A dataset has one of two layouts (-layout). The default,
// single, is one tileset whose tiles hold both kinds together, a tile's
// mesh and its splats in one glb, so that a viewer swaps them for the
// tile's children in one step:
//
//	<out>/tileset.json
//	<out>/content/<L>/<x>/<y>.glb           levels 0 to 15
//	<out>/subtrees/<L>/<x>/<y>.subtree
//	<out>/state/                            the generator's own
//
// The other, split, is two tilesets over the same tiles and a root that
// names both, for CesiumJS, which takes a tileset to be all splats or all
// meshes and opens the two side by side:
//
//	<out>/tileset.json                      the root: both, as external tilesets
//	<out>/meshes/tileset.json               the mesh tileset
//	<out>/meshes/content/<L>/<x>/<y>.glb    levels 12 to 15
//	<out>/meshes/subtrees/<L>/<x>/<y>.subtree
//	<out>/splats/tileset.json               the splat tileset
//	<out>/splats/content/<L>/<x>/<y>.glb    levels 0 to 14
//	<out>/splats/subtrees/<L>/<x>/<y>.subtree
//	<out>/state/                            the generator's own
//
// Both tilesets of a split dataset refine by replacement with the same
// geometric errors, so a viewer that gives them the same screen-space error
// hands over from one to the other at the same distance; but they load on
// their own, so a tile's splats can be gone before its mesh has come. The
// tiles, their meshes and their splats are the same in both layouts.
//
// The work is done in level-8 bake cells, several at once (-workers),
// levels 8 to 15 of each, down to the leaves: a tile at levels 12 to 14
// with at most 50 buildings is a leaf, where every building is a mesh and
// no tile is below, and the rest end at level 15. A cell is baked in memory
// and its tiles written under <out>/.tmp; only then is its old manifest
// removed, its content areas (<out>/content, or <out>/meshes/content and
// <out>/splats/content) made to hold exactly the new tiles, the squares its
// level-8 tile was merged into kept under <out>/state/overview, and its new
// manifest written under <out>/state/cells. The manifest records what each
// tile holds and a hash of the roof sidecars the cell read. A cell with a
// manifest is skipped unless -force or its sidecars have changed since
// (added, rewritten or removed), so a run that stops is resumed by running
// the same command again, and a failed rebake leaves the cell as it was.
//
// After the cells comes the overview: levels 0 to 7, splats alone, whose
// tiles span several cells, are built from the kept squares of every cell
// in <out> that has a manifest, and recorded in <out>/state/overview.json.
// It is built in full whenever a cell was baked or there is no record (a
// run that stopped before it finished), and by -tileset-only; otherwise it
// is kept. If it fails, the run fails, the cells stay baked and in the
// dataset without the overview levels, and the next run builds it without
// baking a cell. Last, every tileset.json and subtree is rewritten from
// every manifest in <out> and the overview's record, so regions baked at
// different times make one dataset. tileset.json with content/ and
// subtrees/, or with meshes/ and splats/, is what is uploaded; state/ and
// .tmp/ are the generator's own and are not.
//
// A dataset holds one release, bake version (-bake-version, by default and
// at least worldtiles.FormatVersion, 5 for this format), layout and
// attribution, which every manifest records. A run for another release or
// bake version is refused (use a new -out), and so is a run with another
// -layout; a run that names none keeps the dataset's, and a manifest
// written before there was a choice is a split dataset's. A run with
// another -attribution, which is in every glb, is refused unless it rebakes
// with -force every cell baked with the old one; a rebake for changed
// sidecars does not count. If a cell retains the old credit, the run stops
// before rebuilding the overview or tileset indexes. Retry with the same
// -force and -attribution flags. A glb names the bake version and not the release
// ("ntmaps-buildings b5"), so a tile a new release leaves unchanged is the
// same bytes; the tileset.json files and the manifests name both.
//
// Ground comes from a Terrarium PMTiles DEM (-dem, a file or an http(s)
// URL); without one every building stands on 0 m.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// bakeCell is worldtiles.BakeCell; tests replace it to make a cell fail.
var bakeCell = worldtiles.BakeCell

// defaultAttribution credits the building extract used by every new dataset.
// It names every source in the buildings theme of Overture's release
// 2026-11-18.0, so it holds for a bake of any area. For a later release,
// compare it with docs.overturemaps.org/attribution. It has no semicolon or
// vertical bar, which some servers reserve as separators.
const defaultAttribution = "© OpenStreetMap contributors, Overture Maps Foundation, Microsoft, Google Open Buildings, Esri Community Maps contributors (CC BY 4.0), Qian Shi et al. (doi:10.5281/zenodo.8174931, CC BY 4.0), USGS 3D Elevation Program. Work derived from BTN 2024 ign.es (CC BY 4.0). Contains information licensed under the Open Government Licence – Vancouver from the City of Vancouver, BC, Canada. Sources are listed at docs.overturemaps.org/attribution. Buildings: ODbL."

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The first signal lets the cells in flight stop cleanly; a second one
	// ends the process at once, which is safe too: unfinished cells have no
	// manifest and are baked again.
	go func() {
		<-ctx.Done()
		stop()
	}()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// box is a west, south, east, north box in degrees.
type box struct{ west, south, east, north float64 }

// parseBounds reads "west,south,east,north": four finite numbers, west <
// east and south < north, inside ±180 and ±90.
func parseBounds(s string) (box, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return box{}, fmt.Errorf("-bounds wants west,south,east,north, got %q", s)
	}
	var v [4]float64
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return box{}, fmt.Errorf("-bounds: %q is not a number", p)
		}
		v[i] = f
	}
	b := box{v[0], v[1], v[2], v[3]}
	if !(b.west < b.east) || !(b.south < b.north) || b.west < -180 || b.east > 180 || b.south < -90 || b.north > 90 {
		return box{}, fmt.Errorf("-bounds %s: want west < east and south < north, inside ±180 and ±90", s)
	}
	return b, nil
}

// checkManifests refuses a dataset baked for another release or bake
// version: its tiles would be mixed with this run's. It refuses one with
// cells baked with another attribution, which is written into every glb,
// unless this run rebakes each of those cells: rebake holds the cells
// inside -bounds when -force is given. A cell rebaked only because its
// roof sidecars changed is not in rebake, so its attribution must already
// match the run's.
func checkManifests(ms []worldtiles.Manifest, out, release string, bakeVersion int, attribution string, rebake map[worldtiles.Tile]bool) error {
	for _, m := range ms {
		if m.Release != release || m.BakeVersion != bakeVersion {
			return fmt.Errorf("%s holds cells baked for release %s bake version %d (%s), not release %s bake version %d: use a new -out for a new release or bake version",
				out, m.Release, m.BakeVersion, worldtiles.ManifestPath(out, m.Cell), release, bakeVersion)
		}
	}
	for _, m := range ms {
		if m.Attribution != attribution && !rebake[m.Cell] {
			return fmt.Errorf("%s holds cells baked with attribution %q (%s), not this run's -attribution %q: the attribution is in every glb, so rebake those cells with -force and -bounds covering them, or use a new -out",
				out, m.Attribution, worldtiles.ManifestPath(out, m.Cell), attribution)
		}
	}
	return nil
}

// cellsIn is the level-8 cells with some of b inside them. The box ends at
// its east and north edges: one that ends exactly on a cell boundary, as
// whole and half degrees often do, takes in nothing of the cells beyond,
// which worldtiles.TilesCovering counts as touched.
func cellsIn(b box) []worldtiles.Tile {
	var out []worldtiles.Tile
	for _, c := range worldtiles.TilesCovering(worldtiles.BakeLevel, b.west, b.south, b.east, b.north) {
		if c.West() < b.east && c.South() < b.north {
			out = append(out, c)
		}
	}
	return out
}

// datasetLayout is the layout the dataset in out records: its manifests',
// or, with none, its overview record's; "" for a dataset that records
// none, a new one. Manifests of two layouts, which no run leaves, are an
// error.
func datasetLayout(ms []worldtiles.Manifest, out string) (worldtiles.Layout, error) {
	for _, m := range ms {
		if m.Layout != ms[0].Layout {
			return "", fmt.Errorf("%s holds cells of the %s layout (%s) and of the %s layout (%s): bake again into a new -out",
				out, ms[0].Layout, worldtiles.ManifestPath(out, ms[0].Cell), m.Layout, worldtiles.ManifestPath(out, m.Cell))
		}
	}
	if len(ms) > 0 {
		return ms[0].Layout, nil
	}
	if _, layout, ok, err := worldtiles.ReadOverview(out); err == nil && ok {
		return layout, nil
	}
	return "", nil
}

// tilesets is how a message names the dataset's tilesets: one, or two.
func tilesets(layout worldtiles.Layout) string {
	if layout == worldtiles.Split {
		return "tilesets"
	}
	return "tileset"
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	start := time.Now()
	flags := flag.NewFlagSet("ntmaps-buildings", flag.ContinueOnError)
	flags.SetOutput(stderr)
	extract := flags.String("extract", "", "extract directory, as given to scripts/overture-extract.sh -out: the c_<lon>_<lat>.ndjson.gz files are read from its <release> directory, and their roof colour sidecars, if any, from <release>/roofs (required unless -tileset-only)")
	out := flags.String("out", "", "dataset directory (required)")
	boundsFlag := flags.String("bounds", "", "west,south,east,north in degrees: the area to bake (required unless -tileset-only)")
	dem := flags.String("dem", "", "Terrarium PMTiles DEM, a file or an http(s) URL; empty stands every building on 0 m")
	release := flags.String("release", "", "Overture release, recorded in the manifests (required)")
	bakeVersion := flags.Int("bake-version", worldtiles.FormatVersion, fmt.Sprintf("bake version, recorded in the manifests; at least %d, the format this code writes", worldtiles.FormatVersion))
	attribution := flags.String("attribution", defaultAttribution, "dataset credit for every glb and each tileset.json (existing datasets keep their recorded credit by default)")
	layoutFlag := flags.String("layout", "", "dataset layout: single, one tileset whose tiles hold meshes and splats together (tileset.json, content/, subtrees/), or split, a mesh tileset and a splat tileset under a root that names both (tileset.json, meshes/, splats/), for CesiumJS; a new dataset is single, and an existing one keeps its recorded layout and refuses another")
	workers := flags.Int("workers", runtime.NumCPU(), "bake cells baked at once")
	force := flags.Bool("force", false, "rebake cells that already have a manifest, not only those whose roof sidecars changed; a cell's old tiles are replaced once its new bake has succeeded")
	tilesetOnly := flags.Bool("tileset-only", false, "bake no cell: only build the overview levels again from the cells' kept squares and rewrite every tileset.json and subtree from the manifests")
	allowMissing := flags.Bool("allow-missing", false, "treat a missing extract file as a 1° cell with no rows (ocean) instead of failing the bake cells that need it")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "ntmaps-buildings:", err)
		return code
	}
	if flags.NArg() != 0 {
		return fail(2, fmt.Errorf("unexpected argument %q", flags.Arg(0)))
	}
	if *out == "" || *release == "" {
		return fail(2, errors.New("-out and -release are required"))
	}
	var bounds box
	if !*tilesetOnly {
		if *extract == "" || *boundsFlag == "" {
			return fail(2, errors.New("-extract and -bounds are required unless -tileset-only"))
		}
		var err error
		if bounds, err = parseBounds(*boundsFlag); err != nil {
			return fail(2, err)
		}
	}
	// A lower version would label this code's tiles as an older format.
	if *bakeVersion < worldtiles.FormatVersion {
		return fail(2, fmt.Errorf("-bake-version %d: want %d or more, the format this code writes", *bakeVersion, worldtiles.FormatVersion))
	}
	if *workers < 1 {
		return fail(2, fmt.Errorf("-workers %d: want 1 or more", *workers))
	}
	var layout worldtiles.Layout // "" until the dataset's is known
	if *layoutFlag != "" {
		var err error
		if layout, err = worldtiles.ParseLayout(*layoutFlag); err != nil {
			return fail(2, fmt.Errorf("-layout %q: want %s or %s", *layoutFlag, worldtiles.Single, worldtiles.Split))
		}
	}
	// A tileset.json names the release; a glb does not, so that a tile a
	// new release leaves unchanged is the same bytes.
	gen := fmt.Sprintf("ntmaps-buildings %s b%d", *release, *bakeVersion)
	glbGen := fmt.Sprintf("ntmaps-buildings b%d", *bakeVersion)
	// The extract files of one release are in their own directory.
	extractDir := filepath.Join(*extract, *release)
	var cells []worldtiles.Tile
	if !*tilesetOnly {
		cells = cellsIn(bounds)
		fmt.Fprintf(stdout, "needs       %s\n", extractNeeds(extractDir, cells))
	}

	// A release, bake-version, layout or attribution mismatch is caught
	// here, before anything is written.
	old, err := worldtiles.ReadManifests(*out)
	if err != nil {
		return fail(1, err)
	}
	// An existing dataset keeps its layout, whose files this run would
	// otherwise leave beside another layout's; a new one is single.
	recorded, err := datasetLayout(old, *out)
	if err != nil {
		return fail(1, err)
	}
	switch {
	case recorded != "" && layout != "" && layout != recorded:
		return fail(1, fmt.Errorf("%s is a dataset of the %s layout, not this run's -layout %s: a dataset has one layout, so omit -layout to keep it, or use a new -out",
			*out, recorded, layout))
	case recorded != "":
		layout = recorded
	case layout == "":
		layout = worldtiles.Single
	}
	// Resuming an existing dataset preserves its credit, including datasets
	// created by an older binary with a different default.
	if len(old) > 0 {
		explicit := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "attribution" {
				explicit = true
			}
		})
		if !explicit {
			*attribution = old[0].Attribution
		}
	}
	meta := worldtiles.TilesetMeta{Copyright: *attribution, Generator: gen}
	rebake := map[worldtiles.Tile]bool{}
	if *force {
		for _, cell := range cells {
			rebake[cell] = true
		}
	}
	if err := checkManifests(old, *out, *release, *bakeVersion, *attribution, rebake); err != nil {
		return fail(1, err)
	}
	overviewOpts := worldtiles.OverviewOptions{Copyright: *attribution, Generator: glbGen, Layout: layout, Workers: *workers}
	if *tilesetOnly {
		ov := buildOverview(ctx, *out, old, overviewOpts)
		if err := worldtiles.WriteTileset(*out, layout, old, ov.tiles, meta); err != nil {
			return fail(1, err)
		}
		rewritten := "tileset.json and the subtrees"
		if layout == worldtiles.Split {
			rewritten = "the three tileset.json files and both tilesets' subtrees"
		}
		fmt.Fprintf(stdout, "tileset     %s rewritten from %d manifests\n", rewritten, len(old))
		fmt.Fprintln(stdout, ov.line())
		printDataset(stdout, *out, layout, old, ov.tiles)
		if ov.err != nil {
			return fail(1, ov.failure())
		}
		return 0
	}

	if info, err := os.Stat(extractDir); errors.Is(err, fs.ErrNotExist) {
		return fail(1, fmt.Errorf("no extract for release %s: %s does not exist (-extract names the directory that holds a directory per release)", *release, extractDir))
	} else if err != nil {
		return fail(1, fmt.Errorf("-extract: %w", err))
	} else if !info.IsDir() {
		return fail(1, fmt.Errorf("-extract: %s is not a directory", extractDir))
	}
	ground, closeDEM, err := openDEM(*dem, *workers)
	if err != nil {
		return fail(1, err)
	}
	defer closeDEM()
	if *dem == "" {
		fmt.Fprintln(stderr, "ntmaps-buildings: warning: no -dem, so every building stands on ground 0 m (mean sea level)")
	}
	tmp := filepath.Join(*out, ".tmp")
	if err := os.RemoveAll(tmp); err != nil {
		return fail(1, err)
	}

	b := &baker{
		out: *out, extract: extractDir, roofs: roofsDir(extractDir), release: *release, bakeVersion: *bakeVersion, allowMissing: *allowMissing,
		opts: worldtiles.BakeOptions{Ground: ground, Copyright: *attribution, Generator: glbGen, Layout: layout},
	}
	stats := newRunStats(layout)
	stats.allowMissing = *allowMissing
	done := map[worldtiles.Tile]worldtiles.Manifest{}
	for _, m := range old {
		done[m.Cell] = m
	}
	// A baked cell is skipped unless -force, its roof sidecars changed, or an
	// extract file it was baked without has arrived.
	if !*force {
		check := 0
		for _, cell := range cells {
			if _, baked := done[cell]; baked {
				check++
			}
		}
		if check > 0 {
			fmt.Fprintf(stderr, "checking roof sidecars for %d cells\n", check)
		}
	}
	roofsChanged := map[worldtiles.Tile]bool{}
	var todo []worldtiles.Tile
	for _, cell := range cells {
		if m, baked := done[cell]; baked && !*force {
			switch {
			case b.extractArrived(m):
				// Baked with -allow-missing as if a file held nothing;
				// the file is there now.
			case b.roofsChanged(cell, m):
				roofsChanged[cell] = true
			default:
				stats.skipped++
				continue
			}
		}
		todo = append(todo, cell)
	}

	finished := 0
	for r := range b.bakeAll(ctx, todo, *workers) {
		// Interrupted, not failed, so baked again next run: a context error
		// once the run's context has ended. A context error while it has
		// not, such as a DEM read over HTTP timing out, is a failure.
		if ctx.Err() != nil && (errors.Is(r.err, context.Canceled) || errors.Is(r.err, context.DeadlineExceeded)) {
			continue
		}
		finished++
		stats.add(r)
		if r.err == nil && !r.report.SkippedPolar && roofsChanged[r.cell] {
			stats.roofsRebaked++
		}
		progress := fmt.Sprintf("%d buildings, %d tiles, %d bytes, %.1f s", r.report.Buildings, r.tiles, r.bytes, r.elapsed.Seconds())
		switch {
		case r.err != nil:
			progress = "failed: " + r.err.Error()
		case r.report.SkippedPolar:
			progress = "beyond 85°, not baked"
		}
		fmt.Fprintf(stderr, "[%d/%d] cell %s: %s\n", finished, len(todo), cellName(r.cell), progress)
		if r.stack != nil {
			stderr.Write(r.stack)
		}
	}
	stats.unfinished = len(todo) - finished

	code := 0
	var ov overviewResult
	all, err := worldtiles.ReadManifests(*out)
	if err == nil {
		// A failed or interrupted rebake can leave old credits on disk.
		// Only completed manifests count now, regardless of -force.
		err = checkManifests(all, *out, *release, *bakeVersion, *attribution, nil)
	}
	if err == nil {
		// Baking a cell removed the overview's record, so no record means
		// the overview is not the cells' as they are now.
		if ov = keptOverview(*out, layout); !ov.kept {
			ov = buildOverview(ctx, *out, all, overviewOpts)
			stats.addOverview(ov.tiles)
		}
		err = worldtiles.WriteTileset(*out, layout, all, ov.tiles, meta)
	}
	if err := os.RemoveAll(tmp); err != nil {
		fmt.Fprintln(stderr, "ntmaps-buildings:", err)
	}
	if err != nil {
		printCells(stdout, stats, gen)
		return fail(1, err)
	}
	printReport(stdout, stats, *out, all, ov, gen, time.Since(start))
	if ov.err != nil {
		fmt.Fprintln(stderr, "ntmaps-buildings:", ov.failure())
		code = 1
	}
	if stats.unfinished > 0 {
		how := "run the same command again to resume"
		if *force {
			how = "rerunning with -force restarts every cell, finished ones too; rerunning without -force resumes the unfinished ones"
		}
		fmt.Fprintf(stderr, "ntmaps-buildings: interrupted with %d cells not finished; %s\n", stats.unfinished, how)
		code = 1
	}
	if stats.failed > 0 {
		fmt.Fprintf(stderr, "ntmaps-buildings: %d cells failed (see above); the rest are baked and in the %s; fix the causes above and run the same command again to retry them\n", stats.failed, tilesets(layout))
		code = 1
	}
	if len(stats.read) == 0 && stats.baked > 0 {
		fmt.Fprintf(stderr, "ntmaps-buildings: warning: no extract files in %s for these bounds\n", extractDir)
	}
	return code
}

// cellName is "8-<x>-<y>", the name of the cell's manifest and temporary
// directory.
func cellName(cell worldtiles.Tile) string {
	return fmt.Sprintf("%d-%d-%d", cell.Level, cell.X, cell.Y)
}

// cellResult is what baking one cell did. tiles counts its tiles and bytes
// its glbs, of every tileset. files holds the report of each extract file
// it read, absent names those that did not exist, and sidecars the roof
// sidecars it read. tileList is its manifest's tiles. stack is set when
// the cell failed with a panic.
type cellResult struct {
	cell         worldtiles.Tile
	report       worldtiles.CellReport
	tiles, bytes int
	tileList     []worldtiles.ManifestTile
	orphans      int
	sources      map[string]int
	files        map[string]worldtiles.ReadReport
	absent       []string
	sidecars     []string
	elapsed      time.Duration
	err          error
	stack        []byte
}

// baker bakes cells into a dataset directory.
type baker struct {
	out, release string
	extract      string // the release's extract directory, <-extract>/<release>
	roofs        string // its roof sidecars' directory, <extract>/roofs
	bakeVersion  int
	allowMissing bool // a missing extract file is a 1° cell with no rows
	opts         worldtiles.BakeOptions
}

// roofsChanged reports whether the roof sidecars cell would read now hash
// differently from those its manifest m was baked with: a sidecar added,
// rewritten or removed. It hashes the files without parsing them. A polar
// cell reads none. When the files cannot be listed or read the answer is
// yes: the bake meets the same error and fails the cell, leaving it as it
// was.
func (b *baker) roofsChanged(cell worldtiles.Tile, m worldtiles.Manifest) bool {
	sum := ""
	if !cell.Polar() {
		present, _, err := b.extractFiles(cell)
		if err == nil {
			sum, err = roofsSHA256(b.roofs, present)
		}
		if err != nil {
			return true
		}
	}
	return sum != m.RoofsSHA256
}

// extractArrived reports whether an extract file that did not exist when
// the cell of m was baked exists now.
func (b *baker) extractArrived(m worldtiles.Manifest) bool {
	for _, name := range m.ExtractAbsent {
		// The names are the generator's own, but the manifest is a file.
		if name != filepath.Base(name) {
			continue
		}
		if _, err := os.Stat(filepath.Join(b.extract, name)); err == nil {
			return true
		}
	}
	return false
}

// bakeAll bakes the cells on a pool of workers, sending each cell's result.
// Once ctx ends no new cell is started; the channel closes when every
// started cell has returned.
func (b *baker) bakeAll(ctx context.Context, todo []worldtiles.Tile, workers int) <-chan cellResult {
	jobs := make(chan worldtiles.Tile)
	results := make(chan cellResult)
	go func() {
		defer close(jobs)
		for _, cell := range todo {
			if ctx.Err() != nil {
				return
			}
			select {
			case jobs <- cell:
			case <-ctx.Done():
				return
			}
		}
	}()
	var wg sync.WaitGroup
	for range min(workers, len(todo)) {
		wg.Go(func() {
			for cell := range jobs {
				results <- b.bakeOrRecover(ctx, cell)
			}
		})
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	return results
}

// bakeOrRecover is bake, with a panic made into the cell's failure.
func (b *baker) bakeOrRecover(ctx context.Context, cell worldtiles.Tile) (r cellResult) {
	defer func() {
		if p := recover(); p != nil {
			r = cellResult{cell: cell, err: fmt.Errorf("panic: %v", p), stack: debug.Stack()}
		}
	}()
	return b.bake(ctx, cell)
}

// bake bakes one cell: it loads the extract rows near the cell and, from
// the roof sidecars of the extract files it read, the rows of those
// features (unless the cell is polar, where BakeCell bakes nothing), bakes
// them, and replaces the cell's output with write. The manifest's
// RoofsSHA256 is the hash of the sidecar bytes the bake parsed, whatever
// they hashed to when the run planned its cells. A cell that fails leaves
// its old output as it was.
func (b *baker) bake(ctx context.Context, cell worldtiles.Tile) cellResult {
	started := time.Now()
	r := cellResult{cell: cell}
	r.err = func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var features []worldtiles.Feature
		opts, roofsSum := b.opts, ""
		if !cell.Polar() {
			var err error
			if features, r.files, r.absent, err = b.load(ctx, cell); err != nil {
				return err
			}
			if opts.Roofs, r.sidecars, roofsSum, err = loadRoofs(b.roofs, slices.Collect(maps.Keys(r.files)), featureIDs(features)); err != nil {
				return err
			}
		}
		buildings, _ := worldtiles.Assemble(features)
		results, rep, err := bakeCell(ctx, cell, buildings, opts)
		r.report = rep
		if err != nil {
			return err
		}
		r.sources = buildingSources(cell, buildings, features)
		r.orphans = orphanParts(cell, features)
		m := worldtiles.Manifest{Release: b.release, BakeVersion: b.bakeVersion, Layout: b.layout(), Attribution: b.opts.Copyright, RoofsSHA256: roofsSum, Cell: cell, Report: rep}
		m.ExtractAbsent = slices.Sorted(slices.Values(r.absent))
		for _, t := range results {
			m.Tiles = append(m.Tiles, t.ManifestTile())
			r.tiles++
			r.bytes += len(t.GLB) + len(t.MeshGLB) + len(t.SplatGLB)
		}
		r.tileList = m.Tiles
		return b.write(cell, results, m)
	}()
	r.elapsed = time.Since(started)
	return r
}

// layout is the dataset's layout: the bake's, single when it names none.
func (b *baker) layout() worldtiles.Layout {
	if b.opts.Layout == "" {
		return worldtiles.Single
	}
	return b.opts.Layout
}

// write replaces a cell's output with a new bake. The glbs of every
// tileset are first written under <out>/.tmp/8-<x>-<y>; a failure there
// leaves the old output untouched. Then the overview's record and the old
// manifest are removed, the new glbs are renamed into their tilesets'
// content directories (<out>/content, or <out>/meshes/content and
// <out>/splats/content), every other content file the cell owns in any of
// them is deleted, the squares of the cell's own tile are kept for the
// overview (or, with none, the old ones removed), and the new manifest is
// written. A crash part way leaves the cell with no manifest, so the next
// run bakes it again, and the dataset with no overview record, so the next
// run builds the overview again.
func (b *baker) write(cell worldtiles.Tile, results []worldtiles.TileResult, m worldtiles.Manifest) error {
	tmp := filepath.Join(b.out, ".tmp", cellName(cell))
	defer os.RemoveAll(tmp)
	kinds := b.layout().Kinds()
	keep := map[worldtiles.Kind]map[worldtiles.Tile]bool{}
	for _, kind := range kinds {
		keep[kind] = map[worldtiles.Tile]bool{}
	}
	var written []string // the glbs' paths, relative to the dataset and to tmp
	for _, t := range results {
		for _, kind := range kinds {
			glb := t.Content(kind)
			if glb == nil {
				continue
			}
			rel := filepath.FromSlash(worldtiles.ContentPath(kind, t.Tile))
			p := filepath.Join(tmp, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, glb, 0o644); err != nil {
				return err
			}
			keep[kind][t.Tile] = true
			written = append(written, rel)
		}
	}
	// The overview is built from the cells' squares, which are about to
	// change.
	if err := os.Remove(worldtiles.OverviewPath(b.out)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(worldtiles.ManifestPath(b.out, cell)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, rel := range written {
		dst := filepath.Join(b.out, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(tmp, rel), dst); err != nil {
			return err
		}
	}
	for _, kind := range kinds {
		if err := removeOtherContent(b.out, kind, cell, keep[kind]); err != nil {
			return err
		}
	}
	var squares []worldtiles.Square
	for _, t := range results {
		if t.Tile == cell {
			squares = t.Squares
		}
	}
	if err := worldtiles.WriteSquares(b.out, cell, squares); err != nil {
		return err
	}
	return worldtiles.WriteManifest(b.out, m)
}

// removeOtherContent deletes the content files cell owns in tileset kind
// that are not in keep. At each of levels 8 to 15, L, the cell owns the
// tileset's content/L/x/y.glb for x and y in its range at that level; only the
// x directories that exist are read, and files whose names are not a y in
// range ("<y>.glb") are left alone. The overview tiles above the cell are
// not its own (removeOtherOverview).
func removeOtherContent(out string, kind worldtiles.Kind, cell worldtiles.Tile, keep map[worldtiles.Tile]bool) error {
	for level := worldtiles.MinContentLevel; level <= worldtiles.LeafLevel; level++ {
		shift := level - worldtiles.BakeLevel
		y0, y1 := cell.Y<<shift, (cell.Y+1)<<shift
		for x := cell.X << shift; x < (cell.X+1)<<shift; x++ {
			dir := filepath.Join(out, string(kind), "content", strconv.Itoa(level), strconv.Itoa(x))
			entries, err := os.ReadDir(dir)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			for _, e := range entries {
				name, glb := strings.CutSuffix(e.Name(), ".glb")
				y, err := strconv.Atoi(name)
				if !glb || err != nil || strconv.Itoa(y) != name || e.IsDir() || y < y0 || y >= y1 || keep[worldtiles.Tile{Level: level, X: x, Y: y}] {
					continue
				}
				if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
	}
	return nil
}
