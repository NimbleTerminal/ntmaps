package city

import (
	"math"
	"strings"
	"testing"
)

// roundRing is a closed ring of n points on a circle of the given radius
// in meters, counterclockwise.
func roundRing(lat, lon, radius float64, n int) []Coordinate {
	p := Projection{Origin: Coordinate{Lat: lat, Lon: lon}}
	out := make([]Coordinate, 0, n+1)
	for i := range n {
		a := 2 * math.Pi * float64(i) / float64(n)
		out = append(out, p.Unproject(radius*math.Cos(a), radius*math.Sin(a)))
	}
	return append(out, out[0])
}

// An outline of more points than the mesher takes, a stadium's say, is
// simplified to fit and built, with or without a budget, and counted.
func TestBuildDistrictSimplifiesALongOutline(t *testing.T) {
	origin := Geodetic{Lat: 48.8566, Lon: 2.3522}
	for _, n := range []int{600, 5000} {
		fps := []Footprint{{ID: "stadium", Outer: roundRing(48.8566, 2.3522, 120, n), Height: 30, HasHeight: true}}
		for _, budget := range []int{0, 1000} {
			d, err := BuildDistrict(fps, DistrictOptions{Origin: origin, MaxTriangles: budget})
			if err != nil {
				t.Fatal(err)
			}
			r := d.Report
			if r.Built != 1 || r.DroppedInvalid != 0 || r.LongOutlines != 1 || len(r.Issues) != 0 {
				t.Fatalf("%d points, budget %d: report %+v", n, budget, r)
			}
			if budget > 0 && r.Triangles > budget {
				t.Errorf("%d points: %d triangles over the budget of %d", n, r.Triangles, budget)
			}
			// The block still covers the circle: its roof is within a
			// meter of the radius all round.
			far := 0.0
			for _, c := range d.Cells {
				for _, v := range c.Mesh.Vertices {
					far = max(far, math.Hypot(v.Position.X, v.Position.Y))
				}
			}
			if far < 119 || far > 121 {
				t.Errorf("%d points: the block reaches %.1f m from its centre, want 120", n, far)
			}
		}
		if err := CheckOutline(fps[0].Outer, Coordinate{Lat: 48.8566, Lon: 2.3522}); err != nil {
			t.Errorf("CheckOutline of %d points: %v", n, err)
		}
	}
}

// What cannot be made to fit is left out with a reason that says so, and
// CheckOutline gives the reason BuildDistrict does.
func TestLongOutlinesThatCannotBeBuilt(t *testing.T) {
	origin := Coordinate{Lat: 48.8566, Lon: 2.3522}
	open := roundRing(48.8566, 2.3522, 120, 600)
	open = open[:len(open)-1]
	huge := roundRing(48.8566, 2.3522, 120, maxLongRingPoints+1)
	// A figure of eight traced by many points crosses itself however far
	// it is simplified.
	eight := make([]Coordinate, 0, 801)
	p := Projection{Origin: origin}
	for i := range 800 {
		a := 2 * math.Pi * float64(i) / 800
		eight = append(eight, p.Unproject(100*math.Sin(a), 60*math.Sin(2*a)))
	}
	eight = append(eight, eight[0])
	// A zigzag of the most points taken, each tooth shorter than the
	// last, costs the simplifier the square of its length: it is given
	// up, not worked through.
	saw := make([]Coordinate, 0, maxLongRingPoints)
	for i := range maxLongRingPoints - 1 {
		y := 5000 - 0.07*float64(i)
		if i%2 == 1 {
			y = -y
		}
		saw = append(saw, p.Unproject(0.1*float64(i), y))
	}
	saw = append(saw, saw[0])
	bowtie := []Coordinate{p.Unproject(0, 0), p.Unproject(20, 20), p.Unproject(20, 0), p.Unproject(0, 20), p.Unproject(0, 0)}
	for name, tc := range map[string]struct {
		ring []Coordinate
		want string
	}{
		"open":      {open, "open/oversized"},
		"huge":      {huge, "the most taken is"},
		"eight":     {eight, "could not be simplified"},
		"sawtooth":  {saw, "too jagged"},
		"bow tie":   {bowtie, "self-intersecting"},
		"no points": {nil, "open/oversized"},
	} {
		err := CheckOutline(tc.ring, origin)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: CheckOutline %v, want %q", name, err, tc.want)
			continue
		}
		d, berr := BuildDistrict([]Footprint{{ID: name, Outer: tc.ring}}, DistrictOptions{Origin: Geodetic{Lat: origin.Lat, Lon: origin.Lon}})
		if berr != nil {
			t.Fatal(berr)
		}
		if d.Report.Built != 0 || d.Report.DroppedInvalid != 1 || len(d.Report.Issues) != 1 || d.Report.Issues[0].Reason != err.Error() {
			t.Errorf("%s: report %+v, want it left out for %q", name, d.Report, err)
		}
	}
	// The longest outline taken, traced smoothly, is within the work allowed.
	if err := CheckOutline(roundRing(48.8566, 2.3522, 300, maxLongRingPoints-1), origin); err != nil {
		t.Errorf("a round outline of %d points: %v", maxLongRingPoints, err)
	}
	if err := CheckOutline(roundRing(48.8566, 2.3522, 20, 12), Coordinate{Lat: 91}); err == nil {
		t.Error("an origin off the Earth: no error")
	}
}
