package worldtiles

import (
	"image/color"
	"math"
	"slices"
	"sort"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

var splatOrigin = city.Geodetic{Lat: 40, Lon: -74}

// splatRing returns a closed outline through points given in metres east
// and north of splatOrigin.
func splatRing(pts ...[2]float64) []city.Coordinate {
	enu := city.ENU{Origin: splatOrigin}
	ring := make([]city.Coordinate, 0, len(pts)+1)
	for _, p := range append(pts, pts[0]) {
		g, _ := enu.Unproject(city.Vec3{X: p[0], Y: p[1]})
		ring = append(ring, city.Coordinate{Lat: g.Lat, Lon: g.Lon})
	}
	return ring
}

// splatRect is the outline of a w × h rectangle centred cx, cy, edges along
// east and north.
func splatRect(cx, cy, w, h float64) []city.Coordinate {
	return splatRing([2]float64{cx - w/2, cy - h/2}, [2]float64{cx + w/2, cy - h/2},
		[2]float64{cx + w/2, cy + h/2}, [2]float64{cx - w/2, cy + h/2})
}

// splatBuilding stands a one-footprint building on the outline, at the
// geodetic position of its first point.
func splatBuilding(ring []city.Coordinate, height float64) Building {
	var lat, lon float64
	for _, c := range ring[:len(ring)-1] {
		lat += c.Lat / float64(len(ring)-1)
		lon += c.Lon / float64(len(ring)-1)
	}
	return Building{Lat: lat, Lon: lon, Footprints: []city.Footprint{{Outer: ring, Height: height, HasHeight: true}}}
}

// onGround stands every footprint of b on ground, as BakeCell prepares
// them for the mesher.
func onGround(b Building, ground float64) Building {
	b.Footprints = slices.Clone(b.Footprints)
	for i := range b.Footprints {
		b.Footprints[i].Ground, b.Footprints[i].HasGround = ground, true
	}
	return b
}

// splatFrame is a frame at splatOrigin with no geoid.
func splatFrame() SplatFrame { return SplatFrame{Origin: splatOrigin} }

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestBuildingSplatsBox(t *testing.T) {
	b := onGround(splatBuilding(splatRect(0, 0, 20, 10), 8), 5)
	got := BuildingSplats(b, splatFrame())
	if len(got) != 1 {
		t.Fatalf("got %d splats, want 1", len(got))
	}
	s := got[0]
	if !near(s.Position[0], 0, 1e-3) || !near(s.Position[2], 0, 1e-3) || !near(s.Position[1], 9, 1e-3) {
		t.Errorf("position = %v, want [0 9 0]", s.Position)
	}
	for k, want := range [3]float64{7, 2.8, 3.5} {
		if !near(s.Sigma[k], want, 1e-3) {
			t.Errorf("sigma[%d] = %v, want %v", k, s.Sigma[k], want)
		}
	}
	if !near(s.Yaw, 0, 1e-6) && !near(math.Abs(s.Yaw), math.Pi, 1e-6) {
		t.Errorf("yaw = %v, want 0 or pi", s.Yaw)
	}
	if s.Opacity != 0.95 {
		t.Errorf("opacity = %v, want 0.95", s.Opacity)
	}
	if want := AuthorSH(DefaultColors()); s.SH != want {
		t.Errorf("SH = %v, want the default colours' %v", s.SH, want)
	}

	// A frame's colours replace the defaults, per footprint.
	roof, wall := color.RGBA{200, 50, 20, 255}, color.RGBA{100, 40, 30, 255}
	f := splatFrame()
	f.Colors = func(city.Footprint) (color.RGBA, color.RGBA) { return roof, wall }
	if got := BuildingSplats(b, f); len(got) != 1 || got[0].SH != AuthorSH(roof, wall) {
		t.Errorf("sampled colours: got %v, want one splat with SH %v", got, AuthorSH(roof, wall))
	}

	// A tall, narrow outline in the north-south direction is still a long
	// side first, turned a quarter.
	n := BuildingSplats(splatBuilding(splatRect(0, 0, 10, 20), 8), splatFrame())
	if len(n) != 1 || !near(n[0].Sigma[0], 7, 1e-3) || !near(n[0].Sigma[2], 3.5, 1e-3) || !near(math.Abs(n[0].Yaw), math.Pi/2, 1e-6) {
		t.Errorf("north-south box = %+v, want long sigma first with yaw ±pi/2", n)
	}
}

func TestBuildingSplatsMinHeightAndSmall(t *testing.T) {
	b := onGround(splatBuilding(splatRect(0, 0, 10, 10), 20), 100)
	b.Footprints[0].MinHeight = 10
	got := BuildingSplats(b, splatFrame())
	if len(got) != 1 || !near(got[0].Position[1], 115, 1e-3) {
		t.Fatalf("raised block = %+v, want one splat at height 115", got)
	}
	if !near(got[0].Sigma[1], 0.7*5, 1e-3) {
		t.Errorf("raised block sigma up = %v, want %v", got[0].Sigma[1], 0.7*5)
	}

	// A block under 1 m is 1 m; a small box keeps the 0.5 m sigma floor.
	flat := splatBuilding(splatRect(0, 0, 0.6, 0.6), 0.2)
	got = BuildingSplats(flat, splatFrame())
	if len(got) != 1 || !near(got[0].Position[1], 0.5, 1e-3) {
		t.Fatalf("flat block = %+v, want one splat at height 0.5", got)
	}
	if got[0].Sigma != [3]float64{0.5, 0.5, 0.5} {
		t.Errorf("small sigma = %v, want 0.5 each", got[0].Sigma)
	}

	// A footprint with no height is DefaultHeight tall, and a min height
	// that is not a number is 0, as the mesher has them.
	none := splatBuilding(splatRect(0, 0, 10, 10), 0)
	none.Footprints[0].HasHeight = false
	none.Footprints[0].MinHeight = math.NaN()
	got = BuildingSplats(none, splatFrame())
	if len(got) != 1 || !near(got[0].Position[1], DefaultHeight/2, 1e-3) || !near(got[0].Sigma[1], 0.7*DefaultHeight/2, 1e-3) {
		t.Errorf("no height = %+v, want one splat in a %v m block from the ground", got, DefaultHeight)
	}
}

func TestBuildingSplatsGrid(t *testing.T) {
	got := BuildingSplats(splatBuilding(splatRect(0, 0, 100, 20), 8), splatFrame())
	if len(got) != 4 {
		t.Fatalf("100 x 20 m: got %d splats, want 4", len(got))
	}
	var xs []float64
	for _, s := range got {
		xs = append(xs, s.Position[0])
		// Cells 25 x 20 m: half-extents 12.5 along the long side, 10 across.
		if !near(s.Sigma[0], 0.7*12.5, 1e-3) || !near(s.Sigma[2], 0.7*10, 1e-3) {
			t.Errorf("cell sigma = %v, want %v along the long side and %v across", s.Sigma, 0.7*12.5, 0.7*10)
		}
	}
	sort.Float64s(xs)
	for i, want := range []float64{-37.5, -12.5, 12.5, 37.5} {
		if !near(xs[i], want, 1e-3) {
			t.Errorf("cell centres = %v, want -37.5 -12.5 12.5 37.5", xs)
			break
		}
	}

	// An L, 60 x 60 m with its north-east 30 m corner missing: three cells.
	l := splatRing([2]float64{-30, -30}, [2]float64{30, -30}, [2]float64{30, 0},
		[2]float64{0, 0}, [2]float64{0, 30}, [2]float64{-30, 30})
	got = BuildingSplats(splatBuilding(l, 8), splatFrame())
	if len(got) != 3 {
		t.Fatalf("L: got %d splats, want 3", len(got))
	}
	for _, s := range got {
		if near(s.Position[0], 15, 1) && near(s.Position[2], -15, 1) {
			t.Errorf("L: kept the empty corner cell at %v", s.Position)
		}
	}
}

// A building turned from east keeps its grid along its long side.
func TestBuildingSplatsRotated(t *testing.T) {
	// A 70 x 10 m rectangle turned 30 degrees from east toward north.
	yaw := math.Pi / 6
	co, si := math.Cos(yaw), math.Sin(yaw)
	at := func(a, c float64) [2]float64 { return [2]float64{a*co - c*si, a*si + c*co} }
	ring := splatRing(at(-35, -5), at(35, -5), at(35, 5), at(-35, 5))
	got := BuildingSplats(splatBuilding(ring, 8), splatFrame())
	if len(got) != 3 {
		t.Fatalf("got %d splats, want 3 cells along the long side", len(got))
	}
	sort.Slice(got, func(i, j int) bool { return got[i].Position[0] < got[j].Position[0] })
	for i, s := range got {
		if !near(s.Yaw, yaw, 1e-6) {
			t.Errorf("splat %d: yaw %v, want %v", i, s.Yaw, yaw)
		}
		// Cells 70/3 x 10 m.
		if want := [3]float64{0.7 * 70 / 6, 2.8, 3.5}; !near(s.Sigma[0], want[0], 1e-3) || !near(s.Sigma[1], want[1], 1e-3) || !near(s.Sigma[2], want[2], 1e-3) {
			t.Errorf("splat %d: sigma %v, want %v", i, s.Sigma, want)
		}
		// Cell centres at -70/3, 0 and 70/3 m along the long side; z is
		// south.
		c := at(70/3.0*float64(i-1), 0)
		if !near(s.Position[0], c[0], 1e-3) || !near(s.Position[2], -c[1], 1e-3) || !near(s.Position[1], 4, 1e-3) {
			t.Errorf("splat %d: position %v, want [%v 4 %v]", i, s.Position, c[0], -c[1])
		}
	}
}

// An outline wider than a cell whose cells' centres all miss it keeps the
// one cell nearest its edges, so it is not missing between the coarse
// levels and its mesh.
func TestBuildingSplatsNoCellInside(t *testing.T) {
	// A 40 x 40 m U, open to the north, with 4 m wings: its 2 x 2 cells'
	// centres, 10 m in from each side, are all in the hollow, 6 m from the
	// nearest edge. One cell is kept, with the cell's sizes.
	u := splatRing([2]float64{-20, -20}, [2]float64{20, -20}, [2]float64{20, 20}, [2]float64{16, 20},
		[2]float64{16, -16}, [2]float64{-16, -16}, [2]float64{-16, 20}, [2]float64{-20, 20})
	got := BuildingSplats(splatBuilding(u, 8), splatFrame())
	if len(got) != 1 {
		t.Fatalf("U: got %d splats, want 1", len(got))
	}
	s := got[0]
	if !near(math.Abs(s.Position[0]), 10, 1e-3) || !near(math.Abs(s.Position[2]), 10, 1e-3) || !near(s.Position[1], 4, 1e-3) {
		t.Errorf("U: position %v, want a cell centre (±10, 4, ±10)", s.Position)
	}
	if !near(s.Sigma[0], 7, 1e-3) || !near(s.Sigma[1], 2.8, 1e-3) || !near(s.Sigma[2], 7, 1e-3) {
		t.Errorf("U: sigma %v, want the cell's 7, 2.8, 7", s.Sigma)
	}
	// A 100 m U keeps the cell's whole stack of three.
	if got := BuildingSplats(splatBuilding(u, 100), splatFrame()); len(got) != 3 {
		t.Errorf("100 m U: got %d splats, want one cell's stack of 3", len(got))
	}

	// A thin bar rising to the north-east in steps, as traced on a grid:
	// slabs 20 m long and 7, 10 and 5 m wide. Its edges are east and north,
	// so its box is 60 x 20 m in two cells, centred at (-15, 0) and (15, 0),
	// both off the bar: the west one is 3 m from it, the east one 5 m.
	bar := splatRing([2]float64{-30, -10}, [2]float64{-10, -10}, [2]float64{-10, -4}, [2]float64{10, -4},
		[2]float64{10, 5}, [2]float64{30, 5}, [2]float64{30, 10}, [2]float64{10, 10},
		[2]float64{10, 6}, [2]float64{-10, 6}, [2]float64{-10, -3}, [2]float64{-30, -3})
	got = BuildingSplats(splatBuilding(bar, 8), splatFrame())
	if len(got) != 1 {
		t.Fatalf("stepped bar: got %d splats, want 1", len(got))
	}
	s = got[0]
	if !near(s.Position[0], -15, 1e-3) || !near(s.Position[1], 4, 1e-3) || !near(s.Position[2], 0, 1e-3) {
		t.Errorf("stepped bar: position %v, want the west cell's (-15, 4, 0)", s.Position)
	}
	if !near(s.Sigma[0], 10.5, 1e-3) || !near(s.Sigma[1], 2.8, 1e-3) || !near(s.Sigma[2], 7, 1e-3) {
		t.Errorf("stepped bar: sigma %v, want the cell's 10.5, 2.8, 7", s.Sigma)
	}

	// A straight thin bar, 60 x 3 m at 45 degrees, has its box along it and
	// keeps both its cells as before.
	d := 1.5 / math.Sqrt2
	straight := splatRing([2]float64{-21.21 + d, -21.21 - d}, [2]float64{21.21 + d, 21.21 - d},
		[2]float64{21.21 - d, 21.21 + d}, [2]float64{-21.21 - d, -21.21 + d})
	if got := BuildingSplats(splatBuilding(straight, 8), splatFrame()); len(got) != 2 {
		t.Errorf("straight diagonal bar: got %d splats, want 2", len(got))
	}
}

func TestBuildingSplatsTower(t *testing.T) {
	got := BuildingSplats(splatBuilding(splatRect(0, 0, 10, 10), 100), splatFrame())
	if len(got) != 5 {
		t.Fatalf("100 m tower: got %d splats, want a stack of 5", len(got))
	}
	sort.Slice(got, func(i, j int) bool { return got[i].Position[1] < got[j].Position[1] })
	for i, s := range got {
		if h := 2 * s.Sigma[1] / 0.7; h > 20+1e-3 {
			t.Errorf("splat %d is %v m tall, want at most 20", i, h)
		}
		if want := 10 + 20*float64(i); !near(s.Position[1], want, 1e-3) {
			t.Errorf("splat %d at height %v, want %v", i, s.Position[1], want)
		}
	}

	if got := BuildingSplats(splatBuilding(splatRect(0, 0, 10, 10), 1000), splatFrame()); len(got) != 8 {
		t.Errorf("1000 m tower: got %d splats, want the stack capped at 8", len(got))
	}
}

func TestBuildingSplatsGroundDrop(t *testing.T) {
	// The tangent plane falls away from the ellipsoid, so a building 10 km
	// from the origin is lowered by about 8 m.
	enu := city.ENU{Origin: splatOrigin}
	g, _ := enu.Unproject(city.Vec3{X: 10000})
	ring := splatRing([2]float64{9990, -10}, [2]float64{10010, -10}, [2]float64{10010, 10}, [2]float64{9990, 10})
	b := onGround(splatBuilding(ring, 20), 100)
	b.Lat, b.Lon = g.Lat, g.Lon
	got := BuildingSplats(b, splatFrame())
	if len(got) != 1 {
		t.Fatalf("got %d splats, want 1", len(got))
	}
	want := 110 + enu.Project(city.Geodetic{Lat: g.Lat, Lon: g.Lon}).Z
	if !near(got[0].Position[1], want, 0.01) || want > 110-7 {
		t.Errorf("height = %v, want %v (about 8 m below 110)", got[0].Position[1], want)
	}
}

// A footprint's splats stand on its own ground, the value prepared for the
// mesher, plus the geoid at its building's centre; a footprint with no
// ground, or one that is not a number, stands on 0 m as the mesher has it.
func TestSplatsGround(t *testing.T) {
	b := splatBuilding(splatRect(0, 0, 10, 10), 10)
	f := SplatFrame{Origin: splatOrigin, Geoid: func(lat, lon float64) float64 {
		if lat != b.Lat || lon != b.Lon {
			t.Errorf("geoid asked at %v, %v; want the building's centre %v, %v", lat, lon, b.Lat, b.Lon)
		}
		return -30
	}}
	for name, c := range map[string]struct {
		ground    float64
		hasGround bool
		want      float64 // the block's middle above the ellipsoid
	}{
		"ground":       {50, true, 50 - 30 + 5},
		"no ground":    {50, false, -30 + 5},
		"not a number": {math.NaN(), true, -30 + 5},
		"infinite":     {math.Inf(1), true, -30 + 5},
	} {
		fb := b
		fb.Footprints = slices.Clone(b.Footprints)
		fb.Footprints[0].Ground, fb.Footprints[0].HasGround = c.ground, c.hasGround
		if got := BuildingSplats(fb, f); len(got) != 1 || !near(got[0].Position[1], c.want, 1e-3) {
			t.Errorf("%s: BuildingSplats = %+v, want one splat at %v", name, got, c.want)
		}
		if got := MergedSplats([]Building{fb}, f, 400); len(got) != 1 || !near(got[0].Position[1], c.want, 1e-3) {
			t.Errorf("%s: MergedSplats = %+v, want one splat at %v", name, got, c.want)
		}
	}
}

func TestMergedSplats(t *testing.T) {
	// Two 10 x 10 m, 10 m tall boxes 60 m apart on a 3-4-5 line, midway at
	// 200 m east and north: both in the 400 m square 0, 0.
	a := splatBuilding(splatRect(182, 176, 10, 10), 10)
	b := splatBuilding(splatRect(218, 224, 10, 10), 10)
	got := MergedSplats([]Building{a, b}, splatFrame(), 400)
	if len(got) != 1 {
		t.Fatalf("got %d splats, want 1", len(got))
	}
	s := got[0]
	if !near(s.Position[0], 200, 1e-2) || !near(s.Position[2], -200, 1e-2) || !near(s.Position[1], 5, 1e-2) {
		t.Errorf("position = %v, want [200 5 -200]", s.Position)
	}
	// The long axis lies along the line between the boxes, turned either way.
	line := math.Atan2(48, 36)
	if d := math.Mod(math.Abs(s.Yaw-line), math.Pi); !near(d, 0, 1e-6) && !near(d, math.Pi, 1e-6) {
		t.Errorf("yaw = %v, want %v modulo pi", s.Yaw, line)
	}
	along := 1.2 * math.Sqrt(900+100.0/12) // centres ±30 m along the line, plus each box's spread
	across := 1.2 * math.Sqrt(100.0/12)
	for k, want := range [3]float64{along, 3.5, math.Max(across, 3)} {
		if !near(s.Sigma[k], want, 1e-2) {
			t.Errorf("sigma[%d] = %v, want %v", k, s.Sigma[k], want)
		}
	}
	if want := 0.95 * (0.25 + 1.5*200.0/(400*400)); !near(s.Opacity, want, 1e-6) {
		t.Errorf("opacity = %v, want %v", s.Opacity, want)
	}
	if want := AuthorSH(DefaultColors()); !near(s.SH[0][0], want[0][0], 0.01) || !near(s.SH[1][1], want[1][1], 0.01) {
		t.Errorf("SH = %v, want about the default colours' %v", s.SH, want)
	}

	// Boxes in different squares make two splats, lower square index first.
	c := splatBuilding(splatRect(-100, 100, 10, 10), 10)
	got = MergedSplats([]Building{a, c}, splatFrame(), 400)
	if len(got) != 2 {
		t.Fatalf("different squares: got %d splats, want 2", len(got))
	}
	if !(got[0].Position[0] < 0 && got[1].Position[0] > 0) {
		t.Errorf("order = %v then %v, want square -1 first", got[0].Position, got[1].Position)
	}
	// Opacity is full-strength cap at most 0.95 however built up.
	big := splatBuilding(splatRect(200, 200, 390, 390), 10)
	if got := MergedSplats([]Building{big}, splatFrame(), 400); len(got) != 1 || got[0].Opacity != 0.95 {
		t.Errorf("built-up square = %+v, want opacity 0.95", got)
	}
}

func TestMergedSplatsWeights(t *testing.T) {
	// Area-weighted mean height, ground and colours: a 20 x 10 m box at
	// 30 m and a 10 x 10 m box at 12 m (weights 2:1), on grounds 0 and 30.
	a := onGround(splatBuilding(splatRect(100, 100, 20, 10), 30), 0)
	c := onGround(splatBuilding(splatRect(150, 100, 10, 10), 12), 30)
	f := splatFrame()
	red, grey := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 0, 255}
	f.Colors = func(fp city.Footprint) (color.RGBA, color.RGBA) {
		if fp.Height == 30 {
			return red, red
		}
		return grey, grey
	}
	got := MergedSplats([]Building{a, c}, f, 400)
	if len(got) != 1 {
		t.Fatalf("got %d splats, want 1", len(got))
	}
	height := (2*30 + 12) / 3.0
	ground := 10.0
	if want := ground + height/2; !near(got[0].Position[1], want, 0.01) {
		t.Errorf("height = %v, want %v", got[0].Position[1], want)
	}
	if want := 0.7 * height / 2; !near(got[0].Sigma[1], want, 1e-3) {
		t.Errorf("sigma up = %v, want %v", got[0].Sigma[1], want)
	}
	if want := authorSH([3]float64{2.0 / 3, 0, 0}, [3]float64{2.0 / 3, 0, 0}); !near(got[0].SH[0][0], want[0][0], 1e-6) || !near(got[0].SH[0][1], want[0][1], 1e-6) {
		t.Errorf("SH[0] = %v, want %v (mean colour)", got[0].SH[0], want[0])
	}
}

