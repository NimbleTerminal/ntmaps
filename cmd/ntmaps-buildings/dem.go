package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/worldtiles"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

const (
	// demMargin is how far, in degrees, the DEM is loaded past each side of
	// the area BakeCell asks about. BakeCell samples at building centres,
	// which lie in the area; the margin keeps one on the area's edge well
	// inside the loaded grid.
	demMargin = 0.01

	// demMaxTiles caps the DEM tiles stitched for one area; LoadDEM picks
	// the deepest zoom that fits.
	demMaxTiles = 64

	// userAgent is sent when the DEM is read over HTTP.
	userAgent = "ntmaps-buildings"

	// demHTTPTimeout bounds one range request for a DEM read over HTTP,
	// which does not follow the bake's context.
	demHTTPTimeout = time.Minute
)

// groundFunc is BakeOptions.Ground.
type groundFunc = func(context.Context, city.Bounds) (worldtiles.GroundFunc, error)

// openDEM opens a Terrarium PMTiles DEM, a local file or an http(s) URL,
// and returns BakeCell's Ground and a function that closes the archive.
// The archive and the Loader are safe for concurrent use, so every worker
// shares them. An empty spec means no DEM: a nil Ground.
func openDEM(spec string, workers int) (groundFunc, func(), error) {
	if spec == "" {
		return nil, func() {}, nil
	}
	var a *pmtiles.Archive
	var err error
	if lower := strings.ToLower(spec); strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		a, err = pmtiles.OpenURL(spec, &http.Client{Timeout: demHTTPTimeout}, userAgent, pmtiles.Options{})
	} else {
		a, err = pmtiles.Open(spec, pmtiles.Options{})
	}
	if err != nil {
		// A path error repeats the path; say it once.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, nil, fmt.Errorf("-dem %s: %w", spec, err)
	}
	loader := tile.NewLoader(tile.Options{Concurrency: workers})
	return demGround(a, loader), func() { _ = a.Close() }, nil
}

// demGround returns a Ground that loads the DEM for each area grown by
// demMargin, at the deepest zoom that fits demMaxTiles tiles. An area where
// the DEM has no tiles, or only void pixels, gets a nil sampler (ground 0)
// rather than an error; any other failure is an error. loader may be nil.
func demGround(src tile.Source, loader *tile.Loader) groundFunc {
	return func(ctx context.Context, b city.Bounds) (worldtiles.GroundFunc, error) {
		grid, err := tile.LoadDEM(ctx,
			max(b.South-demMargin, -tile.MaxLatitude), max(b.West-demMargin, -180),
			min(b.North+demMargin, tile.MaxLatitude), min(b.East+demMargin, 180),
			tile.DEMOptions{Source: src, Loader: loader, Encoding: tile.DEMTerrarium, MaxTiles: demMaxTiles})
		if errors.Is(err, tile.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return func(c city.Coordinate) (float64, bool) { return grid.Sample(c.Lat, c.Lon) }, nil
	}
}
