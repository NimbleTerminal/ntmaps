package worldtiles

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

// The overview levels, MinOverviewLevel to MinContentLevel − 1 (4 to 7),
// keep a country in view from far away. Their tiles span several bake
// cells, so they are not baked with a cell: BuildOverview makes them
// afterwards from the squares each cell's own tile was merged into
// (TileResult.Squares), which the generator keeps beside the manifests.

// overviewMinSigmaDivisor sets the narrowest an overview splat is drawn
// across: its level's square side over this, 100 m at level 7 and 800 m at
// level 4, so that a building on its own is not a speck too small to see
// from the distance its tile is drawn at. Level 8 and finer keep
// mergeMinSigma.
//
// Such splats are wider than an SPZ payload can hold a sigma (about 379):
// the tile's encoder (bake.EncodeTile, bake.EncodeSplatTile) stores an
// overview tile's splats smaller, by a power of two, and scales their
// node's matrix up by it, so they are drawn as wide as they are made here.
const overviewMinSigmaDivisor = 8

// overviewMinSigma is the narrowest a merged splat of an overview level is
// across, in metres.
func overviewMinSigma(level int) float64 {
	return math.Max(mergeMinSigma, MergeSize(level)/overviewMinSigmaDivisor)
}

// overviewLevel reports whether level is one BuildOverview makes tiles at.
func overviewLevel(level int) bool {
	return level >= MinOverviewLevel && level < MinContentLevel
}

// MergeOverview merges the squares of the level below into overview tile
// t's: one Gaussian per occupied square of side MergeSize(t.Level) metres,
// aligned to east and north at t's centre, and the square each stands for,
// for the level above. merged[i] is what splats[i] was made from; they
// come out in order of their index, east first.
//
// Each square is placed in t's frame at its centre: at its height above
// the ellipsoid, lowered by the drop of t's tangent plane there. The
// squares that fall in one output square merge by area-weighted moments:
// position, height, block height and colours as means, and the spread as
// that of their centres plus each one's own. A square's own spread is used
// as it is, without the turn between the north of the frame it was merged
// in and t's (meridian convergence). The Gaussian follows MergedSplats'
// rules, except that it is at least MergeSize(t.Level)/8 across.
//
// The result depends on the squares alone, not on their order. A square
// whose area is not a positive number is ignored. t must be at an overview
// level, MinOverviewLevel to MinContentLevel − 1; otherwise, or with no
// squares, both results are nil. squares is left as it was.
func MergeOverview(t Tile, squares []Square) (splats []bake.Splat, merged []Square) {
	return mergeOverview(t, slices.Clone(squares))
}

// mergeOverview is MergeOverview, putting squares in order in place.
func mergeOverview(t Tile, squares []Square) (splats []bake.Splat, merged []Square) {
	if !overviewLevel(t.Level) || !t.Valid() {
		return nil, nil
	}
	// Floating-point sums depend on the order of their terms.
	slices.SortFunc(squares, compareSquares)
	lat, lon := t.Center()
	enu := city.ENU{Origin: city.Geodetic{Lat: lat, Lon: lon}}
	size := MergeSize(t.Level)
	grid := squareGrid{sizeM: size}
	for _, q := range squares {
		if !(q.Area > 0) || math.IsInf(q.Area, 0) {
			continue
		}
		p := enu.Project(city.Geodetic{Lat: q.Lat, Lon: q.Lon})
		grid.at(p.X, p.Y).addSquare(q, p.X, p.Y, p.Z)
	}
	sums := grid.sorted()
	if len(sums) == 0 {
		return nil, nil
	}
	splats = make([]bake.Splat, 0, len(sums))
	merged = make([]Square, 0, len(sums))
	minSigma := overviewMinSigma(t.Level)
	for _, s := range sums {
		splats = append(splats, s.splat(size, minSigma))
		merged = append(merged, s.square(enu))
	}
	return splats, merged
}

