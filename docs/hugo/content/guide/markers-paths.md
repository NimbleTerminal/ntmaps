---
title: "Markers, paths and files"
weight: 20
---

# Markers, paths and files

## Markers and paths

`SetMarkers` places pins (red, 16 pixels by default) and `SetPaths` draws lines (blue, 3 pixels by default), such as a recorded track or a route. Both take geographic coordinates and are drawn into the map picture at full resolution with antialiased edges. A path that crosses the date line takes the short way round.

```go
mv.SetMarkers([]ntmaps.Marker{{Lat: 40.7415, Lng: -73.989}})
```

Call `Init` or any other setter that draws after changing them.

## Framing what you have

| Call | Frames |
| --- | --- |
| `SetBounds(ntmaps.Bounds{South, West, North, East})` | a box, at the highest zoom that fits the widget with a one-cell margin |
| `FitContent()` | whatever markers and paths are set |
| `ContentBounds()` | returns the box `FitContent` would frame |

So a loaded track is shown whole with no guessing at a zoom. `RenderOptions.Bounds` frames a [static image](../static-images/) the same way.

## GeoJSON and GPX files

The `geodata` package reads the files people keep of such things:

```go
d, err := geodata.Read(f, geodata.Limits{})   // nimbleterminal.dev/ntmaps/geodata
mv.SetMarkers(d.Markers())
mv.SetPaths(d.Paths())
mv.FitContent()
```

| In the file | Becomes |
| --- | --- |
| GeoJSON point | marker |
| GeoJSON line | path |
| GeoJSON polygon ring | thinner outline |
| GPX waypoint | marker |
| GPX route or track segment | path |

`d.Features` keeps each feature's name and parts, and `d.Bounds` the box around them. Nothing is fetched.

`Limits` bound what is read: 64 MiB, a million positions and 100,000 features by default, with nesting capped at 64. A file over a limit fails with `geodata.ErrLimit`. A position up to 0.0001 degrees past the edge of the world, which published files have where shapes were cut at the date line, is taken as on the edge.

Try it with the smallest example:

```sh
task build-ex-mapview
./bin/ntmaps-mapview -geodata walk.gpx
```
