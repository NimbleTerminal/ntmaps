package pyramid

import (
	"errors"
	"math"
	"testing"

	"nimbleterminal.dev/ntmaps/tile"
)

func TestFocusPyramidCounts(t *testing.T) {
	p := Plan{Focus: &Focus{Lat: 40.7570, Lon: -73.9862, MinZoom: 0, MaxZoom: 8}}
	s, err := p.Summary()
	if err != nil {
		t.Fatal(err)
	}
	// Zooms 0 and 1 have fewer than 4 tiles across and are kept whole.
	want := []int{1, 4, 16, 16, 16, 16, 16, 16, 16}
	if len(s.PerZoom) != len(want) {
		t.Fatalf("zooms: %+v", s.PerZoom)
	}
	total := 0
	for i, n := range want {
		if s.PerZoom[i].Zoom != i || s.PerZoom[i].Tiles != n {
			t.Errorf("zoom %d: %+v, want %d tiles", i, s.PerZoom[i], n)
		}
		total += n
	}
	if s.Tiles != total || s.EstimateBytes(1000) != int64(total)*1000 {
		t.Errorf("total %d, want %d", s.Tiles, total)
	}
}

// The focus must sit in the middle half of its block at every zoom, so the
// block at one level always contains the next level's block.
func TestFocusBlockCentersAndNests(t *testing.T) {
	for _, span := range []int{1, 2, 3, 4, 5, 8} {
		for _, pt := range [][2]float64{{40.7570, -73.9862}, {-33.86, 151.21}, {0, 0}, {64.1, -21.9}, {12.3, 179.99}, {-12.3, -179.99}} {
			f := Focus{Lat: pt[0], Lon: pt[1], MinZoom: 0, MaxZoom: 20, Span: span}
			var prev rect
			for z := 0; z <= 20; z++ {
				r := f.rect(z)
				n := 1 << uint(z)
				fx, fy := tileXY(f.Lat, f.Lon, z)
				dx := math.Mod(fx-float64(r.x0)+float64(n), float64(n))
				dy := fy - float64(r.y0)
				if r.w < n {
					lo, hi := float64(span)/2-0.5, float64(span)/2+0.5
					if dx < lo || dx > hi || dy < lo || dy > hi {
						t.Fatalf("span %d %v z%d: focus at %.3f,%.3f of block, want within %.1f..%.1f", span, pt, z, dx, dy, lo, hi)
					}
				}
				if z > 0 && span >= 4 && span%2 == 0 && prev.w < 1<<uint(z-1) {
					// Every tile's parent is in the level above.
					for i := range r.w {
						px := ((r.x0+i)%n)/2 - prev.x0
						if px < 0 {
							px += n / 2
						}
						if px >= prev.w {
							t.Fatalf("span %d %v z%d: column %d has no parent in %+v", span, pt, z, (r.x0+i)%n, prev)
						}
					}
					if r.y0/2 < prev.y0 || (r.y0+r.h-1)/2 >= prev.y0+prev.h {
						t.Fatalf("span %d %v z%d: rows %+v not inside %+v", span, pt, z, r, prev)
					}
				}
				prev = r
			}
		}
	}
}

func TestFocusWrapsDateLineAndClampsPoles(t *testing.T) {
	p := Plan{Focus: &Focus{Lat: 89, Lon: 179.999, MinZoom: 5, MaxZoom: 5}}
	ids, err := p.Tiles()
	if err != nil {
		t.Fatal(err)
	}
	cols := map[int]bool{}
	for _, id := range ids {
		cols[id.X] = true
		if id.Y < 0 || id.Y > 3 {
			t.Errorf("row %d: want the top four rows", id.Y)
		}
	}
	if len(ids) != 16 || !cols[30] || !cols[31] || !cols[0] || !cols[1] {
		t.Errorf("columns %v over %d tiles, want 30, 31, 0, 1", cols, len(ids))
	}
}

