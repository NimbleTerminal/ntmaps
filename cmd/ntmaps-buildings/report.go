package main

import (
	"cmp"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// maxAbsentNames is how many absent extract files the report names.
const maxAbsentNames = 8

// runStats adds up what this run's cells did. Each cell loads its own
// features, so the cell reports add up without counting a building twice.
type runStats struct {
	baked, polar, skipped, failed, unfinished int
	roofsRebaked                              int  // cells baked again because their roof sidecars changed, among baked
	fallbackRoofs                             int  // cells with a fallback roof colour, among baked
	allowMissing                              bool // absent extract files were read as empty

	layout       worldtiles.Layout                                       // the dataset's
	report       worldtiles.CellReport                                   // summed over the cells baked
	tiles, bytes int                                                     // the cells' tiles, and their glbs' bytes in every tileset
	levels       map[worldtiles.Kind]map[int]levelStats                  // the glbs written, by tileset and level: the cells' and, if built, the overview's
	largest      map[worldtiles.Kind]largestTile                         // the largest glb written in each tileset; absent if none
	leaves       [worldtiles.LeafLevel - worldtiles.MinMeshLevel + 1]int // the leaves written, by level from 12
	orphans      int                                                     // orphan parts in the cells baked
	sources      map[string]int                                          // buildings naming each dataset
	read         map[string]worldtiles.ReadReport                        // extract files read, by name: each counted once
	absent       map[string]bool                                         // extract files that did not exist
	sidecars     map[string]bool                                         // roof sidecars read, by name
}

// levelStats adds up the glbs written at one level of one tileset.
type levelStats struct{ tiles, bytes, splats int }

// largestTile is a tile and the size of its glb in one tileset.
type largestTile struct {
	tile  worldtiles.Tile
	bytes int
}

func newRunStats(layout worldtiles.Layout) *runStats {
	levels := map[worldtiles.Kind]map[int]levelStats{}
	for _, kind := range layout.Kinds() {
		levels[kind] = map[int]levelStats{}
	}
	return &runStats{
		layout:  layout,
		levels:  levels,
		largest: map[worldtiles.Kind]largestTile{},
		sources: map[string]int{},
		read:    map[string]worldtiles.ReadReport{}, absent: map[string]bool{}, sidecars: map[string]bool{},
	}
}

// add counts a cell that finished, failed or not.
func (s *runStats) add(r cellResult) {
	for name, rep := range r.files {
		s.read[name] = rep // the same file reads the same for every cell
	}
	for _, name := range r.absent {
		s.absent[name] = true
	}
	for _, name := range r.sidecars {
		s.sidecars[name] = true
	}
	if r.err != nil {
		s.failed++
		return
	}
	if r.report.SkippedPolar {
		s.polar++
	} else {
		s.baked++
		if r.report.HasFallbackRoof {
			s.fallbackRoofs++
		}
	}
	s.report.Buildings += r.report.Buildings
	s.report.Footprints += r.report.Footprints
	s.report.DroppedInvalid += r.report.DroppedInvalid
	s.report.GroundDefaults += r.report.GroundDefaults
	s.report.RoofSampled += r.report.RoofSampled
	s.report.Splats += r.report.Splats
	for i, n := range r.report.ByRule {
		s.report.ByRule[i] += n
	}
	s.tiles += r.tiles
	s.bytes += r.bytes
	for _, mt := range r.tileList {
		for _, kind := range s.layout.Kinds() {
			splats := 0
			if kind == s.layout.SplatKind() {
				splats = mt.Splats
			}
			s.addGLB(kind, mt.Tile(), mt.GLBBytes(kind), splats)
		}
		if i := mt.Level - worldtiles.MinMeshLevel; mt.Leaf && i >= 0 && i < len(s.leaves) {
			s.leaves[i]++
		}
	}
	s.orphans += r.orphans
	for name, n := range r.sources {
		s.sources[name] += n
	}
}

// addOverview counts the overview tiles a run built in the levels of the
// tileset with splats and for its largest glb. They are not among the cells' tiles,
// bytes and splats.
func (s *runStats) addOverview(tiles []worldtiles.OverviewTile) {
	for _, ot := range tiles {
		s.addGLB(s.layout.SplatKind(), ot.Tile(), ot.Bytes, ot.Splats)
	}
}

// addGLB counts one glb the run wrote, tile's in tileset kind, in its
// level, and as the tileset's largest if it is. A tile with no glb there,
// bytes 0, is not counted.
func (s *runStats) addGLB(kind worldtiles.Kind, tile worldtiles.Tile, bytes, splats int) {
	if bytes <= 0 {
		return
	}
	l := s.levels[kind][tile.Level]
	l.tiles++
	l.bytes += bytes
	l.splats += splats
	s.levels[kind][tile.Level] = l
	// Of glbs the same size, the first by level, x, y: the cells finish
	// in no set order.
	largest, any := s.largest[kind]
	if c := cmp.Or(cmp.Compare(bytes, largest.bytes), compareTiles(largest.tile, tile)); !any || c > 0 {
		s.largest[kind] = largestTile{tile, bytes}
	}
}

func printCells(w io.Writer, s *runStats, generator string) {
	fmt.Fprintf(w, "generator   %s\n", generator)
	rebaked := ""
	if s.roofsRebaked > 0 {
		rebaked = fmt.Sprintf(" (%d for changed roof sidecars)", s.roofsRebaked)
	}
	fmt.Fprintf(w, "cells       %d baked%s, %d polar (beyond 85°, not baked), %d skipped (already baked), %d failed", s.baked, rebaked, s.polar, s.skipped, s.failed)
	if s.unfinished > 0 {
		fmt.Fprintf(w, ", %d not finished (interrupted)", s.unfinished)
	}
	fmt.Fprintln(w)
}

// printReport writes the run's report: this run's cells and totals, then
// the whole dataset's totals from its manifests, its overview and the
// files in out. "this run" and "splats" count the cells baked; the overview
// has its own line, for the whole dataset's whether this run built it or
// kept it. The leaves, each tileset's level lines and total, and the
// largest glbs are of what this run wrote: the cells' tiles and, when it
// built the overview, levels 0 to 7. A single dataset's level lines are
// "L<n>" and "all"; a split dataset's name the tileset first.
func printReport(w io.Writer, s *runStats, out string, ms []worldtiles.Manifest, ov overviewResult, generator, credit string, wall time.Duration) {
	printCells(w, s, generator)
	r := s.report
	fmt.Fprintf(w, "this run    %d buildings in %d tiles, %d bytes%s\n", r.Buildings, s.tiles, s.bytes, perBuilding(s.bytes, r.Buildings))
	fmt.Fprintf(w, "splats      %d written\n", r.Splats)
	fmt.Fprintln(w, ov.line())
	fmt.Fprintf(w, "leaves      %s\n", leavesLine(s.leaves))
	for _, kind := range s.layout.Kinds() {
		levels := s.levels[kind]
		var all levelStats
		for _, level := range slices.Sorted(maps.Keys(levels)) {
			l := levels[level]
			fmt.Fprintf(w, "%-12s%s\n", kindLabel(kind, fmt.Sprintf("L%d", level)), glbsLine(kind, l))
			all.tiles, all.bytes, all.splats = all.tiles+l.tiles, all.bytes+l.bytes, all.splats+l.splats
		}
		fmt.Fprintf(w, "%-12s%s\n", kindLabel(kind, "all"), glbsLine(kind, all))
	}
	fmt.Fprintf(w, "largest     %s\n", largestLine(s.layout, s.largest))
	fmt.Fprintf(w, "heights     %d recorded, %d from floors, %d default (%g m)\n",
		r.ByRule[worldtiles.HeightRecorded], r.ByRule[worldtiles.HeightFloors], r.ByRule[worldtiles.HeightDefault], worldtiles.DefaultHeight)
	fmt.Fprintf(w, "footprints  %d meshed, %d dropped as invalid\n", r.Footprints, r.DroppedInvalid)
	fmt.Fprintf(w, "ground      %d buildings on ground 0 m (no DEM value at their centres)\n", r.GroundDefaults)
	fmt.Fprintf(w, "roofs       %d buildings with a sampled roof colour, %d roof sidecar %s read\n",
		r.RoofSampled, len(s.sidecars), plural(len(s.sidecars), "file", "files"))
	fmt.Fprintf(w, "fallback    %d baked %s coloured unsampled roofs with their median sampled roof colour, %d kept the defaults\n",
		s.fallbackRoofs, plural(s.fallbackRoofs, "cell", "cells"), s.baked-s.fallbackRoofs)
	var badGeometry, underground int
	for _, rep := range s.read {
		badGeometry += rep.SkippedBadGeometry
		underground += rep.SkippedUnderground
	}
	fmt.Fprintf(w, "dropped     %d rows with bad geometry, %d rows underground (rows of the extract files read, each file counted once); %d orphan parts (parts in the cells baked whose building row is absent or underground)\n",
		badGeometry, underground, s.orphans)
	fmt.Fprintf(w, "sources     %s\n", sourcesLine(s.sources))
	fmt.Fprintf(w, "extract     %d %s read, %d absent%s\n", len(s.read), plural(len(s.read), "file", "files"), len(s.absent), absentNames(s.absent, s.allowMissing))
	rate := ""
	if secs := wall.Seconds(); secs > 0 {
		rate = fmt.Sprintf(", %.0f buildings per second", float64(r.Buildings)/secs)
	}
	fmt.Fprintf(w, "time        %.1f s%s\n", wall.Seconds(), rate)
	printDataset(w, out, s.layout, ms, ov.tiles, credit)
}

// kindLabel is what a report line about tileset kind starts with: what,
// after the tileset's name if the dataset has two.
func kindLabel(kind worldtiles.Kind, what string) string {
	if kind == worldtiles.Tiles {
		return what
	}
	return string(kind) + " " + what
}

// leavesLine says how many leaves there are at each level from 12 to 15.
func leavesLine(leaves [worldtiles.LeafLevel - worldtiles.MinMeshLevel + 1]int) string {
	parts := make([]string, len(leaves))
	for i, n := range leaves {
		parts[i] = fmt.Sprintf("%d at level %d", n, worldtiles.MinMeshLevel+i)
	}
	return strings.Join(parts, ", ")
}

// glbsLine is "N tiles, B bytes", with the splats they hold for a tileset
// that has splats.
func glbsLine(kind worldtiles.Kind, l levelStats) string {
	line := fmt.Sprintf("%d %s, %d bytes", l.tiles, plural(l.tiles, "tile", "tiles"), l.bytes)
	if kind != worldtiles.Meshes {
		line += fmt.Sprintf(", %d splats", l.splats)
	}
	return line
}

// largestLine names the largest glb of each tileset, or says none.
func largestLine(layout worldtiles.Layout, largest map[worldtiles.Kind]largestTile) string {
	var parts []string
	for _, kind := range layout.Kinds() {
		if l, ok := largest[kind]; ok {
			parts = append(parts, fmt.Sprintf("%s, %d bytes", kindLabel(kind, tileName(l.tile)), l.bytes))
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, "; ")
}

// printDataset writes the dataset's credit, as its tileset.json files give
// it, and its totals. "dataset" counts the tiles with content in each
// tileset, from every manifest and the overview tiles. "upload" is
// everything a viewer needs and so everything that is uploaded: every
// tileset.json, content tree and subtree tree, the tileset.json and subtree
// files as they are in out. For a single dataset that is tileset.json,
// content/ and subtrees/; for a split one, tileset.json, meshes/ and
// splats/.
func printDataset(w io.Writer, out string, layout worldtiles.Layout, ms []worldtiles.Manifest, overview []worldtiles.OverviewTile, credit string) {
	fmt.Fprintf(w, "credit      %s\n", credit)
	buildings := 0
	glbs := map[worldtiles.Kind]levelStats{}
	add := func(kind worldtiles.Kind, bytes int) {
		if bytes > 0 {
			l := glbs[kind]
			l.tiles++
			l.bytes += bytes
			glbs[kind] = l
		}
	}
	for _, t := range overview {
		add(layout.SplatKind(), t.Bytes)
	}
	for _, m := range ms {
		buildings += m.Report.Buildings
		for _, t := range m.Tiles {
			for _, kind := range layout.Kinds() {
				add(kind, t.GLBBytes(kind))
			}
		}
	}
	tilesets, subtrees, other := tilesetFiles(out, layout)
	if layout != worldtiles.Split {
		all := glbs[worldtiles.Tiles]
		fmt.Fprintf(w, "dataset     %d cells, %d buildings; %d %s, %d bytes\n", len(ms), buildings, all.tiles, plural(all.tiles, "tile", "tiles"), all.bytes)
		files, bytes := all.tiles+tilesets+subtrees, all.bytes+other
		fmt.Fprintf(w, "upload      %d files, %d bytes%s: tileset.json, content/ and subtrees/ (%d tileset.json, %d glbs, %d subtrees)\n",
			files, bytes, perBuilding(bytes, buildings), tilesets, all.tiles, subtrees)
		return
	}
	meshes, splats := glbs[worldtiles.Meshes], glbs[worldtiles.Splats]
	fmt.Fprintf(w, "dataset     %d cells, %d buildings; meshes: %d %s, %d bytes; splats: %d %s, %d bytes\n", len(ms), buildings,
		meshes.tiles, plural(meshes.tiles, "tile", "tiles"), meshes.bytes, splats.tiles, plural(splats.tiles, "tile", "tiles"), splats.bytes)
	files, bytes := meshes.tiles+splats.tiles+tilesets+subtrees, meshes.bytes+splats.bytes+other
	fmt.Fprintf(w, "upload      %d files, %d bytes%s: tileset.json, meshes/ and splats/ (%d tileset.json, %d glbs, %d subtrees)\n",
		files, bytes, perBuilding(bytes, buildings), tilesets, meshes.tiles+splats.tiles, subtrees)
}

// tilesetFiles counts the tileset.json files and the subtree files of the
// dataset in out, of the given layout, and adds up their bytes. A file that
// is not there, or does not read, is not counted.
func tilesetFiles(out string, layout worldtiles.Layout) (tilesets, subtrees, bytes int) {
	names := []string{"tileset.json"}
	for _, kind := range layout.Kinds() {
		if kind != worldtiles.Tiles {
			names = append(names, worldtiles.TilesetPath(kind))
		}
	}
	for _, name := range names {
		if info, err := os.Stat(filepath.Join(out, filepath.FromSlash(name))); err == nil && info.Mode().IsRegular() {
			tilesets++
			bytes += int(info.Size())
		}
	}
	for _, kind := range layout.Kinds() {
		_ = filepath.WalkDir(filepath.Join(out, string(kind), "subtrees"), func(_ string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".subtree") {
				return nil
			}
			if info, err := d.Info(); err == nil {
				subtrees++
				bytes += int(info.Size())
			}
			return nil
		})
	}
	return tilesets, subtrees, bytes
}

// perBuilding is ", N bytes per building", or nothing with no buildings.
func perBuilding(bytes, buildings int) string {
	if buildings == 0 {
		return ""
	}
	return fmt.Sprintf(", %d bytes per building", bytes/buildings)
}

// sourcesLine lists dataset names by how many buildings name them, most
// first.
func sourcesLine(sources map[string]int) string {
	if len(sources) == 0 {
		return "none named"
	}
	names := slices.SortedFunc(maps.Keys(sources), func(a, b string) int {
		return cmp.Or(cmp.Compare(sources[b], sources[a]), cmp.Compare(a, b))
	})
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = fmt.Sprintf("%d %s", sources[name], name)
	}
	return strings.Join(parts, ", ") + " (buildings naming each)"
}

