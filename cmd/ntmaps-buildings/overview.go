package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// overviewResult is the dataset's overview after a run: its tiles, sorted
// by level, x, y, in the dataset's layout. kept is set when the run did not
// build it, because no cell was baked since it was. err is set, and there
// are no tiles, when building it failed.
type overviewResult struct {
	layout worldtiles.Layout
	tiles  []worldtiles.OverviewTile
	kept   bool
	err    error
}

// keptOverview is the overview as the dataset records it, kept, when it has
// a record that reads, is of the dataset's layout and reaches up to the
// coarsest overview level; otherwise the overview is to be built. Any tile
// has ancestors at every overview level, so a record of tiles that starts
// lower was left by a baker that made fewer levels (v0.7.0 made 4 to 7).
func keptOverview(out string, layout worldtiles.Layout) overviewResult {
	tiles, recorded, ok, err := worldtiles.ReadOverview(out)
	if err != nil || !ok || recorded != layout {
		return overviewResult{layout: layout}
	}
	if len(tiles) > 0 && tiles[0].Level != worldtiles.MinOverviewLevel {
		return overviewResult{layout: layout}
	}
	return overviewResult{layout: layout, tiles: tiles, kept: true}
}

// lacking is the tileset that has no overview levels when the overview is
// not built.
func (o overviewResult) lacking() string {
	if o.layout == worldtiles.Split {
		return "the splat tileset"
	}
	return "the tileset"
}

// line is the report's line for the overview.
func (o overviewResult) line() string {
	if o.err != nil {
		return fmt.Sprintf("overview    not built: %s has no levels %d to %d", o.lacking(), worldtiles.MinOverviewLevel, worldtiles.MinContentLevel-1)
	}
	bytes, splats := 0, 0
	for _, t := range o.tiles {
		bytes += t.Bytes
		splats += t.Splats
	}
	kept := ""
	if o.kept {
		kept = " (kept: no cell was baked)"
	}
	return fmt.Sprintf("overview    %d %s, %d bytes, %d splats at levels %d to %d%s",
		len(o.tiles), plural(len(o.tiles), "tile", "tiles"), bytes, splats, worldtiles.MinOverviewLevel, worldtiles.MinContentLevel-1, kept)
}

// failure says why the overview was not built, what that leaves and what
// to do: a run that was interrupted is only run again.
func (o overviewResult) failure() error {
	if errors.Is(o.err, context.Canceled) || errors.Is(o.err, context.DeadlineExceeded) {
		return fmt.Errorf("overview: interrupted before the overview levels (%d to %d) were built; the cells' tiles are in the %[3]s without them: run the same command again, or -tileset-only, to build them (no cell is baked again)",
			worldtiles.MinOverviewLevel, worldtiles.MinContentLevel-1, tilesets(o.layout))
	}
	return fmt.Errorf("overview: %w; the cells' tiles are in the %[4]s without the overview levels (%[2]d to %[3]d): fix the cause and run the same command again, or -tileset-only, to build them without baking a cell",
		o.err, worldtiles.MinOverviewLevel, worldtiles.MinContentLevel-1, tilesets(o.layout))
}

