package worldtiles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

// overviewTile7 is the level-7 tile the overview tests merge into, and
// tileFrame its frame.
var overviewTile7 = TileAt(7, 40, -74)

func tileFrame(t Tile) city.ENU {
	lat, lon := t.Center()
	return city.ENU{Origin: city.Geodetic{Lat: lat, Lon: lon}}
}

// squareAt is a square of 1000 m², 10 m blocks with their middle 20 m up,
// a spread of 100 m² each way and the default colours, centred x, y metres
// east and north of tile t's centre.
func squareAt(t Tile, x, y float64) Square {
	q := Square{Height: 20, Area: 1000, XX: 100, YY: 100, Block: 10}
	q.Lat, q.Lon = groundPoint(tileFrame(t), x, y)
	roof, wall := DefaultColors()
	q.Roof, q.Wall = unit(roof), unit(wall)
	return q
}

// tileDrop is how far tile t's tangent plane has fallen from the ellipsoid
// at x, y: negative.
func tileDrop(t Tile, x, y float64) float64 {
	enu := tileFrame(t)
	lat, lon := groundPoint(enu, x, y)
	return enu.Project(city.Geodetic{Lat: lat, Lon: lon}).Z
}

func TestOverviewConstants(t *testing.T) {
	if MinOverviewLevel != 0 || overviewFrameLevel != 4 {
		t.Fatalf("MinOverviewLevel = %d", MinOverviewLevel)
	}
	for level, want := range map[int]float64{7: 800, 6: 1600, 5: 3200, 4: 6400, 3: 12800, 0: 102400} {
		if got := MergeSize(level); got != want {
			t.Errorf("MergeSize(%d) = %v, want %v", level, got, want)
		}
		if got := overviewMinSigma(level); got != want/8 {
			t.Errorf("overviewMinSigma(%d) = %v, want %v", level, got, want/8)
		}
	}
}

// Two squares in one 800 m square merge by area-weighted moments, each
// bringing its own spread.
func TestMergeOverviewMoments(t *testing.T) {
	tile := overviewTile7
	a := squareAt(tile, 1000, 1000)
	a.XX, a.XY, a.YY = 100, 0, 400
	a.Roof, a.Wall = [3]float64{1, 0, 0}, [3]float64{0, 0, 1}
	b := squareAt(tile, 1300, 1400)
	b.Area, b.Height, b.Block = 3000, 40, 30
	b.XX, b.XY, b.YY = 900, 50, 100
	b.Roof, b.Wall = [3]float64{0, 0, 1}, [3]float64{1, 0, 0}

	splats, merged := MergeOverview(tile, []Square{a, b})
	if len(splats) != 1 || len(merged) != 1 {
		t.Fatalf("got %d splats and %d squares, want 1 and 1", len(splats), len(merged))
	}
	const (
		mx, my = 1225.0, 1300.0
		xx     = 0.25*(225*225+100) + 0.75*(75*75+900)
		yy     = 0.25*(300*300+400) + 0.75*(100*100+100)
		xy     = 0.25*(225*300) + 0.75*(75*100+50)
	)
	s := splats[0]
	up := 35 + 0.25*tileDrop(tile, 1000, 1000) + 0.75*tileDrop(tile, 1300, 1400)
	if !near(s.Position[0], mx, 1e-3) || !near(s.Position[2], -my, 1e-3) || !near(s.Position[1], up, 1e-3) {
		t.Errorf("position = %v, want [%v %v %v]", s.Position, mx, up, -my)
	}
	if want := 0.5 * math.Atan2(2*xy, xx-yy); !near(s.Yaw, want, 1e-6) {
		t.Errorf("yaw = %v, want %v", s.Yaw, want)
	}
	d := math.Sqrt((xx+yy)*(xx+yy)/4 - (xx*yy - xy*xy))
	for k, want := range [3]float64{1.2 * math.Sqrt((xx+yy)/2+d), 0.7 * 25 / 2, math.Max(1.2*math.Sqrt((xx+yy)/2-d), 100)} {
		if !near(s.Sigma[k], want, 1e-3) {
			t.Errorf("sigma[%d] = %v, want %v", k, s.Sigma[k], want)
		}
	}
	if want := 0.95 * (0.25 + 1.5*4000/(800*800)); !near(s.Opacity, want, 1e-9) {
		t.Errorf("opacity = %v, want %v", s.Opacity, want)
	}
	roof, wall := [3]float64{0.25, 0, 0.75}, [3]float64{0.75, 0, 0.25}
	if want := authorSH(roof, wall); !reflect.DeepEqual(s.SH, want) {
		t.Errorf("SH = %v, want %v", s.SH, want)
	}

	q := merged[0]
	if x, y := squareXY(tileFrame(tile).Origin, q); !near(x, mx, 1e-3) || !near(y, my, 1e-3) {
		t.Errorf("merged centre = %v, %v m, want %v, %v", x, y, mx, my)
	}
	if !near(q.Area, 4000, 1e-9) || !near(q.Height, 35, 1e-6) || !near(q.Block, 25, 1e-9) {
		t.Errorf("merged area %v, height %v, block %v; want 4000, 35, 25", q.Area, q.Height, q.Block)
	}
	if !near(q.XX, xx, 1e-3) || !near(q.XY, xy, 1e-3) || !near(q.YY, yy, 1e-3) {
		t.Errorf("merged covariance = %v, %v, %v; want %v, %v, %v", q.XX, q.XY, q.YY, xx, xy, yy)
	}
	if !nearColour(q.Roof, roof) || !nearColour(q.Wall, wall) {
		t.Errorf("merged colours = %v, %v; want %v, %v", q.Roof, q.Wall, roof, wall)
	}

	// A fully built-up square is as opaque as a splat gets.
	a.Area = 800 * 800
	if splats, _ := MergeOverview(tile, []Square{a}); len(splats) != 1 || splats[0].Opacity != 0.95 {
		t.Errorf("built-up square = %+v, want opacity 0.95", splats)
	}
}

