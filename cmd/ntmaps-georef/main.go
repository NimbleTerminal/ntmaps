// Command ntmaps-georef fits the transform that places a 3D capture, in
// its own frame and scale, into a local east, north, up frame on the
// Earth, and writes it as a georeference file.
//
//	ntmaps-georef -pairs points.txt -origin lat,lon,height -o capture.georef.json
//
// The pairs file has one control point a line: x y z in the capture's
// frame, then the same point's latitude, longitude and height in meters
// above the WGS84 ellipsoid. Three points not in a line are the least
// that work; more average out survey error. The origin's height is
// ellipsoidal too.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/georef"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ntmaps-georef", flag.ContinueOnError)
	fs.SetOutput(stderr)
	pairsPath := fs.String("pairs", "", "text file of control points: x y z latitude longitude height, one a line (required)")
	originFlag := fs.String("origin", "", "lat,lon,height of the local frame's origin; height in meters above the WGS84 ellipsoid (required)")
	out := fs.String("o", "georef.json", "output georeference file")
	maxRMS := fs.Float64("max-rms", 0, "fail, writing nothing, when the residual RMS in meters is over this (0 means no limit)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "ntmaps-georef:", err)
		return code
	}
	if fs.NArg() != 0 || *pairsPath == "" || *originFlag == "" {
		return fail(2, errors.New("-pairs and -origin are required, and nothing else is expected"))
	}
	parts := strings.Split(*originFlag, ",")
	if len(parts) != 3 {
		return fail(2, fmt.Errorf("-origin wants lat,lon,height, got %q", *originFlag))
	}
	var o [3]float64
	for i, p := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return fail(2, fmt.Errorf("-origin: %q is not a number", p))
		}
		o[i] = v
	}
	origin := city.Geodetic{Lat: o[0], Lon: o[1], Height: o[2]}
	if !origin.Valid() {
		return fail(2, fmt.Errorf("-origin %s is not a place", *originFlag))
	}
	if *maxRMS < 0 || *maxRMS != *maxRMS {
		return fail(2, errors.New("-max-rms cannot be negative"))
	}

	f, err := os.Open(*pairsPath)
	if err != nil {
		return fail(1, err)
	}
	pairs, err := georef.ReadPairs(f)
	f.Close()
	if err != nil {
		return fail(1, err)
	}
	t, err := georef.Solve(pairs, origin)
	if err != nil {
		return fail(1, err)
	}
	fmt.Fprintf(stdout, "scale        %.9g\n", t.Scale)
	fmt.Fprintf(stdout, "rotation     %.9f %.9f %.9f %.9f  (x y z w)\n", t.Rotation[0], t.Rotation[1], t.Rotation[2], t.Rotation[3])
	fmt.Fprintf(stdout, "translation  %.4f %.4f %.4f  (meters east, north, up)\n", t.Translation[0], t.Translation[1], t.Translation[2])
	for i, c := range t.ControlPoints {
		fmt.Fprintf(stdout, "point %-4d   residual %.4f m\n", i+1, c.Residual)
	}
	fmt.Fprintf(stdout, "residual RMS %.4f m over %d points\n", t.ResidualRMS, len(t.ControlPoints))
	if *maxRMS > 0 && t.ResidualRMS > *maxRMS {
		return fail(1, fmt.Errorf("residual RMS %.4f m is over -max-rms %.4f; nothing written", t.ResidualRMS, *maxRMS))
	}
	data, err := t.Marshal()
	if err != nil {
		return fail(1, err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return fail(1, err)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		return fail(1, err)
	}
	fmt.Fprintf(stdout, "wrote        %s\n", *out)
	return 0
}
