---
title: "ntmaps"
type: docs
bookToC: false
---

# ntmaps

Maps in the terminal, for [Bubble Tea](https://github.com/charmbracelet/bubbletea) programs in Go, and tools that bake maps for use offline. The widget starts offline: no tile source, no geocoder and no look-ahead fetching until your program chooses them.

<img class="poster" src="images/globeview/globe.png" alt="A flat-colored Earth on a globe: North America in daylight, South America in the dark with its city lights">

[**Try the demos in your browser →**](https://nimbleterminal.github.io/ntmaps/) Each one is a Go terminal program compiled to WebAssembly.

## A first look

```go
mv := ntmaps.NewWithConfig(ntmaps.Config{
    Source:    tile.OpenStreetMap(),
    UserAgent: "my-app/1.0 (+https://example.com)",
})
defer mv.Close()
mv.SetLatLng(40.6892, -74.0445, 13) // Statue of Liberty
```

[Getting started](guide/getting-started/) turns that into a complete program.

## What it does

- **A map widget.** Pan and zoom with keys or the mouse, markers and paths, overlays, drawn as half-block glyphs in any terminal or as a full-resolution picture where the Kitty graphics protocol is supported.
- **Tile sources.** Any XYZ server, OGC WMTS and OGC API - Tiles, PMTiles archives on disk or over HTTP, and your own `tile.Source`.
- **Static images.** One call composes a map picture with no terminal, for scripts, reports and tests.
- **Offline bakes.** `ntmaps-pyramid` bakes a tile archive and a whole-Earth picture from a tile service, a large picture or styled vector data, with a provenance file that is checked offline.
- **Buildings and captures.** `ntmaps-district` turns building footprints into one glb, and `ntmaps-georef` places a 3D capture on the Earth.
- **World building tiles.** [Bake Overture buildings](howto/world-buildings/) with `ntmaps-buildings` and explore them at different distances in `tiles3dview`.

## Where to look

- **[Guide](guide/)**: the widget, from a first program through tile sources, rendering and embedding it in a larger program.
- **[How-tos](howto/)**: recipes for one job each, such as [baking an offline archive](howto/offline-archive/) or [making your own cartoon Earth](howto/cartoon-earth/).
- **[Reference](reference/)**: every member of a pyramid job file and of a style file.
- **API reference**: [`ntmaps`](https://pkg.go.dev/nimbleterminal.dev/ntmaps) and its packages on pkg.go.dev.

> **You answer for the services you use.** Each tile server and geocoder has terms of use. Many forbid bulk downloads and look-ahead fetching. ntmaps carries the attribution you give it; it does not read or judge anyone's terms.

## Source

ntmaps is MIT-licensed, copyright Neomantra Corp. The source and issues are on [GitHub](https://github.com/NimbleTerminal/ntmaps).
