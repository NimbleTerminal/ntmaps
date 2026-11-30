package georef

import (
	"bytes"
	"errors"
	"math"
	"math/rand"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
)

var origin = city.Geodetic{Lat: 40.7570, Lon: -73.9862, Height: -17.5}

// quat is a unit quaternion (x, y, z, w) turning by degrees about an axis.
func quat(ax, ay, az, degrees float64) [4]float64 {
	n := math.Sqrt(ax*ax + ay*ay + az*az)
	s, c := math.Sincos(degrees * math.Pi / 360)
	return [4]float64{ax / n * s, ay / n * s, az / n * s, c}
}

// pairsFor makes control points for a known transform: capture points
// scattered through a block-sized volume, and where each really is.
func pairsFor(t *testing.T, truth Transform, n int, noise float64, rng *rand.Rand) []Pair {
	t.Helper()
	frame := city.ENU{Origin: truth.Origin}
	pairs := make([]Pair, n)
	for i := range pairs {
		p := [3]float64{rng.Float64()*400 - 200, rng.Float64()*400 - 200, rng.Float64() * 120}
		e := truth.Apply(p)
		for k := range e {
			e[k] += rng.NormFloat64() * noise
		}
		g, ok := frame.Unproject(city.Vec3{X: e[0], Y: e[1], Z: e[2]})
		if !ok {
			t.Fatal("unproject")
		}
		pairs[i] = Pair{Local: p, Geodetic: g}
	}
	return pairs
}

// angleBetween is the angle in degrees between two rotations.
func angleBetween(a, b [4]float64) float64 {
	d := math.Abs(a[0]*b[0] + a[1]*b[1] + a[2]*b[2] + a[3]*b[3])
	return 2 * math.Acos(min(1, d)) * 180 / math.Pi
}

func truths() []Transform {
	return []Transform{
		{Version: 1, Frame: "enu", Origin: origin, Scale: 1, Rotation: [4]float64{0, 0, 0, 1}},
		{Version: 1, Frame: "enu", Origin: origin, Scale: 0.37, Rotation: quat(0, 0, 1, 29), Translation: [3]float64{120, -45, 12}},
		{Version: 1, Frame: "enu", Origin: origin, Scale: 2.54, Rotation: quat(1, 2, -0.5, 133), Translation: [3]float64{-800, 1500, 60}},
		// A capture whose up is its Y axis, as many are, turned half round.
		{Version: 1, Frame: "enu", Origin: origin, Scale: 12.5, Rotation: quat(1, 0, 0, 90), Translation: [3]float64{3, 4, 5}},
		{Version: 1, Frame: "enu", Origin: origin, Scale: 0.001, Rotation: quat(0.3, -1, 0.2, 179.5), Translation: [3]float64{0.5, 0.25, -30}},
	}
}

func TestSolveRecoversAKnownTransform(t *testing.T) {
	for ti, truth := range truths() {
		rng := rand.New(rand.NewSource(int64(ti) + 1))
		for _, n := range []int{3, 4, 12, 200} {
			pairs := pairsFor(t, truth, n, 0, rng)
			got, err := Solve(pairs, origin)
			if err != nil {
				t.Fatalf("truth %d with %d pairs: %v", ti, n, err)
			}
			if math.Abs(got.Scale-truth.Scale)/truth.Scale > 1e-8 {
				t.Errorf("truth %d, %d pairs: scale %v, want %v", ti, n, got.Scale, truth.Scale)
			}
			if a := angleBetween(got.Rotation, truth.Rotation); a > 1e-5 {
				t.Errorf("truth %d, %d pairs: rotation off by %v degrees", ti, n, a)
			}
			for k := range 3 {
				if math.Abs(got.Translation[k]-truth.Translation[k]) > 1e-5 {
					t.Errorf("truth %d, %d pairs: translation %v, want %v", ti, n, got.Translation, truth.Translation)
					break
				}
			}
			if got.ResidualRMS > 1e-5 || len(got.ControlPoints) != n {
				t.Errorf("truth %d, %d pairs: RMS %v over %d points", ti, n, got.ResidualRMS, len(got.ControlPoints))
			}
			if got.Version != 1 || got.Frame != "enu" || got.Source != "control-points" || got.Origin != origin || got.Rotation[3] < 0 {
				t.Errorf("truth %d: result %+v", ti, got)
			}
			if err := got.Validate(); err != nil {
				t.Errorf("truth %d: a solved transform does not validate: %v", ti, err)
			}
		}
	}
}