func TestSplatsDegenerate(t *testing.T) {
	enu := city.ENU{Origin: splatOrigin}
	at := func(e, n float64) city.Coordinate {
		g, _ := enu.Unproject(city.Vec3{X: e, Y: n})
		return city.Coordinate{Lat: g.Lat, Lon: g.Lon}
	}
	outlines := map[string][]city.Coordinate{
		"empty":     nil,
		"one point": {at(0, 0)},
		"two point": {at(0, 0), at(20, 0)},
		"flat":      {at(0, 0), at(20, 0), at(0, 0)},
		"collinear": {at(0, 0), at(10, 10), at(20, 20), at(0, 0)},
		"repeated":  {at(5, 5), at(5, 5), at(5, 5), at(5, 5)},
		"tiny":      {at(0, 0), at(0.1, 0), at(0.1, 0.1), at(0, 0.1), at(0, 0)},
		"nan":       {{Lat: math.NaN(), Lon: 1}, {Lat: 1, Lon: 1}, {Lat: 1, Lon: 2}, {Lat: math.NaN(), Lon: 1}},
	}
	for name, ring := range outlines {
		b := Building{Lat: splatOrigin.Lat, Lon: splatOrigin.Lon, Footprints: []city.Footprint{{Outer: ring, Height: 10, HasHeight: true}}}
		if got := BuildingSplats(b, splatFrame()); len(got) != 0 {
			t.Errorf("%s: BuildingSplats = %v, want none", name, got)
		}
		if got := MergedSplats([]Building{b}, splatFrame(), 400); len(got) != 0 {
			t.Errorf("%s: MergedSplats = %v, want none", name, got)
		}
	}
	if got := MergedSplats(nil, splatFrame(), 400); len(got) != 0 {
		t.Errorf("no buildings: got %v, want none", got)
	}
	if got := MergedSplats([]Building{splatBuilding(splatRect(10, 10, 10, 10), 10)}, splatFrame(), 0); got != nil {
		t.Errorf("zero size: got %v, want nil", got)
	}

	// A block the mesher does not build, one starting at or above its top
	// by the mesher's height rules, has no splats either; nor a min height
	// far out of range, which would not fit SPZ's 24-bit positions.
	rect := splatRect(0, 0, 10, 10)
	for name, fp := range map[string]city.Footprint{
		"min at height":     {Outer: rect, Height: 10, HasHeight: true, MinHeight: 10},
		"min above height":  {Outer: rect, Height: 10, HasHeight: true, MinHeight: 15},
		"min height 1e7":    {Outer: rect, Height: 10, HasHeight: true, MinHeight: 1e7},
		"min height +Inf":   {Outer: rect, Height: 10, HasHeight: true, MinHeight: math.Inf(1)},
		"min above default": {Outer: rect, MinHeight: DefaultHeight},
	} {
		b := Building{Lat: splatOrigin.Lat, Lon: splatOrigin.Lon, Footprints: []city.Footprint{fp}}
		if got := BuildingSplats(b, splatFrame()); len(got) != 0 {
			t.Errorf("%s: BuildingSplats = %v, want none", name, got)
		}
		if got := MergedSplats([]Building{b}, splatFrame(), 400); len(got) != 0 {
			t.Errorf("%s: MergedSplats = %v, want none", name, got)
		}
	}

	// A good outline beside a bad one still gives its splat, all finite.
	good := splatBuilding(splatRect(0, 0, 10, 10), 10)
	good.Footprints = append(good.Footprints, city.Footprint{Outer: outlines["two point"], Height: 5})
	for _, got := range [][]float64{
		flatten(BuildingSplats(good, splatFrame())),
		flatten(MergedSplats([]Building{good}, splatFrame(), 400)),
	} {
		if len(got) == 0 {
			t.Errorf("good footprint with a bad one gave no splat")
		}
		for _, v := range got {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Errorf("non-finite value in %v", got)
				break
			}
		}
	}

	// One small building in a square has the minimum sigmas: 3, 2, 3.
	one := splatBuilding(splatRect(100, 100, 4, 4), 2)
	got := MergedSplats([]Building{one}, splatFrame(), 400)
	if len(got) != 1 || got[0].Sigma != [3]float64{3, 2, 3} {
		t.Errorf("one small building = %+v, want sigmas 3, 2, 3", got)
	}
}

