# `ntmaps` CHANGELOG

## Unreleased

- Add `tile/pyramid` and the `ntmaps-pyramid` command (`plan`, `bake`,
  `check`) for baking offline PMTiles archives from any `tile.DataSource`: a
  `Plan` keeps a focus pyramid (an N by N block of tiles around one point at
  every zoom), boxes at zoom ranges, or both; fetching has bounded
  concurrency, a rate limit, retries with backoff, and resumes through the
  disk cache; a tile the source cannot supply is an error unless a fallback
  source is declared, and the JSON provenance file records the plan, each
  source's attribution and terms as given, the tiles each fallback supplied,
  and the SHA-256 of every output. `Check` verifies an archive against it
  offline. Optional JPEG or PNG re-encoding and a whole-Earth latitude and
  longitude overview image. Output is byte-identical for the same job and
  source bytes. A tile every source reports it does not have fails the bake
  by default; `Job.Missing` declares `overzoom` (enlarge the nearest
  shallower tile of a declared source) or `skip` instead, and the provenance
  file lists each such tile. This replaces `internal/tools/pmtiles-fetch`.
- Add `tile/pyramid/webp`, which lets a bake write WebP tiles through
  `github.com/gen2brain/webp` (a new dependency of the module, with no cgo;
  build with `-tags nodynamic` for output that does not depend on an
  installed libwebp), and `pyramid.RegisterEncoder`.
- Add a `{bbox}` placeholder to `tile.Provider` URL templates: the tile's box
  in Web Mercator meters, for WMS `GetMap` and ArcGIS `export` services.
- `internal/tools/notices` now also covers the root module's commands, and
  the libwebp license bundled in `github.com/gen2brain/webp`.
- Add `tile/rasterfile`: large latitude and longitude pictures on disk (one
  whole-Earth picture, a picture with bounds, or several that tile together)
  as a `tile.Source`, holding one decoded picture at a time by default.
- Add `tile/vectordraw`: GeoJSON polygons, lines and points drawn into tiles
  from a plain-data style (ordered layers, attribute filters, fill, stroke,
  and points sized or dimmed by a numeric attribute on a linear, square-root
  or log scale), antialiased by exact coverage, simplified per zoom, and
  seamless across tile edges and the date line.
- Add `tile/latlongrid`: a latitude and longitude tile grid (EPSG:4326,
  CRS:84), which `tile.WMTS` refuses, resampled into Web Mercator tiles.
- Add `tile/resample`, the shared averaging and interpolating sampler behind
  the three.
- Add `Loader.FetchData` and `Loader.CachedData`, a tile's encoded bytes
  through the disk cache, and `geodata.Limits.Attributes`, which keeps each
  GeoJSON feature's scalar properties in `Feature.Attributes`.
- Add `city.BuildDistrict`, `city.ReadFootprints`, `city.DatasetFootprints`
  and the `ntmaps-district` command: a district of flat-roofed buildings as
  one glb in a true east, north, up frame at a caller-given origin, with
  ellipsoidal heights (a geoid offset, one number or a function, is applied
  to source elevations), one mesh per grid square, a triangle budget met by
  simplifying outlines and then dropping the smallest buildings, and a report
  of both. Footprints are GeoJSON polygons decoded as a stream and filtered
  to the bounds, with caller-named height and ground attributes and units;
  OpenStreetMap remains the fallback. `bake.EncodeDistrict` writes the glb
  (attribution in `asset.copyright`, a per-vertex `_RISE` attribute from 0 at
  the base to 1 at the roof) and a JSON sidecar stating the origin, the frame
  and its mapping onto glTF's axes, and the datums.
- Move glb and OGC 3D Tiles baking (`WriteGLB`, `EncodeGLB`, `Bake3DTiles`,
  `Write3DTiles`, `TilesetOptions`, the building colors and street ribbons)
  from `examples/internal/cityview` into the importable `city/bake`; the
  examples use it through aliases. `bake.EncodeParts` and `bake.Part` write
  any meshes as a glb, with an optional float vertex attribute.
- Add `georef` and the `ntmaps-georef` command: a least-squares similarity
  transform (scale, rotation, translation) from three or more control point
  pairs, placing a capture in its own frame into a local east, north, up
  frame; per-point residuals and the RMS; an error for too few or collinear
  points; and a versioned JSON georeference file (`georef.Read`,
  `Transform.Write`) that other programs read without importing ntmaps.