func TestSolveWithNoise(t *testing.T) {
	const sigma = 0.05 // meters, each axis
	for ti, truth := range truths()[1:4] {
		rng := rand.New(rand.NewSource(int64(ti) + 77))
		pairs := pairsFor(t, truth, 40, sigma, rng)
		got, err := Solve(pairs, origin)
		if err != nil {
			t.Fatal(err)
		}
		// The fit soaks up a little of the noise; what is left is about
		// sigma on each of three axes.
		if want := sigma * math.Sqrt(3); got.ResidualRMS < 0.6*want || got.ResidualRMS > 1.3*want {
			t.Errorf("truth %d: RMS %v, want about %v", ti, got.ResidualRMS, want)
		}
		if math.Abs(got.Scale-truth.Scale)/truth.Scale > 1e-3 {
			t.Errorf("truth %d: scale %v, want about %v", ti, got.Scale, truth.Scale)
		}
		if a := angleBetween(got.Rotation, truth.Rotation); a > 0.05 {
			t.Errorf("truth %d: rotation off by %v degrees", ti, a)
		}
		// A point the fit never saw lands within a few sigma.
		p := [3]float64{50, -70, 30}
		a, b := got.Apply(p), truth.Apply(p)
		if d := math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2])); d > 4*sigma {
			t.Errorf("truth %d: a fresh point is %v m off", ti, d)
		}
		var sum, worst float64
		for _, c := range got.ControlPoints {
			sum += c.Residual * c.Residual
			worst = max(worst, c.Residual)
		}
		if rms := math.Sqrt(sum / 40); math.Abs(rms-got.ResidualRMS) > 1e-12 || worst < got.ResidualRMS {
			t.Errorf("truth %d: per-point residuals do not add up to the RMS", ti)
		}
		// One blunder stands out in its own residual.
		pairs[7].Geodetic.Height += 25
		bad, err := Solve(pairs, origin)
		if err != nil {
			t.Fatal(err)
		}
		most := 0
		for i, c := range bad.ControlPoints {
			if c.Residual > bad.ControlPoints[most].Residual {
				most = i
			}
		}
		if most != 7 || bad.ControlPoints[7].Residual < 15 {
			t.Errorf("truth %d: the blunder at pair 7 is not the worst residual (pair %d, %v m)", ti, most, bad.ControlPoints[most].Residual)
		}
	}
}

