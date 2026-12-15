package worldtiles

import (
	"math"
	"testing"
)

func TestTileAt(t *testing.T) {
	// Stamford
	s := TileAt(15, 41.0534, -73.5387)
	if s.West() > -73.5387 || s.East() <= -73.5387 || s.South() > 41.0534 || s.North() <= 41.0534 {
		t.Fatal("not inside own tile")
	}
	if got := s.East() - s.West(); math.Abs(got-360.0/32768) > 1e-12 {
		t.Fatal(got)
	}
	if got := s.North() - s.South(); math.Abs(got-180.0/32768) > 1e-12 {
		t.Fatal(got)
	}
	if a := s.Ancestor(8); a != TileAt(8, 41.0534, -73.5387) {
		t.Fatal(a)
	}
	if TileAt(0, 0, 0) != (Tile{}) {
		t.Fatal()
	}
	if TileAt(15, 0, 180) != TileAt(15, 0, -180) {
		t.Fatal("antimeridian")
	}
	if p := TileAt(15, 90, 0); p.Y != 32767 {
		t.Fatal(p)
	}
	if p := TileAt(15, -90, 0); p.Y != 0 {
		t.Fatal(p)
	}
}

func TestTileAtWrapAndClamp(t *testing.T) {
	if got := TileAt(15, 0, 180); got.X != 0 {
		t.Fatalf("lon 180: %+v", got)
	}
	if got := TileAt(15, 0, 540.0); got.X != 0 {
		t.Fatalf("lon 540: %+v", got)
	}
	if got, want := TileAt(15, 0, -181), TileAt(15, 0, 179); got != want {
		t.Fatalf("lon -181: %+v want %+v", got, want)
	}
	if got := TileAt(15, 0, 179.9999999); got.X != 32767 {
		t.Fatalf("just west of 180: %+v", got)
	}
	// Just west of -180 is just west of 180: the last column, even though
	// the wrapped value rounds to exactly 360 and must not reach x = 2^level.
	if got := TileAt(15, 0, math.Nextafter(-180, math.Inf(-1))); got.X != 32767 {
		t.Fatalf("just west of -180: %+v", got)
	}
	if got := TileAt(15, 123, 0); got.Y != 32767 {
		t.Fatalf("lat 123: %+v", got)
	}
	if got := TileAt(15, -123, 0); got.Y != 0 {
		t.Fatalf("lat -123: %+v", got)
	}
	for _, lvl := range []int{0, 8, 12, 15} {
		if got := TileAt(lvl, 90, 180); !got.Valid() {
			t.Fatalf("level %d corner invalid: %+v", lvl, got)
		}
	}
}

func TestTileBounds(t *testing.T) {
	// Level 8: 256 columns and 256 rows, so 1.40625 x 0.703125 degrees.
	tile := Tile{Level: 8, X: 0, Y: 0}
	if tile.West() != -180 || tile.South() != -90 {
		t.Fatalf("origin: %v %v", tile.West(), tile.South())
	}
	if tile.East()-tile.West() != 1.40625 || tile.North()-tile.South() != 0.703125 {
		t.Fatalf("size: %v x %v", tile.East()-tile.West(), tile.North()-tile.South())
	}
	last := Tile{Level: 8, X: 255, Y: 255}
	if last.East() != 180 || last.North() != 90 {
		t.Fatalf("far corner: %v %v", last.East(), last.North())
	}
	lat, lon := Tile{Level: 1, X: 1, Y: 0}.Center()
	if lat != -45 || lon != 90 {
		t.Fatalf("center: %v %v", lat, lon)
	}
	root := Tile{}
	if root.West() != -180 || root.East() != 180 || root.South() != -90 || root.North() != 90 {
		t.Fatalf("root: %v %v %v %v", root.West(), root.South(), root.East(), root.North())
	}
}

func TestTileAncestorContainsValid(t *testing.T) {
	leaf := TileAt(15, 41.0534, -73.5387)
	if got := leaf.Ancestor(15); got != leaf {
		t.Fatalf("self ancestor: %+v", got)
	}
	for _, lvl := range []int{0, 8, 12, 14} {
		a := leaf.Ancestor(lvl)
		if a.Level != lvl || a != TileAt(lvl, 41.0534, -73.5387) {
			t.Fatalf("ancestor %d: %+v", lvl, a)
		}
		if !a.Contains(41.0534, -73.5387) {
			t.Fatalf("ancestor %d does not contain point", lvl)
		}
	}

	if !leaf.Contains(41.0534, -73.5387) {
		t.Fatal("tile must contain its own point")
	}
	if !leaf.Contains(leaf.South(), leaf.West()) {
		t.Fatal("south-west corner is inside (half-open)")
	}
	if leaf.Contains(leaf.North(), leaf.West()) || leaf.Contains(leaf.South(), leaf.East()) {
		t.Fatal("north and east edges belong to the neighbour")
	}
	if leaf.Contains(math.NaN(), -73.5387) || leaf.Contains(41.0534, math.NaN()) {
		t.Fatal("NaN is in no tile")
	}
	top := Tile{Level: 15, X: 0, Y: 32767}
	if !top.Contains(90, -180) || !top.Contains(90, 180) {
		t.Fatal("pole row includes latitude 90 and lon 180 wraps to x 0")
	}

	for _, c := range []struct {
		t    Tile
		want bool
	}{
		{Tile{0, 0, 0}, true},
		{Tile{15, 32767, 32767}, true},
		{Tile{15, 32768, 0}, false},
		{Tile{15, 0, 32768}, false},
		{Tile{15, -1, 0}, false},
		{Tile{15, 0, -1}, false},
		{Tile{16, 0, 0}, false},
		{Tile{-1, 0, 0}, false},
		{Tile{0, 1, 0}, false},
		{Tile{0, 0, 1}, false},
	} {
		if got := c.t.Valid(); got != c.want {
			t.Errorf("%+v Valid = %v", c.t, got)
		}
	}
}

