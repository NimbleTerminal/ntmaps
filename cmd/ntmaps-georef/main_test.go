package main

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/georef"
)

func cli(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestSolveFromAPairsFile(t *testing.T) {
	origin := city.Geodetic{Lat: 40.7570, Lon: -73.9862, Height: -17.5}
	// A capture in centimeters, turned a quarter round about up.
	s := math.Sqrt2 / 2
	truth := georef.Transform{Version: 1, Frame: "enu", Origin: origin, Scale: 0.01, Rotation: [4]float64{0, 0, s, s}, Translation: [3]float64{40, -25, 3}}
	frame := city.ENU{Origin: origin}
	var text strings.Builder
	text.WriteString("# x y z, then latitude longitude height\n\n")
	for _, p := range [][3]float64{{0, 0, 0}, {5000, 0, 0}, {0, 8000, 0}, {2500, 2500, 6000}} {
		e := truth.Apply(p)
		g, _ := frame.Unproject(city.Vec3{X: e[0], Y: e[1], Z: e[2]})
		fmt.Fprintf(&text, "%v, %v, %v\t%.10f %.10f %.4f # a corner\n", p[0], p[1], p[2], g.Lat, g.Lon, g.Height)
	}
	dir := t.TempDir()
	pairs := filepath.Join(dir, "points.txt")
	if err := os.WriteFile(pairs, []byte(text.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "sub", "capture.georef.json")
	code, stdout, stderr := cli("-pairs", pairs, "-origin", "40.7570,-73.9862,-17.5", "-o", out)
	if code != 0 {
		t.Fatalf("code %d\n%s%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "over 4 points") || !strings.Contains(stdout, "point 4") {
		t.Errorf("output:\n%s", stdout)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := georef.Read(f)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Scale-0.01) > 1e-7 || got.ResidualRMS > 1e-3 || len(got.ControlPoints) != 4 {
		t.Errorf("solved %+v", got)
	}
	a, b := got.Apply([3]float64{1234, 567, 89}), truth.Apply([3]float64{1234, 567, 89})
	for k := range a {
		if math.Abs(a[k]-b[k]) > 1e-3 {
			t.Fatalf("a fresh point maps to %v, want %v", a, b)
		}
	}

	// -max-rms refuses a poor fit and writes nothing.
	bad := filepath.Join(dir, "bad.txt")
	lines := strings.Split(strings.TrimSpace(text.String()), "\n")
	lines[len(lines)-1] = "2500 2500 6000 40.7600 -73.9800 50"
	if err := os.WriteFile(bad, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	refused := filepath.Join(dir, "refused.json")
	if code, _, stderr := cli("-pairs", bad, "-origin", "40.7570,-73.9862,-17.5", "-max-rms", "0.5", "-o", refused); code != 1 || !strings.Contains(stderr, "over -max-rms") {
		t.Errorf("a poor fit: code %d, %s", code, stderr)
	}
	if _, err := os.Stat(refused); err == nil {
		t.Error("a refused fit was written")
	}

	two := filepath.Join(dir, "two.txt")
	os.WriteFile(two, []byte("0 0 0 40.757 -73.9862 0\n1 0 0 40.757 -73.9861 0\n"), 0o644)
	junk := filepath.Join(dir, "junk.txt")
	os.WriteFile(junk, []byte("1 2 three 4 5 6\n"), 0o644)
	for name, c := range map[string]struct {
		args []string
		code int
	}{
		"nothing":    {nil, 2},
		"no origin":  {[]string{"-pairs", pairs}, 2},
		"bad origin": {[]string{"-pairs", pairs, "-origin", "1,2"}, 2},
		"off earth":  {[]string{"-pairs", pairs, "-origin", "99,0,0"}, 2},
		"extra":      {[]string{"-pairs", pairs, "-origin", "40.757,-73.9862,0", "x"}, 2},
		"neg rms":    {[]string{"-pairs", pairs, "-origin", "40.757,-73.9862,0", "-max-rms", "-1"}, 2},
		"missing":    {[]string{"-pairs", filepath.Join(dir, "none.txt"), "-origin", "40.757,-73.9862,0"}, 1},
		"too few":    {[]string{"-pairs", two, "-origin", "40.757,-73.9862,0"}, 1},
		"junk":       {[]string{"-pairs", junk, "-origin", "40.757,-73.9862,0"}, 1},
		"help":       {[]string{"-h"}, 0},
	} {
		if code, _, _ := cli(c.args...); code != c.code {
			t.Errorf("%s: exit code %d, want %d", name, code, c.code)
		}
	}
}
