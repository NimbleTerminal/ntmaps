// Command ntmaps-district bakes a district of extruded buildings into one
// glb in a local east, north, up frame, with a JSON sidecar that states
// the frame and the datums.
//
//	ntmaps-district -footprints buildings.geojson \
//	    -bounds south,west,north,east -origin lat,lon,height \
//	    -height-attr H -height-unit ft -ground-attr G -ground-unit ft \
//	    -geoid-offset -32.6 -vertical-datum NAVD88 \
//	    -max-triangles 400000 -attribution "..." -o district.glb
//
// Footprints are GeoJSON polygons; the attributes holding the roof height
// and the ground elevation, and their units, are named on the command
// line. Without -footprints, buildings come from OpenStreetMap data: a
// file with -osm, or fetched for the bounds with -overpass.
//
// The origin's height, and every height in the output, is above the WGS84
// ellipsoid. Source elevations are usually above a geoid; -geoid-offset is
// the geoid's height above the ellipsoid in the area, and is added to
// them.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func numbers(s string, n int, what string) ([]float64, error) {
	parts := strings.Split(s, ",")
	if len(parts) != n {
		return nil, fmt.Errorf("%s wants %d numbers separated by commas, got %q", what, n, s)
	}
	out := make([]float64, n)
	for i, p := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a number", what, p)
		}
		out[i] = v
	}
	return out, nil
}

