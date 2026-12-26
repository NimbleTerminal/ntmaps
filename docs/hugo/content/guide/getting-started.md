---
title: "Getting started"
weight: 10
---

# Getting started

`ntmaps` is a [Bubble Tea](https://github.com/charmbracelet/bubbletea) widget that draws a map in the terminal. Three rules explain most of the API:

- **Offline until you say otherwise.** A new map has no tile source and no geocoder, and fetches nothing. It draws a plain background with your markers and paths. Your program chooses a source.
- **Positions are degrees north and degrees east.** West longitudes are negative.
- **Setters return commands.** The map draws asynchronously. Run the `tea.Cmd` a setter returns and keep forwarding messages to the map.

## Install

`ntmaps` targets Bubble Tea v2 (`charm.land/bubbletea/v2`). There is no v1 backport.

```sh
go get nimbleterminal.dev/ntmaps@latest
```

## A complete program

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

This shows a plain background, because no source is chosen. To see streets, pick one of the built-in sources and read its terms first ([Tile sources](../tile-sources/)):

```go
mv := ntmaps.NewWithConfig(ntmaps.Config{
    Source:    tile.OpenStreetMap(), // nimbleterminal.dev/ntmaps/tile
    UserAgent: "my-app/1.0 (+https://example.com)",
})
```

## Keys and mouse

The widget owns its bindings, so the host wires nothing:

| Input | Does |
| --- | --- |
| arrows, `h` `j` `k` `l` | pan |
| `+` `-` | zoom, between 1 and the source's `MaxZoom` |
| drag | pan |
| wheel | zoom around the pointer |

The mouse works once the host enables reporting (`tea.MouseModeCellMotion` in its `View`). The widget reads mouse events in its own cell coordinates. A host that draws the map away from the terminal's origin translates them with `ntmaps.OffsetMouse(msg, x, y)` before forwarding, and can keep routing motion to the map while `Dragging()` is true after the pointer leaves it.

`ntmaps.Config{SmoothPan: true}` animates arrow-key pans with a critically damped spring. Repeated arrows keep their velocity; zooming or jumping to a place cancels the motion.

## Quitting cleanly

Return `tea.Sequence(mv.Dispose(), tea.Quit)` so the map removes its picture while the terminal is still listening, and call `mv.Close()` after the program ends. [Embedding in a larger program](../hosting/) covers the rest of the lifecycle.

## Next

- [Markers, paths and files](../markers-paths/) to put your own data on the map.
- [Tile sources](../tile-sources/) to choose a base map, online or from an archive.
- [Rendering](../rendering/) for full-resolution pictures in terminals that support them.
