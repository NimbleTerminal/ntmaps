---
title: "Tile sources"
weight: 40
---

# Tile sources

`Config.Source` selects the first base map and `SetTileSource(...)` changes it later. A nil source, or a provider with an empty URL, draws the placeholder and fetches nothing, which is handy in tests. `RenderOptions.Source` has the same offline default.

> **Read the terms before shipping.** Each source below comes with its provider's terms of use and attribution requirements. The credit strip along the bottom of the map and the text row under it follow the current source.

## Built-in sources

The `nimbleterminal.dev/ntmaps/tile` package has these:

| Base maps | Overlays | Elevation |
| --- | --- | --- |
| `tile.OpenStreetMap()` | `tile.OpenSeaMap()` | `tile.Terrarium()` |
| `tile.OpenTopoMap()` | `tile.OpenRailwayMap()` | |
| `tile.ArcGISWorldImagery()` | | |
| `tile.CartoLight(apiKey)`, needs a key | | |
| `tile.CartoDark(apiKey)`, needs a key | | |
| `tile.Wikimedia()`, for Wikimedia and affiliated sites only | | |

### CARTO's light and dark styles

CARTO's raster tiles have needed an API key since September 2026. [Get one from CARTO](https://carto.com/basemaps/apikey), which also gives the limits and terms of its free use, and pass it in:

```go
key := os.Getenv("CARTO_API_KEY")
mv.SetTileSource(tile.CartoLight(key))
```

Asked without a key, CARTO still answers with success, but every tile is blank and stamped "API KEY REQUIRED". ntmaps does not fetch those: with an empty key every fetch returns `tile.ErrKeyRequired`, and the map shows that message. CARTO stamps tiles for a wrong key too, and ntmaps cannot tell those from a map, so look at the picture once after setting a key.

## Any XYZ server

Any XYZ tile server is a `tile.Provider`, including keyed services:

```go
mv.SetTileSource(tile.Provider{
    Name:        "thunderforest-outdoors",
    URL:         "https://{s}.tile.thunderforest.com/outdoors/{z}/{x}/{y}.png?apikey=" + key,
    Shards:      []string{"a", "b", "c"},
    Attribution: "Maps (c) Thunderforest; Data (c) OSM and contributors, ODbL",
    MaxZoom:     22,
})
```

`Name` keys the tile and render caches, so give distinct sources distinct names. `Token` sends an HTTPS Bearer token.

## OGC services

OGC Web Map Tile Service (WMTS 1.0.0) and OGC API - Tiles 1.0 raster endpoints are opened directly or from their capabilities documents:

```go
ortho, err := tile.OpenWMTS(ctx, "https://example.com/wmts/1.0.0/WMTSCapabilities.xml", tile.WMTSOptions{
    Layer: "ortho",
    Token: token, // optional HTTPS Bearer authentication
})
mv.SetTileSource(tile.FirstOf(ortho, tile.OpenStreetMap()))
```