func TestSolveRefusesDegenerateInput(t *testing.T) {
	truth := truths()[1]
	rng := rand.New(rand.NewSource(5))
	good := pairsFor(t, truth, 6, 0, rng)

	line := make([]Pair, 5)
	frame := city.ENU{Origin: origin}
	for i := range line {
		p := [3]float64{float64(i) * 10, float64(i) * 20, float64(i) * 5}
		e := truth.Apply(p)
		g, _ := frame.Unproject(city.Vec3{X: e[0], Y: e[1], Z: e[2]})
		line[i] = Pair{Local: p, Geodetic: g}
	}
	same := []Pair{good[0], good[0], good[0]}
	// The capture points spread out, but all surveyed at one place.
	onePlace := []Pair{good[0], good[1], good[2]}
	onePlace[1].Geodetic, onePlace[2].Geodetic = good[0].Geodetic, good[0].Geodetic

	for name, pairs := range map[string][]Pair{
		"none":      nil,
		"one":       good[:1],
		"two":       good[:2],
		"collinear": line,
		"same":      same,
		"one place": onePlace,
	} {
		if _, err := Solve(pairs, origin); !errors.Is(err, ErrDegenerate) {
			t.Errorf("%s: got %v, want ErrDegenerate", name, err)
		}
	}

	nan := append([]Pair(nil), good...)
	nan[2].Local[1] = math.NaN()
	offEarth := append([]Pair(nil), good...)
	offEarth[1].Geodetic.Lat = 123
	for name, pairs := range map[string][]Pair{"nan": nan, "off earth": offEarth} {
		if _, err := Solve(pairs, origin); err == nil || errors.Is(err, ErrDegenerate) {
			t.Errorf("%s: got %v, want an error naming the pair", name, err)
		}
	}
	if _, err := Solve(good, city.Geodetic{Lat: -91}); err == nil {
		t.Error("solved at an invalid origin")
	}
	if _, err := Solve(make([]Pair, maxControlPoints+1), origin); err == nil {
		t.Error("solved over the pair limit")
	}

	// A mirrored capture cannot be fitted by a rotation: the residuals
	// say so rather than the fit quietly flipping it.
	mirrored := append([]Pair(nil), good...)
	for i := range mirrored {
		mirrored[i].Local[0] = -mirrored[i].Local[0]
	}
	if got, err := Solve(mirrored, origin); err == nil && got.ResidualRMS < 1 {
		t.Errorf("a mirrored capture fitted with RMS %v", got.ResidualRMS)
	}
}