// An isolated building is drawn no narrower than an eighth of its level's
// square, so it is not a speck from the distance its tile is seen at.
func TestMergeOverviewSigmaFloor(t *testing.T) {
	for level := 7; level >= overviewFrameLevel; level-- {
		tile := overviewTile7.Ancestor(level)
		q := squareAt(tile, 100, 100)
		q.Area, q.XX, q.YY = 50, 2, 2
		splats, _ := MergeOverview(tile, []Square{q})
		want := MergeSize(level) / 8
		if len(splats) != 1 || splats[0].Sigma[0] != want || splats[0].Sigma[2] != want {
			t.Errorf("level %d: %+v, want one splat %v m wide each way", level, splats, want)
		}
		if got := splats[0].Sigma[1]; got != 0.7*10/2 {
			t.Errorf("level %d: sigma up = %v, want 3.5", level, got)
		}
	}
}

// Squares either side of an output square's edge stay apart, and squares
// come out in order of their index, east first.
func TestMergeOverviewBoundary(t *testing.T) {
	tile := overviewTile7
	in := []Square{squareAt(tile, 810, 100), squareAt(tile, 790, 100), squareAt(tile, 790, -10)}
	splats, merged := MergeOverview(tile, in)
	if len(splats) != 3 || len(merged) != 3 {
		t.Fatalf("got %d splats and %d squares, want 3 and 3", len(splats), len(merged))
	}
	want := [][2]float64{{790, -10}, {790, 100}, {810, 100}}
	for i, s := range splats {
		if !near(s.Position[0], want[i][0], 1e-3) || !near(s.Position[2], -want[i][1], 1e-3) {
			t.Errorf("splat %d at %v, want %v", i, s.Position, want[i])
		}
		if x, y := squareXY(tileFrame(tile).Origin, merged[i]); !near(x, want[i][0], 1e-3) || !near(y, want[i][1], 1e-3) {
			t.Errorf("square %d at %v, %v; want %v", i, x, y, want[i])
		}
	}
	if s, q := MergeOverview(tile, nil); s != nil || q != nil {
		t.Errorf("no squares: %v, %v", s, q)
	}
	if s, q := MergeOverview(Tile{Level: 8}, in); s != nil || q != nil {
		t.Errorf("a level with no overview: %v, %v", s, q)
	}
}

// overviewRun is BuildOverview over squares held in memory, its results
// by tile.
func overviewRun(t *testing.T, squares map[Tile][]Square, workers int) map[Tile]TileResult {
	t.Helper()
	cells := slices.Collect(func(yield func(Tile) bool) {
		for c := range squares {
			if !yield(c) {
				return
			}
		}
	})
	out := map[Tile]TileResult{}
	var order []Tile
	err := BuildOverview(context.Background(), cells,
		func(c Tile) ([]Square, error) { return squares[c], nil },
		func(r TileResult) error {
			if _, dup := out[r.Tile]; dup {
				t.Errorf("tile %s emitted twice", tileName(r.Tile))
			}
			out[r.Tile] = r
			order = append(order, r.Tile)
			return nil
		},
		OverviewOptions{Layout: Split, Generator: "test", Copyright: "© test", Workers: workers})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range out {
		// An overview tile is a tile of the splat tileset alone.
		if r.SplatGLB == nil || r.MeshGLB != nil || r.Leaf || r.Splats == 0 || r.Buildings != 0 || r.Meshed != 0 || r.Squares != nil {
			t.Errorf("tile %s: a splat glb of %d bytes, a mesh glb of %d, %d splats, %d buildings", tileName(r.Tile), len(r.SplatGLB), len(r.MeshGLB), r.Splats, r.Buildings)
		}
		if g := readTile(t, r); g.splats != r.Splats || len(g.vertices) != 0 {
			t.Errorf("tile %s: the glb holds %d splats and %d vertices, want %d and 0", tileName(r.Tile), g.splats, len(g.vertices), r.Splats)
		}
	}
	return out
}

