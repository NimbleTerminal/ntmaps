---
title: "Pyramid jobs"
weight: 10
---

# Pyramid jobs

A job is the JSON file `ntmaps-pyramid` bakes from. Unknown members are errors, and relative paths are relative to the job file. In Go, the same work is the `tile/pyramid` package.

```sh
ntmaps-pyramid plan  [-bytes-per-tile n] job.json
ntmaps-pyramid bake  [-o dir] [-cache dir] [-no-cache] [-quiet] job.json
ntmaps-pyramid check file.provenance.json
```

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

## Top level

| Member | Meaning |
| --- | --- |
| `plan` | which tiles to keep |
| `source` | where tiles come from |
| `fallbacks` | other sources, tried in order when the source has no tile; nothing else is ever substituted |
| `missing` | what to do about a tile no source has: `"error"` (default), `"overzoom"` or `"skip"` |
| `encode` | the format to store tiles in |
| `overview` | a whole-Earth picture to write beside the archive |
| `output` | the archive's file name, with no directory; the plan's name with `.pmtiles` when not given |
| `fetch` | how hard to ask a server |

## `plan`

| Member | Meaning |
| --- | --- |
| `name` | names the output files |
| `focus` | a `span` by `span` block of tiles (default 4) around `lat`, `lon` at every zoom from `min_zoom` to `max_zoom`, so each level covers half the width of the one above |
| `boxes` | plain areas, each `south`, `west`, `north`, `east` with `min_zoom` and `max_zoom`; west greater than east crosses the date line |
| `max_tiles` | the most tiles a plan may hold: 100,000 by default, at most 250,000, because the archive is assembled in memory |

A plan may have a `focus`, `boxes`, or both.

## `source` and `fallbacks`

Every source has a `name` and a `kind`. Four members are carried into the provenance file as you wrote them: `address`, `date`, `attribution` and `terms`. The provenance file has no timestamp, so `date` is where you say when the data is from.

### Source kinds

| `kind` | What it reads | Its members |
| --- | --- | --- |
| `xyz` | a tile server | `url` with `{z}`, `{x}`, `{y}`; or with `{bbox}`, the tile's box in Web Mercator meters, for a service that draws any box on request, such as a WMS `GetMap` (`CRS=EPSG:3857&BBOX={bbox}&WIDTH=256&HEIGHT=256`) or an ArcGIS `export` |
| `wmts` | OGC WMTS | `url` of a capabilities document, or a tile template with `{TileMatrix}`, `{TileRow}`, `{TileCol}`; `layer`, `style`, `tile_matrix_set`, `format`, `dimensions` |
| `ogc-tiles` | OGC API - Tiles | `url` of a tileset |
| `pmtiles` | an archive | `url`: a file path or an address |
| `raster` | large pictures on disk in plain latitude and longitude | `pictures`, `keep` |
| `vector` | GeoJSON drawn with a style | `style_file`, `limits` |
| `latlon` | a latitude and longitude tile grid, resampled to Web Mercator | `url` with `{z}` level, `{x}` column, `{y}` row; `grid` |

`tile_size` and `max_zoom` apply to the tile services.

### `raster`

| Member | Meaning |
| --- | --- |
| `pictures` | each a `path` to a PNG, JPEG or TIFF, with `south`, `west`, `north`, `east` unless it covers the whole Earth; several must tile together without overlapping |
| `keep` | how many pictures to hold decoded at once (default 1) |

While in use a picture takes its decoded size (4 bytes a pixel for most PNG and TIFF, about 1.5 for a typical JPEG) plus 0.42 bytes a pixel. Each picture that has been read also keeps 0.08 bytes a pixel of reduced copies, from which tiles that shrink it sixteen times or more are drawn. A picture over 2^30 pixels is refused.

### `vector`

| Member | Meaning |
| --- | --- |
| `style_file` | a [style file](../styles/); the files it names are relative to it |
| `limits` | the most each file may hold: `bytes`, `positions`, `features`. The defaults are 64 MB, a million positions and 100,000 features |

### `latlon`

For a service that publishes only a latitude and longitude grid (EPSG:4326, CRS:84), which the WMTS and OGC API sources refuse.

| `grid` member | Meaning |
| --- | --- |
| `span` | degrees a tile covers at level 0: 180 is the OGC WorldCRS84Quad grid, and NASA GIBS uses 288 |
| `min_level`, `max_level` | the levels the service has |
| `tile_size` | pixels on a side |

## `missing`

A service stops at some zoom, or does not cover some place, and says so (not found).

| Value | The tile is |
| --- | --- |
| `"error"` (default) | a failure: the bake stops |
| `"overzoom"` | made by enlarging the nearest shallower tile a declared source does have, up to six levels above, so the pixels are that source's own |
| `"skip"` | left out of the archive |

Either way the provenance file lists every such tile, and `check` verifies the archive against that list. A source that fails to answer (a server error, a timeout) is never treated as missing: after its retries the bake fails.

## `encode`

Without `encode`, tiles are stored as the source sent them and must all be one format.

| Member | Meaning |
| --- | --- |
| `format` | `"jpeg"`, `"png"` or `"webp"` |
| `quality` | for JPEG and WebP; WebP at 100 is lossless |
| `always` | re-encode even a tile already in that format; otherwise such a tile is kept byte for byte |

PNG is exact, and indexed when a tile has 256 colors or fewer. The provenance file names the encoder.

WebP is written by libwebp without cgo. That library carries its own libwebp but prefers a shared one when the machine has it, and versions differ in the bytes they write. Build with `-tags nodynamic` for WebP that is identical everywhere; `task build` does.

## `overview`

A whole-Earth picture, `width` by `height`, in plain latitude and longitude: 180° W at the left edge and 90° N at the top, ready to wrap round a globe. It does not depend on the plan.

Sources that hold the polar caps (`raster`, `vector`) draw them. For tile services, the row at the Web Mercator limit, about 85 degrees, is repeated to the pole.

## `fetch`

| Member | Default | Meaning |
| --- | --- | --- |
| `concurrency` | 2 | requests at a time |
| `rate` | 2 | requests a second |
| `retries` | 4 | tries after a failure, with backoff |
| `user_agent` | the ntmaps user agent | sent to the server; many servers require your own |

Tiles are fetched through the [disk tile cache](../../guide/caching/) (`-cache`), so a second run asks the server only for what is missing. `-no-cache` turns it off, which suits sources on disk.

## The provenance file

`<name>.provenance.json` records the plan, the encoding, each source with its role and the words you gave about it, how many tiles each supplied, every tile that was enlarged or skipped, and the size and SHA-256 of each output. `ntmaps-pyramid check` reads it and verifies the outputs offline.

The same job over the same source bytes gives byte-identical files with one Go toolchain, because the JPEG and PNG encoders are Go's.