func TestLevelFor(t *testing.T) {
	for _, c := range []struct {
		h, a float64
		want int
	}{
		{150, 100, 12}, {149.9, 100, 13}, {60, 100, 13}, {10, 20000, 13},
		{59.9, 100, 14}, {25, 100, 14}, {8, 3000, 14}, {24.9, 2999, 15}, {0, 0, 15}, {math.NaN(), math.NaN(), 15},
		// Either measure alone can promote a building; the taller class wins.
		{10, 19999.9, 14}, {500, 1e6, 12}, {math.NaN(), 20000, 13}, {150, math.NaN(), 12},
		{math.Inf(1), 0, 12}, {-5, -5, 15},
	} {
		if got := LevelFor(c.h, c.a); got != c.want {
			t.Errorf("%v %v: %d, want %d", c.h, c.a, got, c.want)
		}
	}
}

func TestTilesCovering(t *testing.T) {
	west, south, east, north := -74.30, 40.45, -73.45, 41.15
	got := TilesCovering(8, west, south, east, north)
	if len(got) == 0 {
		t.Fatal("no tiles")
	}

	seen := map[Tile]bool{}
	for _, tile := range got {
		if tile.Level != 8 || !tile.Valid() {
			t.Fatalf("bad tile %+v", tile)
		}
		if seen[tile] {
			t.Fatalf("duplicate %+v", tile)
		}
		seen[tile] = true
	}

	// Every corner of the box is in some returned tile.
	for _, p := range [][2]float64{{south, west}, {south, east}, {north, west}, {north, east}} {
		if !seen[TileAt(8, p[0], p[1])] {
			t.Errorf("corner lat %v lon %v not covered", p[0], p[1])
		}
	}

	// The result is exactly the full grid between the corner tiles:
	// no tile the box misses, none missing in the middle.
	sw, ne := TileAt(8, south, west), TileAt(8, north, east)
	wantCols, wantRows := ne.X-sw.X+1, ne.Y-sw.Y+1
	if len(got) != wantCols*wantRows {
		t.Fatalf("got %d tiles, want %d x %d", len(got), wantCols, wantRows)
	}
	for _, tile := range got {
		if tile.X < sw.X || tile.X > ne.X || tile.Y < sw.Y || tile.Y > ne.Y {
			t.Errorf("tile %+v outside corner range", tile)
		}
		// Each returned tile really overlaps the box.
		if tile.East() <= west || tile.West() > east || tile.North() <= south || tile.South() > north {
			t.Errorf("tile %+v does not overlap the box", tile)
		}
	}

	// Row-major and deterministic: y outer, x inner, both ascending.
	i := 0
	for y := sw.Y; y <= ne.Y; y++ {
		for x := sw.X; x <= ne.X; x++ {
			if want := (Tile{Level: 8, X: x, Y: y}); got[i] != want {
				t.Fatalf("index %d: got %+v want %+v", i, got[i], want)
			}
			i++
		}
	}
	again := TilesCovering(8, west, south, east, north)
	if len(again) != len(got) {
		t.Fatal("not deterministic")
	}
	for i := range got {
		if got[i] != again[i] {
			t.Fatalf("not deterministic at %d", i)
		}
	}

	// A box inside one tile returns that single tile.
	base := TileAt(8, 41.0534, -73.5387)
	lat, lon := base.Center()
	one := TilesCovering(8, lon-0.01, lat-0.01, lon+0.01, lat+0.01)
	if len(one) != 1 || one[0] != base {
		t.Fatalf("box inside one tile: %+v", one)
	}
	// A point (zero-size box) is one tile too.
	if pt := TilesCovering(8, lon, lat, lon, lat); len(pt) != 1 || pt[0] != base {
		t.Fatalf("point box: %+v", pt)
	}

	// Degenerate (inverted) boxes return nil.
	if g := TilesCovering(8, -73.45, 40.45, -74.30, 41.15); g != nil {
		t.Fatalf("east < west: %+v", g)
	}
	if g := TilesCovering(8, -74.30, 41.15, -73.45, 40.45); g != nil {
		t.Fatalf("north < south: %+v", g)
	}
	if g := TilesCovering(8, math.NaN(), 40, -73, 41); g != nil {
		t.Fatalf("NaN edge: %+v", g)
	}

	// The whole world at level 2 is 4 x 4 tiles; the east edge at 180
	// stays in the last column instead of wrapping to the first.
	world := TilesCovering(2, -180, -90, 180, 90)
	if len(world) != 16 {
		t.Fatalf("world at level 2: %d tiles", len(world))
	}
	if world[0] != (Tile{2, 0, 0}) || world[15] != (Tile{2, 3, 3}) {
		t.Fatalf("world corners: %+v %+v", world[0], world[15])
	}
}