func TestBuildOverviewTiles(t *testing.T) {
	// Two cells in one level-7 tile, one in its eastern neighbour.
	t7 := overviewTile7
	a := Tile{Level: 8, X: 2 * t7.X, Y: 2 * t7.Y}
	b := Tile{Level: 8, X: 2*t7.X + 1, Y: 2*t7.Y + 1}
	c := Tile{Level: 8, X: 2*t7.X + 2, Y: 2 * t7.Y}
	east := Tile{Level: 7, X: t7.X + 1, Y: t7.Y}
	// The last of a's squares is exactly on the edge between the two
	// level-7 tiles: it belongs with its cell.
	edge := squareAt(t7, 0, 0)
	edge.Lon, edge.Lat = t7.East(), (t7.South()+t7.North())/2
	squares := map[Tile][]Square{
		a: {squareAt(t7, -30000, -20000), edge},
		b: {squareAt(t7, 30000, 20000)},
		c: {squareAt(east, -30000, -20000), squareAt(east, -30000, -10000)},
	}
	out := overviewRun(t, squares, 1)

	want := map[Tile]int{t7: 3, east: 2}
	for level := 6; level >= overviewFrameLevel; level-- {
		want[t7.Ancestor(level)] += 3
		want[east.Ancestor(level)] += 2
	}
	for level := overviewFrameLevel - 1; level >= MinOverviewLevel; level-- {
		want[t7.Ancestor(level)] = 4 // two squares 10 km apart share one of 12.8 km
	}
	got := map[Tile]int{}
	for tile, r := range out {
		got[tile] = r.Splats
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("splats by tile = %v, want %v", got, want)
	}
	for tile, r := range out {
		g := readTile(t, r)
		if g.generator != "test" || g.copyright != "© test" {
			t.Errorf("tile %s: generator %q, copyright %q", tileName(tile), g.generator, g.copyright)
		}
		lat, lon := tile.Center()
		if !near(g.origin.Lat, lat, 1e-9) || !near(g.origin.Lon, lon, 1e-9) || !near(g.origin.Height, 0, 1e-6) {
			t.Errorf("tile %s is drawn at %+v, want its centre at height 0", tileName(tile), g.origin)
		}
	}
}

// overviewCity is a few hundred squares scattered over the four cells of
// one level-7 tile and one cell of its western neighbour, which shares its
// level-6 tile, by cell.
func overviewCity() map[Tile][]Square {
	rng := rand.New(rand.NewSource(7))
	t7 := overviewTile7
	out := map[Tile][]Square{}
	for _, cell := range []Tile{
		{Level: 8, X: 2 * t7.X, Y: 2 * t7.Y}, {Level: 8, X: 2*t7.X + 1, Y: 2 * t7.Y},
		{Level: 8, X: 2 * t7.X, Y: 2*t7.Y + 1}, {Level: 8, X: 2*t7.X + 1, Y: 2*t7.Y + 1},
		{Level: 8, X: 2*t7.X - 1, Y: 2 * t7.Y},
	} {
		for range 120 {
			q := Square{
				Lat:    cell.South() + rng.Float64()*(cell.North()-cell.South()),
				Lon:    cell.West() + rng.Float64()*(cell.East()-cell.West()),
				Height: 500 * rng.Float64(), Area: 100 + 50000*rng.Float64(),
				XX: 12000 * rng.Float64(), YY: 12000 * rng.Float64(),
				Block: 3 + 40*rng.Float64(),
				Roof:  [3]float64{rng.Float64(), rng.Float64(), rng.Float64()},
				Wall:  [3]float64{rng.Float64(), rng.Float64(), rng.Float64()},
			}
			q.XY = (rng.Float64() - 0.5) * math.Sqrt(q.XX*q.YY)
			out[cell] = append(out[cell], q)
		}
	}
	return out
}

func totalArea(squares []Square) (area float64) {
	for _, q := range squares {
		area += q.Area
	}
	return area
}

