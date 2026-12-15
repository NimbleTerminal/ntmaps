package worldtiles

import (
	"image/color"
	"math"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

func TestReadRoofsRule(t *testing.T) {
	in := `{"id":"low","rgb":[10,20,30],"npix":3,"ndvi":0.1}
{"id":"green","rgb":[10,20,30],"npix":9,"ndvi":0.3}

{"id":"good","rgb":[200,100,0],"npix":4,"ndvi":0.29,"extra":"ignored"}
`
	rs, skipped, err := ReadRoofs(strings.NewReader(in))
	if err != nil {
		t.Fatalf("ReadRoofs: %v", err)
	}
	if skipped != 2 {
		t.Errorf("skipped = %d, want 2", skipped)
	}
	if len(rs) != 1 {
		t.Fatalf("kept %d rows, want 1: %v", len(rs), rs)
	}
	if got, want := rs["good"], (RoofColor{200, 100, 0}); got != want {
		t.Errorf("good = %v, want %v", got, want)
	}

	_, _, err = ReadRoofs(strings.NewReader(`{"id":"a","rgb":[1,2,3],"npix":5,"ndvi":0}` + "\n" + `{not json` + "\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("malformed line error = %v, want one naming line 2", err)
	}

	for _, bad := range []string{
		`{"id":"a","rgb":[1,2],"npix":5,"ndvi":0}`,
		`{"id":"a","rgb":[1,2,256],"npix":5,"ndvi":0}`,
		`{"id":"a","rgb":[1,2,-1],"npix":5,"ndvi":0}`,
	} {
		if _, _, err := ReadRoofs(strings.NewReader(bad)); err == nil {
			t.Errorf("ReadRoofs(%s) = nil error, want error", bad)
		}
	}
}

func TestRoofColors(t *testing.T) {
	defRoof, defWall := DefaultColors()
	if defRoof != (color.RGBA{208, 206, 198, 255}) || defWall != (color.RGBA{178, 176, 168, 255}) {
		t.Fatalf("DefaultColors = %v, %v", defRoof, defWall)
	}
	rs := Roofs{
		"b":      {200, 100, 0},
		"parent": {10, 20, 30},
	}

	roof, wall, sampled := rs.Colors("b", "", 10)
	if !sampled || roof != (color.RGBA{200, 100, 0, 255}) || wall != (color.RGBA{150, 103, 56, 255}) {
		t.Errorf("Colors(b) = %v, %v, %v", roof, wall, sampled)
	}

	roof, _, sampled = rs.Colors("child", "parent", 10)
	if !sampled || roof != (color.RGBA{10, 20, 30, 255}) {
		t.Errorf("parent fallback = %v, %v", roof, sampled)
	}

	roof, _, sampled = rs.Colors("b", "parent", 9.99)
	if !sampled || roof != (color.RGBA{200, 100, 0, 255}) {
		t.Errorf("own id should win over parent: %v, %v", roof, sampled)
	}

	for _, h := range []float64{50, 120} {
		roof, wall, sampled = rs.Colors("b", "", h)
		if sampled || roof != defRoof || wall != defWall {
			t.Errorf("height %v = %v, %v, %v, want defaults", h, roof, wall, sampled)
		}
	}

	roof, wall, sampled = rs.Colors("nope", "alsonope", 10)
	if sampled || roof != defRoof || wall != defWall {
		t.Errorf("unknown id = %v, %v, %v, want defaults", roof, wall, sampled)
	}

	var nilRoofs Roofs
	if _, _, sampled = nilRoofs.Colors("b", "", 10); sampled {
		t.Error("nil Roofs sampled")
	}
}

// A cell's fallback roof is the median of its sampled roofs, channel by
// channel, the lower middle value for an even count, once at least 50 were
// sampled.
func TestFallbackRoof(t *testing.T) {
	roofs := func(n int, f func(i int) RoofColor) []RoofColor {
		var cs []RoofColor
		for i := range n {
			cs = append(cs, f(i))
		}
		return cs
	}
	for _, c := range []struct {
		name string
		in   []RoofColor
		want RoofColor
		ok   bool
	}{
		{"none", nil, RoofColor{}, false},
		{"49 sampled", roofs(49, func(i int) RoofColor { return RoofColor{uint8(i), 1, 2} }), RoofColor{}, false},
		// Red 0..49 and green 99, 97, .. 1 meet at none of the colours: each
		// channel is its own median, the 25th of 50 values.
		{"50 sampled", roofs(50, func(i int) RoofColor { return RoofColor{uint8(i), uint8(99 - 2*i), 200} }), RoofColor{24, 49, 200}, true},
		// 26 blues of 0 and 25 of 255.
		{"51 sampled", roofs(51, func(i int) RoofColor { return RoofColor{uint8(i), uint8(50 - i), uint8(i % 2 * 255)} }), RoofColor{25, 25, 0}, true},
	} {
		got, ok := fallbackRoof(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: fallbackRoof = %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// DefaultColors are the mesher's own defaults: a footprint with no colours
// of its own gets them on its roof and its walls.
func TestDefaultColorsAreTheMeshers(t *testing.T) {
	d, err := city.BuildDistrict([]city.Footprint{{ID: "x", Outer: square(40, -74, 0.0001), Height: 10, HasHeight: true}},
		city.DistrictOptions{Origin: city.Geodetic{Lat: 40, Lon: -74}})
	if err != nil {
		t.Fatal(err)
	}
	roof, wall := DefaultColors()
	roofs, walls := 0, 0
	for _, c := range d.Cells {
		for _, v := range c.Mesh.Vertices {
			switch {
			case v.Normal.Z > 0.99:
				roofs++
				if v.Color != roof {
					t.Errorf("roof vertex colour %v, want DefaultColors' %v", v.Color, roof)
				}
			case math.Abs(v.Normal.Z) < 0.01:
				walls++
				if v.Color != wall {
					t.Errorf("wall vertex colour %v, want DefaultColors' %v", v.Color, wall)
				}
			}
		}
	}
	if roofs == 0 || walls == 0 {
		t.Fatalf("%d roof and %d wall vertices, want some of each", roofs, walls)
	}
}
