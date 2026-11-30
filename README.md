# ntmaps — Terminal OpenStreetMap widget for Bubble Tea

<p>
    <a href="https://github.com/NimbleTerminal/ntmaps/tags"><img src="https://img.shields.io/github/tag/NimbleTerminal/ntmaps.svg" alt="Latest Release"></a>
    <a href="https://pkg.go.dev/nimbleterminal.dev/ntmaps"><img src="https://pkg.go.dev/badge/nimbleterminal.dev/ntmaps.svg" alt="GoDoc"></a>
    <a href="https://github.com/NimbleTerminal/ntmaps/blob/main/CODE_OF_CONDUCT.md"><img src="https://img.shields.io/badge/Contributor%20Covenant-2.1-4baaaa.svg"  alt="Code Of Conduct"></a>
</p>

`ntmaps` is a [Bubble Tea](https://github.com/charmbracelet/bubbletea) widget that renders maps in the terminal. It starts offline: no tile source, no geocoder, and no look-ahead fetching. Applications explicitly choose local archives or online services. It fetches and composes XYZ tiles itself and renders them with [`ntpicture`](https://nimbleterminal.dev/ntpicture) — half-block glyphs anywhere, full-resolution Kitty graphics on terminals that support them (Kitty, Ghostty, WezTerm).

[Open the map explorer](https://nimbleterminal.github.io/ntmaps/?demo=explorer) ·
[Minimal 2D example](examples/mapview/main.go) ·
[Explorer sample app](examples/explorer/main.go)

## Quickstart

```sh
go get nimbleterminal.dev/ntmaps@latest
```

```go
package main

import (
    "fmt"
    "os"

    tea "charm.land/bubbletea/v2"
    "nimbleterminal.dev/ntmaps"
)

type model struct{ mv ntmaps.Model }

func (m model) Init() tea.Cmd { return m.mv.Init() }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
    if k, ok := msg.(tea.KeyMsg); ok && (k.String() == "q" || k.String() == "ctrl+c") {
        return m, tea.Sequence(m.mv.Dispose(), tea.Quit)
    }
    if sz, ok := msg.(tea.WindowSizeMsg); ok {
        return m, m.mv.SetSize(sz.Width, sz.Height)
    }
    var cmd tea.Cmd
    m.mv, cmd = m.mv.Update(msg)
    return m, cmd
}

func (m model) View() tea.View { return m.mv.View() }

func main() {
    mv := ntmaps.New(0, 0) // Offline background; add markers/paths or choose a source.
    defer mv.Close()
    mv.SetLatLng(40.6892, -74.0445, 13) // Statue of Liberty
    if _, err := tea.NewProgram(model{mv: mv}).Run(); err != nil {
        fmt.Println(err); os.Exit(1)
    }
}
```

Pan with arrows or `hjkl`, zoom with `+`/`-`. The widget owns those bindings — no parent wiring needed. Mouse works too once the host enables reporting (`tea.MouseModeCellMotion` in its View): drag to pan, wheel to zoom around the cursor. The widget reads mouse events in its own cell coordinates, so a host that draws the map away from the terminal origin translates them with `ntmaps.OffsetMouse(msg, x, y)` before forwarding, and can keep routing motion to the map with `Dragging()` after the pointer leaves it.

## Demo

The sample app lives at [`examples/explorer`](./examples/explorer/main.go), with a places list, tile-style cycling, and 2D/3D switching. The minimal widget host is [`examples/mapview`](./examples/mapview/main.go).

```sh
task build-ex-explorer
./bin/ntmaps-explorer
```

Arrows move two columns horizontally or one row vertically. The native
explorer animates them with a critically damped
[Harmonica](https://github.com/charmbracelet/harmonica) spring
(`ntmaps.Config{SmoothPan: true}`), targeting 60 updates per second; actual
display rate depends on the terminal and transport. Repeated arrows preserve
velocity and move the target; zooming or selecting a location cancels the
previous trajectory. Frames compose from the tile cache. `Config.Prefetch`
defaults to zero (disabled); positive values opt into up to four tile widths
of look-ahead for providers that permit it. Leave it disabled for OSMF servers. Kitty presentations run
one at a time: input that arrives mid-frame is queued and the latest image is
shown when the frame has been sent.

For a compatible local Kitty/Ghostty terminal, try shared-memory transport:

```sh
go -C examples run ./explorer -medium shm
```

The demo starts in Kitty rendering when the terminal supports it; press `g` to toggle. The default `-medium direct` also works
over SSH. Call `mv.Close()` after your Bubble Tea program exits to release
pending shared-memory images.

## Static images

`ntmaps.Render` composes one map image with no terminal involved, for scripts, documentation, and tests:

```go
img, err := ntmaps.Render(ctx, ntmaps.RenderOptions{
    Source: tile.CartoLight(),
    Lat: 40.7415, Lng: -73.989, Zoom: 15,
    Width: 1024, Height: 512,
    Markers: []ntmaps.Marker{{Lat: 40.7415, Lng: -73.989}},
    UserAgent: "my-report/1.0 (+https://example.com)",
})
```

It fetches every tile the view needs through the same cache the widget uses, keeps the placeholder where a tile fails, and returns an error only when nothing at all could be shown. `NoAttribution` drops the credit strip for callers that credit the source elsewhere.

## Markers and paths

`SetMarkers` places pins (red, 16 px by default) and `SetPaths` draws polylines (blue, 3 px by default) such as a GPX track or a route; both take geographic coordinates and are drawn into the map image at full resolution, with anti-aliased edges. A path crossing the antimeridian takes the short way around. Call `Init` or any other render trigger after changing them.

`SetBounds(ntmaps.Bounds{South, West, North, East})` frames a box at the highest zoom that fits the cell rectangle with a one-cell margin, and `FitContent()` does the same for whatever markers and paths are set, so a loaded track is shown whole with no zoom guessing. `ContentBounds()` returns that box. `RenderOptions.Bounds` frames a static image the same way.

The `geodata` package reads the files people keep of such things, GeoJSON and GPX, into markers and paths:

```go
d, err := geodata.Read(f, geodata.Limits{})   // nimbleterminal.dev/ntmaps/geodata
mv.SetMarkers(d.Markers())
mv.SetPaths(d.Paths())
mv.FitContent()
```

GeoJSON points become markers, lines become paths, and polygon rings become thinner outlines; GPX waypoints become markers, and routes and track segments become paths. `d.Features` keeps each feature's name and parts, `d.Bounds` the box around them. `Limits` bound the bytes read, positions and features (64 MiB, a million and 100,000 by default), with nesting capped at 64; a file over one fails with `geodata.ErrLimit`. Nothing is fetched. Try it with `./bin/ntmaps-mapview -geodata walk.gpx`.

## Tile styles

`Config.Source` selects the initial base map; `SetTileSource(...)` changes it later. Both a nil source and a provider with an empty URL draw the placeholder without fetching. `RenderOptions.Source` has the same offline default. The `nimbleterminal.dev/ntmaps/tile` package ships keyless built-ins: `tile.OpenStreetMap()`, `tile.Wikimedia()`, `tile.OpenTopoMap()`, `tile.CartoLight()`, `tile.CartoDark()`, and `tile.ArcGISWorldImagery()`. Each comes with the upstream provider's terms-of-use and attribution requirements — read them before shipping a public app. The attribution strip drawn along the bottom of the map and the text row under it both follow the current source.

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

`Name` keys the tile and render caches, so give distinct sources distinct names. A provider with an empty `URL`, or a nil source, renders only the placeholder color and fetches nothing, which is handy in tests. Anything else that can produce a tile image, such as an MBTiles or PMTiles file or an in-memory generator, implements `tile.Source` directly; a source that can also hand over encoded bytes (`tile.DataSource`) gets the disk cache too. The arrow keys zoom between 1 and the source's `MaxZoom`.

OGC Web Map Tile Service (WMTS 1.0.0) and OGC API - Tiles 1.0 raster endpoints using Web Mercator (`EPSG:3857` / `GoogleMapsCompatible` / `WebMercatorQuad`) are supported directly or from their capabilities documents:

```go
ortho, err := tile.OpenWMTS(ctx, "https://geo.nimbleterminal.com/v1/geo/wmts/1.0.0/WMTSCapabilities.xml", tile.WMTSOptions{
    Layer: "stamford_ortho",
    Token: token, // optional HTTPS Bearer authentication
})
mv.SetTileSource(tile.FirstOf(ortho, tile.OpenStreetMap()))
```

`tile.WMTS` handles RESTful resource templates (`{TileMatrix}`, `{TileRow}`, `{TileCol}`, custom dimensions) and KVP `GetTile` endpoints, non-numeric matrix identifiers (such as `EPSG:3857:14`), and `TileMatrixSetLimits` so requests outside a local orthoimagery extent immediately fall through in `tile.FirstOf` without network traffic. `tile.OGCTiles`, `tile.ParseOGCTileSet`, and `tile.OpenOGCTiles` do the same for OGC API - Tiles `TileSet` and `TileSets` JSON documents. Both implement `tile.MetadataSource` for disk caching and `ETag` revalidation, sanitize remote attribution text, and enforce HTTPS and same-origin rules when `Token` is set (`tile.Provider.Token` applies the same HTTPS Bearer rule to XYZ endpoints).

For 3D terrain elevation, `tile.LoadDEM` stitches and bilinearly samples raster DEM tiles (`tile.DEMTerrarium` from `tile.Terrarium()` or NTCloud `/v1/geo/dem/{z}/{x}/{y}.png`, and `tile.DEMMapbox` Terrain-RGB archives) into an immutable `tile.DEMGrid` ready for `city.BuildOptions{Elevation: ...}`.

Offline, a [PMTiles](https://github.com/protomaps/PMTiles) archive is a source too, from a local file or a server that honors range requests:

```go
src, err := pmtiles.Open("city.pmtiles", pmtiles.Options{})   // nimbleterminal.dev/ntmaps/tile/pmtiles
mv.SetTileSource(src)
```

For vector data, `pmtiles.OpenRaw`, `OpenRawURL`, and `NewRaw` return a
`RawArchive`. `ReadTileRaw(ctx, tile.ID{Z: z, X: x, Y: y})` returns decompressed
tile bytes, while `DecodeMVT` / `RawArchive.ReadMVT` decode Mapbox Vector Tile
2.1 (`.mvt`/`.pbf`) layers, typed properties, and geometries using only the Go
standard library (`EncodeMVT` and `pmtiles.Write` with `TileType: pmtiles.TypeMVT`
write vector tiles and archives for fixtures and tools). `RawArchive.ExtractCity`
translates Protomaps Basemaps, OpenMapTiles, Shortbread, and OSM-tagged MVT
buildings (including courtyard holes and building parts) and roads directly into
a `city.Dataset` without Overpass or raster tiles (`cityview3d -vector-pmtiles`).
`Header().TileType` identifies MVT versus raster, and `Metadata()` exposes the
archive JSON (including `vector_layers` when present). The raw reader shares the
archive size limits and directory cache. It does not implement `tile.Source` (no
2D rasterizer is bundled), and the raster `Open` APIs continue to reject MVT
archives. Remote reads require HTTP 206 and reject other statuses before reading
their response bodies.

Raster archives with uncompressed or gzip directories and PNG, JPEG or WebP tiles are supported (not AVIF), at the size of their tiles (the header does not say; `Options.TileSize` overrides); the attribution comes from the archive metadata. Try it with `./bin/ntmaps-mapview -pmtiles city.pmtiles`. `tile.FirstOf(archive, tile.OpenStreetMap())` puts an archive in front of an online provider, which is how the explorer serves its bundled Flatiron tiles offline. `pmtiles.Write` builds an archive, and [`ntmaps-pyramid`](#baking-an-offline-tile-pyramid) bakes one from any source with a provenance file. OSMF tile servers prohibit archive building and prefetching.

Archive reads default to 16 MiB for each directory/metadata document and 8 MiB
for each tile, both stored and decompressed. `pmtiles.Options.MaxDirectoryBytes`
and `MaxTileBytes` can raise these limits for trusted archives; exceeding them
returns `pmtiles.ErrTooLarge`. Decoded leaf caching is capped at 32 MiB of entries
and 64 directories. Tile images over 4096 pixels on either side are rejected
before pixel decoding. Archive attribution is displayed as bounded printable text.


`SetOverlays(...)` draws transparent layers over the base, bottom to top: `tile.OpenSeaMap()` for seamarks, `tile.OpenRailwayMap()` for railways, or any source serving transparent tiles. An overlay is skipped beyond its `MaxZoom`, its credit joins the attribution, and tiles of another size are scaled into the base grid. Base and overlay tiles are fetched together, so progressive painting and the prefetch ring cover both. `RenderOptions.Overlays` does the same for static images. Press `o` in the explorer to toggle seamarks.

The library retains `ntmaps/<version> (+https://github.com/NimbleTerminal/ntmaps)`
as a fallback User-Agent for your own servers. OSMF servers block library-default
agents: apps using them must set `Config.UserAgent` / `RenderOptions.UserAgent`
to their own name and contact URL. Set the geocoder's User-Agent separately.
Browsers supply their own User-Agent; preserve their HTTP Referer. Read the
[OSMF tile policy](https://operations.osmfoundation.org/policies/tiles/): prefetch
features, bulk/offline downloads, and headless bots panning/zooming are prohibited.

`SetLocation` uses `Config.Geocoder`. Nil means no geocoder: its command returns
`MapCoordinates{Err: ...}` saying no geocoder is configured. An explicitly supplied
`&geocode.Nominatim{Endpoint: ..., UserAgent: ...}` can use your own server, or
implement `geocode.Geocoder` for another service. Choosing public Nominatim is an
application decision subject to its
[usage policy](https://operations.osmfoundation.org/policies/nominatim/): at most
one request per second **across all users of an application**, user-triggered
searches only (no autocomplete or systematic queries), and a service that can be
switched without a software update. Nominatim's built-in pacing is per instance;
it cannot enforce the aggregate limit across separate processes or users.

`&geocode.NTCloud{}` selects the normalized NTCloud service at
`https://geo.nimbleterminal.com/v1/geo/search`. It implements `Geocoder` without
local pacing and also exposes `Reverse(ctx, lat, lng)`. Set `Endpoint` to a full
search URL, `ReverseEndpoint` for a custom reverse route, `Token` for optional
Bearer authentication over HTTPS, or `Client` for HTTP configuration.
Requests reject redirects to another origin. Authenticated reverse requests must
use the configured search origin. Empty results return
`geocode.ErrNotFound`; malformed coordinates and oversized responses fail.

The interactive examples and browser demos select OSM raster tiles, with
prefetch disabled. Browser builds and authenticated native runs use NTCloud for
geocoding and live neighborhood downloads; native runs targeting the default
service root without `NTCLOUD_TOKEN` fall back automatically to public Nominatim
and OpenStreetMap's `0.6/map.json` neighborhood endpoint. `-geo-url` or
`NTMAPS_GEO_URL` sets the service root (ending in `/v1/geo`); the default is
`https://geo.nimbleterminal.com/v1/geo`. For geocoding only,
`NTMAPS_GEOCODER_URL` overrides the full search URL, with `GLOSS_GEOCODER` as a
fallback. Native examples read an optional `NTCLOUD_TOKEN`; browser builds do
not load tokens from the environment. Native examples send that token only to
`https://geo.nimbleterminal.com` by default. To authenticate to a custom service,
also set `NTMAPS_GEO_TOKEN_ORIGIN=https://your-host[:port]`; a URL override alone
never authorizes credential forwarding. Library clients take explicit fields and
do not read these environment variables.

Search text, reverse coordinates, and neighborhood bounds are sent to the selected
service in URL query parameters and may reach its upstream provider. Avoid private
or confidential input unless you control the service and its retention policy.
Operators must enforce upstream budgets and applicable provider usage policies;
the adapter does not guarantee server-side pacing or caching.

Native tiles use memory and persistent disk caches; browser tiles use memory
and the browser HTTP cache. Explorer also ships bundled Flatiron tiles and
caches its 3D neighborhoods. Geocoding caching is handled by the selected
service; no performance or cache-hit guarantee is assumed.

## Baking an offline tile pyramid

`tile/pyramid` and the `ntmaps-pyramid` command bake a PMTiles archive for offline use from any `tile.DataSource`, with a provenance file that a later `check` verifies without a network.

**You are responsible for the terms of the service you point this at.** Many public tile servers forbid bulk downloads. The defaults are gentle (two requests at a time, two a second, the ntmaps user agent), but gentle is not the same as permitted. The tool carries the attribution and terms text you give it into its outputs; it does not read or judge them.

```sh
go install -tags nodynamic nimbleterminal.dev/ntmaps/cmd/ntmaps-pyramid@latest
ntmaps-pyramid plan  job.json                 # tile count per zoom and a size estimate; fetches nothing
ntmaps-pyramid bake  -o out job.json          # archive, overview and provenance file
ntmaps-pyramid check out/city.provenance.json # offline: hashes, and every planned tile present
```

A job is JSON; unknown members are errors and relative paths are relative to the file:

```json
{
  "plan": {
    "name": "city",
    "focus": {"lat": 0.0, "lon": 0.0, "min_zoom": 9, "max_zoom": 17, "span": 4},
    "boxes": [{"south": -1, "west": -1, "north": 1, "east": 1, "min_zoom": 0, "max_zoom": 6}]
  },
  "source": {"name": "ortho", "kind": "wmts", "url": "https://example.test/WMTSCapabilities.xml",
             "layer": "ortho", "date": "2024", "attribution": "…", "terms": "…"},
  "fallbacks": [],
  "missing": "overzoom",
  "encode": {"format": "jpeg", "quality": 85},
  "overview": {"width": 2048, "height": 1024},
  "fetch": {"concurrency": 2, "rate": 2, "retries": 4}
}
```

- **Plan.** A `focus` keeps a `span` by `span` block of tiles (default 4) around one point at every zoom, so each level covers half the width of the one above: all that a camera falling toward the point sees. `boxes` keep plain areas at zoom ranges; west greater than east crosses the date line. A plan is limited to `max_tiles` (default 100,000, at most 250,000), because the archive is assembled in memory.
- **No silent substitution.** Only sources listed under `fallbacks` are ever tried in place of the source, and the provenance file names every tile each one supplied.
- **Tiles no source has.** A service stops at some zoom, or does not cover some place, and says so (not found). What then is yours to declare with `"missing"`: `"error"` (the default) fails the bake; `"overzoom"` makes the tile by enlarging the nearest shallower tile a declared source does have, up to six levels above, so the pixels are that source's own; `"skip"` leaves it out of the archive. Either way the provenance file lists every such tile, and `check` verifies the archive against that list. A source that fails to answer (a server error, a timeout) is never treated as missing: after its retries the bake fails.
- **Resumable.** Tiles are fetched through the [disk tile cache](#disk-tile-cache) (`-cache`), with retries and backoff; a second run asks the server only for what is missing.
- **Deterministic.** The same job over the same source bytes gives byte-identical files, with one Go toolchain (the JPEG and PNG encoders are Go's). The provenance file has no timestamp for that reason; a source's `date` is where you say when its data is from.
- **Encoding.** Without `encode`, tiles are stored as the source sent them and must all be one format. With it they become JPEG, PNG or WebP; a tile already in that format is kept byte for byte unless `"always": true`. The provenance file names the encoder. WebP is written by libwebp through `github.com/gen2brain/webp` (no cgo), which a program opts into by importing `nimbleterminal.dev/ntmaps/tile/pyramid/webp`; `ntmaps-pyramid` does. That library carries its own libwebp but prefers a shared one when the machine has it, and versions differ in the bytes they write, so build with `-tags nodynamic` for WebP that is identical everywhere (`task build` does).
- **Overview.** A whole-Earth picture in plain latitude and longitude for a globe. Sources that hold the polar caps (`raster`, `vector`) draw them; for tile services the row at the Web Mercator limit, about 85 degrees, is repeated to the pole.

Source kinds:

| `kind` | What it reads |
| --- | --- |
| `xyz` | `url` template with `{z}`, `{x}`, `{y}`; or with `{bbox}`, the tile's box in Web Mercator meters, for a service that draws any box on request, such as a WMS `GetMap` (`CRS=EPSG:3857&BBOX={bbox}&WIDTH=256&HEIGHT=256`) or an ArcGIS `export` |
| `wmts` | `url` of a capabilities document, or a tile template with `{TileMatrix}`, `{TileRow}`, `{TileCol}`; `layer`, `style`, `tile_matrix_set`, `format`, `dimensions` |
| `ogc-tiles` | `url` of an OGC API tileset |
| `pmtiles` | `url`: a file path or an address |
| `raster` | `pictures`: large pictures on disk in plain latitude and longitude (`tile/rasterfile`) |
| `vector` | `style_file`: GeoJSON drawn with a style (`tile/vectordraw`) |
| `latlon` | a latitude and longitude tile grid resampled to Web Mercator (`tile/latlongrid`): `url` with `{z}` level, `{x}` column, `{y}` row, and `grid` |

`tile.WMTS` and `tile.OGCTiles` serve Web Mercator grids only: a matrix set in EPSG:3857 or EPSG:900913, or named GoogleMapsCompatible or WebMercatorQuad, with square power-of-two matrices. Anything else is `tile.ErrUnsupportedCRS`. For a service that publishes only a latitude and longitude grid (EPSG:4326, CRS:84), describe the grid to `latlon`: `"grid": {"span": 180, "max_level": 12}` is the OGC WorldCRS84Quad grid, and NASA GIBS uses `"span": 288`.

**Pictures on disk** (`tile/rasterfile`). One picture of the whole Earth, a picture with `south`/`west`/`north`/`east`, or several that tile together without overlapping; PNG, JPEG or TIFF. Tiles are averaged where the picture is shrunk and interpolated where it is enlarged, and wrap at the date line. Go decodes a whole picture into memory, so that is the cost: while in use a picture takes its decoded size (4 bytes a pixel for most PNG and TIFF, about 1.5 for a typical JPEG) plus 0.42 bytes a pixel, so roughly 0.5 GB for a 21,600 by 10,800 JPEG and 2 GB for a 21,600 by 21,600 PNG. Only `keep` pictures (default 1) are held like that at once, however many the source has; each picture that has been read also keeps 0.08 bytes a pixel of reduced copies, from which tiles that shrink it sixteen times or more are drawn. A picture over 2^30 pixels is refused. Decoding is the slow part, so raise `keep` if memory allows.

**Styled vectors** (`tile/vectordraw`). A style is plain data with no expressions:

```json
{
  "background": "#0b1d2e",
  "layers": [
    {"file": "land.geojson", "fill": "#24402b"},
    {"file": "coast.geojson", "stroke": "#9fb8c8", "width": 1},
    {"file": "places.geojson",
     "filter": {"attribute": "POP_MAX", "min": 100000},
     "point": {"color": "#ffe9a8", "radius": 1,
               "scale": {"attribute": "POP_MAX", "type": "sqrt", "domain": [100000, 20000000],
                         "radius": [0.6, 4], "brightness": [0.4, 1]}}}
## Georeferencing a 3D capture

A 3D capture (a scan, a photogrammetry model) arrives in its own arbitrary frame and scale. `georef` fits the similarity transform that places it in a local east, north, up frame on the Earth, from three or more points known in both, and writes it as a small file other programs read without importing ntmaps.

```sh
go install nimbleterminal.dev/ntmaps/cmd/ntmaps-georef@latest
ntmaps-georef -pairs points.txt -origin lat,lon,height -o capture.georef.json
```

`points.txt` has one control point a line: `x y z` in the capture's frame, then the same point's latitude, longitude and height in meters above the WGS84 ellipsoid (spaces, tabs or commas; `#` starts a comment). The command prints each point's residual and the overall RMS; `-max-rms` refuses a fit worse than a threshold. Fewer than three points, or points all in one line, are an error (`georef.ErrDegenerate`). A mirrored capture cannot be fitted by a rotation and shows as large residuals.

```json
{
  "version": 1,
  "origin": { "lat": 0.0, "lon": 0.0, "height": 0.0 },
  "frame": "enu",
  "scale": 1.0,
  "rotation": [0, 0, 0, 1],
  "translation": [0, 0, 0],
  "source": "control-points",
  "residual_rms_m": 0.0,
  "control_points": [
    { "local": [0, 0, 0], "geodetic": [0.0, 0.0, 0.0], "residual_m": 0.0 }
  ]
}
```

Layers draw in order. `fill` colors polygons, `stroke` and `width` (pixels) draw lines and polygon outlines, `point` draws discs. A `filter` keeps features whose attribute `equals` a value or lies between `min` and `max`. A `scale` places a numeric attribute in its `domain` on a `linear`, `sqrt` or `log` scale to pick a radius, a brightness (opacity, 0 to 1), or both. `min_zoom` and `max_zoom` limit a layer. Shapes are antialiased by exact area coverage, simplified to a quarter pixel at each zoom, and drawn identically by every tile they touch, so tiles join without a seam, including across the date line. Files are read through `geodata.ReadGeoJSON` and its limits (64 MB, a million positions, 100,000 features by default).
## Baking a district of buildings

`city.BuildDistrict` and the `ntmaps-district` command turn building footprints into one glb of flat-roofed blocks for a fly-over: a few square kilometers, on the order of ten thousand buildings, merged into one mesh per grid square so a renderer can cull them.

```sh
go install nimbleterminal.dev/ntmaps/cmd/ntmaps-district@latest
ntmaps-district -footprints buildings.geojson \
    -bounds south,west,north,east -origin lat,lon,height \
    -height-attr ROOF -height-unit ft -ground-attr GROUND -ground-unit ft \
    -geoid-offset -32.6 -vertical-datum NAVD88 \
    -max-triangles 400000 -attribution "…" -o district.glb
```

- **Footprints.** `city.ReadFootprints` reads GeoJSON polygons one feature at a time and keeps those touching the bounds, so a citywide file far over `city.MaxSourceBytes` is fine. You name the attributes holding the roof height above ground and the ground elevation, and their units (`m`, `ft`, `ftUS`); nothing in the code knows a publisher's schema. Without `-footprints`, buildings come from OpenStreetMap data (`-osm file`, or `-overpass` to fetch the bounds), through `city.DatasetFootprints`.
- **Frame.** Positions are meters east, north and up from the origin you give as latitude, longitude and height above the WGS84 ellipsoid: `city.ENU{Origin}.Project` of each point, so the ground curves away from the plane with distance (0.5 m at 2.5 km). In the glb, glTF's x is east, y is up and z is south.
- **Datums.** Every height in the output is ellipsoidal. Source elevations are usually above a geoid, so `-geoid-offset` (or `DistrictOptions.Geoid`, a function of place) is the geoid's height above the ellipsoid there and is added to them: about -32 m in New York, +45 m in Paris.
- **Budget.** Over `-max-triangles`, outlines are simplified by up to 4 m and then the buildings of least volume are dropped. The report says how far it went, and lists footprints that could not be built.
- **Outputs.** The glb has a node and mesh per grid square (`-cell`, default 500 m), vertex colors, no textures, the attribution in `asset.copyright`, and a per-vertex `_RISE` attribute that is 0 at a building's base and 1 at its roof. `<name>.district.json` beside it records the origin, the frame and how it maps onto glTF's axes, the source's vertical datum, the offset applied, the attribution, the cells and the report; the same record is the glb scene's `extras`. Both files are deterministic.

The glb and 3D Tiles writers the city viewer uses (`WriteGLB`, `EncodeGLB`, `Bake3DTiles`, `Write3DTiles`) now live in `city/bake`, where any program can import them. `city.BuildOptions` already takes `MaxBuildings`, `MaxRoads` and `MaxTriangles` for scenes larger than the neighborhood defaults.
`origin` is WGS84 with ellipsoidal height in meters. A capture point `p` maps to meters east, north and up of it as `scale * rotate(rotation, p) + translation`, where `rotation` is a unit quaternion in x, y, z, w order; a control point's `geodetic` is latitude, longitude, ellipsoidal height. Use the same origin as a district glb's sidecar to put a capture in that district's frame. In Go: `georef.Solve`, `Transform.Apply`, `Transform.Geodetic`, `georef.Read` and `Transform.Write`.

## Render modes

| Mode | What it does | Where it works |
|---|---|---|
| `ntmaps.RenderGlyph` (default) | Half-block ANSI from ntpicture | Any modern terminal |
| `ntmaps.RenderKitty` | Full-resolution image via Kitty graphics protocol | Kitty, Ghostty, WezTerm |

`mv.SetRenderMode(mode)` returns a `tea.Cmd` that re-renders at the new mode. Toggling away from Kitty automatically deletes the uploaded image so no ghost stays in the terminal.

To start in Kitty whenever it is available, set `ntmaps.Config{PreferKitty: true}`. The model begins in Glyph and switches once the terminal's Kitty-support probe succeeds; it never overrides a mode chosen with `SetRenderMode`.

The WASM browser demo requests Kitty shared-memory transport through booba v0.10.5 and starts in Kitty rendering; press `g` to switch to glyphs. Native demos default to direct transmission, including over SSH. Other consumers can opt in with `ntmaps.Config{KittyMedium: ntmaps.KittyMediumSharedMemory}` when their terminal or browser bridge supports it. Shared-memory allocation or bridge failures fall back to direct transmission.

Serve the browser demos over `https` or from `localhost`. On a plain `http` origin that is not localhost, Safari 26 and later runs the page in its Enhanced Security content process with the JIT disabled, so the WebAssembly runs interpreted, roughly twenty times slower: every tile arrival blocks the page for most of a second and resizing crawls. The same insecure origin also hides WebGPU, since `navigator.gpu` exists only in secure contexts. `task serve-wasm-site` serves `http://localhost:8000/ntmaps/`, which is fine on the same machine; to test from a tablet or another computer put the site behind TLS (for example `tailscale serve`, `cloudflared`, or a certificate the device trusts) rather than opening the LAN address directly.

## Bubble Tea version

Targets Bubble Tea **v2** (`charm.land/bubbletea/v2`). No v1 backport.

## Routing messages across multiple picture owners

`ntmaps.IsMapUpdate(msg)` recognizes map results, Picture's asynchronous preparation,
presentation and retirement messages, and terminal discovery/geometry events.
Forward these even when the map is unfocused, and execute every returned command.
Picture messages are filtered internally by picture/session identity; broadcast them
to every picture owner on that terminal. `IsMapOwnMsg` covers only map inputs and
render/animation results; route those to the map that produced or expects them.

```go
if ntmaps.IsMapUpdate(msg) {
    var cmd tea.Cmd
    m.mv, cmd = m.mv.Update(msg)
    return m, tea.Batch(cmd, m.otherPicture.Update(msg))
}
```

A host may instead forward all messages to each Picture and route navigation keys
only to the focused component. ntpicture v0.1.1 has private completion message
types; `IsMapUpdate` includes its message namespace so filtering cannot drop them.

## Sharing a terminal and cleaning up

```go
session := ntpicture.NewTerminalSession(ntpicture.TerminalOptions{})
mv := ntmaps.NewWithConfig(ntmaps.Config{
    Session: session,
    NextImageID: ntpicture.NextImageID,
    PreferKitty: true,
    KittyMedium: ntmaps.KittyMediumSharedMemory,
})
```

Pass the same `Session` and image ID allocator to every picture owner in the host.
`Config.Session` defaults to a map-owned session; `Config.NextImageID` defaults to
`ntpicture.NextImageID`. A supplied session remains owned by the host. Repeated
initialization shares discovery without issuing duplicate probes. Glyph mode is
the default; `PreferKitty` switches once the shared session reports support, unless
the application explicitly selected a mode.

On removal or quit, run `mv.Dispose()` while the terminal event loop is alive,
then call `mv.Close()` to release remaining resources. For example, return
`tea.Sequence(mv.Dispose(), tea.Quit)` and defer `mv.Close()` in the application.
For a main-screen exit retaining the last frame, include `mv.View().Content` in
the host's final view with `AltScreen = false`, and run
`tea.Sequence(mv.Keep(), tea.Quit)` instead. `Close()` after `Keep()` preserves the
frame. All three lifecycle methods tolerate repeat calls; the host closes its
shared session after closing its picture owners.

Both glyph and Kitty presentations are asynchronous. Execute returned commands
and keep forwarding messages until completion; reading `View` immediately after
a setter may still show the previous frame. Map composition/cache hits remain
synchronous when tiles are cached. Presentation coalesces to the newest pending
image while allowing the current frame to finish.

## Examples and sample application

| Program | Purpose |
| --- | --- |
| `mapview` | Minimal 2D map widget host: arrows/drag to pan, +/-/wheel to zoom, marker, glyph/Kitty toggle; `-pmtiles` serves a local archive, `-wmts` and `-ogc-tiles` serve OGC raster endpoints, `-geodata` shows a GeoJSON or GPX file, and `-snapshot out.png` renders headlessly |
| `explorer` | Places browser: six base styles (`s`, including USGS WMTS imagery), seamarks overlay (`o`), routes with `F` to frame them, `G` to geocode a name, mouse drag and wheel, bundled offline Flatiron tiles, bundled Flatiron and Stamford 3D neighborhoods, and switchable 2D / 3D buildings |
| `cityview3d` | Standalone 3D OSM neighborhood viewer and headless `.obj` / `.glb` / OGC 3D Tiles 1.1 baker (`-export`, `-export-glb`, `-export-3dtiles`) |
| `tiles3dview` | Standalone OGC 3D Tiles 1.1 viewer (`tileset.json`, `-tileset-id`, implicit subtrees, `.glb`/`.gltf`/`.b3dm` meshes, and Gaussian splats) on `nt3d/widget` in WGS84 ENU meters, with draped street/satellite/WMTS basemaps, 3D DEM terrain, and a bundled multi-LOD Stamford sample |
| `mapview3d` | Flat textured-map rendering and performance fixture |

The small 2D example keeps application concerns out of the embedding code:

```sh
task build-ex-mapview
./bin/ntmaps-mapview -lat 40.7415 -lon -73.989 -zoom 16
```

### Map explorer

The richer places/list UI lives in `examples/explorer`. It starts at Flatiron,
Manhattan; the Flatiron, downtown Stamford, and Heidelberg Castle & Altstadt 3D
neighborhoods (plus zoom-14 Terrarium DEM tiles for all three) are bundled and
work without network access.

```sh
task build-ex-explorer
./bin/ntmaps-explorer
```

Press **`v` to switch 2D/3D**, `j`/`k` or Shift-Up/Down to choose a place, and `/`
to filter the list. Filtering owns keyboard input until accepted or canceled.
Arrows pan in 2D and orbit/tilt in 3D. In 3D, the active map/satellite/WMTS style
is draped onto the neighborhood ground plane (offline at zoom 18 for Flatiron);
WASD moves, E/F rises/lowers, `+`/`-` zooms, `S` cycles ground style, `m` toggles
the ground drape, `T` toggles 3D DEM terrain heightfields (`-dem`), `p` toggles
architectural vs. height-provenance building colors,
`0` resets the camera, and `t` switches GPU/software. In 2D, `s`
changes map/satellite style, `f` cycles fit, and `[`/`]` changes optical zoom.
`g` toggles glyph/Kitty output in either view; `?` expands the help.

Mouse controls work inside the active map pane: drag to pan in 2D, drag to
orbit in 3D, Shift-drag to pan the 3D camera, and scroll to zoom. Click or scroll
in the places list to select a place. Borders/status rows do not receive map
zoom gestures, and releasing outside the pane ends the drag. The app enables
terminal mouse reporting in both native and browser sessions.

City arrow keys look left/right/up/down while keeping the camera eye fixed.
Mouse drag orbits the current focus; Shift-drag translates the camera.

Switching preserves the geographic center. Returning from 3D moves the 2D map
to the city camera's ground target. Moving within an already loaded neighborhood
reuses the city geometry. Selecting a different place loads a small neighborhood
around that point; obsolete requests are canceled and stale results are ignored.
The app shows loading/error feedback instead of displaying the previous city's
buildings under a new place name. It does not stream new areas during flight.

Neighborhood scenes use a bounded in-memory cache. Native runs additionally
cache source data under the OS user-cache directory at
`ntmaps/neighborhoods-v1`: up to eight files / 32 MiB, expiring after seven
days. Use `-cache-dir PATH` to choose a directory, or `-cache-dir ''` to disable
disk storage. The browser uses memory only. Uppercase **`R` explicitly refreshes**
the current 3D neighborhood; `-offline` allows only cached/bundled data. The bundled
sample is seeded in memory even without a cache directory; normal LRU eviction
still applies as other neighborhoods are loaded.

3D data loads use OpenStreetMap's read API with bounded area/response size and a
deadline. Raw geographic data, mesh generation, rendering, and app caching remain
separate internal pieces; no new public library API is introduced.

## Flat textured-map fixture

The `mapview3d` example displays `ntmaps.Image()` on an unlit ntcharts3d
surface. It is a flat map in 3D, without terrain elevation. Camera movement
reuses the texture; panning or changing map zoom updates it.

```sh
go -C examples run ./mapview3d -medium shm
```

Use arrows to tilt and rotate, WASD to pan the map, `[` / `]` for map zoom,
and `+` / `-` for camera zoom. Mouse drag orbits and the wheel zooms only the
camera; horizontal scrolling is ignored. `n` / `p` select places, `0` resets the camera,
`r` toggles rotation, `o` switches projection, and `g` toggles glyph/Kitty output.
Press `t` to switch between software and GPU rendering without restarting. The
status line shows the active renderer and, if it falls back, the requested mode
and any rendering error. Switching renderers preserves the map and camera.

Software rendering is the default. Add `-renderer gpu` to request WebGPU:
`go -C examples run ./mapview3d -renderer gpu`. Native GPU backends are included
without an extra build tag. ntcharts3d falls back to software if GPU rendering fails.
The `webgpu` tag enables opt-in GPU tests and benchmarks; run
`task bench-mapview3d-gpu` to measure GPU snapshots (the benchmark rejects fallback).
Use `-medium direct` (the default) over SSH. Build a native binary with
`task build-ex-mapview3d`.

## Experimental city viewer

`cityview3d` explores actual building footprints and heights. It starts with a
bundled OpenStreetMap sample around Flatiron in Manhattan, so no network request
is needed. It requests GPU rendering by default, with software fallback.

```sh
task build-ex-cityview3d
./bin/ntmaps-cityview3d
```

Arrows orbit/tilt the camera; WASD moves the camera target along the ground,
E/F raises/lowers it, `+`/`-` zooms, `0` resets, and `t` switches GPU/software.
`g` switches glyph/Kitty output. Only the loaded neighborhood is drawn; moving
farther does not fetch more data. Flight has no collision detection.

Buildings default to cohesive architectural facade tones (honoring OSM
`building:colour` and `building:material` tags) with vertical ground-contact
ambient occlusion and base plinth outlines; press **`p`** to toggle diagnostic
height-provenance colors (orange recorded height, blue floor estimate, gray 9 m
default). `multipolygon` courtyard relations (`outer`/`inner` rings),
`type=building` part groups, and OpenStreetMap Simple 3D Buildings roofs
(`pyramidal`, `gabled`, `skillion`, `hipped` / `half-hipped`, `mansard`,
`dome` / `onion`, and `gambrel` via `roof:shape`, `roof:height`, `roof:levels`,
`roof:direction`, and `roof:orientation`) are extruded in 3D; when raster ground
draping is hidden (`m`) or exported via `-export`, streets, plazas, sidewalks,
and crosswalks render as width-scaled, terrain-draped 3D ribbons; open/incomplete
ways and invalid footprints are omitted and counted in the HUD.

Load a local OSM Map API/Overpass JSON file with `-file path.json`, extract 3D
buildings and roads directly from a local or HTTP-Range Protomaps/OpenMapTiles
vector archive with `-vector-pmtiles path-or-url.pmtiles` (auto-centering on the
archive when `-lat`/`-lon` are omitted), or pass `-stamford` for downtown
Stamford or `-heidelberg` for the bundled Heidelberg Castle & Altstadt hillside
and pitched-roof showcase. An optional top-level `bounds` object uses `south`,
`west`, `north`, `east` or OSM Map API `minlat`, `minlon`, `maxlat`, `maxlon`;
otherwise supply `-lat`, `-lon`, and `-radius` to describe its neighborhood.
Overpass geometry must be complete, not clipped. A single live neighborhood
fetch is explicit:

```sh
./bin/ntmaps-cityview3d -heidelberg -ground satellite -medium shm
./bin/ntmaps-cityview3d -vector-pmtiles region.pmtiles -lat 40.7415 -lon -73.989 -radius 200
./bin/ntmaps-cityview3d -osm -lat 40.7415 -lon -73.989 -radius 200
./bin/ntmaps-cityview3d -ground satellite -medium shm
./bin/ntmaps-cityview3d -stamford -dem terrarium -medium shm \
  -wmts https://cteco.uconn.edu/ctraster/rest/services/images/Ortho_2023_tiled/ImageServer/WMTS/1.0.0/WMTSCapabilities.xml
./bin/ntmaps-cityview3d -snapshot /tmp/city.png
./bin/ntmaps-cityview3d -export /tmp/city.obj
./bin/ntmaps-cityview3d -heidelberg -export-glb /tmp/heidelberg.glb
./bin/ntmaps-cityview3d -heidelberg -export-3dtiles /tmp/heidelberg-3dtiles
```

The public [`city`](city/README.md) package uses only the standard library and
provides projection, building meshes and footprints, street semantics, spatial
queries, Overpass downloads, and offline JSON compaction. The Tea pane and chart adapter are shared
by this development viewer and the explorer in `examples/internal/cityview`. The
standalone viewer remains native; the explorer is included in the browser site. The bundled data's source and
attribution are recorded in [examples/cityview3d/DATA.md](examples/cityview3d/DATA.md).

![Bundled Flatiron neighborhood rendered with WebGPU](examples/cityview3d/preview.png)

## Experimental 3D Tiles viewer

`tiles3dview` streams OGC 3D Tiles 1.1 tilesets (`tileset.json`, external and implicit subtrees, `.glb`, `.gltf`, legacy `.b3dm` `RTC_CENTER`, and `KHR_gaussian_splatting` / `.spz` splats) into an `nt3d/widget` scene through `nt3d/tiles3d`, `nt3d/tiles3d/scene`, and `nt3d/geo.ENU` float64 origins (`Scene.SetNodeOrigin` and `Camera.Origin`). Without `-tileset` or `-tileset-id`, it starts offline with a bundled multi-LOD downtown Stamford, Connecticut tileset whose coarse root refines via `REPLACE` into four quadrant leaf tiles:

```sh
task build-ex-tiles3dview
./bin/ntmaps-tiles3dview
./bin/ntmaps-tiles3dview -ground satellite -dem terrarium -medium shm
./bin/ntmaps-tiles3dview -wmts https://cteco.uconn.edu/ctraster/rest/services/images/Ortho_2023_tiled/ImageServer/WMTS/1.0.0/WMTSCapabilities.xml -dem bundled -medium shm
./bin/ntmaps-tiles3dview -tileset /path/or/https-url/tileset.json
./bin/ntmaps-tiles3dview -tileset /tmp/heidelberg-3dtiles -ground satellite -dem bundled -medium shm
./bin/ntmaps-tiles3dview -tileset-id stamford -geo-url http://localhost:8080/v1/geo
./bin/ntmaps-tiles3dview -snapshot /tmp/stamford-3dtiles.png
```

Arrows or mouse drag orbit, `WASD` and `E`/`F` fly in ENU meters, `+`/`-` zoom, `[` and `]` halve or double the screen-space error threshold (`-sse`, default 16) to inspect LOD refinement live, `m` toggles the georeferenced ENU ground mesh (`-ground`, `-pmtiles`, `-wmts`, `-ogc-tiles`), `S` cycles basemap styles (`OSM`, `Light`, `Dark`, `Topo`, `Satellite`, `USGS WMTS`), `T` toggles 3D DEM terrain (`-dem`), `t` cycles `WebGPU` / `Software` / `Wireframe`, `g` toggles glyph/Kitty output, and `-export-sample DIR` writes the bundled Stamford tileset tree to disk.

Live WMTS and OGC API - Tiles imagery can also be opened or snapshotted directly with `mapview`:

```sh
./bin/ntmaps-mapview -lat 41.0465 -lon -73.5418 -zoom 17 \
  -wmts https://cteco.uconn.edu/ctraster/rest/services/images/Ortho_2023_tiled/ImageServer/WMTS/1.0.0/WMTSCapabilities.xml
```

## Known caveats

- **WASM dependencies.** `wasm.work` selects Bubble Tea and clipboard forks with browser support. Native builds use upstream versions. The WASM task and CI select this workspace automatically; manual builds need `task build-wasm` (or select that workspace with `go -C examples build`).
- **Progressive tile rendering.** A render paints the tiles already in memory, fetches the rest, and repaints as they land (batched to about ten repaints per second), keeping the Loading badge up until the last tile arrives. Panning across tiles seen before composes synchronously with no fetch and no badge. Tiles live in a per-Loader memory LRU (`Config.TileCacheCap`, default 256 tiles) and, natively, a bounded disk cache under the user cache directory (`Config.TileCacheDir`, `Config.DisableDiskCache`); pass one `Config.Loader` to several models to share both. A newer render cancels the fetches of the one it supersedes, except for tiles both need. Downloads share one concurrency limit, so a background prefetch never starves the render on screen. Composited viewports are kept in a small per-Model LRU keyed on `(lat, lng, zoom, cols, rows, provider, oversample, markers)` — revisiting a state hits the cache synchronously. Default cap is 16 entries; tune via `ntmaps.NewWithConfig(Config{RenderCacheCap: N})` (`-1` disables this LRU). Spring-animation frames bypass it. Hosts that snapshot the first frame should wait until no render is in flight, since it may show placeholder tiles.
- **Server-side supersample (`Config.Oversample`).** Raises the source-image pixel density without changing visible geographic coverage — `Oversample: N` (powers of 2) renders the same area at `N×` per-cell resolution and `+log2(N)` OSM tile zoom, so Kitty terminals can downscale a sharper source. `1` (default) keeps current behavior; `2` is a noticeable boost; `4` is hi-DPI quality at ~16× the tile fetches. Capped so the effective tile zoom never exceeds the provider's `MaxZoom`. Glyph mode pays the cost without visible benefit.
- **Client-side optical zoom (`Config.OpticalZoom` / `mv.SetOpticalZoom(n)`).** Magnifies the *cached* source image by cropping the center `1/2^n` of each axis and letting the renderer scale it back up to the cell rectangle. No network, no tile-render goroutine — switching is instant. Pixelated at high N (it's digital zoom in spirit even though we call it optical), but useful for going past the OSM tile-zoom ceiling or just inspecting fine detail without re-fetching. Composes with `Oversample`: e.g. `Oversample: 2` + `OpticalZoom: 1` is a 2× zoomed view rendered from a 2× supersampled source.
- **Aspect-ratio guardrail (`Config.MaxAspectRatio` / `Config.LetterboxColor`).** Maps display correctly at any cell-rect AR — every pixel sits at its true geographic location — but at extreme ARs (a 100×5 status bar, say) viewers find the result disorienting because their mental model of "a map" is roughly square. `MaxAspectRatio: 3.0` lets the cell rect's AR range up to 3:1 in either direction; beyond that, the map portion is rendered at the boundary AR centered in the cell rect, with the rest filled by `LetterboxColor` (default opaque black; `color.Transparent` shows the terminal background through the bars). The letterbox is composed into the source image *before* picture renders, so Glyph and Kitty show identical letterbox geometry — toggling render modes doesn't change layout. Default `0` keeps the current "fill the cell rect at any AR" behavior; opt in when your layout might land in extreme territory.
- **Geocoding is opt-in.** Supply `Config.Geocoder`; no service is contacted by default.

## License

Many thanks to the **OpenStreetMap Foundation** ([donate](https://supporting.openstreetmap.org/donate/)).

[MIT License](./LICENSE.txt) — Copyright (c) 2026 [Neomantra Corp](https://www.neomantra.com).

----
Made with :heart: and :fire: by the team behind [Nimble.Markets](https://nimble.markets).

## Development and browser demos

Both Go modules pin ntpicture v0.2.0, including capability-gated frame updates.
Native and browser builds use released modules; no sibling checkout is required.
The examples use ntcharts3d v0.4.0 for continuous camera frame presentation,
with wgpu v0.34.5 and naga v0.20.4 for the working Metal backend.

In Kitty mode, ntmaps retains a canvas twice the viewport width and height when
the surrounding tiles are already cached. Nearby pans and optical zooms reuse
the composed canvas while uploading fresh cropped pixels for terminal compatibility.
This does not fetch additional tiles unless prefetching was already enabled.
Retained canvases are capped at 16 Mi pixels;
missing tiles, letterboxed views, and views spanning the world use the ordinary
renderer. Attribution stays in the fixed terminal row; `Image()` retains
viewport-sized pixels with embedded attribution for exports.

The root module contains the map widget. `examples/go.mod` owns ntcharts3d
v0.4.0 (with nt3d v0.14.0) and [booba](https://nimbleterminal.dev/booba) v0.13.0; library users do not inherit the demo or GPU
dependencies. ntcharts3d uses published nt3d and the same pinned ntpicture release. The root
module path is `nimbleterminal.dev/ntmaps`, hosted at
[github.com/NimbleTerminal/ntmaps](https://github.com/NimbleTerminal/ntmaps).

Run `task test` for both modules, `task build` for native binaries, and
`task ci` for race tests, vet, dependency checks, native builds, and browser
smoke tests. Build the browser site with `task build-wasm-site`, then serve it
with `task serve-wasm-site`. The landing page offers the explorer, OGC 3D Tiles 1.1 viewer, minimal 2D map, and flat-map fixture, with action
buttons, renderer selection, and restart. Generated assets are ignored.
GitHub Pages deploys only after the same CI checks pass.

Fuzz targets (`FuzzXxx` functions in `fuzz_test.go` files) cover what arrives
from outside: PMTiles archives and directories, GeoJSON and GPX files, the OSM
JSON behind the city viewer, HTTP cache headers, and the bounds, centers and
path geometry a program or geocoder hands the widget. `go test` runs their seed
corpora. `task fuzz-smoke` runs every target briefly the way the NimbleTerminal
fuzzing fleet at [fuzz.nimbleterminal.com](https://fuzz.nimbleterminal.com)
does, one process on one CPU; `task fuzz TARGET=FuzzArchive FUZZTIME=5m` works
one target harder. A failing input lands under `testdata/fuzz/`; commit it with
the fix so it stays a regression test.

After changing dependencies, run `task go-tidy` and `task notices`. Browser
builds use `wasm.work`; native tasks explicitly disable workspaces.

See [migration notes](MIGRATION.md) for the compatibility adapter, the upstream
glyph-cache regression, and suggested platform guide corrections.

For reproducible 3D CPU benchmarks, run `task bench-mapview3d`. See the
[performance baseline](examples/mapview3d/PERFORMANCE.md) for timings, allocation
profiles, and measurement limits.

### Disk tile cache

The built loader uses a dedicated cache directory (`Config.TileCacheDir`), with a
500 MiB byte cap including metadata. `Config.TileCacheDiskCap` sets the cap;
zero selects the default and a negative value permits unlimited storage.
`Config.DisableDiskCache` disables all disk access. With a custom loader, use
`tile.Options{Dir: ..., DiskCap: ..., DefaultTTL: ...}`; an empty `Dir` disables disk storage.

HTTP tiles honor private-cache `Cache-Control: max-age`, `Expires`, `Date`, and
`Age`; `s-maxage` is ignored. Without explicit freshness, tiles are fresh for
seven days (`Config.TileCacheDefaultTTL` / `tile.Options.DefaultTTL`; zero means
the default, negative means always revalidate). Stale entries send `ETag` and
`Last-Modified` validators. A 304 refreshes metadata; a 200 replaces the tile.
Network failures and 5xx responses serve the stale tile without extending its
freshness or rewriting it. `no-store` prevents storage and removes an existing
disk entry; `no-cache` stores but revalidates on every use. Memory entries also
expire according to these rules.

Each cache file contains a version marker, a bounded JSON metadata line (at most
16 KiB), and at most 8 MiB of encoded image data. The entire file is replaced by
an atomic rename, so readers cannot see mismatched metadata and pixels. Provider
names are SHA-256 directory keys, including empty or path-like names. Existing
unversioned cache files are not reused but count toward eviction. Use a directory
dedicated to tiles: pruning may remove files anywhere within that directory.

Disk reads update file modification time for least-recently-used eviction.
The loader builds a size index once, reconciles after writing 5% of capacity,
and rescans under pressure before pruning in batches toward 90% of capacity.
Several processes can share the directory; totals are approximate and may
briefly exceed the cap while writers overlap. Temporary atomic-write files are
excluded from accounting.

Existing `tile.DataSource` implementations continue to work with default
freshness. Implement `tile.MetadataSource` to supply cache headers and accept
conditional validators. Local sources can implement `tile.DiskCachePolicy`
with `DiskCacheable() bool` returning false; PMTiles archives do this already.
`tile.FirstOf` preserves each constituent source's disk policy and metadata.