// Each level is built from the one below. Area is conserved all the way
// up, and a level-6 square made from level-7 squares is the square made
// from the level-8 squares directly.
func TestOverviewHierarchy(t *testing.T) {
	var level8 []Square
	for _, sq := range overviewCity() {
		level8 = append(level8, sq...)
	}
	want := totalArea(level8)
	below := map[Tile][]Square{}
	for _, q := range level8 {
		// By place, here: every square is well inside its cell.
		tile := TileAt(7, q.Lat, q.Lon)
		below[tile] = append(below[tile], q)
	}
	var level7 []Square
	for level := 7; level >= overviewFrameLevel; level-- {
		next := map[Tile][]Square{}
		area := 0.0
		for tile, in := range below {
			splats, merged := MergeOverview(tile, in)
			if len(splats) != len(merged) || len(merged) == 0 || len(merged) > len(in) {
				t.Fatalf("tile %s: %d splats and %d squares from %d", tileName(tile), len(splats), len(merged), len(in))
			}
			area += totalArea(merged)
			if level > overviewFrameLevel {
				next[tile.Ancestor(level-1)] = append(next[tile.Ancestor(level-1)], merged...)
			}
			if level == 7 {
				level7 = append(level7, merged...)
			}
		}
		if !near(area, want, 1e-6*want) {
			t.Errorf("level %d holds %v m², the level-8 squares %v", level, area, want)
		}
		below = next
	}

	// One sparse case, so that no 1600 m square's contents are split
	// differently by the 800 m squares between: three squares 300 m apart.
	t6 := overviewTile7.Ancestor(6)
	in := []Square{squareAt(t6, 20100, 29100), squareAt(t6, 20400, 29100), squareAt(t6, 20400, 29400)}
	in[1].Area, in[1].Height, in[2].Block = 5000, 80, 25
	lat, lon := groundPoint(tileFrame(t6), 20100, 29100)
	t7 := TileAt(7, lat, lon)
	_, mid := MergeOverview(t7, in)
	viaSplats, via := MergeOverview(t6, mid)
	directSplats, direct := MergeOverview(t6, in)
	if len(via) != 1 || len(direct) != 1 {
		t.Fatalf("%d squares by way of level 7, %d directly; want 1 and 1", len(via), len(direct))
	}
	v, d := via[0], direct[0]
	vx, vy := squareXY(tileFrame(t6).Origin, v)
	dx, dy := squareXY(tileFrame(t6).Origin, d)
	if !near(vx, dx, 0.05) || !near(vy, dy, 0.05) || !near(v.Height, d.Height, 1e-3) || !near(v.Area, d.Area, 1e-6) || !near(v.Block, d.Block, 1e-6) {
		t.Errorf("by way of level 7: %+v\ndirectly: %+v", v, d)
	}
	// The spreads agree to within the turn between the two tiles' norths.
	if !near(v.XX, d.XX, 0.02*d.XX) || !near(v.YY, d.YY, 0.02*d.YY) || !near(v.XY, d.XY, 0.02*math.Sqrt(d.XX*d.YY)) {
		t.Errorf("covariance by way of level 7 = %v, %v, %v; directly %v, %v, %v", v.XX, v.XY, v.YY, d.XX, d.XY, d.YY)
	}
	for k := range 3 {
		if !near(viaSplats[0].Position[k], directSplats[0].Position[k], 0.05) || !near(viaSplats[0].Sigma[k], directSplats[0].Sigma[k], 0.01*directSplats[0].Sigma[k]) {
			t.Errorf("splat by way of level 7 = %+v, directly %+v", viaSplats[0], directSplats[0])
		}
	}
}

// The glbs depend on the squares alone: not on the order of the cells, of
// a cell's squares, or on how many tiles are built at once.
func TestBuildOverviewDeterministic(t *testing.T) {
	squares := overviewCity()
	first := overviewRun(t, squares, 1)
	if len(first) != 2+7 {
		t.Fatalf("%d tiles, want two at level 7 and one at each of 6 to 0", len(first))
	}
	rng := rand.New(rand.NewSource(1))
	for _, workers := range []int{1, 3, 16} {
		shuffled := map[Tile][]Square{}
		for cell, sq := range squares {
			sq = slices.Clone(sq)
			rng.Shuffle(len(sq), func(i, j int) { sq[i], sq[j] = sq[j], sq[i] })
			shuffled[cell] = sq
		}
		again := overviewRun(t, shuffled, workers)
		if len(again) != len(first) {
			t.Fatalf("%d workers: %d tiles, want %d", workers, len(again), len(first))
		}
		for tile, r := range first {
			if !bytes.Equal(again[tile].SplatGLB, r.SplatGLB) {
				t.Errorf("%d workers, squares shuffled: tile %s differs", workers, tileName(tile))
			}
		}
	}
}

// Tiles are emitted a level-4 tile at a time, level 7 first, in x, y order,
// and then levels 3 to 0.
func TestBuildOverviewOrder(t *testing.T) {
	squares := overviewCity()
	far := Tile{Level: 8, X: 3, Y: 100}
	squares[far] = []Square{squareAt(far, 0, 0)}
	var mu sync.Mutex
	var got []Tile
	err := BuildOverview(context.Background(), slices.Collect(func(yield func(Tile) bool) {
		for c := range squares {
			if !yield(c) {
				return
			}
		}
	}), func(c Tile) ([]Square, error) { return squares[c], nil }, func(r TileResult) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Tile)
		return nil
	}, OverviewOptions{Layout: Split, Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	t7 := overviewTile7
	want := []Tile{far.Ancestor(7), far.Ancestor(6), far.Ancestor(5), far.Ancestor(4),
		{Level: 7, X: t7.X - 1, Y: t7.Y}, t7, t7.Ancestor(6), t7.Ancestor(5), t7.Ancestor(4),
		far.Ancestor(3), t7.Ancestor(3), far.Ancestor(2), t7.Ancestor(2), far.Ancestor(1), t7.Ancestor(1), {}}
	if !slices.Equal(got, want) {
		t.Errorf("emitted %v, want %v", got, want)
	}
}