- **WMTS.** `tile.WMTS` handles RESTful templates (`{TileMatrix}`, `{TileRow}`, `{TileCol}`, custom dimensions), KVP `GetTile` endpoints and non-numeric matrix identifiers such as `EPSG:3857:14`.
- **OGC API - Tiles.** `tile.OGCTiles`, `tile.ParseOGCTileSet` and `tile.OpenOGCTiles` read `TileSet` and `TileSets` documents.
- **Limits.** Both honor `TileMatrixSetLimits`, so a request outside a local imagery extent falls through in `tile.FirstOf` with no network traffic.
- **Web Mercator only.** A matrix set must be in EPSG:3857 or EPSG:900913, or be named GoogleMapsCompatible or WebMercatorQuad, with square power-of-two matrices. Anything else is `tile.ErrUnsupportedCRS`. A service that publishes only a latitude and longitude grid can still be [baked into an archive](../../reference/pyramid-jobs/#source-kinds).
- **Safety.** Both sanitize remote attribution text, and enforce HTTPS and same-origin rules when `Token` is set.

## PMTiles archives

Offline, a [PMTiles](https://github.com/protomaps/PMTiles) archive is a source too, from a local file or a server that honors range requests:

```go
src, err := pmtiles.Open("city.pmtiles", pmtiles.Options{})   // nimbleterminal.dev/ntmaps/tile/pmtiles
mv.SetTileSource(src)
```

Raster archives with PNG, JPEG or WebP tiles are supported (not AVIF), with uncompressed or gzip directories. The attribution comes from the archive's metadata. `tile.FirstOf(archive, tile.OpenStreetMap())` puts an archive in front of an online provider.

```sh
./bin/ntmaps-mapview -pmtiles city.pmtiles
```

To make an archive, see [Bake an offline tile archive](../../howto/offline-archive/). `pmtiles.Write` builds one from Go.

| Limit | Default | Raise with |
| --- | --- | --- |
| Each directory or metadata document | 16 MiB | `pmtiles.Options.MaxDirectoryBytes` |
| Each tile, stored and decompressed | 8 MiB | `pmtiles.Options.MaxTileBytes` |
| Tile picture side | 4,096 pixels | fixed |

Exceeding one returns `pmtiles.ErrTooLarge`. Remote reads require HTTP 206.

### Vector archives

`pmtiles.OpenRaw`, `OpenRawURL` and `NewRaw` return a `RawArchive` for archives of Mapbox Vector Tiles:

- `ReadTileRaw(ctx, tile.ID{Z: z, X: x, Y: y})` returns decompressed tile bytes.
- `DecodeMVT` and `RawArchive.ReadMVT` decode Mapbox Vector Tile 2.1 layers, typed properties and geometries with the standard library alone. `EncodeMVT` writes them.
- `vectortiles.Extract`, in `nimbleterminal.dev/ntmaps/city/vectortiles`, takes a `RawArchive` and translates Protomaps Basemaps, OpenMapTiles, Shortbread and OSM-tagged buildings and roads into a `city.Dataset`.
- `Header().TileType` tells vector from raster, and `Metadata()` exposes the archive's JSON.

A `RawArchive` is not a `tile.Source`: no 2D drawing of vector tiles is included, and the raster `Open` functions reject vector archives.

## Your own source

Anything that can produce a tile picture implements `tile.Source`. A source that can also hand over encoded bytes (`tile.DataSource`) gets the [disk cache](../caching/) too, and `tile.MetadataSource` adds cache headers and revalidation.

## Overlays

`SetOverlays(...)` draws transparent layers over the base, bottom to top: `tile.OpenSeaMap()` for seamarks, `tile.OpenRailwayMap()` for railways, or any source serving transparent tiles.

- An overlay is skipped beyond its `MaxZoom`.
- Its credit joins the attribution.
- Tiles of another size are scaled into the base grid.
- Base and overlay tiles are fetched together.

`RenderOptions.Overlays` does the same for static images.

## Elevation

For 3D terrain, `tile.LoadDEM` stitches and samples raster elevation tiles (`tile.DEMTerrarium` from `tile.Terrarium()`, and `tile.DEMMapbox` Terrain-RGB archives) into a `tile.DEMGrid` ready for `city.BuildOptions{Elevation: ...}`.

## User agent and server policies

The library keeps `ntmaps/<version> (+https://github.com/NimbleTerminal/ntmaps)` as a fallback User-Agent for your own servers. OpenStreetMap Foundation servers block library-default agents, so a program using them must set `Config.UserAgent` or `RenderOptions.UserAgent` to its own name and contact URL. Browsers supply their own User-Agent.

Read the [OSMF tile policy](https://operations.osmfoundation.org/policies/tiles/). It prohibits look-ahead fetching, bulk and offline downloads, and headless programs that pan and zoom. For that reason `Config.Prefetch` defaults to zero; a positive value fetches up to four tile widths beyond the view, for providers that permit it.
