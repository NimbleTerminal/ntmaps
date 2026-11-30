package city

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// square is a closed ring of a w by h meter box whose southwest corner is
// at (lat, lon), with n extra points along each side.
func boxRing(lat, lon, w, h float64, extra int) []Coordinate {
	mLat := 1 / 111_132.0
	mLon := 1 / (111_320.0 * math.Cos(lat*math.Pi/180))
	corners := [][2]float64{{0, 0}, {w, 0}, {w, h}, {0, h}}
	var out []Coordinate
	for i, c := range corners {
		n := corners[(i+1)%4]
		for k := 0; k <= extra; k++ {
			t := float64(k) / float64(extra+1)
			// A slight bulge keeps the extra points from being collinear.
			bulge := 0.05 * math.Sin(t*math.Pi)
			x := c[0] + (n[0]-c[0])*t + bulge*(n[1]-c[1])/max(w, h)
			y := c[1] + (n[1]-c[1])*t - bulge*(n[0]-c[0])/max(w, h)
			out = append(out, Coordinate{Lat: lat + y*mLat, Lon: lon + x*mLon})
		}
	}
	return append(out, out[0])
}

var midtown = Geodetic{Lat: 40.7570, Lon: -73.9862, Height: -22.5}

// The acceptance test: a building corner known as latitude, longitude and
// height must land within a centimeter of where geo.go puts it, at the
// origin and kilometers from it, base and roof.
func TestDistrictCornersMatchGeodesy(t *testing.T) {
	const geoid = -32.6 // meters: the datum of the elevations below sits this far above the ellipsoid
	frame := ENU{Origin: midtown}
	for _, c := range []struct {
		name             string
		lat, lon         float64
		heightFt, ground float64
	}{
		{"at the origin", 40.7570, -73.9862, 300, 15.2},
		{"2 km north", 40.7750, -73.9862, 120, 31},
		{"2.5 km southwest", 40.7410, -74.0080, 1250, 2.5},
		{"1.5 km east", 40.7570, -73.9684, 60, 8},
	} {
		ring := boxRing(c.lat, c.lon, 40, 25, 0)
		d, err := BuildDistrict([]Footprint{{
			ID: c.name, Outer: ring,
			Height: c.heightFt * 0.3048, HasHeight: true,
			Ground: c.ground, HasGround: true,
		}}, DistrictOptions{Origin: midtown, GeoidOffset: geoid})
		if err != nil {
			t.Fatal(err)
		}
		if d.Report.Built != 1 || len(d.Cells) != 1 {
			t.Fatalf("%s: report %+v", c.name, d.Report)
		}
		for _, corner := range ring[:4] {
			for _, h := range []float64{c.ground + geoid, c.ground + geoid + c.heightFt*0.3048} {
				want := frame.Project(Geodetic{Lat: corner.Lat, Lon: corner.Lon, Height: h})
				best := math.Inf(1)
				for _, v := range d.Cells[0].Mesh.Vertices {
					p := v.Position
					best = min(best, math.Sqrt((p.X-want.X)*(p.X-want.X)+(p.Y-want.Y)*(p.Y-want.Y)+(p.Z-want.Z)*(p.Z-want.Z)))
				}
				if best > 0.01 {
					t.Errorf("%s: corner %v at height %.2f is %.4f m from the nearest vertex", c.name, corner, h, best)
				}
			}
		}
	}

	// The ground curves away from the frame's plane: a base at the
	// origin's own ellipsoidal height, 2.5 km off, is half a meter down.
	d, err := BuildDistrict([]Footprint{{Outer: boxRing(40.7570, -73.9566, 20, 20, 0), Height: 10, HasHeight: true, Ground: 0, HasGround: true}},
		DistrictOptions{Origin: midtown, GeoidOffset: midtown.Height})
	if err != nil {
		t.Fatal(err)
	}
	if z := d.Min.Z; z > -0.44 || z < -0.54 {
		t.Errorf("base 2.5 km east is at z = %.3f, want about -0.49", z)
	}
}