func TestBuildOverviewErrors(t *testing.T) {
	ctx := context.Background()
	cell := Tile{Level: 8, X: 2 * overviewTile7.X, Y: 2 * overviewTile7.Y}
	squares := []Square{squareAt(overviewTile7, -30000, -20000)}
	load := func(Tile) ([]Square, error) { return squares, nil }
	emit := func(TileResult) error { return nil }

	for _, bad := range []Tile{{Level: 7, X: 1, Y: 1}, {Level: 8, X: 256, Y: 0}} {
		if err := BuildOverview(ctx, []Tile{bad}, load, emit, OverviewOptions{Layout: Split}); err == nil || !strings.HasPrefix(err.Error(), "worldtiles: overview: ") {
			t.Errorf("cell %v: err = %v", bad, err)
		}
	}
	boom := errors.New("boom")
	err := BuildOverview(ctx, []Tile{cell}, func(Tile) ([]Square, error) { return nil, boom }, emit, OverviewOptions{Layout: Split})
	if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "worldtiles: overview: ") {
		t.Errorf("load error: %v", err)
	}
	if err := BuildOverview(ctx, []Tile{cell}, load, func(TileResult) error { return boom }, OverviewOptions{Layout: Split}); !errors.Is(err, boom) {
		t.Errorf("emit error: %v", err)
	}
	err = BuildOverview(ctx, []Tile{cell}, load, emit, OverviewOptions{Layout: Split, MaxTileBytes: 100})
	if want := fmt.Sprintf("worldtiles: overview: splat tile %s is ", tileName(overviewTile7)); err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), "over the 100 byte limit") {
		t.Errorf("over the limit: %v", err)
	}
	if err := BuildOverview(ctx, []Tile{cell}, load, emit, OverviewOptions{Layout: Split, MaxTileBytes: -1}); err == nil {
		t.Error("a negative limit is accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := BuildOverview(cancelled, []Tile{cell}, load, emit, OverviewOptions{Layout: Split}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	// A cell with no squares, and no cells, make no tiles.
	n := 0
	count := func(TileResult) error { n++; return nil }
	if err := BuildOverview(ctx, []Tile{cell}, func(Tile) ([]Square, error) { return nil, nil }, count, OverviewOptions{Layout: Split}); err != nil || n != 0 {
		t.Errorf("no squares: %d tiles, err %v", n, err)
	}
	if err := BuildOverview(ctx, nil, load, count, OverviewOptions{Layout: Split}); err != nil || n != 0 {
		t.Errorf("no cells: %d tiles, err %v", n, err)
	}
	// A cell named twice is read once.
	if err := BuildOverview(ctx, []Tile{cell, cell}, load, count, OverviewOptions{Layout: Split}); err != nil || n != 8 {
		t.Errorf("a cell twice: %d tiles, err %v; want 8", n, err)
	}
}

// Levels 0 to 3 are merged in the frames of the level-4 tiles below, so a
// Gaussian stays on the ground wherever its tile's plane goes: cities on
// opposite sides of the Earth, which fall on one square of the level-0
// tile's plane, are two Gaussians, each a ball in its own place.
func TestCoarseOverviewAroundTheGlobe(t *testing.T) {
	places := []city.Geodetic{{Lat: 20.5, Lon: 30.5}, {Lat: 20.5, Lon: 149.5}, {Lat: -60, Lon: -175}}
	squares := map[Tile][]Square{}
	for _, g := range places {
		cell := TileAt(BakeLevel, g.Lat, g.Lon)
		q := squareAt(cell, 0, 0)
		q.Lat, q.Lon = g.Lat, g.Lon
		squares[cell] = append(squares[cell], q)
	}
	enu := centerFrame(Tile{})
	if a, b := enu.Project(places[0]), enu.Project(places[1]); !near(a.X, b.X, 1) || !near(a.Y, b.Y, 1) {
		t.Fatalf("the first two places are at %v and %v, want one place on the level-0 plane", a, b)
	}

	got := map[Tile][]bake.Splat{}
	for cell, sq := range squares {
		for level := overviewFrameLevel - 1; level >= 0; level-- {
			splats, merged := mergeCoarse(cell.Ancestor(overviewFrameLevel), level, slices.Clone(sq))
			if totalArea(merged) != totalArea(sq) {
				t.Errorf("level %d holds %v m², want %v", level, totalArea(merged), totalArea(sq))
			}
			got[cell.Ancestor(level)] = append(got[cell.Ancestor(level)], splats...)
		}
	}
	if n := len(got[Tile{}]); n != len(places) {
		t.Errorf("%d splats at level 0, want %d", n, len(places))
	}
	for tile, splats := range got {
		frame, want := centerFrame(tile), MergeSize(tile.Level)/8
		for _, s := range splats {
			if s.Sigma != [3]float64{want, want, want} || s.Yaw != 0 {
				t.Errorf("tile %s: sigma %v, yaw %v; want a ball of %v m", tileName(tile), s.Sigma, s.Yaw, want)
			}
			at, _ := frame.Unproject(city.Vec3{X: s.Position[0], Y: -s.Position[2], Z: s.Position[1]})
			if !slices.ContainsFunc(places, func(g city.Geodetic) bool {
				// squareAt's blocks have their middle 20 m up.
				return near(at.Lat, g.Lat, 1e-4) && near(at.Lon, g.Lon, 1e-4) && near(at.Height, 20, 1)
			}) {
				t.Errorf("tile %s: a splat at %+v, want one of %v", tileName(tile), at, places)
			}
		}
	}

	// The built dataset holds the same: one root tile with all three.
	if out := overviewRun(t, squares, 4); out[Tile{}].Splats != len(places) {
		t.Errorf("the level-0 tile holds %d splats, want %d", out[Tile{}].Splats, len(places))
	}
}

// Moving a Gaussian to a tilted frame turns its colours with the ground:
// the roof still shows from straight above the place, the wall from its
// horizon.
func TestMoveSplatColors(t *testing.T) {
	from := city.ENU{Origin: city.Geodetic{Lat: 40, Lon: -74}}
	to := city.ENU{Origin: city.Geodetic{}}
	roof, wall := [3]float64{0.9, 0.5, 0.1}, [3]float64{0.2, 0.4, 0.6}
	s := bake.Splat{Sigma: [3]float64{400, 5, 100}, Yaw: 1, Opacity: 0.5, SH: authorSH(roof, wall)}
	moved := moveSplat(s, from, to)
	if moved.Opacity != 0.5 || !near(moved.Sigma[0], 200, 1e-9) || moved.Sigma[1] != moved.Sigma[0] || moved.Sigma[2] != moved.Sigma[0] {
		t.Errorf("moved = %+v, want a 200 m ball of opacity 0.5", moved)
	}
	// color is what a splat shows towards d, a direction in its frame.
	color := func(s bake.Splat, d city.Vec3) (c [3]float64) {
		for k := range 3 {
			c[k] = 0.5 + shY00*s.SH[0][k] + shY1*(s.SH[1][k]*d.Z+s.SH[2][k]*d.Y+s.SH[3][k]*d.X)
		}
		return c
	}
	if c := color(s, city.Vec3{Z: 1}); !nearColour(c, roof) {
		t.Fatalf("from above the splat shows %v, want its roof %v", c, roof)
	}
	zero := to.FromECEF(from.ToECEF(city.Vec3{}))
	for _, d := range []city.Vec3{{Z: 1}, {X: 1}, {Y: 1}, {X: -0.6, Y: -0.8}, {X: 0.48, Y: -0.6, Z: 0.64}} {
		v := to.FromECEF(from.ToECEF(d))
		turned := city.Vec3{X: v.X - zero.X, Y: v.Y - zero.Y, Z: v.Z - zero.Z}
		if got, want := color(moved, turned), color(s, d); !nearColour(got, want) {
			t.Errorf("towards %v the moved splat shows %v, want %v", d, got, want)
		}
	}
}

func TestSquaresFile(t *testing.T) {
	dir := t.TempDir()
	cell := Tile{Level: 8, X: 75, Y: 186}
	if got, want := SquaresPath(dir, cell), dir+"/state/overview/8-75-186.squares.gz"; got != want {
		t.Errorf("SquaresPath = %q, want %q", got, want)
	}
	if sq, err := ReadSquares(dir, cell); sq != nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no file: %v, %v", sq, err)
	}
	squares := overviewCity()[Tile{Level: 8, X: 2 * overviewTile7.X, Y: 2 * overviewTile7.Y}]
	squares[3].XY, squares[4].Height = -1.0/3, -417.25
	if err := WriteSquares(dir, cell, squares); err != nil {
		t.Fatal(err)
	}
	first := readFile(t, SquaresPath(dir, cell))
	got, err := ReadSquares(dir, cell)
	if err != nil || !reflect.DeepEqual(got, squares) {
		t.Fatalf("read back %d squares (err %v), want the %d written, bit for bit", len(got), err, len(squares))
	}
	if err := WriteSquares(dir, cell, squares); err != nil || !bytes.Equal(readFile(t, SquaresPath(dir, cell)), first) {
		t.Errorf("a second write differs (err %v)", err)
	}
	entries, _ := os.ReadDir(dir + "/state/overview")
	if len(entries) != 1 {
		t.Errorf("%d files in state/overview, want only the squares", len(entries))
	}

	// A file that is cut short, or is not a squares file, does not read.
	for name, data := range map[string][]byte{"cut short": first[:len(first)-9], "not gzip": []byte("squares"), "empty": nil} {
		if err := os.WriteFile(SquaresPath(dir, cell), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadSquares(dir, cell); err == nil || !strings.Contains(err.Error(), "8-75-186.squares.gz") {
			t.Errorf("%s: err = %v, want one naming the file", name, err)
		}
	}

	// No squares is no file: an old one is removed.
	if err := WriteSquares(dir, cell, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(SquaresPath(dir, cell)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file is still there: %v", err)
	}
	if err := WriteSquares(dir, cell, nil); err != nil {
		t.Errorf("removing no file: %v", err)
	}
	if err := WriteSquares(dir, Tile{Level: 7, X: 1, Y: 1}, squares); err == nil {
		t.Error("a level-7 cell is accepted")
	}
	bad := slices.Clone(squares)
	bad[2].Area = math.NaN()
	if err := WriteSquares(dir, cell, bad); err == nil {
		t.Error("a square with a NaN area is written")
	}
}

func TestOverviewFile(t *testing.T) {
	dir := t.TempDir()
	if tiles, _, ok, err := ReadOverview(dir); tiles != nil || ok || err != nil {
		t.Errorf("no file: %v, %v, %v", tiles, ok, err)
	}
	tiles := []OverviewTile{{Level: 4, X: 4, Y: 11, Bytes: 900, Splats: 7}, {Level: 7, X: 37, Y: 92, Bytes: 1200, Splats: 9}}
	if err := WriteOverview(dir, Split, []OverviewTile{tiles[1], tiles[0]}); err != nil {
		t.Fatal(err)
	}
	if got, want := OverviewPath(dir), dir+"/state/overview.json"; got != want {
		t.Errorf("OverviewPath = %q, want %q", got, want)
	}
	data := string(readFile(t, OverviewPath(dir)))
	if !strings.HasPrefix(data, "{\n  \"layout\": \"split\",\n  \"tiles\": [\n    {\n      \"level\": 4,\n      \"x\": 4,\n      \"y\": 11,\n      \"bytes\": 900,\n      \"splats\": 7\n    },") {
		t.Errorf("overview.json:\n%s", data)
	}
	got, layout, ok, err := ReadOverview(dir)
	if err != nil || !ok || layout != Split || !slices.Equal(got, tiles) {
		t.Errorf("read back %v, %v, %v; want %v sorted by level, x, y", got, ok, err, tiles)
	}
	// No tiles is still a record: the overview was built and is empty.
	if err := WriteOverview(dir, Split, nil); err != nil {
		t.Fatal(err)
	}
	if got, _, ok, err := ReadOverview(dir); err != nil || !ok || len(got) != 0 {
		t.Errorf("empty: %v, %v, %v", got, ok, err)
	}
	for _, bad := range []OverviewTile{{Level: 8, X: 75, Y: 186}, {Level: -1}, {Level: 3, X: 8, Y: 1}, {Level: 7, X: 128, Y: 0}} {
		if err := WriteOverview(dir, Split, []OverviewTile{bad}); err == nil || !strings.HasPrefix(err.Error(), "worldtiles: write overview: ") {
			t.Errorf("tile %+v: err = %v", bad, err)
		}
	}
	if err := os.WriteFile(OverviewPath(dir), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadOverview(dir); err == nil || !strings.Contains(err.Error(), "overview.json") {
		t.Errorf("a broken file: %v", err)
	}
}

// scopedRun is BuildOverview in scoped mode over squares held in memory
// with the sources of each cell, giving each tile's copyright.
func scopedRun(t *testing.T, squares map[Tile][]Square, sources map[Tile]Sources, workers int) map[Tile]string {
	t.Helper()
	var cells []Tile
	for c := range squares {
		cells = append(cells, c)
	}
	rule := CreditRule{Extra: []string{"Extra"}}
	got := map[Tile]string{}
	var mu sync.Mutex
	err := BuildOverview(context.Background(), cells,
		func(c Tile) ([]Square, error) { return squares[c], nil },
		func(r TileResult) error {
			got[r.Tile] = readTile(t, r).copyright
			return nil
		},
		OverviewOptions{
			Layout: Split, Generator: "test", Workers: workers, Credit: &rule,
			CellSources: func(c Tile) Sources {
				mu.Lock()
				defer mu.Unlock()
				return sources[c]
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// checkScoped checks every tile credits exactly the union of the sources of
// the cells under it, and that there are tiles for the levels named.
func checkScoped(t *testing.T, got map[Tile]string, squares map[Tile][]Square, sources map[Tile]Sources) {
	t.Helper()
	rule := CreditRule{Extra: []string{"Extra"}}
	want := map[Tile]Sources{}
	for cell, sq := range squares {
		if len(sq) == 0 {
			continue
		}
		for level := MinOverviewLevel; level < BakeLevel; level++ {
			want[cell.Ancestor(level)] |= sources[cell]
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d tiles, want %d", len(got), len(want))
	}
	for tile, src := range want {
		if c, ok := got[tile]; !ok || c != rule.Credit(src) {
			t.Errorf("tile %s: credit %q (present %v), want %q", tileName(tile), c, ok, rule.Credit(src))
		}
	}
}

// Two cells far apart credit their own source in the tiles over them alone,
// and the tiles over both credit both.
func TestOverviewScopedCredits(t *testing.T) {
	a := TileAt(BakeLevel, 40.7, -74)    // New York: OpenStreetMap
	b := TileAt(BakeLevel, -33.9, 151.2) // Sydney: Google
	sq := func(c Tile) []Square { return []Square{squareAt(c, 0, 0)} }
	squares := map[Tile][]Square{a: sq(a), b: sq(b)}
	sources := map[Tile]Sources{a: OSM, b: Google}
	rule := CreditRule{Extra: []string{"Extra"}}

	got := scopedRun(t, squares, sources, 1)
	for level := BakeLevel - 1; level >= overviewFrameLevel; level-- {
		if c := got[a.Ancestor(level)]; c != rule.Credit(OSM) {
			t.Errorf("level %d over a: %q, want %q", level, c, rule.Credit(OSM))
		}
		if c := got[b.Ancestor(level)]; c != rule.Credit(Google) {
			t.Errorf("level %d over b: %q, want %q", level, c, rule.Credit(Google))
		}
	}
	if c := got[Tile{}]; c != rule.Credit(OSM|Google) {
		t.Errorf("level 0: %q, want %q", c, rule.Credit(OSM|Google))
	}
	checkScoped(t, got, squares, sources)
	for _, workers := range []int{2, 8} {
		if again := scopedRun(t, squares, sources, workers); !reflect.DeepEqual(again, got) {
			t.Errorf("%d workers: credits differ from one worker's", workers)
		}
	}
}

// A cell's squares are in the tiles over the cell wherever their centres
// lie, so a square on the edge of its tile, or a good way into the
// neighbour's, is credited in the tile it is in: the cell's, and not less.
func TestOverviewNeighbourCredit(t *testing.T) {
	t7 := overviewTile7
	a := Tile{Level: 8, X: 2 * t7.X, Y: 2 * t7.Y}
	c := Tile{Level: 8, X: 2*t7.X + 2, Y: 2 * t7.Y}
	east := Tile{Level: 7, X: t7.X + 1, Y: t7.Y}
	edge := squareAt(t7, 0, 0)
	edge.Lon, edge.Lat = t7.East(), (t7.South()+t7.North())/2
	squares := map[Tile][]Square{
		// a's squares both lie in east, which is not a's tile.
		a: {edge, squareAt(east, 0, 0)},
		c: {squareAt(east, -30000, -20000)},
	}
	sources := map[Tile]Sources{a: OSM, c: Google}
	rule := CreditRule{Extra: []string{"Extra"}}

	got := scopedRun(t, squares, sources, 1)
	if got[t7] != rule.Credit(OSM) {
		t.Errorf("a's tile: %q, want %q", got[t7], rule.Credit(OSM))
	}
	if got[east] != rule.Credit(Google) {
		t.Errorf("east tile: %q, want %q", got[east], rule.Credit(Google))
	}
	// The first tile over both cells credits both.
	level := 6
	for t7.Ancestor(level) != east.Ancestor(level) {
		level--
	}
	if tile := t7.Ancestor(level); got[tile] != rule.Credit(OSM|Google) {
		t.Errorf("shared level-%d tile %s: %q, want %q", level, tileName(tile), got[tile], rule.Credit(OSM|Google))
	}
	checkScoped(t, got, squares, sources)

	// A cell with no squares credits nothing.
	squares[c] = nil
	got = scopedRun(t, squares, sources, 4)
	if got[east] != "" {
		t.Errorf("a cell with no squares: east tile %q, want no tile", got[east])
	}
	if top := t7.Ancestor(MinOverviewLevel); got[top] != rule.Credit(OSM) {
		t.Errorf("a cell with no squares: level 0 %q, want %q", got[top], rule.Credit(OSM))
	}
	checkScoped(t, got, squares, sources)
}

func TestOverviewScopedOptions(t *testing.T) {
	cell := Tile{Level: 8, X: 2 * overviewTile7.X, Y: 2 * overviewTile7.Y}
	load := func(Tile) ([]Square, error) { return []Square{squareAt(overviewTile7, 0, 0)}, nil }
	emit := func(TileResult) error { return nil }
	rule := &CreditRule{}
	src := func(Tile) Sources { return OSM }
	for name, o := range map[string]OverviewOptions{
		"credit without sources": {Credit: rule},
		"sources without credit": {CellSources: src},
		"credit and copyright":   {Credit: rule, CellSources: src, Copyright: "c"},
	} {
		if err := BuildOverview(context.Background(), []Tile{cell}, load, emit, o); err == nil || !strings.HasPrefix(err.Error(), "worldtiles: overview: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := BuildOverview(context.Background(), []Tile{cell}, load, emit, OverviewOptions{Credit: rule, CellSources: src}); err != nil {
		t.Errorf("scoped: %v", err)
	}
}
