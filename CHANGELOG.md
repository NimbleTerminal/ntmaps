# `ntmaps` CHANGELOG

## v0.10.0 (2027-01-01)

CARTO's basemaps work again, with an API key. CARTO stopped serving its raster
tiles without one in September 2026, and answers such requests with blank
tiles stamped "API KEY REQUIRED".

### Upgrading from v0.9.0

- `tile.CartoLight` and `tile.CartoDark` take the key: `tile.CartoLight(key)`.
  Get one at <https://carto.com/basemaps/apikey>. With an empty key every fetch
  returns the new `tile.ErrKeyRequired`, which says where to get one.
- For a base map with no key, use `tile.OpenStreetMap()`, as the guide now does.

### Libraries

- The CARTO sources use CARTO's current host and attribution. They are now
  named `carto-positron` and `carto-dark-matter`, so stamped tiles in a disk
  cache are not shown again.
- The key stays out of fetch errors, which the map shows on screen, and is not
  sent to another host by a redirect.

### Examples

- The demos read the key from `CARTO_API_KEY`, and offer the light and dark
  styles only when it is set. `-ground light` and `-ground dark` say what is
  missing.

### Documentation

- The tile sources page says which built-in sources need a key, and that
  Wikimedia serves its own and affiliated sites only.

### Requirements and dependencies

- Releases are Git tags only. The notes are here, with no GitHub release to
  repeat them.
- The library requires Go 1.27, up from 1.26.8.
- ntpicture v0.4.0, Bubble Tea v2.4.2 and Lip Gloss v2.1.2. The examples also
  use nt3d v0.17.0, ntcharts3d v0.7.0 and Booba v0.16.1.

## v0.9.0 (2026-12-22)

World building tiles now credit exactly the sources of the buildings they
carry, and `city` exports its roof builder (`RoofMesh`, `ParseRoofShape`,
`ParseRoofDirection`) split from the walls below.

### Upgrading from v0.8.0

- Rebake `ntmaps-buildings` datasets into a new output directory. The bake
  version is now 6, and version 5 datasets are refused.
- Drop `-attribution` and give a `-credit` for each input other than
  Overture, such as roof colours and elevation.

### World buildings credit exactly their sources