- Add a zero-dependency Mapbox Vector Tile 2.1 wire decoder/encoder and offline
  `city.Dataset` extractor to `tile/pmtiles` (`DecodeMVT`, `DecodeMVTWithLimits`,
  `EncodeMVT`, `MVTProject`, `RawArchive.ReadMVT`, `RawArchive.ExtractCity`, and
  `WriteOptions{TileType: TypeMVT, TileCompression: CompressionGzip}`),
  translating Protomaps Basemaps, OpenMapTiles, Shortbread, and OSM-tagged MVT
  buildings (with courtyard holes, building parts, and cross-tile buffer
  deduplication) and roads (clipped to tile boundaries with welded junction
  `NodeID`s) directly into 3D scenes, plus `-vector-pmtiles` in
  `examples/cityview3d` and fuzz targets (`FuzzDecodeMVT`, `FuzzExtractCity`).
- Add deterministic binary glTF 2.0 (`-export-glb` / `cityview.WriteGLB` /
  `EncodeGLB`) and multi-LOD OGC 3D Tiles 1.1 (`-export-3dtiles` /
  `cityview.Bake3DTiles` / `Write3DTiles`) baking in `examples/cityview3d` and
  `examples/internal/cityview`, exporting extruded S3DB buildings, architectural
  shading, 3D terrain, and street ribbons into standalone `.glb` models or
  WGS84 ECEF quadtree tilesets (`tileset.json` + OBB-massing `coarse.glb` +
  `nw`/`ne`/`sw`/`se.glb` leaf tiles) that stream directly in `tiles3dview` and
  `ntcloud-geo`.
- Complete the OpenStreetMap Simple 3D Buildings roof suite in `city` with
  watertight OBB-ridge `hipped` (`half-hipped`), homothetic curb-beveled
  `mansard`, multi-tier cupola `dome` (`onion`), and dual-pitch `gambrel`
  extrusions (`RoofHipped`, `RoofMansard`, `RoofDome`, `RoofGambrel`), and
  replace untextured 2 px road wire-lines in `examples/internal/cityview` and
  `cityview3d -export` (`WriteOBJ`) with width-scaled, terrain-draped 3D street,
  plaza, sidewalk/footway, and crosswalk ribbons plus node-welded intersection
  caps.
- Add georeferenced ENU ground basemap and curved-Earth 3D DEM terrain draping
  underneath streamed OGC 3D Tilesets in `examples/tiles3dview` (`-ground`,
  `-pmtiles`, `-wmts`, `-wmts-layer`, `-ogc-tiles`, `-dem`, `-dem-encoding`,
  `-terrain-grid`, plus interactive `m` ground toggle, `S` basemap cycling, and
  `T` terrain toggle) along with `-tileset-id` (`<geo-url>/3dtiles/<id>/tileset.json`)
  for `ntcloud-geo`.
- Support `roof:shape` (`pyramidal`, `gabled`, and `skillion`) in `city`:
  separate `Height.Eaves` from `Height.Top` using `roof:height` and
  `roof:levels`, parse numeric and compass `roof:direction` plus
  `roof:orientation=across`, extrude watertight pitched roofs, gable end-walls,
  and pyramidal tower crowns with analytical normals, shade steep pitched roofs
  in `examples/internal/cityview`, and bundle a Heidelberg Castle & Altstadt
  3D hillside/roof showcase (plus offline zoom-14 Terrarium DEM tiles in
  `terrain.pmtiles`) in `explorer` and `cityview3d -heidelberg`.
- Add 3D terrain heightfields, building foundation grounding, and raster DEM
  sampling (`city.ElevationFunc`, `BuildOptions.Elevation`,
  `BuildOptions.TerrainGrid`, `Scene.Terrain`, `Scene.Datum`,
  `Scene.GroundElevation`, `tile.Terrarium()`, `tile.DEMEncoding`,
  `tile.LoadDEM`, `tile.DEMGrid.Sample`, and `tile.Provider.Token` for HTTPS
  Bearer XYZ endpoints): subdivide `Scene.Ground` into an `N×N` terrain mesh
  with draped map/orthoimagery UVs and directional relief shading, seat
  buildings onto sloped ground, drape roads and OBJ exports onto hills, and add
  `-dem` / `-dem-encoding` / `-terrain-grid` flags to `cityview3d` plus `-dem`
  and live `T` terrain toggling to `explorer`.
- Support `multipolygon` (`outer`/`inner` courtyard holes and multi-way stitched
  rings) and `type=building` relations in `city.Decode` and `city.Build`, accept
  OSM Map API v0.6 `minlat`/`minlon`/`maxlat`/`maxlon` `Bounds` JSON alongside
  `south`/`west`/`north`/`east`, exclude open courtyards from
  `Scene.InsideBuilding`, and expand `Scene.Ground` with a ground apron whenever
  boundary-straddling buildings extend past `Bounds`.