func TestFileRoundTripAndContract(t *testing.T) {
	truth := truths()[2]
	rng := rand.New(rand.NewSource(9))
	solved, err := Solve(pairsFor(t, truth, 5, 0.02, rng), origin)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := solved.Write(&buf); err != nil {
		t.Fatal(err)
	}
	// The member names are the contract other programs read.
	for _, member := range []string{`"version": 1`, `"origin": {`, `"lat": 40.757`, `"lon": -73.9862`, `"height": -17.5`, `"frame": "enu"`,
		`"scale": `, `"rotation": [`, `"translation": [`, `"source": "control-points"`, `"residual_rms_m": `, `"control_points": [`,
		`"local": [`, `"geodetic": [`, `"residual_m": `} {
		if !strings.Contains(buf.String(), member) {
			t.Errorf("the file lacks %s:\n%s", member, buf.String())
		}
	}
	back, err := Read(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	again, err := back.Marshal()
	if err != nil || !bytes.Equal(again, buf.Bytes()) {
		t.Errorf("reading and writing changed the file: %v", err)
	}
	if back.Scale != solved.Scale || back.Rotation != solved.Rotation || back.Translation != solved.Translation || len(back.ControlPoints) != 5 {
		t.Errorf("round trip changed the transform")
	}

	// The documented example, and the formula it documents.
	doc := `{"version":1,"origin":{"lat":40.757,"lon":-73.9862,"height":10},"frame":"enu","scale":2,
		"rotation":[0,0,0.7071067811865476,0.7071067811865476],"translation":[100,200,300],"source":"manual",
		"residual_rms_m":0,"control_points":[],"future_member":{"ignored":true}}`
	tr, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	// A quarter turn about up takes the capture's x to north.
	got := tr.Apply([3]float64{1, 0, 0})
	for k, want := range [3]float64{100, 202, 300} {
		if math.Abs(got[k]-want) > 1e-9 {
			t.Fatalf("apply: %v, want [100 202 300]", got)
		}
	}
	g, ok := tr.Geodetic([3]float64{0, 0, 0})
	want, _ := city.ENU{Origin: tr.Origin}.Unproject(city.Vec3{X: 100, Y: 200, Z: 300})
	if !ok || g != want || math.Abs(g.Height-310) > 0.1 {
		t.Errorf("geodetic %+v, want %+v", g, want)
	}
	// No control points still writes the member, as an empty list.
	out, err := tr.Marshal()
	if err != nil || !bytes.Contains(out, []byte(`"control_points": []`)) {
		t.Errorf("marshal without control points: %v\n%s", err, out)
	}
}

func TestParseRejects(t *testing.T) {
	base := func(change func(*Transform)) []byte {
		tr := Transform{Version: 1, Frame: "enu", Origin: origin, Scale: 1, Rotation: [4]float64{0, 0, 0, 1}, Source: "manual",
			ControlPoints: []ControlPoint{{Local: [3]float64{1, 2, 3}, Geodetic: [3]float64{40.75, -73.98, 5}, Residual: 0.1}}}
		good, err := tr.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if change == nil {
			return good
		}
		change(&tr)
		// Marshal validates, so build the bad file by hand.
		tr2 := tr
		raw, _ := jsonRaw(tr2)
		return raw
	}
	if _, err := Parse(base(nil)); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Transform){
		"version":     func(t *Transform) { t.Version = 2 },
		"frame":       func(t *Transform) { t.Frame = "ecef" },
		"origin":      func(t *Transform) { t.Origin.Lat = 200 },
		"zero scale":  func(t *Transform) { t.Scale = 0 },
		"neg scale":   func(t *Transform) { t.Scale = -1 },
		"quaternion":  func(t *Transform) { t.Rotation = [4]float64{0, 0, 0, 2} },
		"zero quat":   func(t *Transform) { t.Rotation = [4]float64{} },
		"residual":    func(t *Transform) { t.ResidualRMS = -1 },
		"cp residual": func(t *Transform) { t.ControlPoints[0].Residual = -3 },
		"cp place":    func(t *Transform) { t.ControlPoints[0].Geodetic[0] = 91 },
	} {
		if _, err := Parse(base(change)); !errors.Is(err, ErrFile) {
			t.Errorf("%s: got %v, want ErrFile", name, err)
		}
	}
	for name, doc := range map[string]string{
		"empty":    ``,
		"not json": `{`,
		"array":    `[]`,
		"trailing": string(base(nil)) + `{}`,
		"huge":     `{"version":1,"frame":"enu","scale":1e999}`,
		"types":    `{"version":"1"}`,
	} {
		if _, err := Parse([]byte(doc)); !errors.Is(err, ErrFile) {
			t.Errorf("%s: got %v, want ErrFile", name, err)
		}
	}
	if _, err := Parse(make([]byte, maxFileBytes+1)); !errors.Is(err, ErrFile) {
		t.Errorf("oversized: %v", err)
	}
	if _, err := (Transform{}).Marshal(); !errors.Is(err, ErrFile) {
		t.Errorf("marshal of a zero transform: %v", err)
	}
	if _, ok := (Transform{Origin: origin, Scale: math.Inf(1), Rotation: [4]float64{0, 0, 0, 1}}).Geodetic([3]float64{1, 1, 1}); ok {
		t.Error("geodetic of an infinite point")
	}
}

func TestReadPairs(t *testing.T) {
	pairs, err := ReadPairs(strings.NewReader("# header\n\n1 2 3 40.75 -73.98 10\r\n4,5,6,40.76,-73.97,11 # note\n\t7\t8\t9\t40.77\t-73.96\t12\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 3 || pairs[1].Local != [3]float64{4, 5, 6} || pairs[2].Geodetic != (city.Geodetic{Lat: 40.77, Lon: -73.96, Height: 12}) {
		t.Errorf("pairs %+v", pairs)
	}
	for name, text := range map[string]string{
		"five":      "1 2 3 4 5\n",
		"seven":     "1 2 3 4 5 6 7\n",
		"word":      "1 2 x 4 5 6\n",
		"infinite":  "1 2 1e999 4 5 6\n",
		"nan":       "1 2 NaN 4 5 6\n",
		"off earth": "1 2 3 95 0 0\n",
	} {
		if _, err := ReadPairs(strings.NewReader(text)); err == nil || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if pairs, err := ReadPairs(strings.NewReader("")); err != nil || len(pairs) != 0 {
		t.Errorf("empty: %v %v", pairs, err)
	}
}