- Each tile of an `ntmaps-buildings` dataset credits the sources of its
  buildings, and each `tileset.json` those of the whole dataset, instead
  of one credit naming every Overture source. Credits are parts separated
  by `; `. See [Credits](city/README.md#credits).
- A building whose sources are missing or not in the credit table stops
  the bake, so that no source goes uncredited.
- New `-credit` adds a credit part, such as `Roof colours: USDA NAIP`, after
  the building sources. Repeat it for more parts.
- `-attribution` has no default. It now overrides the scoped credits with
  one fixed credit for every tile, and is refused beside `-credit`.
- The report has a `credit` line with the dataset's credit.
- The credit text for Microsoft's and Qian Shi et al.'s buildings follows
  [Overture's attribution page](https://docs.overturemaps.org/attribution/).
- A dataset credit contains `; `. With ntcloud, let `ntcloud geo 3dtiles pack`
  take it from `tileset.json` rather than the `-tiles3d` spec, which splits
  on `;`.

### Libraries

- `city` adds `RoofMesh` and `ParseRoofShape` to build pitched and curved roof
  surfaces and their vertical gable or skillion end walls above `Height.Eaves`
  separately from the walls below (`round`, a barrel vault, remains
  `RoofFlat`).
- `city` adds `ParseRoofDirection` to parse 16-point compass names and degree
  azimuths (`roof:direction`) into degrees clockwise from north in `[0, 360)`.
- `city/worldtiles` adds `Sources`, `ParseSources`, `CreditRule`,
  `CheckCreditPart` and `CreditTableVersion`, `Building.Sources`,
  `BakeOptions.Credit`, `CellReport.Sources`, `OverviewOptions.Credit` and
  `CellSources`, and `Manifest.Credit` with `ManifestCredit`.
  `Manifest.Attribution` is now omitted from the JSON when empty.

### Dependencies

- The library uses `ntpicture` v0.3.2 and Bubble Tea v2.4.1 (still requiring
  Go 1.26.8). The examples use `nt3d` v0.16.2, `ntpicture` v0.3.2 and `wgpu`
  v0.35.15.

## v0.8.0 (2026-12-16)

Click a building to see what it is. World building datasets now carry the
name, use, height and sources of their buildings, and stay in view from
street level out to the whole country.

### Upgrading from v0.7.0

- Rebake `ntmaps-buildings` datasets into a new output directory. The bake
  version is now 5, and version 4 datasets are refused.
- For building names, run `scripts/overture-extract.sh` again into a new
  directory. Older extracts still bake, without names.

### World buildings

- `ntmaps-buildings` writes a row for every building into each tile with a
  mesh: Overture ID, name, class, height, and where the height and outline
  come from. Any 3D Tiles reader that supports `EXT_mesh_features` and
  `EXT_structural_metadata` can look them up. A dataset of the continental
  United States grew about 12%, compressed. See
  [Building features](city/README.md#building-features).
- The overview now goes up to the root of the tileset. Levels 0 to 3 were
  empty, so buildings vanished from a few thousand kilometers away.
- `scripts/overture-extract.sh` also writes `name`, `outline_source` and
  `height_source`.
- The default credit now names every source in Overture's buildings theme. It
  adds Google Open Buildings, Qian Shi et al., Spain's IGN, the USGS 3D
  Elevation Program and the City of Vancouver, which v0.7.0 covered only by a
  link to Overture's attribution page. Existing datasets keep the credit they
  were baked with.

### Viewer

- Click a building in `tiles3dview` to see its details under the picture.
  Zoom in first: distant buildings are splats, which cannot be picked.

### Libraries

- `city/bake` adds `EncodeTileFeatures` and `EncodeQuantizedTileFeatures` for
  meshes whose vertices belong to features. `DistrictCell.Footprint` says
  which footprint each vertex of a district is of.
- `tile.OGCTiles` and `tile.WMTS` no longer accept a URL template whose tile
  placeholders are in the fragment (after `#`), which is never sent: every
  tile was the same request. Such a link is passed over for one that works.

### Releases and dependencies

- Pushing a version tag now publishes a GitHub Release from this file.
- The examples use `nt3d` v0.16.1, `ntcharts3d` v0.6.1, `booba` v0.15.0
  (with `ntwebterm` v0.6.3) and Bubble Tea v2.4.1. Browser demos start more
  reliably and track the mouse with less work. The library's own
  requirements are unchanged.

## v0.7.0 (2026-12-15)

Build an offline map from a tile service, a large image, or GeoJSON. Turn
building footprints into a single 3D model or stream a city as 3D Tiles.
The new [guide](https://nimbleterminal.github.io/ntmaps/docs/) covers the
widget, the four command-line tools, and the job and style file formats.

### Upgrading from v0.6.3

- The library and commands still require Go 1.26.8. Use Go 1.27 or later
  for the examples and WebAssembly builds. The examples now use published
  versions of `ntcharts3d`, `nt3d`, and `wgpu`. Browser builds use upstream
  Bubble Tea and keep the clipboard fork in `wasm.work`.
- If you used `internal/tools/pmtiles-fetch`, switch to
  [`ntmaps-pyramid`](docs/hugo/content/howto/offline-archive.md). Run
  `plan` to review tile counts before downloading, `bake` to write the
  archive, and `check` to verify it offline.
- If you tried the development builds, re-export older neighborhood
  3D Tiles so they line up with terrain. Exports now add the EGM96 geoid
  height to the scene's mean-sea-level datum. For `ntmaps-buildings`,
  rebake datasets older than **bake version 4** into a new output directory.

### Offline maps and tile sources

- `ntmaps-pyramid` and `tile/pyramid` can follow a point across zoom levels,
  cover bounding boxes at selected zooms, or combine both. Bakes resume
  through the disk cache. A provenance file records source credits, fallback
  use, missing tiles, and output checksums. Missing tiles fail the bake by
  default. Choose `overzoom` to enlarge a parent tile or `skip` to leave a gap.
- Bake [large raster images](docs/hugo/content/howto/picture-to-tiles.md)
  with `tile/rasterfile` or [styled GeoJSON](docs/hugo/content/howto/vector-data.md)
  with `tile/vectordraw`. Styles can filter by feature properties and scale
  symbols by numeric values. Set `geodata.Limits.Attributes` to retain scalar
  GeoJSON properties in your own code.
- Write JPEG, PNG, or WebP tiles and an optional whole-Earth overview.
  PNG output uses a palette for images with up to 256 colors. WebP quality
  100 is lossless. Build `ntmaps-pyramid` with `-tags nodynamic` to use the
  bundled WebP encoder consistently across machines, as `task build` does.
- Read Web Mercator raster tiles from WMTS and OGC API - Tiles. Use
  `tile/latlongrid` for geographic grids and `{bbox}` in provider URLs
  for WMS and ArcGIS services that take Web Mercator bounds.
  `Loader.FetchData` and `Loader.CachedData` expose encoded tile bytes.
- `tile/pmtiles` reads and writes Mapbox Vector Tiles. Open local or
  HTTP-range archives with `OpenRaw` or `OpenRawURL`, then use
  `vectortiles.Extract` in `city/vectortiles` to build a neighborhood from
  Protomaps Basemaps, OpenMapTiles, Shortbread, or OSM-tagged features.

### Buildings, terrain, and 3D exports

- The public [`city` package](city/README.md) decodes OpenStreetMap data
  and builds scenes in a local WGS84 east-north-up frame. It handles
  building parts, courtyard holes, pitched and curved roofs, and streets
  draped over terrain. `tile.LoadDEM` samples elevations from raster tiles.
- [`ntmaps-district`](docs/hugo/content/howto/district.md) turns GeoJSON
  or OpenStreetMap footprints into one GLB and a sidecar describing its
  coordinate frame. Set a triangle budget and inspect the report to see
  which outlines were simplified and which buildings were dropped. Outlines
  of more than 512 points are simplified to fit. An OpenStreetMap building
  mapped as an outline with parts becomes one block.
- [`ntmaps-buildings`](docs/hugo/content/howto/world-buildings.md) and
  `city/worldtiles` bake Overture Maps extracts into a resumable 3D Tiles 1.1
  dataset. Gaussian splats show the skyline from a distance. Buildings
  switch to quantized meshes as you approach. Optional NAIP roof samples
  color both representations. Updating a roof sidecar rebakes affected cells,
  and so does an extract file that was missing when a cell was baked with
  `-allow-missing`. `-bounds` ends at its east and north edges.
- The default `single` layout keeps meshes and splats in the same tile.
  For CesiumJS, use `-layout split` and load the mesh and splat tilesets
  separately with the same screen-space error. They can briefly show gaps
  while loading independently. See the [CesiumJS compatibility notes](city/README.md#cesiumjs)
  for the splat attribute conventions. Use a new directory to change layouts.
- `-tileset-only` rebuilds the overview and indexes from saved cells. If a
  forced attribution change fails partway through, the baker stops before
  rebuilding those files with mixed credits. Fix the input and repeat the
  same command with `-force` and `-attribution` before publishing.
- [`ntmaps-georef`](docs/hugo/content/howto/georeference.md) fits a 3D
  capture to surveyed coordinates using at least three noncollinear control
  point pairs. It reports the error at each point and writes the fitted
  transform as versioned JSON.
- Use `city/bake` to export GLB and 3D Tiles from Go. In `cityview3d`,
  load a vector archive with `-vector-pmtiles` and export OBJ, GLB, or
  3D Tiles with `-export`, `-export-glb`, or `-export-3dtiles`.

### Viewers and examples

- [`tiles3dview`](https://nimbleterminal.github.io/ntmaps/?demo=tiles3dview)
  opens an offline Stamford scene, local tilesets, or remote 3D Tiles.
  Use `-focus lat,lon` for world datasets, `-snapshot` for a headless PNG,
  and `-trace` to inspect fetching and rendering. Camera motion eases
  between frames. Tune loading and drawing with `-workers` and `-splat-budget`.
- [`globeview`](https://nimbleterminal.github.io/ntmaps/?demo=globeview)
  follows daylight around the Earth and shows city lights after dark.
  Bake your own surface and lights with the [Earth recipes](recipes/earth/)
  and load them with `-surface` and `-lights`.
- Explore Stamford and Heidelberg offline in `explorer` and `cityview3d`.
  Terrain, imagery, building materials, and roof shapes are visible in 3D.
  Horizontal drags now turn the scene with the pointer.
- `geocode.NTCloud` supports search and reverse geocoding.
  `city.NewNTCloudClient` fetches neighborhoods. Bearer tokens require
  HTTPS and same-origin redirects. See the [geocoding guide](docs/hugo/content/guide/geocoding.md)
  for native example defaults and custom token origins.

### Fixes and dependencies

- Raster PMTiles and XYZ sources decode WebP. Raster archives infer tile
  size from the first tile when `Options.TileSize` is zero, fixing overlap
  in 512-pixel archives. WMTS and OGC cache keys distinguish styles,
  matrix sets, and dimensions.
- GPX parsing ignores misplaced track segments and routes inside extensions
  so point counts and bounds match the returned geometry. The GPX and
  GeoJSON readers clamp coordinates that fall up to 0.0001° beyond the
  valid latitude or longitude range to the nearest limit.
- `tile.Cover` handles nonfinite centers and excessive zooms without a panic.
  Nominatim rejects invalid coordinates. New Go fuzz targets cover archives,
  geographic data, tile sources, and rendering. Run them with `task fuzz-smoke`.
- Update Bubble Tea to v2.3.0, `ntpicture` to v0.3.1, `ntcharts3d` to v0.5.0,
  `nt3d` to v0.15.0, `ntcanvas` to v0.3.1, `ntgpuimage` to v0.7.0, Booba to
  v0.14.0, and `wgpu` to v0.35.9. The library module now requires
  `github.com/gen2brain/webp` for WebP tiles. Refresh third-party notices.

## v0.6.3 (2026-11-04)

- Restore the working Metal backend with wgpu v0.34.5 and naga v0.20.4.
  Use the ntcharts3d v0.3.6 scheduling fix so continuous camera motion presents
  completed frames while coalescing the next pose, avoiding drag starvation.
- Migrate Booba imports and the asset tool to `nimbleterminal.dev/booba`
  v0.12.1. Generate and validate the browser runtime under `ntwebterm/`.
- Update ntpicture to v0.1.5, nt3d to v0.8.1, ntcanvas to v0.1.4, and
  ntcharts3d to v0.3.6. Refresh checksums and dependency license notices.

## v0.6.2 (2026-10-31)

- Honor HTTP tile freshness, validators, no-store, and no-cache in disk and
  memory caches; serve stale disk tiles on network errors or server failures.
  Add optional MetadataSource without breaking existing DataSource implementations.
- Bound disk storage to 500 MiB by default with batched LRU pruning and shared
  directory reconciliation. Add TileCacheDiskCap and TileCacheDefaultTTL config
  fields (DiskCap and DefaultTTL on tile.Options); default freshness is seven days.
- Atomically store bounded metadata with tile bytes, hash provider directory
  names, and bound disk reads. PMTiles avoids duplicate disk storage; FirstOf
  preserves each source's cache behavior.

## v0.6.1 (2026-10-30)

- Correct city look controls: arrow keys look in the indicated direction while
  keeping the camera eye fixed, including at elevation limits. Mouse dragging
  continues to orbit the current focus.
- Route mouse input in the standalone 3D map only to the visible chart, so
  orbiting and camera zoom no longer also pan or zoom the hidden map texture.
  Ignore horizontal wheel events in both standalone 3D viewers.
- Update ntpicture to v0.1.4. Cached map canvases still avoid recomposition,
  but panning and optical zoom now upload fresh cropped pixels for terminal
  compatibility instead of relying on virtual-placement source rectangles.
- Update nt3d to v0.8.0, ntcharts3d to v0.3.4, ntgpuimage to v0.6.0,
  ntcanvas to v0.1.3, go-booba to v0.10.7, naga to v0.20.4, and terminfo
  to v1.3.0. Refresh checksums and dependency license notices.
- Pin the examples to ntmaps v0.6.1 while retaining the local replacement
  for development against the current checkout.

## v0.6.0 (2026-10-28)

- Reuse a bounded canvas of cached map tiles for Kitty panning and optical zoom,
  sending crop placement updates instead of uploading each frame. Preserve
  progressive loading, presentation coalescing, and viewport-sized exports.
- Use ntpicture’s capability-gated frame updates in the city viewer: terminals
  without frame-edit support receive full image replacements during orbit.
- Pin ntpicture v0.1.2 and remove the temporary local replacements.
- Update nt3d to v0.7.0, ntcharts3d to v0.3.3, ntgpuimage to v0.5.0,
  ntcanvas to v0.1.2, go-booba to v0.10.5, and Bubble Tea to v2.1.1.
  Refresh Ultraviolet and the browser Bubble Tea fork.

## v0.5.1 (2026-10-23)

- `tile/pmtiles` bounds what an archive can make it read: a directory or the
  metadata at most `Options.MaxDirectoryBytes` (16 MiB), a tile at most
  `Options.MaxTileBytes` (8 MiB), stored or decompressed (`ErrTooLarge`);
  offsets past the addressable range are refused, a directory's entry count
  must fit its bytes. Cached leaf directories are limited to 64 directories
  and 32 MiB of decoded entries; oversized leaves are read without caching.
  Directory integers that would overflow or truncate are rejected.
- `tile.Decode` refuses a tile over `tile.MaxTileEdge` (4096) pixels a side
  before decoding it.
- `pmtiles.Write` derives an east bound of 180° for tiles on the world's
  east edge, not -180°.
- An archive's attribution is kept to one line of printable text, at most
  500 characters: it is shown as a terminal row, and a control character
  from someone else's archive could otherwise reach the screen.
- The error a map shows in place of itself keeps only printable text and
  newlines: it can carry what a tile server or geocoder sent.

## v0.5.0 (2026-10-23)

- Breaking: maps and headless `Render` now default to no tile source, drawing
  a placeholder without network access. Select `Config.Source`, `SetTileSource`,
  or `RenderOptions.Source` explicitly. The archive-download tool requires `-url`.
- Breaking: nil `Config.Geocoder` disables place lookup; `SetLocation` delivers
  a no-geocoder-configured error. Supply a geocoder explicitly.
- Breaking: `Config.Prefetch: 0` now disables look-ahead fetching; positive
  values opt in only for providers that permit it. Interactive examples retain
  explicit OSM/Nominatim configuration and an app-specific User-Agent.
- Enable mouse reporting in mapview: drag to pan and wheel to zoom.

- Move map presentation to `ntpicture.Picture`, with host-supplied terminal
  sessions and image ID allocation, `Dispose`/`Keep`/`Close` lifecycle methods,
  and asynchronous frame coalescing for glyph and Kitty rendering.

- `geodata` reads GeoJSON and GPX into markers and paths: points and
  waypoints as markers, lines, routes and track segments as paths, polygon
  rings as thinner outlines, with each feature's name and the box around
  them all. Reads are bounded by `Limits`. The mapview example shows a file
  with `-geodata`.

## v0.4.0 (2026-10-21)

The project is now `ntmaps` under NimbleTerminal, and the map is composed
from tiles in-house instead of through go-staticmaps.

- Breaking: the module is `nimbleterminal.dev/ntmaps` and the root package
  is `ntmaps`, so `mapview.New` becomes `ntmaps.New`; the API is otherwise
  the same. Example binaries are `ntmaps-*`, the explorer cache moves to
  `ntmaps/neighborhoods-v1`, and the browser demo lives at
  https://nimbleterminal.github.io/ntmaps/.
- Breaking: tiles come from a `tile.Source` (`Info` plus `Tile`), and
  `SetTileSource`/`TileSource` replace `SetTileProvider`/`TileProvider`.
  Pass `tile.OpenStreetMap()` and friends directly: the `Style` enum,
  `SetStyle`, `TileStyle`, `AttributionText`, `Config.PanBuffer`, and
  `NominatimResponse` are gone, `Config.CacheCap` is `RenderCacheCap`, and
  the Stamen and OpenCycleMap providers are removed.
- Breaking: the curated `Place` list moves to examples/internal/places, and
  `SetLocation` returns the lookup Cmd instead of waiting for the next message.
- Progressive rendering: a render paints the tiles it has, fetches the rest,
  and repaints as they land. Tiles are cached in memory and, natively, on
  disk, and a prefetch ring keeps pans composing from cache. New `Config`
  fields: `Loader`, `TileCacheCap`, `TileCacheDir`, `DisableDiskCache`,
  `UserAgent`, and `Prefetch`. go-staticmaps, gg, and freetype leave the
  dependency list.
- Mouse: left drag pans and the wheel zooms around the cursor, with
  `OffsetMouse` and `Dragging()` for hosts.
- Paths (`SetPaths`, `ClearPaths`), transparent overlays (`SetOverlays`,
  `Overlays`, with `tile.OpenSeaMap()` and `tile.OpenRailwayMap()` built in),
  and framing (`Bounds`, `SetBounds`, `ContentBounds`, `FitContent`).
- `Render` composes a static map image from `RenderOptions` with no terminal.
- Geocoding moves to `nimbleterminal.dev/ntmaps/geocode` behind a `Geocoder`
  interface (`Config.Geocoder`); the Nominatim client identifies itself and
  paces requests as the usage policy requires.
- Attribution follows the source, zoom is clamped to the source's `MaxZoom`,
  and requests carry a `User-Agent`; set `Config.UserAgent` before shipping.
- Offline: `tile/pmtiles` reads raster PMTiles v3 archives from a file or
  over HTTP range requests, `tile.FirstOf` layers sources offline-first, and
  `pmtiles.Write` with the `pmtiles-fetch` tool builds archives.
- Demos: the explorer cycles five styles (`s`), toggles seamarks (`o`), draws
  routes and frames them with `F`, geocodes with `G`, and serves Flatiron
  from a bundled archive; mapview takes `-pmtiles` and `-snapshot`. The demo
  page warns on an insecure origin, where Safari runs without a JIT or WebGPU.
- deps: go-booba v0.10.4 turns touch gestures into mouse input, so the
  explorer works on an iPad.

## v0.3.0 (2026-10-19)

- Fix explorer mouse reporting and pane-relative 3D coordinates; add 2D
  drag/wheel navigation, sidebar selection, and capture cleanup on view changes.

- Split the minimal 2D map example from the explorer sample app; add 2D/3D
  switching, shared city rendering, bounded neighborhood caching, cancellation,
  and an explorer browser demo with lifecycle checks.

- Add experimental internal building-data/projection/extrusion helpers and a
  native city viewer with a bundled OSM neighborhood, height provenance, and
  camera movement; no public API is exposed yet.
- Add live software/GPU switching to the 3D demo with `t`, and show the active
  renderer and fallback errors without resetting the map or camera.
- Move map rendering from NTCharts picture to ntpicture v0.1.1's legacy API,
  retaining the existing map API and buffered-panning behavior.
- Upgrade the 3D map demo to ntcharts3d v0.3.1 (nt3d v0.2.0/ntpicture), share terminal
  discovery with the map source, and dispose chart placements before quitting.
- Isolate demos in an examples module; update booba to v0.10.1 and publish both
  demos with browser action controls, runtime validation, and WASM smoke tests.
- Opt into graceful action-metadata fallback so oversized descriptions cannot
  prevent demo startup; keyboard controls remain available.
- Use released texture fast paths to eliminate per-pixel texture allocations.
- deps: update ntcharts3d to v0.3.2, nt3d to v0.3.1, ntpicture to v0.1.1,
  go-booba to v0.10.3, the Bubble Tea WASM fork to `aa0ac3f1b5fe`,
  `actions/setup-node` to v7, and the remaining transitive dependencies to their
  latest compatible versions.

## v0.2.0 (2026-09-29)

 * feat(demo): add a textured ntcharts3d map surface with independent camera and map controls.
 * feat(mapview): add optional Harmonica v0.2.0 spring animation for buffered arrow panning; enable smooth movement in the native demo.
 * feat(mapview): add optional buffered panning with background border refills and serialized Kitty presentation; enable it in the native demo and use smaller screen-relative pan steps.
 * fix(mapview): preserve the glyph cache across value-receiver redraws and avoid re-rendering the map when switching display modes.
 * fix(mapview): safely wrap and cull offscreen markers when using existing go-staticmaps releases.
 * feat(demo): add `-medium direct|shm` for native Kitty transport, and `mapview.Model.Close()` to release pending shared-memory images on exit.
 * deps: upgrade ntcharts to v2.4.0 and go-booba to v0.7.0, which include Kitty shared-memory support.
 * feat(mapview): expose `Config.KittyMedium` and enable shared-memory transport for Kitty rendering in the WASM browser demo. Native demos and the default config retain direct transmission.
 * deps: raise the minimum Go version to 1.26.8 and update the Bubble Tea WASM fork to `1b36865b418a`, as required by go-booba v0.7.0.
 * deps: update Bubble Tea to v2.0.10, Bubbles to v2.2.1, Lip Gloss to v2.0.6, and the remaining application and tool dependencies to their latest compatible versions; tidy module checksums.

## v0.1.2 (2026-05-19)

 * feat(mapview): add `mapview.Model.Image()` to access the composited map `Image`.

## v0.1.1 (2026-05-14)

 * feat(mapview): add `IsMapOwnMsg` function for message routing

## v0.1.0 (2026-05-13)

 * Initial release
