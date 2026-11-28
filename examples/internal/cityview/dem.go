package cityview

import (
	"context"
	"net/url"
	"runtime"
	"strings"
	"time"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// OpenDEMSource resolves a CLI or explorer DEM specification into a tile.Source
// and pixel encoding:
//   - "" or "none": disabled (nil source)
//   - "terrarium" / "aws": public AWS Open Data Terrarium tiles
//   - "ntcloud": NTCloud /v1/geo/dem/{z}/{x}/{y}.png (falling back to Terrarium on unauthenticated default native runs)
//   - "auto": NTCloud /dem when configured/authenticated (or in browsers), with Terrarium fallback
//   - {z}/{x}/{y} URL template, WMTS URL, OGC API - Tiles URL, or local/remote .pmtiles archive
func OpenDEMSource(spec, encodingFlag, geoBaseURL string) (tile.Source, tile.DEMEncoding, func(), error) {
	nop := func() {}
	explicitEnc := strings.TrimSpace(encodingFlag) != ""
	enc, err := tile.ParseDEMEncoding(encodingFlag)
	if err != nil {
		return nil, tile.DEMTerrarium, nop, err
	}

	spec = strings.TrimSpace(spec)
	lower := strings.ToLower(spec)
	withBundled := func(remote tile.Source) (tile.Source, func()) {
		b, err := BundledTerrain()
		if err != nil {
			return remote, nop
		}
		if remote == nil {
			return b, func() { _ = b.Close() }
		}
		return tile.FirstOf(b, remote), func() { _ = b.Close() }
	}

	switch lower {
	case "", "none":
		return nil, enc, nop, nil
	case "bundled":
		b, err := BundledTerrain()
		if err != nil {
			return nil, enc, nop, err
		}
		return b, tile.DEMTerrarium, func() { _ = b.Close() }, nil
	case "terrarium", "aws":
		p := tile.Terrarium()
		p.UserAgent = demorun.UserAgent
		src, cleanup := withBundled(p)
		return src, enc, cleanup, nil
	case "ntcloud", "auto":
		base := strings.TrimSpace(geoBaseURL)
		if base == "" {
			base = city.NTCloudBaseURL
		}
		trimmed := strings.TrimRight(base, "/")
		token := demorun.GeoTokenFor(base)
		nt := tile.Provider{
			Name:        "ntcloud-dem",
			URL:         trimmed + "/dem/{z}/{x}/{y}.png",
			Attribution: "Terrain data via NTCloud (Mapzen, USGS 3DEP, SRTM)",
			TileSize:    256,
			MaxZoom:     15,
			Token:       token,
			UserAgent:   demorun.UserAgent,
		}
		aws := tile.Terrarium()
		aws.UserAgent = demorun.UserAgent
		if runtime.GOOS != "js" && trimmed == city.NTCloudBaseURL && token == "" {
			src, cleanup := withBundled(aws)
			return src, enc, cleanup, nil
		}
		if lower == "ntcloud" && trimmed != city.NTCloudBaseURL {
			return nt, enc, nop, nil
		}
		src, cleanup := withBundled(tile.FirstOf(nt, aws))
		return src, enc, cleanup, nil
	}

	if !explicitEnc && (strings.Contains(lower, "terrain-rgb") || strings.Contains(lower, "mapbox")) {
		enc = tile.DEMMapbox
	}

	if strings.Contains(spec, "{z}") && strings.Contains(spec, "{x}") && strings.Contains(spec, "{y}") {
		return tile.Provider{
			Name:      "custom-dem",
			URL:       spec,
			TileSize:  256,
			MaxZoom:   15,
			Token:     demorun.GeoTokenFor(spec),
			UserAgent: demorun.UserAgent,
		}, enc, nop, nil
	}

	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if u, err := url.Parse(spec); err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".pmtiles") {
			a, err := pmtiles.OpenURL(spec, nil, demorun.UserAgent, pmtiles.Options{})
			if err != nil {
				return nil, enc, nop, err
			}
			return a, enc, func() { _ = a.Close() }, nil
		}
		token := demorun.GeoTokenFor(spec)
		if strings.Contains(lower, "wmts") || strings.Contains(lower, "{tilematrix}") {
			direct := tile.WMTS{Name: "wmts-dem", URL: spec, Token: token, UserAgent: demorun.UserAgent}
			if strings.Contains(lower, "{tilematrix}") && direct.Valid() {
				return direct, enc, nop, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			src, err := tile.OpenWMTS(ctx, spec, tile.WMTSOptions{Token: token, UserAgent: demorun.UserAgent})
			return src, enc, nop, err
		}
		directOGC := tile.OGCTiles{Name: "ogc-dem", URL: spec, Token: token, UserAgent: demorun.UserAgent}
		if directOGC.Valid() {
			return directOGC, enc, nop, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		src, err := tile.OpenOGCTiles(ctx, spec, tile.OGCTilesOptions{Token: token, UserAgent: demorun.UserAgent})
		return src, enc, nop, err
	}

	a, err := pmtiles.Open(spec, pmtiles.Options{})
	if err != nil {
		return nil, enc, nop, err
	}
	return a, enc, func() { _ = a.Close() }, nil
}

// BuildTerrainScene loads DEM tiles covering baseScene's ground apron and
// rebuilds d with an N×N terrain heightfield and grounded buildings.
func BuildTerrainScene(ctx context.Context, d city.Dataset, baseScene city.Scene, src tile.Source, enc tile.DEMEncoding, loader *tile.Loader, terrainGrid int) (city.Scene, error) {
	b := SceneGroundBounds(baseScene, d.Bounds)
	// Pad by ~55 m so bilinear terrain samples at apron corners have neighbor texels.
	const padDeg = 0.0005
	south := max(-85.0, b.South-padDeg)
	north := min(85.0, b.North+padDeg)
	west := max(-180.0, b.West-padDeg)
	east := min(180.0, b.East+padDeg)

	demGrid, err := tile.LoadDEM(ctx, south, west, north, east, tile.DEMOptions{
		Source:   src,
		Loader:   loader,
		Encoding: enc,
	})
	if err != nil {
		return city.Scene{}, err
	}
	return city.BuildWithOptions(d, city.DefaultHeightPolicy(), city.BuildOptions{
		Elevation: func(c city.Coordinate) (float64, bool) {
			return demGrid.Sample(c.Lat, c.Lon)
		},
		TerrainGrid: terrainGrid,
	})
}