func flatten(ss []bake.Splat) (out []float64) {
	for _, s := range ss {
		out = append(out, s.Position[:]...)
		out = append(out, s.Yaw, s.Opacity)
		out = append(out, s.Sigma[:]...)
		for _, h := range s.SH {
			out = append(out, h[:]...)
		}
	}
	return out
}

func TestAuthorSH(t *testing.T) {
	white, black := color.RGBA{255, 255, 255, 255}, color.RGBA{0, 0, 0, 255}
	sh := AuthorSH(white, black)
	for k := range 3 {
		if !near(sh[0][k], -0.5/shY00, 1e-9) {
			t.Errorf("c0[%d] = %v, want %v", k, sh[0][k], -0.5/shY00)
		}
		if !near(sh[1][k], 1/shY1, 1e-9) {
			t.Errorf("c1[%d] = %v, want 1/Y1 = %v", k, sh[1][k], 1/shY1)
		}
		if sh[2][k] != 0 || sh[3][k] != 0 {
			t.Errorf("black wall: sun terms = %v, %v, want 0", sh[2][k], sh[3][k])
		}
	}

	grey := color.RGBA{102, 102, 102, 255} // 0.4
	sh = AuthorSH(grey, grey)
	for k := range 3 {
		if sh[1][k] != 0 {
			t.Errorf("equal colours: c1[%d] = %v, want 0", k, sh[1][k])
		}
		if !near(sh[0][k], (0.4-0.5)/shY00, 1e-9) {
			t.Errorf("c0[%d] = %v, want %v", k, sh[0][k], (0.4-0.5)/shY00)
		}
		if want := 0.18 * 0.4 * -0.866 / shY1; !near(sh[2][k], want, 1e-9) {
			t.Errorf("c2[%d] = %v, want %v (north)", k, sh[2][k], want)
		}
		if want := 0.18 * 0.4 * -0.5 / shY1; !near(sh[3][k], want, 1e-9) {
			t.Errorf("c3[%d] = %v, want %v (east)", k, sh[3][k], want)
		}
	}

	// Channels are independent.
	sh = AuthorSH(color.RGBA{255, 0, 51, 255}, color.RGBA{0, 51, 0, 255})
	if !near(sh[1][0], 1/shY1, 1e-9) || !near(sh[1][1], -0.2/shY1, 1e-9) || !near(sh[1][2], 0.2/shY1, 1e-9) {
		t.Errorf("c1 = %v, want per-channel roof - wall", sh[1])
	}
}

func TestMergeSize(t *testing.T) {
	for level, want := range map[int]float64{8: 400, 9: 200, 10: 100, 11: 50, 12: 0, 13: 0, 15: 0} {
		if got := MergeSize(level); got != want {
			t.Errorf("MergeSize(%d) = %v, want %v", level, got, want)
		}
	}
}