func TestBoxTiles(t *testing.T) {
	// One tile exactly: its edges must not pull in neighbors.
	lat1, lon0 := tile.Unproject(5, 6, 4, 1)
	lat0, lon1 := tile.Unproject(6, 7, 4, 1)
	ids, err := Plan{Boxes: []Box{{South: lat0, West: lon0, North: lat1, East: lon1, MinZoom: 4, MaxZoom: 5}}}.Tiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 5 || ids[0] != (tile.ID{Z: 4, X: 5, Y: 6}) || ids[1] != (tile.ID{Z: 5, X: 10, Y: 12}) || ids[4] != (tile.ID{Z: 5, X: 11, Y: 13}) {
		t.Errorf("tiles %v", ids)
	}

	world, err := Plan{Boxes: []Box{{South: -90, West: -180, North: 90, East: 180, MinZoom: 0, MaxZoom: 3}}}.Summary()
	if err != nil {
		t.Fatal(err)
	}
	if world.Tiles != 1+4+16+64 {
		t.Errorf("world: %d tiles", world.Tiles)
	}

	// Fiji: 170 E east to 170 W is two columns at zoom 4, not fourteen.
	cross, err := Plan{Boxes: []Box{{South: -20, West: 170, North: -10, East: -170, MinZoom: 4, MaxZoom: 4}}}.Tiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(cross) != 2 || cross[0].X != 0 || cross[1].X != 15 {
		t.Errorf("date line box: %v", cross)
	}
}

func TestOverlapsKeptOnceAndOrdered(t *testing.T) {
	p := Plan{
		Focus: &Focus{Lat: 10, Lon: 10, MinZoom: 3, MaxZoom: 4},
		Boxes: []Box{{South: 0, West: 0, North: 20, East: 20, MinZoom: 4, MaxZoom: 4}},
	}
	ids, err := p.Tiles()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(ids); i++ {
		a, b := ids[i-1], ids[i]
		if a == b || a.Z > b.Z || (a.Z == b.Z && (a.X > b.X || (a.X == b.X && a.Y >= b.Y))) {
			t.Fatalf("order or duplicate at %d: %v then %v", i, a, b)
		}
	}
	if len(ids) != 32 {
		t.Errorf("%d tiles, want 32: the box lies inside the focus block", len(ids))
	}
}

func TestPlanErrors(t *testing.T) {
	nan := math.NaN()
	bad := []Plan{
		{},
		{MaxTiles: -1, Focus: &Focus{}},
		{MaxTiles: HardMaxTiles + 1, Focus: &Focus{}},
		{Focus: &Focus{Lat: 91}},
		{Focus: &Focus{Lon: nan}},
		{Focus: &Focus{MinZoom: 3, MaxZoom: 2}},
		{Focus: &Focus{MaxZoom: MaxZoom + 1}},
		{Focus: &Focus{MinZoom: -1}},
		{Focus: &Focus{Span: -4}},
		{Focus: &Focus{Span: 5000}},
		{Boxes: []Box{{South: 1, North: 1, West: 0, East: 1}}},
		{Boxes: []Box{{South: 0, North: 1, West: 5, East: 5}}},
		{Boxes: []Box{{South: 0, North: 1, West: 0, East: 181}}},
		{Boxes: []Box{{South: 0, North: math.Inf(1), West: 0, East: 1}}},
		{Boxes: []Box{{South: 0, North: 1, West: 0, East: 1, MinZoom: 9, MaxZoom: 1}}},
		{Boxes: []Box{{South: -80, North: 80, West: -170, East: 170, MinZoom: 0, MaxZoom: 24}}},
		{MaxTiles: 10, Focus: &Focus{MinZoom: 0, MaxZoom: 8}},
		{MaxTiles: 20, Focus: &Focus{MinZoom: 2, MaxZoom: 2}, Boxes: []Box{{South: -80, North: 80, West: -170, East: 170, MinZoom: 2, MaxZoom: 3}}},
	}
	for i, p := range bad {
		if _, err := p.Tiles(); !errors.Is(err, ErrPlan) {
			t.Errorf("plan %d: got %v, want ErrPlan", i, err)
		}
	}
}