// sidecarName is the sidecar's file name for a glb's.
func sidecarName(glb string) string {
	return strings.TrimSuffix(glb, filepath.Ext(glb)) + ".district.json"
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ntmaps-district", flag.ContinueOnError)
	fs.SetOutput(stderr)
	footprints := fs.String("footprints", "", "GeoJSON file of building footprint polygons")
	osm := fs.String("osm", "", "OpenStreetMap data file (Overpass JSON), used when -footprints is not given")
	overpass := fs.Bool("overpass", false, "fetch OpenStreetMap buildings for the bounds from an Overpass server")
	boundsFlag := fs.String("bounds", "", "south,west,north,east in degrees (required)")
	originFlag := fs.String("origin", "", "lat,lon,height of the frame's origin; height in meters above the WGS84 ellipsoid (required)")
	heightAttr := fs.String("height-attr", "", "footprint attribute holding the roof height above ground")
	heightUnit := fs.String("height-unit", "m", "unit of -height-attr: m, ft or ftUS")
	groundAttr := fs.String("ground-attr", "", "footprint attribute holding the ground elevation")
	groundUnit := fs.String("ground-unit", "m", "unit of -ground-attr: m, ft or ftUS")
	idAttr := fs.String("id-attr", "", "footprint attribute used as the building's ID")
	geoid := fs.Float64("geoid-offset", 0, "meters added to source elevations to make them ellipsoidal: the geoid's height above the ellipsoid in the area")
	datum := fs.String("vertical-datum", "", "name of the source elevations' datum, recorded in the output (for example NAVD88)")
	defaultGround := fs.Float64("default-ground", 0, "ground elevation, in the source datum, for buildings without one")
	defaultHeight := fs.Float64("default-height", 0, "height in meters for buildings without one (0 means 10)")
	maxTriangles := fs.Int("max-triangles", 0, "triangle budget for the whole district (0 means no limit)")
	cell := fs.Float64("cell", 0, "side in meters of the grid squares buildings are merged into (0 means 500)")
	name := fs.String("name", "", "name recorded in the output")
	attribution := fs.String("attribution", "", "credit written to the glb's copyright field and the sidecar")
	source := fs.String("source", "", "description of the source recorded in the sidecar (default: the input's file name)")
	out := fs.String("o", "district.glb", "output glb; the sidecar is written beside it as <name>.district.json")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "ntmaps-district:", err)
		return code
	}
	if fs.NArg() != 0 {
		return fail(2, fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	if *boundsFlag == "" || *originFlag == "" {
		return fail(2, errors.New("-bounds and -origin are required"))
	}
	b, err := numbers(*boundsFlag, 4, "-bounds")
	if err != nil {
		return fail(2, err)
	}
	bounds := city.Bounds{South: b[0], West: b[1], North: b[2], East: b[3]}
	if err := bounds.Validate(); err != nil {
		return fail(2, fmt.Errorf("-bounds: %w", err))
	}
	og, err := numbers(*originFlag, 3, "-origin")
	if err != nil {
		return fail(2, err)
	}
	origin := city.Geodetic{Lat: og[0], Lon: og[1], Height: og[2]}
	if !origin.Valid() {
		return fail(2, fmt.Errorf("-origin %s is not a place", *originFlag))
	}
	given := 0
	for _, on := range []bool{*footprints != "", *osm != "", *overpass} {
		if on {
			given++
		}
	}
	if given != 1 {
		return fail(2, errors.New("give exactly one of -footprints, -osm or -overpass"))
	}

	var fps []city.Footprint
	meta := bake.DistrictMeta{Name: *name, Attribution: *attribution, Source: *source, VerticalDatum: *datum}
	switch {
	case *footprints != "":
		f, err := os.Open(*footprints)
		if err != nil {
			return fail(1, err)
		}
		var rep city.FootprintReport
		fps, rep, err = city.ReadFootprints(f, city.FootprintOptions{
			Bounds:          bounds,
			HeightAttribute: *heightAttr, HeightUnit: city.LengthUnit(*heightUnit),
			GroundAttribute: *groundAttr, GroundUnit: city.LengthUnit(*groundUnit),
			IDAttribute: *idAttr,
		})
		f.Close()
		if err != nil {
			return fail(1, err)
		}
		fmt.Fprintf(stdout, "footprints  %d features read, %d inside the bounds, %d outside, %d not polygons, %d invalid\n",
			rep.Features, rep.Kept, rep.OutsideBounds, rep.NotPolygons, rep.Invalid)
		fmt.Fprintf(stdout, "            %d without a height, %d without a ground elevation\n", rep.MissingHeight, rep.MissingGround)
		if meta.Source == "" {
			meta.Source = filepath.Base(*footprints)
		}
	default:
		var ds city.Dataset
		if *osm != "" {
			f, err := os.Open(*osm)
			if err != nil {
				return fail(1, err)
			}
			ds, err = city.DecodeWithBounds(f, bounds)
			f.Close()
			if err != nil {
				return fail(1, err)
			}
			if meta.Source == "" {
				meta.Source = filepath.Base(*osm)
			}
		} else {
			if ds, err = (city.Client{}).FetchOverpass(ctx, bounds); err != nil {
				return fail(1, err)
			}
			if meta.Source == "" {
				meta.Source = "OpenStreetMap via Overpass"
			}
		}
		fps = city.DatasetFootprints(ds, city.DefaultHeightPolicy())
		if meta.Attribution == "" {
			meta.Attribution = ds.Attribution
		}
		fmt.Fprintf(stdout, "footprints  %d buildings from OpenStreetMap data\n", len(fps))
	}

	d, err := city.BuildDistrict(fps, city.DistrictOptions{
		Origin:        origin,
		GeoidOffset:   *geoid,
		DefaultGround: *defaultGround,
		DefaultHeight: *defaultHeight,
		CellSize:      *cell,
		MaxTriangles:  *maxTriangles,
	})
	if err != nil {
		return fail(1, err)
	}
	glb, sidecar, err := bake.EncodeDistrict(d, meta)
	if err != nil {
		return fail(1, err)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return fail(1, err)
	}
	if err := os.WriteFile(*out, glb, 0o644); err != nil {
		return fail(1, err)
	}
	if err := os.WriteFile(sidecarName(*out), sidecar, 0o644); err != nil {
		return fail(1, err)
	}
	r := d.Report
	fmt.Fprintf(stdout, "built       %d buildings, %d triangles, %d vertices in %d cells of %.0f m\n", r.Built, r.Triangles, r.Vertices, len(d.Cells), d.CellSize)
	if *maxTriangles > 0 {
		fmt.Fprintf(stdout, "budget      %d triangles: outlines simplified by up to %.2f m (%d points removed), %d buildings dropped (largest %.0f m³)\n",
			*maxTriangles, r.Tolerance, r.SimplifiedAway, r.DroppedForBudget, r.LargestDropped)
	}
	fmt.Fprintf(stdout, "skipped     %d footprints that could not be built\n", r.DroppedInvalid)
	fmt.Fprintf(stdout, "defaults    %d heights, %d ground elevations\n", r.DefaultHeights, r.DefaultGrounds)
	fmt.Fprintf(stdout, "frame       east, north, up at %.6f, %.6f, %.2f m above the WGS84 ellipsoid; geoid offset %.2f m\n", origin.Lat, origin.Lon, origin.Height, *geoid)
	fmt.Fprintf(stdout, "wrote       %s (%d bytes) and %s\n", *out, len(glb), sidecarName(*out))
	return 0
}