// buildOverview builds the overview levels of the dataset in out, in full,
// from the squares kept for every cell whose own tile has splats, by its
// manifest: the tiles are written into the content directory of the
// layout's tileset with splats (<out>/content, or <out>/splats/content)
// through <out>/.tmp, the other overview glbs there are deleted, and the
// tiles are recorded with o's layout (worldtiles.WriteOverview) last. The record is removed first, so a build
// that fails leaves none and the next run builds again; the glbs it wrote
// stay, named by nothing. Squares with no manifest, left by a bake that
// stopped, are not read. A cell whose own tile has splats and no squares,
// as a dataset whose state was tampered with has, is an error.
func buildOverview(ctx context.Context, out string, manifests []worldtiles.Manifest, o worldtiles.OverviewOptions) overviewResult {
	layout := o.Layout
	if layout == "" {
		layout = worldtiles.Single
	}
	kind := layout.SplatKind()
	tiles, err := func() ([]worldtiles.OverviewTile, error) {
		if err := os.Remove(worldtiles.OverviewPath(out)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		var cells []worldtiles.Tile
		for _, m := range manifests {
			for _, mt := range m.Tiles {
				if mt.Tile() == m.Cell && mt.Splats > 0 {
					cells = append(cells, m.Cell)
					break
				}
			}
		}
		tmp := filepath.Join(out, ".tmp", "overview")
		defer func() {
			os.RemoveAll(tmp)
			os.Remove(filepath.Dir(tmp)) // if the overview's was all it held
		}()
		var tiles []worldtiles.OverviewTile
		keep := map[worldtiles.Tile]bool{}
		load := func(cell worldtiles.Tile) ([]worldtiles.Square, error) {
			squares, err := worldtiles.ReadSquares(out, cell)
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("its tiles are baked but its squares, %s, are missing: bake it again with -force", worldtiles.SquaresPath(out, cell))
			}
			return squares, err
		}
		emit := func(r worldtiles.TileResult) error {
			// Renamed into place, so a reader sees the old tile or the new.
			part := filepath.Join(tmp, cellName(r.Tile)+".glb")
			dst := filepath.Join(out, filepath.FromSlash(worldtiles.ContentPath(kind, r.Tile)))
			for _, dir := range []string{tmp, filepath.Dir(dst)} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return err
				}
			}
			glb := r.Content(kind)
			if err := os.WriteFile(part, glb, 0o644); err != nil {
				return err
			}
			if err := os.Rename(part, dst); err != nil {
				return err
			}
			keep[r.Tile] = true
			tiles = append(tiles, worldtiles.OverviewTile{Level: r.Tile.Level, X: r.Tile.X, Y: r.Tile.Y, Bytes: len(glb), Splats: r.Splats})
			return nil
		}
		if err := worldtiles.BuildOverview(ctx, cells, load, emit, o); err != nil {
			return nil, err
		}
		if err := removeOtherOverview(out, kind, keep); err != nil {
			return nil, err
		}
		if err := worldtiles.WriteOverview(out, layout, tiles); err != nil {
			return nil, err
		}
		// As the record lists them.
		tiles, _, _, err := worldtiles.ReadOverview(out)
		return tiles, err
	}()
	if err != nil {
		return overviewResult{layout: layout, err: err}
	}
	return overviewResult{layout: layout, tiles: tiles}
}

// removeOtherOverview deletes the overview glbs of tileset kind that are
// not in keep: its content/L/x/y.glb at the overview levels, 0 to 7. Files
// whose names are not a tile's ("<x>/<y>.glb") are left alone.
func removeOtherOverview(out string, kind worldtiles.Kind, keep map[worldtiles.Tile]bool) error {
	for level := worldtiles.MinOverviewLevel; level < worldtiles.MinContentLevel; level++ {
		levelDir := filepath.Join(out, string(kind), "content", strconv.Itoa(level))
		columns, err := os.ReadDir(levelDir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, c := range columns {
			x, err := strconv.Atoi(c.Name())
			if err != nil || strconv.Itoa(x) != c.Name() || !c.IsDir() {
				continue
			}
			dir := filepath.Join(levelDir, c.Name())
			entries, err := os.ReadDir(dir)
			if err != nil {
				return err
			}
			left := len(entries)
			for _, e := range entries {
				name, glb := strings.CutSuffix(e.Name(), ".glb")
				y, err := strconv.Atoi(name)
				if !glb || err != nil || strconv.Itoa(y) != name || e.IsDir() || keep[worldtiles.Tile{Level: level, X: x, Y: y}] {
					continue
				}
				if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				left--
			}
			if left == 0 {
				os.Remove(dir) // an empty column; harmless if it fails
			}
		}
	}
	return nil
}
