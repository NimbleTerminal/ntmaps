package worldtiles

import (
	"context"
	"image/color"
	"reflect"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

// squareXY is where a square's centre lies in a frame, metres east and
// north of its origin.
func squareXY(origin city.Geodetic, q Square) (x, y float64) {
	p := city.ENU{Origin: origin}.Project(city.Geodetic{Lat: q.Lat, Lon: q.Lon})
	return p.X, p.Y
}

func TestMergedSquares(t *testing.T) {
	// TestMergedSplats' two boxes: 10 x 10 m, 10 m tall, at ±(18, 24) m
	// from 200 m east and north.
	a := splatBuilding(splatRect(182, 176, 10, 10), 10)
	b := splatBuilding(splatRect(218, 224, 10, 10), 10)
	splats, squares := MergedSquares([]Building{a, b}, splatFrame(), 400)
	if want := MergedSplats([]Building{a, b}, splatFrame(), 400); !reflect.DeepEqual(splats, want) {
		t.Errorf("splats = %+v, want MergedSplats' %+v", splats, want)
	}
	if len(squares) != 1 {
		t.Fatalf("got %d squares, want 1", len(squares))
	}
	q := squares[0]
	if x, y := squareXY(splatOrigin, q); !near(x, 200, 1e-3) || !near(y, 200, 1e-3) {
		t.Errorf("centre = %v, %v m, want 200, 200", x, y)
	}
	if !near(q.Area, 200, 1e-2) || !near(q.Height, 5, 1e-3) || !near(q.Block, 10, 1e-9) {
		t.Errorf("area %v, height %v, block %v; want 200, 5, 10", q.Area, q.Height, q.Block)
	}
	spread := 100.0 / 12 // of a 10 m box about its own centre
	if !near(q.XX, 18*18+spread, 1e-2) || !near(q.YY, 24*24+spread, 1e-2) || !near(q.XY, 18*24, 1e-2) {
		t.Errorf("covariance = %v, %v, %v; want %v, %v, %v", q.XX, q.XY, q.YY, 18*18+spread, 18*24, 24*24+spread)
	}
	roof, wall := DefaultColors()
	if !nearColour(q.Roof, unit(roof)) || !nearColour(q.Wall, unit(wall)) {
		t.Errorf("colours = %v, %v; want the defaults %v, %v", q.Roof, q.Wall, unit(roof), unit(wall))
	}

	// One square per splat, in the splats' order.
	c := splatBuilding(splatRect(-100, 100, 10, 10), 10)
	splats, squares = MergedSquares([]Building{a, c}, splatFrame(), 400)
	if len(splats) != 2 || len(squares) != 2 {
		t.Fatalf("different squares: %d splats and %d squares, want 2 and 2", len(splats), len(squares))
	}
	for i, q := range squares {
		if x, y := squareXY(splatOrigin, q); !near(x, splats[i].Position[0], 1e-3) || !near(y, -splats[i].Position[2], 1e-3) {
			t.Errorf("square %d is at %v, %v m, its splat at %v", i, x, y, splats[i].Position)
		}
	}
	if s, q := MergedSquares(nil, splatFrame(), 400); s != nil || q != nil {
		t.Errorf("no buildings: %v, %v", s, q)
	}
}

// A square's height is above the ellipsoid: the ground, the geoid and the
// blocks' middle, without the drop of the tangent plane the splat carries.
func TestMergedSquaresHeightAndColours(t *testing.T) {
	// 60 km east of the origin the tangent plane is some 280 m above the
	// ellipsoid. A 20 x 10 m box 30 m tall on ground 0 and a 10 x 10 m box
	// 12 m tall on ground 30 (weights 2:1).
	a := onGround(splatBuilding(splatRect(60100, 100, 20, 10), 30), 0)
	c := onGround(splatBuilding(splatRect(60150, 100, 10, 10), 12), 30)
	f := splatFrame()
	f.Geoid = func(lat, lon float64) float64 { return -30 }
	red, grey := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	f.Colors = func(fp city.Footprint) (color.RGBA, color.RGBA) {
		if fp.Height == 30 {
			return red, grey
		}
		return grey, red
	}
	splats, squares := MergedSquares([]Building{a, c}, f, 400)
	if len(squares) != 1 || len(splats) != 1 {
		t.Fatalf("got %d squares and %d splats, want 1 and 1", len(squares), len(splats))
	}
	q := squares[0]
	want := -30 + (2*0+30)/3.0 + (2*15+6)/3.0
	if !near(q.Height, want, 1e-2) {
		t.Errorf("height = %v, want %v", q.Height, want)
	}
	if drop := splats[0].Position[1] - q.Height; !(drop < -250 && drop > -320) {
		t.Errorf("the splat is %v m from the square's height, want the tangent plane's drop of about -283", drop)
	}
	if !near(q.Block, (2*30+12)/3.0, 1e-6) {
		t.Errorf("block = %v, want 24", q.Block)
	}
	if wantRoof, wantWall := [3]float64{2.0 / 3, 0, 1.0 / 3}, [3]float64{1.0 / 3, 0, 2.0 / 3}; !nearColour(q.Roof, wantRoof) || !nearColour(q.Wall, wantWall) {
		t.Errorf("colours = %v, %v; want %v, %v", q.Roof, q.Wall, wantRoof, wantWall)
	}
}

// nearColour forgives the rounding of area-weighted means.
func nearColour(a, b [3]float64) bool {
	return near(a[0], b[0], 1e-6) && near(a[1], b[1], 1e-6) && near(a[2], b[2], 1e-6)
}

// BakeCell hands the cell's own tile's squares to its caller: one per
// merged splat of the level-8 tile, and none with any other tile.
func TestBakeCellSquares(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	// A second group far enough away to be in another 400 m square.
	buildings = append(buildings, boxBuilding("far", buildings[0].Lat+0.05, buildings[0].Lon+0.05, 14))
	res, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, Generator: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 || res[0].Tile != cell {
		t.Fatalf("the first tile is not the cell's own: %+v", res)
	}
	if n := len(res[0].Squares); n < 2 || n != res[0].Splats {
		t.Fatalf("the cell's tile has %d squares and %d splats, want one square per splat and the two groups apart", n, res[0].Splats)
	}
	for _, q := range res[0].Squares {
		if !cell.Contains(q.Lat, q.Lon) || !(q.Area > 0) || !(q.Block > 0) {
			t.Errorf("square %+v: want a built-up square inside the cell", q)
		}
	}
	for _, r := range res[1:] {
		if r.Squares != nil {
			t.Errorf("tile %s has squares", tileName(r.Tile))
		}
	}
	again, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, Generator: "test"})
	if err != nil || !reflect.DeepEqual(again[0].Squares, res[0].Squares) {
		t.Errorf("a second bake gives other squares (err %v)", err)
	}
}
