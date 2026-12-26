---
title: "Static images"
weight: 30
bookToC: false
---

# Static images

`ntmaps.Render` composes one map picture with no terminal involved, for scripts, documentation and tests:

```go
img, err := ntmaps.Render(ctx, ntmaps.RenderOptions{
    Source: tile.OpenStreetMap(),
    Lat: 40.7415, Lng: -73.989, Zoom: 15,
    Width: 1024, Height: 512,
    Markers: []ntmaps.Marker{{Lat: 40.7415, Lng: -73.989}},
    UserAgent: "my-report/1.0 (+https://example.com)",
})
```

It fetches every tile the view needs through the same cache the widget uses and keeps the placeholder where a tile fails. It returns an error only when nothing at all could be shown.

| Option | Does |
| --- | --- |
| `Source` | the base map; nil draws the placeholder and fetches nothing |
| `Overlays` | transparent layers over the base, as in the widget |
| `Bounds` | frames a box in place of `Lat`, `Lng` and `Zoom` |
| `Markers`, `Paths` | drawn as in the widget |
| `NoAttribution` | drops the credit strip, for callers that credit the source elsewhere |
| `UserAgent` | sent to tile servers; public servers require your own |

From the command line, the smallest example does the same:

```sh
./bin/ntmaps-mapview -lat 40.7415 -lon -73.989 -zoom 16 -snapshot out.png
```