// absentNames says what became of the absent extract files and names the
// first of them, or is empty when none were.
func absentNames(absent map[string]bool, allowMissing bool) string {
	if len(absent) == 0 {
		return ""
	}
	fate := " (no file; the cells needing them failed): "
	if allowMissing {
		fate = " (no file; treated as empty, -allow-missing): "
	}
	names := slices.Sorted(maps.Keys(absent))
	more := ""
	if len(names) > maxAbsentNames {
		names, more = names[:maxAbsentNames], ", …"
	}
	return fate + strings.Join(names, ", ") + more
}

// tileName is "<level>/<x>/<y>".
func tileName(t worldtiles.Tile) string {
	return fmt.Sprintf("%d/%d/%d", t.Level, t.X, t.Y)
}

// compareTiles orders tiles by level, then x, then y.
func compareTiles(a, b worldtiles.Tile) int {
	return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.X, b.X), cmp.Compare(a.Y, b.Y))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// buildingSources counts, per dataset name, the buildings BakeCell places
// in cell that name it: in the row of any footprint it is built from, or,
// for a building built from parts, in its own row.
func buildingSources(cell worldtiles.Tile, buildings []worldtiles.Building, features []worldtiles.Feature) map[string]int {
	byID := make(map[string]*worldtiles.Feature, len(features))
	for i := range features {
		if _, dup := byID[features[i].ID]; !dup { // first wins, as in Assemble
			byID[features[i].ID] = &features[i]
		}
	}
	counts := map[string]int{}
	for _, b := range buildings {
		if math.IsNaN(b.Lat) || math.IsInf(b.Lat, 0) || math.IsNaN(b.Lon) || math.IsInf(b.Lon, 0) || !cell.Contains(b.Lat, b.Lon) {
			continue
		}
		var names []string
		add := func(f *worldtiles.Feature) {
			for _, s := range f.Sources {
				if !slices.Contains(names, s) {
					names = append(names, s)
				}
			}
		}
		for _, fp := range b.Footprints {
			f := byID[fp.ID]
			if i := strings.LastIndexByte(fp.ID, '#'); f == nil && i >= 0 {
				f = byID[fp.ID[:i]] // a piece of a multipolygon
			}
			if f == nil {
				continue
			}
			add(f)
			if parent := byID[f.BuildingID]; f.Type == "building_part" && parent != nil {
				add(parent)
			}
		}
		for _, s := range names {
			counts[s]++
		}
	}
	return counts
}

// orphanParts counts the building parts whose box centre is in cell and
// whose building is not among the features: the parts Assemble drops as
// orphans, counted in the one cell that holds them.
func orphanParts(cell worldtiles.Tile, features []worldtiles.Feature) int {
	buildings := map[string]bool{}
	for _, f := range features {
		if f.Type == "building" {
			buildings[f.ID] = true
		}
	}
	n := 0
	for _, f := range features {
		if lat, lon := featureCentre(f); f.Type == "building_part" && !buildings[f.BuildingID] && cell.Contains(lat, lon) {
			n++
		}
	}
	return n
}