// compareSquares orders squares by every field, so that equal squares are
// the only ones whose order is not set.
func compareSquares(a, b Square) int {
	return cmp.Or(
		cmp.Compare(a.Lon, b.Lon), cmp.Compare(a.Lat, b.Lat), cmp.Compare(a.Height, b.Height), cmp.Compare(a.Area, b.Area),
		cmp.Compare(a.XX, b.XX), cmp.Compare(a.XY, b.XY), cmp.Compare(a.YY, b.YY), cmp.Compare(a.Block, b.Block),
		slices.Compare(a.Roof[:], b.Roof[:]), slices.Compare(a.Wall[:], b.Wall[:]),
	)
}

// OverviewOptions configures BuildOverview.
type OverviewOptions struct {
	Copyright string
	Generator string
	// Layout is the dataset's: Single, or the zero value, for tiles of its
	// one tileset (TileResult.GLB), Split for tiles of its splat tileset
	// (TileResult.SplatGLB).
	Layout       Layout
	MaxTileBytes int // of one glb; 0 means 20 << 20
	Workers      int // tiles built at once; less than 1 means 1
}

// BuildOverview builds the overview tiles above the bake cells: for each
// level from MinContentLevel − 1 down to MinOverviewLevel, a tile of
// splats alone for every tile with squares below it (MergeOverview),
// encoded as a cell's tile of splats alone is in o.Layout and handed to
// emit: in a Single dataset a tile of its one tileset (TileResult.GLB), in
// a Split dataset a tile of the splat tileset alone (TileResult.SplatGLB).
//
// cells are the bake cells whose own tile has splats; load returns a
// cell's squares, the TileResult.Squares of that tile (ReadSquares). A
// cell's squares go to the tiles above the cell, wherever their centres
// lie, so a square on a tile's edge is in one tile. Level 7 is merged from
// the cells' squares, and each level above from the merged squares of the
// one below. A cell with no squares adds nothing, and a cell named twice
// is read once.
//
// The work is done one level-MinOverviewLevel tile and everything below it
// at a time, in x, y order, so only that area's squares are held: level 7
// first, then each level above, the tiles of a level in x, y order. Within
// a level, o.Workers tiles are built at once, so load must be safe to call
// from several goroutines; emit is called from one at a time, in the order
// above, with the level's tiles once all of them are built. The tiles
// depend on the squares alone: not on the order of cells, of a cell's
// squares, or on o.Workers.
//
// A glb over MaxTileBytes, an o.Layout that is not a layout, an error from
// load or emit, or ctx ending (checked between tiles) stops the build with
// an error; tiles emitted before it stay emitted.
func BuildOverview(ctx context.Context, cells []Tile, load func(cell Tile) ([]Square, error), emit func(TileResult) error, o OverviewOptions) error {
	if o.MaxTileBytes < 0 {
		return fmt.Errorf("worldtiles: overview: tile size limit %d is negative", o.MaxTileBytes)
	}
	limit := o.MaxTileBytes
	if limit == 0 {
		limit = defaultMaxTileBytes
	}
	o.Layout = o.Layout.orSingle()
	if o.Layout != Single && o.Layout != Split {
		return fmt.Errorf("worldtiles: overview: layout %q is not %q or %q", o.Layout, Single, Split)
	}
	byTop := map[Tile][]Tile{}
	seen := map[Tile]bool{}
	for _, cell := range cells {
		if cell.Level != BakeLevel || !cell.Valid() {
			return fmt.Errorf("worldtiles: overview: %s is not a level-%d cell", tileName(cell), BakeLevel)
		}
		if !seen[cell] {
			seen[cell] = true
			top := cell.Ancestor(MinOverviewLevel)
			byTop[top] = append(byTop[top], cell)
		}
	}

	for _, top := range slices.SortedFunc(maps.Keys(byTop), compareTiles) {
		// below holds the merged squares of the level under the one being
		// built; the cells' own are read as level 7 needs them.
		var below map[Tile][]Square
		for level := BakeLevel - 1; level >= MinOverviewLevel; level-- {
			parents := map[Tile]bool{}
			for _, cell := range byTop[top] {
				parents[cell.Ancestor(level)] = true
			}
			tiles := slices.SortedFunc(maps.Keys(parents), compareTiles)
			results := make([]TileResult, len(tiles))
			merged := make([][]Square, len(tiles))
			err := forEach(ctx, len(tiles), o.Workers, func(i int) error {
				t := tiles[i]
				var in []Square
				for _, child := range children(t) {
					if level+1 > BakeLevel-1 {
						if !seen[child] {
							continue
						}
						sq, err := load(child)
						if err != nil {
							return fmt.Errorf("worldtiles: overview: cell %s: %w", tileName(child), err)
						}
						// load's slice is the caller's.
						in = append(in, sq...)
					} else {
						in = append(in, below[child]...)
					}
				}
				splats, out := mergeOverview(t, in)
				if len(splats) == 0 {
					return nil
				}
				lat, lon := t.Center()
				origin := city.Geodetic{Lat: lat, Lon: lon}
				res := TileResult{Tile: t, Splats: len(splats)}
				if o.Layout == Split {
					glb, err := bake.EncodeSplatTile(splats, origin, o.Generator, o.Copyright)
					if res.SplatGLB, err = checkTile(Splats, t, glb, err, limit); err != nil {
						return fmt.Errorf("worldtiles: overview: %w", err)
					}
				} else {
					glb, err := bake.EncodeTile(city.Mesh{}, splats, origin, o.Generator, o.Copyright)
					if res.GLB, err = checkTile(Tiles, t, glb, err, limit); err != nil {
						return fmt.Errorf("worldtiles: overview: %w", err)
					}
				}
				results[i] = res
				merged[i] = out
				return nil
			})
			if err != nil {
				return err
			}
			below = map[Tile][]Square{}
			for i, t := range tiles {
				if results[i].Splats == 0 {
					continue
				}
				below[t] = merged[i]
				if err := emit(results[i]); err != nil {
					return fmt.Errorf("worldtiles: overview: tile %s: %w", tileName(t), err)
				}
			}
		}
	}
	return nil
}