- Bundle a compact downtown Stamford, Connecticut 3D neighborhood alongside
  Flatiron (`explorer` pre-seeds both offline; `cityview3d` adds `-stamford`),
  and fall back automatically to public Nominatim and OpenStreetMap `0.6/map.json`
  in native examples when `NTCLOUD_TOKEN` and custom geo URLs are unset.
- Drape raster street, satellite, and OGC WMTS/Tiles imagery onto `Scene.Ground`
  under extruded 3D buildings in `examples/internal/cityview`, `explorer`, and
  `cityview3d` with exact Web Mercator UV alignment, architectural facade colors
  (honoring OSM `building:colour`/`building:material`, vertical ground-contact
  ambient occlusion, and base plinth outlines, with `p` toggling height-provenance
  colors): `explorer` drapes the selected style in 3D (`S` cycles styles, `m`
  toggles ground drape), and `cityview3d` adds `-ground`, `-pmtiles`, `-wmts`,
  `-wmts-layer`, and `-ogc-tiles` flags.
- Add `examples/tiles3dview` (`./bin/ntmaps-tiles3dview`), an OGC 3D Tiles 1.1
  viewer on `nt3d/widget`, `nt3d/geo`, `nt3d/tiles3d`, and `nt3d/tiles3d/scene`
  in WGS84 ENU meters with SSE `REPLACE`/`ADD` and implicit subtree refinement,
  `.glb`/`.gltf`/`.b3dm` meshes and Gaussian splats (`KHR_gaussian_splatting`
  and `.spz`), headless `-snapshot`, an offline multi-LOD Stamford sample, and
  a live WASM browser demo (`?demo=tiles3dview`);
  add `-wmts`, `-wmts-layer`, and `-ogc-tiles` flags to `mapview`, plus Stamford
  and USGS WMTS imagery to `explorer`.
- Add `tile.WMTS`, `tile.ParseWMTSCapabilities`, `tile.OpenWMTS`,
  `tile.OGCTiles`, `tile.ParseOGCTileSet`, and `tile.OpenOGCTiles` for OGC WMTS
  1.0.0 (RESTful and KVP) and OGC API - Tiles 1.0 raster sources in Web
  Mercator (`GoogleMapsCompatible` / `WebMercatorQuad` / `EPSG:3857`), with
  per-zoom `MatrixLimits` fast paths for `tile.FirstOf`, conditional disk
  caching, optional HTTPS Bearer authentication, and fuzz targets.
- Align `city.Projection` and `city.Around` to the WGS84 ellipsoid and local
  East-North-Up tangent frame (`city.Geodetic`, `city.ECEFToGeodetic`,
  `city.ENU`), verified against PROJ reference vectors in
  `city/testdata/geo-vectors.json` so neighborhood scenes share exact meter
  coordinates with 3D Tiles consumers.

- `tile/pmtiles` reads raster archives of WebP tiles, and an archive's tile
  size comes from its first tile when `Options.TileSize` is zero: 512-pixel
  archives were drawn as 256, each tile over its neighbors. XYZ providers'
  WebP tiles decode too. AVIF archives are still refused.
- `cityview3d -export city.obj` writes the built neighborhood as a Wavefront
  OBJ file (one object per building, a ground quad and road polylines, in
  meters with vertex colors) and exits without opening a terminal. The output
  is reproducible byte for byte and carries the OpenStreetMap attribution.
- Add native Go fuzz targets for PMTiles archives, directories, tile ids and
  the writer round trip; GeoJSON and GPX reading; OSM JSON decoding and scene
  building; HTTP cache freshness; tile coverage; bounds fitting; and path
  drawing. `task fuzz-smoke` runs them all briefly as the fuzzing fleet does,
  and `task fuzz TARGET=... FUZZTIME=...` works one target harder.
- `tile.Cover` covers nothing instead of panicking for a NaN or infinite
  center or a zoom over the new `tile.MaxCoverZoom`, and wraps or clamps a
  center far outside the world. A Nominatim hit whose coordinates parse as
  `NaN`, `Inf`, or out of range is now an error rather than a map center that
  crashed the renderer.
- Update `nt3d` to v0.14.0, `ntcharts3d` to v0.4.0, `ntpicture` to v0.2.0,
  `ntcanvas` to v0.2.0, `booba` to v0.13.0, Bubble Tea to v2.2.0, Bubbles to
  v2.2.2, `x/ansi` to v0.12.0, and Ultraviolet, keeping `wgpu` v0.34.5 and
  `naga` v0.20.4 for the Metal backend. Refresh checksums and dependency
  license notices.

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
