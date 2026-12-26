# ntmaps — Terminal OpenStreetMap widget for Bubble Tea

<p>
    <a href="https://github.com/NimbleTerminal/ntmaps/tags"><img src="https://img.shields.io/github/tag/NimbleTerminal/ntmaps.svg" alt="Latest Release"></a>
    <a href="https://pkg.go.dev/nimbleterminal.dev/ntmaps"><img src="https://pkg.go.dev/badge/nimbleterminal.dev/ntmaps.svg" alt="GoDoc"></a>
    <a href="https://github.com/NimbleTerminal/ntmaps/blob/main/CODE_OF_CONDUCT.md"><img src="https://img.shields.io/badge/Contributor%20Covenant-2.1-4baaaa.svg"  alt="Code Of Conduct"></a>
</p>

`ntmaps` is a [Bubble Tea](https://github.com/charmbracelet/bubbletea) widget that renders maps in the terminal, and a set of tools that bake maps for offline use. It starts offline: no tile source, no geocoder, and no look-ahead fetching. Applications explicitly choose local archives or online services. It fetches and composes XYZ tiles itself and renders them with [`ntpicture`](https://nimbleterminal.dev/ntpicture) — half-block glyphs anywhere, full-resolution Kitty graphics on terminals that support them (Kitty, Ghostty, WezTerm).

[Try the browser demos](https://nimbleterminal.github.io/ntmaps/) · [Guide](https://nimbleterminal.github.io/ntmaps/docs/) · [How-tos](https://nimbleterminal.github.io/ntmaps/docs/howto/) · [Example programs](./examples) · [API](https://pkg.go.dev/nimbleterminal.dev/ntmaps)

![A flat-colored Earth on a globe, baked offline: North America in daylight, South America in the dark with its city lights](examples/globeview/globe.png)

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

Pan with arrows or `hjkl`, zoom with `+`/`-`; drag and the wheel work once the host enables mouse reporting. Targets Bubble Tea **v2** (`charm.land/bubbletea/v2`).

## What is in it

The [**guide**](https://nimbleterminal.github.io/ntmaps/docs/) covers each of these. Its source is in [`docs/hugo`](./docs/hugo).

| | In the guide |
| --- | --- |
| The map widget: keys, mouse, smooth panning | [Getting started](https://nimbleterminal.github.io/ntmaps/docs/guide/getting-started/) |
| Markers, paths, framing, GeoJSON and GPX files | [Markers, paths and files](https://nimbleterminal.github.io/ntmaps/docs/guide/markers-paths/) |
| One map picture with no terminal (`ntmaps.Render`) | [Static images](https://nimbleterminal.github.io/ntmaps/docs/guide/static-images/) |
| XYZ, WMTS, OGC API - Tiles, PMTiles, overlays, elevation | [Tile sources](https://nimbleterminal.github.io/ntmaps/docs/guide/tile-sources/) |
| Finding a place by name | [Geocoding](https://nimbleterminal.github.io/ntmaps/docs/guide/geocoding/) |
| Glyph and Kitty modes, oversampling, optical zoom | [Rendering](https://nimbleterminal.github.io/ntmaps/docs/guide/rendering/) |
| Message routing, shared sessions, cleanup | [Embedding in a larger program](https://nimbleterminal.github.io/ntmaps/docs/guide/hosting/) |
| Memory and disk caching, HTTP freshness | [The tile cache](https://nimbleterminal.github.io/ntmaps/docs/guide/caching/) |

## Tools and how-tos

Four commands prepare data for offline use. Each how-to is a recipe for one job.

| Command | Does | How-to |
| --- | --- | --- |
| `ntmaps-pyramid` | bakes a PMTiles archive and a whole-Earth picture from a tile service, a large picture or styled vector data, with a provenance file checked offline | [Bake an offline tile archive](https://nimbleterminal.github.io/ntmaps/docs/howto/offline-archive/), [Turn a large picture into tiles](https://nimbleterminal.github.io/ntmaps/docs/howto/picture-to-tiles/), [Draw your own vector data](https://nimbleterminal.github.io/ntmaps/docs/howto/vector-data/) |
| `ntmaps-district` | turns building footprints into one glb of blocks for a fly-over | [Bake a district of buildings](https://nimbleterminal.github.io/ntmaps/docs/howto/district/) |
| `ntmaps-buildings` | bakes Overture buildings into 3D Tiles with meshes up close and Gaussian splats at a distance | [Bake world building tiles](https://nimbleterminal.github.io/ntmaps/docs/howto/world-buildings/) |
| `ntmaps-georef` | fits the transform that places a 3D capture on the Earth | [Georeference a 3D capture](https://nimbleterminal.github.io/ntmaps/docs/howto/georeference/) |

```sh
go install -tags nodynamic nimbleterminal.dev/ntmaps/cmd/ntmaps-pyramid@latest
go install nimbleterminal.dev/ntmaps/cmd/ntmaps-district@latest
go install nimbleterminal.dev/ntmaps/cmd/ntmaps-buildings@latest
go install nimbleterminal.dev/ntmaps/cmd/ntmaps-georef@latest
```

[Make your own cartoon Earth](https://nimbleterminal.github.io/ntmaps/docs/howto/cartoon-earth/) walks through the ready-made jobs in [`recipes/earth`](recipes/earth): the globe pictured above, in your own colors. The members of a job file and of a style file are in the guide's [reference](https://nimbleterminal.github.io/ntmaps/docs/reference/).

**You are responsible for the terms of the services you use.** Many public tile servers, OpenStreetMap's among them, forbid bulk downloads and look-ahead fetching. Read the [OSMF tile policy](https://operations.osmfoundation.org/policies/tiles/) and the [Nominatim usage policy](https://operations.osmfoundation.org/policies/nominatim/), and set your own `Config.UserAgent`.

## Examples

| Program | Purpose |
| --- | --- |
| `mapview` | Minimal 2D map host; also opens PMTiles archives, OGC services and GeoJSON or GPX files, and writes snapshots |
| `explorer` | Places browser with several base styles, routes, geocoding, and a switch between the 2D map and 3D buildings |
| `globeview` | A cartoon Earth on a globe, baked offline: day and night placed by the sun, city lights on the night side |
| `cityview3d` | 3D building viewer and headless `.obj` / `.glb` / OGC 3D Tiles 1.1 baker |
| `tiles3dview` | OGC 3D Tiles 1.1 viewer with draped base maps and terrain |
| `mapview3d` | Flat textured-map rendering and performance fixture |

```sh
task build-ex-explorer && ./bin/ntmaps-explorer
go -C examples run ./mapview -lat 40.7415 -lon -73.989 -zoom 16
```

The guide's [Demos](https://nimbleterminal.github.io/ntmaps/docs/guide/demos/) page lists every key and flag. The examples are a separate Go module, so library users do not inherit the demo or GPU dependencies.

## Development

```sh
task test                     # the tests of both modules
task ci                       # race tests, vet, dependency checks, native builds and browser smoke tests
task build-wasm-site          # the browser demos, into web/
git submodule update --init   # the guide's theme, once
task docs:hugo:serve          # serve the guide while editing it (needs hugo, extended)
task build-site               # the demo site with the guide at its /docs/, as Pages serves them
```

The guide's [Development](https://nimbleterminal.github.io/ntmaps/docs/guide/development/) page covers the layout, fuzzing and releases. See also the [migration notes](MIGRATION.md) and the [changelog](CHANGELOG.md).

## License

Many thanks to the **OpenStreetMap Foundation** ([donate](https://supporting.openstreetmap.org/donate/)).

[MIT License](./LICENSE.txt) — Copyright (c) 2026 [Neomantra Corp](https://www.neomantra.com).

----
Made with :heart: and :fire: by the team behind [Nimble.Markets](https://nimble.markets).
