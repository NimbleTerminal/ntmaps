---
title: "Demos"
weight: 90
---

# Demos

The example programs live in `examples/`, a separate Go module, so a program that imports the library does not inherit the demos' 3D and GPU dependencies. Five of them also run in the [browser gallery](https://nimbleterminal.github.io/ntmaps/), compiled to WebAssembly.

| Demo | In the browser | Build | Shows |
| --- | --- | --- | --- |
| Map explorer | [open](https://nimbleterminal.github.io/ntmaps/?demo=explorer) | `task build-ex-explorer` | a places list, several base styles, seamarks, routes, geocoding, and a switch between the 2D map and 3D buildings |
| Simple 2D map | [open](https://nimbleterminal.github.io/ntmaps/?demo=mapview) | `task build-ex-mapview` | the smallest host; also opens archives, OGC services and GeoJSON or GPX files, and writes snapshots |
| Cartoon Earth globe | [open](https://nimbleterminal.github.io/ntmaps/?demo=globeview) | `task build-ex-globeview` | a flat-colored Earth baked offline, with day and night placed by the sun |
| 3D Tiles 1.1 | [open](https://nimbleterminal.github.io/ntmaps/?demo=tiles3dview) | `task build-ex-tiles3dview` | an OGC 3D Tiles viewer with draped base maps and terrain |
| Flat map in 3D | [open](https://nimbleterminal.github.io/ntmaps/?demo=mapview3d) | `task build-ex-mapview3d` | a map as a texture on a tilting plane; a rendering and performance fixture |
| City viewer | native only | `task build-ex-cityview3d` | building footprints and heights in 3D, and a baker of `.obj`, `.glb` and 3D Tiles |

Each build lands in `bin/` as `ntmaps-<name>`. Without [Task](https://taskfile.dev), run one from the repository root with `go -C examples run ./mapview`. In every demo `g` switches between glyphs and Kitty pictures and `q` quits. `-medium shm` uses shared-memory transport on a local Kitty or Ghostty.

CARTO's light and dark styles need [a key from CARTO](https://carto.com/basemaps/apikey). Native demos read it from `CARTO_API_KEY` and leave the two styles out without it; the browser gallery never offers them.

## Map explorer

It starts at Flatiron, Manhattan. The Flatiron, downtown Stamford and Heidelberg neighborhoods, with their elevation tiles, are bundled and work with no network.

| Key | In 2D | In 3D |
| --- | --- | --- |
| `v` | switch to 3D | switch to 2D |
| arrows | pan | look left, right, up, down |
| `+` `-` | zoom | zoom |
| `j` `k`, shift-up, shift-down | choose a place | the same |
| `/` | filter the list | the same |
| `G` | geocode a name | |
| `s` / `S` | change the map style | change the ground style |
| `o` | seamarks overlay | |
| `F` | frame the routes | |
| `f`, `[` `]` | cycle fit, optical zoom | |
| `W` `A` `S` `D`, `E` `F` | | move, rise and lower |
| `m` | | ground picture on or off |
| `T` | | 3D terrain on or off |
| `p` | | building colors: architectural or by where the height came from |
| `t` | | GPU or software |
| `0` | | reset the camera |
| `R` | | refresh the neighborhood |
| `?` | more help | more help |

The mouse works inside the active pane: drag pans in 2D and orbits in 3D, shift-drag moves the 3D camera, and the wheel zooms. Click or scroll in the places list to choose a place.

Switching views keeps the geographic center. Choosing another place loads a small neighborhood around it; the app does not stream new areas during flight. Native runs cache neighborhoods under the user cache directory (eight files, 32 MiB, seven days). `-cache-dir PATH` chooses a directory, `-cache-dir ''` turns the cache off, and `-offline` allows only cached and bundled data.

## Simple 2D map

```sh
./bin/ntmaps-mapview -lat 40.7415 -lon -73.989 -zoom 16
./bin/ntmaps-mapview -pmtiles city.pmtiles
./bin/ntmaps-mapview -geodata walk.gpx
./bin/ntmaps-mapview -wmts https://example.com/wmts/1.0.0/WMTSCapabilities.xml
./bin/ntmaps-mapview -snapshot out.png
```

Arrows or drag pan, and `+`, `-` or the wheel zoom.

## Cartoon Earth globe

<img class="poster" src="../../images/globeview/globe.png" alt="The globe at dusk: North America in daylight, South America in the dark with its city lights">

The line between day and night is where the sun puts it at the moment shown, and the city lights show on the night side only. Its three pictures were baked offline from Natural Earth and are bundled, so it needs no network. [Make your own cartoon Earth](../../howto/cartoon-earth/) bakes them again in your own colors.

```sh
go -C examples run ./globeview
go -C examples run ./globeview -at 2026-06-21T23:30:00Z
go -C examples run ./globeview -surface mine.overview.png -lights toon-lights.overview.png
```

| Key | Does |
| --- | --- |
| `[` `]` | an hour earlier or later |
| `{` `}` | thirty days earlier or later |
| `space` | run the clock: a day in about half a minute |
| `n` | return to now |
| `e` | next palette |
| `l` | lights on or off |
| arrows | turn the globe |
| `+` `-` | zoom |
| `0` | return to the view along the line between day and night |
| `t` | GPU or software |

| Flag | Does |
| --- | --- |
| `-at` | the moment to show, such as `2026-06-21T12:00:00Z` |
| `-surface` | whole-Earth PNG pictures to wear in place of the bundled ones, comma-separated; `e` walks them |
| `-lights` | a whole-Earth PNG of lights on a transparent background |

The surfaces and the lights must all be one size.

## 3D Tiles 1.1

`tiles3dview` streams OGC 3D Tiles 1.1 tilesets (`tileset.json`, external and implicit subtrees, `.glb`, `.gltf`, legacy `.b3dm`, and Gaussian splats). With no `-tileset` it starts offline on a bundled downtown Stamford tileset whose coarse root refines into four leaf tiles.

```sh
./bin/ntmaps-tiles3dview
./bin/ntmaps-tiles3dview -ground satellite -dem terrarium -medium shm
./bin/ntmaps-tiles3dview -tileset /path/or/https-url/tileset.json
./bin/ntmaps-tiles3dview -snapshot /tmp/stamford-3dtiles.png
```

| Key | Does |
| --- | --- |
| arrows, drag | orbit |
| `W` `A` `S` `D`, `E` `F` | fly |
| `+` `-` | zoom |
| `[` `]` | halve or double the screen-space error threshold (`-sse`, default 16), to watch refinement |
| `m` | ground mesh on or off |
| `S` | next base map |
| `T` | 3D terrain on or off |
| `t` | WebGPU, software or wireframe |

`-export-sample DIR` writes the bundled tileset to disk.

## Flat map in 3D

`mapview3d` shows the map picture on an unlit surface, with no terrain. Moving the camera reuses the texture; panning or changing the map zoom updates it.

| Key | Does |
| --- | --- |
| arrows | tilt and rotate |
| `W` `A` `S` `D` | pan the map |
| `[` `]` | map zoom |
| `+` `-` | camera zoom |
| `n` `p` | next or previous place |
| `0` | reset the camera |
| `r`, `o` | rotation, projection |
| `t` | GPU or software |

Software rendering is the default; `-renderer gpu` asks for WebGPU and falls back to software if it fails. `task bench-mapview3d` measures it, and the [performance baseline](https://github.com/NimbleTerminal/ntmaps/blob/main/examples/mapview3d/PERFORMANCE.md) records the results.

## City viewer

<img class="poster" src="../../images/cityview3d/preview.png" alt="The bundled Flatiron neighborhood drawn in 3D">

`cityview3d` explores real building footprints and heights. It starts on a bundled OpenStreetMap sample around Flatiron, so it needs no network, and asks for GPU rendering with a software fallback.

```sh
./bin/ntmaps-cityview3d
./bin/ntmaps-cityview3d -heidelberg -ground satellite -medium shm
./bin/ntmaps-cityview3d -vector-pmtiles region.pmtiles -lat 40.7415 -lon -73.989 -radius 200
./bin/ntmaps-cityview3d -osm -lat 40.7415 -lon -73.989 -radius 200
./bin/ntmaps-cityview3d -snapshot /tmp/city.png
./bin/ntmaps-cityview3d -heidelberg -export-glb /tmp/heidelberg.glb
./bin/ntmaps-cityview3d -heidelberg -export-3dtiles /tmp/heidelberg-3dtiles
```

| Key | Does |
| --- | --- |
| arrows | orbit and tilt |
| `W` `A` `S` `D`, `E` `F` | move the target, raise and lower it |
| `+` `-` | zoom |
| `p` | building colors: architectural or by where the height came from |
| `m` | ground picture on or off |
| `t` | GPU or software |
| `0` | reset |

| Data from | Flag |
| --- | --- |
| The bundled samples | none, `-stamford` or `-heidelberg` |
| A local OSM or Overpass JSON file | `-file path.json`, with `-lat`, `-lon`, `-radius` or a `bounds` object in the file |
| A vector PMTiles archive | `-vector-pmtiles path-or-url` |
| One live fetch from OpenStreetMap | `-osm` |

Only the loaded neighborhood is drawn; moving farther fetches nothing. Courtyards, building parts and the common roof shapes of OpenStreetMap's Simple 3D Buildings are extruded. Footprints that cannot be built are left out and counted on screen. The bundled data's source and attribution are in [DATA.md](https://github.com/NimbleTerminal/ntmaps/blob/main/examples/cityview3d/DATA.md), and the `city` package behind the viewer is described in its [README](https://github.com/NimbleTerminal/ntmaps/blob/main/city/README.md).
