package georef

import (
	"bytes"
	"encoding/json"
	"math"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

// jsonRaw encodes a transform without validating it.
func jsonRaw(t Transform) ([]byte, error) { return json.Marshal(t) }

// FuzzParse feeds arbitrary bytes to the georeference file reader. Wrong
// input is an error, never a panic; a file that parses must write back to
// a file that parses to the same transform, and must map points to finite
// places.
func FuzzParse(f *testing.F) {
	f.Add([]byte(`{"version":1,"origin":{"lat":0.0,"lon":0.0,"height":0.0},"frame":"enu","scale":1.0,"rotation":[0,0,0,1],"translation":[0,0,0],"source":"control-points","residual_rms_m":0.0,"control_points":[{"local":[0,0,0],"geodetic":[0.0,0.0,0.0],"residual_m":0.0}]}`))
	f.Add([]byte(`{"version":1,"origin":{"lat":40.757,"lon":-73.9862,"height":-17.5},"frame":"enu","scale":0.37,"rotation":[0,0,0.2503800,0.9681476],"translation":[120,-45,12],"source":"manual","residual_rms_m":0.04,"control_points":[]}`))
	f.Add([]byte(`{"version":1,"frame":"enu","scale":1e308,"rotation":[1,0,0,0],"translation":[1e308,-1e308,0],"origin":{"lat":90,"lon":180,"height":1e9}}`))
	f.Add([]byte(`{"version":2}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		tr, err := Parse(data)
		if err != nil {
			return
		}
		out, err := tr.Marshal()
		if err != nil {
			t.Fatalf("a parsed file does not write: %v", err)
		}
		back, err := Parse(out)
		if err != nil {
			t.Fatalf("a written file does not parse: %v", err)
		}
		if back.Scale != tr.Scale || back.Rotation != tr.Rotation || back.Translation != tr.Translation || back.Origin != tr.Origin || len(back.ControlPoints) != len(tr.ControlPoints) {
			t.Fatal("writing and reading changed the transform")
		}
		p := tr.Apply([3]float64{1, -2, 3})
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsNaN(p[2]) {
			t.Fatalf("a valid transform mapped a point to %v", p)
		}
		_, _ = tr.Geodetic([3]float64{1, -2, 3})
	})
}

// FuzzReadPairs feeds arbitrary text to the pairs reader and solves from
// whatever it accepts: an error or a transform, never a panic.
func FuzzReadPairs(f *testing.F) {
	f.Add([]byte("# x y z lat lon h\n0 0 0 40.757 -73.9862 -17\n100,0,0, 40.757, -73.985, -17\n0\t100\t0\t40.758\t-73.9862\t-17 # north\n"))
	f.Add([]byte("1 2 3 4 5\n"))
	f.Add([]byte("1 2 3 91 0 0\n1e400 0 0 0 0 0\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<12 {
			return
		}
		pairs, err := ReadPairs(bytes.NewReader(data))
		if err != nil {
			return
		}
		tr, err := Solve(pairs, city.Geodetic{Lat: 40.757, Lon: -73.9862})
		if err != nil {
			return
		}
		if err := tr.Validate(); err != nil {
			t.Fatalf("a solved transform does not validate: %v", err)
		}
	})
}