func TestDistrictCellsRiseAndDefaults(t *testing.T) {
	fps := []Footprint{
		{ID: "a", Outer: boxRing(40.7571, -73.9861, 30, 30, 0), Height: 50, HasHeight: true, Ground: 10, HasGround: true},
		{ID: "b", Outer: boxRing(40.7575, -73.9858, 30, 30, 0)},                              // no height, no ground
		{ID: "c", Outer: boxRing(40.7650, -73.9861, 30, 30, 0), Height: 20, HasHeight: true}, // 900 m north
		{ID: "d", Outer: boxRing(40.7571, -73.9990, 30, 30, 0), Height: 20, HasHeight: true, // 1 km west, with a courtyard
			Holes: [][]Coordinate{boxRing(40.75715, -73.99895, 10, 10, 0)}},
	}
	asked := 0
	d, err := BuildDistrict(fps, DistrictOptions{
		Origin:        midtown,
		Geoid:         func(c Coordinate) float64 { return -32 - (c.Lat-40.75)*10 },
		Ground:        func(c Coordinate) (float64, bool) { asked++; return 7, c.Lat < 40.76 },
		DefaultGround: 3,
		DefaultHeight: 12,
		CellSize:      400,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := d.Report
	if r.Footprints != 4 || r.Built != 4 || r.DefaultHeights != 1 || r.DefaultGrounds != 3 || asked != 3 || r.DroppedInvalid != 0 {
		t.Errorf("report %+v, ground asked %d times", r, asked)
	}
	if !(r.GeoidMin < r.GeoidMax) || r.GeoidMax > -32 || r.GeoidMin < -32.2 {
		t.Errorf("geoid range %v..%v", r.GeoidMin, r.GeoidMax)
	}
	names := []string{}
	total := 0
	for _, c := range d.Cells {
		names = append(names, c.Name)
		total += len(c.Mesh.Indices) / 3
		if len(c.Rise) != len(c.Mesh.Vertices) {
			t.Errorf("%s: %d rise values for %d vertices", c.Name, len(c.Rise), len(c.Mesh.Vertices))
		}
		lo, hi := math.Inf(1), math.Inf(-1)
		for i, v := range c.Mesh.Vertices {
			if c.Rise[i] != 0 && c.Rise[i] != 1 {
				t.Fatalf("%s: rise %v", c.Name, c.Rise[i])
			}
			if c.Rise[i] == 0 {
				hi = max(hi, v.Position.Z)
			} else {
				lo = min(lo, v.Position.Z)
			}
		}
		if hi >= lo {
			t.Errorf("%s: a base vertex (z %.2f) is above a roof vertex (z %.2f)", c.Name, hi, lo)
		}
		for i := 0; i+2 < len(c.Mesh.Indices); i += 3 {
			for _, ix := range c.Mesh.Indices[i : i+3] {
				if int(ix) >= len(c.Mesh.Vertices) {
					t.Fatalf("%s: index %d out of range", c.Name, ix)
				}
			}
		}
	}
	// Ordered south to north, then west to east.
	if got := strings.Join(names, " "); got != "cell_-3_0 cell_0_0 cell_0_2" {
		t.Errorf("cells %q", got)
	}
	if total != r.Triangles || d.Cells[1].Buildings != 2 {
		t.Errorf("%d triangles in cells, report says %d; %d buildings in the origin's cell", total, r.Triangles, d.Cells[1].Buildings)
	}
	// A box is 2 roof triangles and 8 wall triangles; a courtyard adds 8
	// walls and 6 to the roof.
	if r.Triangles != 3*10+24 {
		t.Errorf("%d triangles, want 54", r.Triangles)
	}
	// b stands on the Ground function's 7 m; c, where it declines, on
	// DefaultGround's 3 m.
	z := func(lat float64) float64 {
		best := math.Inf(1)
		for _, c := range d.Cells {
			for i, v := range c.Mesh.Vertices {
				if c.Rise[i] == 0 {
					g, _ := (ENU{Origin: midtown}).Unproject(v.Position)
					if math.Abs(g.Lat-lat) < 0.0005 {
						best = min(best, g.Height)
					}
				}
			}
		}
		return best
	}
	if got, want := z(40.7576), 7+(-32-0.0076*10); math.Abs(got-want) > 0.02 {
		t.Errorf("b's base at %.3f, want %.3f", got, want)
	}
	if got, want := z(40.7651), 3+(-32-0.0151*10); math.Abs(got-want) > 0.02 {
		t.Errorf("c's base at %.3f, want %.3f", got, want)
	}
}

func TestDistrictTriangleBudget(t *testing.T) {
	var fps []Footprint
	for i := range 60 {
		size := 10 + float64(i)
		fps = append(fps, Footprint{
			ID:    fmt.Sprintf("b%d", i),
			Outer: boxRing(40.7500+float64(i/10)*0.001, -73.9900+float64(i%10)*0.001, size, size, 5),
			// Volume rises with i.
			Height: 10 + float64(i), HasHeight: true,
		})
	}
	free, err := BuildDistrict(fps, DistrictOptions{Origin: midtown})
	if err != nil {
		t.Fatal(err)
	}
	// 24 outline points: 22 roof and 48 wall triangles.
	if free.Report.Triangles != 60*70 || free.Report.Tolerance != 0 || free.Report.DroppedForBudget != 0 || free.Report.SimplifiedAway != 0 {
		t.Fatalf("unlimited: %+v", free.Report)
	}

	// Simplifying alone meets this: the bulges are 5 cm, so every box
	// becomes four corners and 10 triangles.
	simpler, err := BuildDistrict(fps, DistrictOptions{Origin: midtown, MaxTriangles: 1000})
	if err != nil {
		t.Fatal(err)
	}
	r := simpler.Report
	if r.Built != 60 || r.Triangles != 600 || r.Tolerance != 0.25 || r.SimplifiedAway != 60*20 || r.DroppedForBudget != 0 {
		t.Errorf("budget 1000: %+v", r)
	}

	// This needs buildings dropped too, smallest first.
	tight, err := BuildDistrict(fps, DistrictOptions{Origin: midtown, MaxTriangles: 255})
	if err != nil {
		t.Fatal(err)
	}
	r = tight.Report
	if r.Triangles > 255 || r.Built != 25 || r.DroppedForBudget != 35 || r.Triangles != 250 {
		t.Errorf("budget 255: %+v", r)
	}
	// The 35 smallest went: the largest of them is b34.
	if want := 44.0 * 44 * 44; math.Abs(r.LargestDropped-want)/want > 0.02 {
		t.Errorf("largest dropped volume %.0f, want about %.0f", r.LargestDropped, want)
	}
	if none, _ := BuildDistrict(fps, DistrictOptions{Origin: midtown, MaxTriangles: 5}); none.Report.Built != 0 || len(none.Cells) != 0 {
		t.Errorf("a budget below one building built %d", none.Report.Built)
	}
}

func TestDistrictRejectsAndErrors(t *testing.T) {
	bowtie := []Coordinate{{40.757, -73.986}, {40.758, -73.985}, {40.758, -73.986}, {40.757, -73.985}, {40.757, -73.986}}
	fps := []Footprint{
		{ID: "bowtie", Outer: bowtie},
		{ID: "open", Outer: bowtie[:3]},
		{ID: "paris", Outer: boxRing(48.85, 2.35, 20, 20, 0)},
		{ID: "nan", Outer: boxRing(40.757, -73.986, 20, 20, 0), Height: math.NaN(), HasHeight: true, Ground: math.Inf(1), HasGround: true},
		// A courtyard that pokes outside its building is filled in, not fatal.
		{ID: "hole", Outer: boxRing(40.759, -73.986, 20, 20, 0), Holes: [][]Coordinate{boxRing(40.759, -73.9861, 30, 5, 0)}},
	}
	d, err := BuildDistrict(fps, DistrictOptions{Origin: midtown})
	if err != nil {
		t.Fatal(err)
	}
	r := d.Report
	if r.Built != 2 || r.DroppedInvalid != 3 || len(r.Issues) != 3 || r.DefaultHeights != 2 || r.DefaultGrounds != 2 {
		t.Errorf("report %+v", r)
	}
	if r.Triangles != 20 {
		t.Errorf("%d triangles, want two plain boxes", r.Triangles)
	}
	geoidNaN, err := BuildDistrict(fps[3:4], DistrictOptions{Origin: midtown, Geoid: func(Coordinate) float64 { return math.NaN() }})
	if err != nil || geoidNaN.Report.Built != 0 || geoidNaN.Report.DroppedInvalid != 1 {
		t.Errorf("NaN geoid: %+v %v", geoidNaN.Report, err)
	}
	empty, err := BuildDistrict(nil, DistrictOptions{Origin: midtown})
	if err != nil || len(empty.Cells) != 0 || empty.Min != (Vec3{}) {
		t.Errorf("no footprints: %+v %v", empty, err)
	}
	for name, o := range map[string]DistrictOptions{
		"origin":   {Origin: Geodetic{Lat: 95}},
		"nan":      {Origin: midtown, GeoidOffset: math.NaN()},
		"height":   {Origin: midtown, DefaultHeight: -1},
		"cell":     {Origin: midtown, CellSize: math.Inf(1)},
		"budget":   {Origin: midtown, MaxTriangles: -1},
		"negative": {Origin: midtown, CellSize: -5},
	} {
		if _, err := BuildDistrict(fps, o); err == nil {
			t.Errorf("%s: built", name)
		}
	}
}

func TestSimplifyRing(t *testing.T) {
	r := []Vec3{{0, 0, 0}, {5, 0.1, 0}, {10, 0, 0}, {10, 5, 0}, {10, 10, 0}, {5, 10.1, 0}, {0, 10, 0}, {-0.1, 5, 0}}
	got := simplifyRing(r, 0.25)
	if len(got) != 4 {
		t.Errorf("simplified to %v", got)
	}
	if len(simplifyRing(r, 0)) != len(r) || len(simplifyRing(r[:3], 9)) != 3 {
		t.Error("simplified with no tolerance, or a triangle")
	}
	// However large the tolerance, a ring stays a ring.
	if got := simplifyRing(r, 1000); len(got) < 3 {
		t.Errorf("collapsed to %v", got)
	}
}