// children are the four tiles one level below t, in x, y order.
func children(t Tile) [4]Tile {
	l, x, y := t.Level+1, 2*t.X, 2*t.Y
	return [4]Tile{{l, x, y}, {l, x, y + 1}, {l, x + 1, y}, {l, x + 1, y + 1}}
}

// forEach calls f for each index below n, workers at a time (at least
// one). Once a call fails or ctx ends no new call is started; it returns
// ctx's error, or else the error of the lowest index that failed.
func forEach(ctx context.Context, n, workers int, f func(i int) error) error {
	errs := make([]error, n)
	var failed bool
	var mu sync.Mutex
	next := 0
	take := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if failed || next >= n || ctx.Err() != nil {
			return 0, false
		}
		next++
		return next - 1, true
	}
	var wg sync.WaitGroup
	for range min(max(workers, 1), max(n, 1)) {
		wg.Go(func() {
			for {
				i, ok := take()
				if !ok {
					return
				}
				if errs[i] = f(i); errs[i] != nil {
					mu.Lock()
					failed = true
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(slices.DeleteFunc(errs, func(err error) bool { return err == nil })...)
}

// The squares file of a cell: a gzip stream holding squaresMagic, the
// count of squares as a little-endian uint64, and then each square's
// fields in the order of squareFields, as little-endian float64s. The
// gzip header carries no name or time, so the same squares make the same
// bytes, and the float64s are kept bit for bit.
const (
	squaresMagic  = "ntmaps squares 1\n"
	squareFloats  = 14
	squareBytes   = 8 * squareFloats
	squaresHeader = len(squaresMagic) + 8
)

// squareFields are a square's numbers in the order its file holds them.
func squareFields(q *Square) [squareFloats]*float64 {
	return [squareFloats]*float64{
		&q.Lon, &q.Lat, &q.Height, &q.Area, &q.XX, &q.XY, &q.YY, &q.Block,
		&q.Roof[0], &q.Roof[1], &q.Roof[2], &q.Wall[0], &q.Wall[1], &q.Wall[2],
	}
}

// SquaresPath is where WriteSquares keeps cell's squares:
// <dir>/state/overview/8-<x>-<y>.squares.gz.
func SquaresPath(dir string, cell Tile) string {
	return filepath.Join(dir, "state", "overview", fmt.Sprintf("%d-%d-%d.squares.gz", cell.Level, cell.X, cell.Y))
}

// WriteSquares keeps a bake cell's squares, the TileResult.Squares of its
// own tile, at SquaresPath for BuildOverview, through a temporary file and
// a rename, making directories as needed. The file holds them exactly and
// the same squares make the same bytes. With no squares it keeps no file
// and removes the one a former bake left. A cell that is not a level-8
// cell, or a square holding a value that is not a finite number, is an
// error, and nothing is written.
func WriteSquares(dir string, cell Tile, squares []Square) error {
	if cell.Level != BakeLevel || !cell.Valid() {
		return fmt.Errorf("worldtiles: write squares: %s is not a level-%d cell", tileName(cell), BakeLevel)
	}
	path := SquaresPath(dir, cell)
	if len(squares) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("worldtiles: write squares: %w", err)
		}
		return nil
	}
	raw := make([]byte, squaresHeader, squaresHeader+squareBytes*len(squares))
	copy(raw, squaresMagic)
	binary.LittleEndian.PutUint64(raw[len(squaresMagic):], uint64(len(squares)))
	for i := range squares {
		q := squares[i]
		for _, v := range squareFields(&q) {
			if !finite(*v) {
				return fmt.Errorf("worldtiles: write squares: cell %s: square %d holds a value that is not a finite number", tileName(cell), i)
			}
			raw = binary.LittleEndian.AppendUint64(raw, math.Float64bits(*v))
		}
	}
	var out bytes.Buffer
	zw, err := gzip.NewWriterLevel(&out, gzip.BestSpeed)
	if err == nil {
		_, err = zw.Write(raw)
	}
	if err == nil {
		err = zw.Close()
	}
	if err == nil {
		err = writeFileAtomic(path, out.Bytes())
	}
	if err != nil {
		return fmt.Errorf("worldtiles: write squares: %w", err)
	}
	return nil
}

// ReadSquares reads the squares WriteSquares kept for cell, exactly as
// they were written. A cell with no file is an error that is
// fs.ErrNotExist; a file that is not a whole squares file is an error
// naming it.
func ReadSquares(dir string, cell Tile) ([]Square, error) {
	path := SquaresPath(dir, cell)
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("worldtiles: read squares: %w", err)
	}
	defer f.Close()
	var raw []byte
	zr, err := gzip.NewReader(f)
	if err == nil {
		raw, err = io.ReadAll(zr)
	}
	if err != nil {
		return nil, fmt.Errorf("worldtiles: read squares: %s: %w", path, err)
	}
	if len(raw) < squaresHeader || string(raw[:len(squaresMagic)]) != squaresMagic {
		return nil, fmt.Errorf("worldtiles: read squares: %s: not a squares file", path)
	}
	n := binary.LittleEndian.Uint64(raw[len(squaresMagic):])
	body := raw[squaresHeader:]
	if n == 0 || uint64(len(body))%squareBytes != 0 || uint64(len(body))/squareBytes != n {
		return nil, fmt.Errorf("worldtiles: read squares: %s: %d bytes of squares for a count of %d", path, len(body), n)
	}
	squares := make([]Square, n)
	for i := range squares {
		for k, v := range squareFields(&squares[i]) {
			*v = math.Float64frombits(binary.LittleEndian.Uint64(body[i*squareBytes+8*k:]))
			if !finite(*v) {
				return nil, fmt.Errorf("worldtiles: read squares: %s: square %d holds a value that is not a finite number", path, i)
			}
		}
	}
	return squares, nil
}

// OverviewTile is one overview tile BuildOverview made, at any of levels 4
// to 7, a tile of the dataset's tileset with splats (Layout.SplatKind):
// Bytes is the glb's size and Splats how many splats it holds.
type OverviewTile struct {
	Level  int `json:"level"`
	X      int `json:"x"`
	Y      int `json:"y"`
	Bytes  int `json:"bytes"`
	Splats int `json:"splats"`
}

// Tile is the tile the entry is for.
func (t OverviewTile) Tile() Tile { return Tile{Level: t.Level, X: t.X, Y: t.Y} }

// overviewJSON is <dir>/state/overview.json. A record that names no layout
// is of a Split dataset, written before there was a choice.
type overviewJSON struct {
	Layout Layout         `json:"layout"`
	Tiles  []OverviewTile `json:"tiles"`
}

// checkOverview reports an overview tile that is not a real tile at an
// overview level, 4 to 7.
func checkOverview(tiles []OverviewTile) error {
	for _, ot := range tiles {
		if t := ot.Tile(); !overviewLevel(t.Level) || !t.Valid() {
			return fmt.Errorf("overview tile %s is not a tile at an overview level (%d to %d)", tileName(t), MinOverviewLevel, MinContentLevel-1)
		}
	}
	return nil
}

// OverviewPath is where WriteOverview records a dataset's overview tiles:
// <dir>/state/overview.json.
func OverviewPath(dir string) string {
	return filepath.Join(dir, "state", "overview.json")
}

// WriteOverview records the overview tiles of the dataset in dir, the
// whole of what BuildOverview emitted, and the layout they were built in,
// at OverviewPath, sorted by level, x, y, through a temporary file and a
// rename. The file says the overview is built and matches the cells'
// squares, so the generator removes it before it changes a cell. No tiles
// is a record too. A layout that is not one, or a tile outside the overview
// levels, is an error, and nothing is written.
func WriteOverview(dir string, layout Layout, tiles []OverviewTile) error {
	layout = layout.orSingle()
	if layout != Single && layout != Split {
		return fmt.Errorf("worldtiles: write overview: layout %q is not %q or %q", layout, Single, Split)
	}
	if err := checkOverview(tiles); err != nil {
		return fmt.Errorf("worldtiles: write overview: %w", err)
	}
	sorted := slices.Clone(tiles)
	slices.SortFunc(sorted, func(a, b OverviewTile) int { return compareTiles(a.Tile(), b.Tile()) })
	if sorted == nil {
		sorted = []OverviewTile{} // "tiles": [], not null
	}
	data, err := marshalIndent(overviewJSON{Layout: layout, Tiles: sorted})
	if err == nil {
		err = writeFileAtomic(OverviewPath(dir), data)
	}
	if err != nil {
		return fmt.Errorf("worldtiles: write overview: %w", err)
	}
	return nil
}

// ReadOverview reads the overview tiles WriteOverview recorded, sorted by
// level, x, y, and the layout they were built in (Split for a record that
// names none). ok is false, with no error, when there is no record: the
// overview is not built, or not for the cells as they are now. A record
// that does not parse is an error naming its file.
func ReadOverview(dir string) (tiles []OverviewTile, layout Layout, ok bool, err error) {
	path := OverviewPath(dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, fmt.Errorf("worldtiles: read overview: %w", err)
	}
	var doc overviewJSON
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, "", false, fmt.Errorf("worldtiles: read overview: %s: %w", path, err)
	}
	slices.SortFunc(doc.Tiles, func(a, b OverviewTile) int { return compareTiles(a.Tile(), b.Tile()) })
	return doc.Tiles, doc.Layout.recorded(), true, nil
}
