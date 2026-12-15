---
title: "Style files"
weight: 20
---

# Style files

A style draws GeoJSON files into tiles. It is plain data with no expressions. Unknown members are errors. In Go it is the `tile/vectordraw` package.

```json
{
  "background": "#0b1d2e",
  "sizes": "globe",
  "layers": [
    {"file": "land.geojson", "fill": "#24402b"},
    {"file": "coast.geojson", "stroke": "#9fb8c8", "width": 1},
    {"file": "borders.geojson", "stroke": "#93a39a", "width": 1, "min_zoom": 5, "off": true},
    {"file": "places.geojson",
     "filter": {"attribute": "POP_MAX", "min": 100000},
     "point": {"color": "#ffe9a8", "radius": 1,
               "scale": {"attribute": "POP_MAX", "type": "sqrt", "domain": [100000, 20000000],
                         "radius": [0.6, 4], "brightness": [0.4, 1]}}}
  ]
}
```

## Top level

| Member | Meaning |
| --- | --- |
| `background` | the color behind every layer; leave it out for a transparent background |
| `sizes` | `"pixels"` (default) or `"globe"` |
| `layers` | drawn in order, the first at the bottom |

Colors are written `#rgb`, `#rgba`, `#rrggbb` or `#rrggbbaa`; the fourth part is opacity.

## A layer

| Member | Meaning |
| --- | --- |
| `file` | a GeoJSON file, relative to the style file |
| `fill` | the color of polygons |
| `stroke`, `width` | the color and width in pixels of lines and polygon outlines |
| `point` | a disc at each point |
| `filter` | which features to keep |
| `min_zoom`, `max_zoom` | the zooms the layer is drawn at |
| `off` | `true` keeps the layer in the file without drawing it |

`min_zoom` and `max_zoom` are how one layer hands over to a more detailed file. The whole-Earth overview counts as the zoom its width matches: 2,048 pixels of 256-pixel tiles is zoom 3.

## `filter`

Keeps the features whose `attribute` either `equals` a value or lies between `min` and `max`. Either bound may be left out.

## `point`

| Member | Meaning |
| --- | --- |
| `color` | the disc's color |
| `radius` | its radius in pixels |
| `scale` | a radius, a brightness or both, taken from a numeric attribute |

## `scale`

| Member | Meaning |
| --- | --- |
| `attribute` | the numeric attribute |
| `type` | `"linear"`, `"sqrt"` or `"log"` |
| `domain` | the attribute's range, low and high; values outside are held at the ends |
| `radius` | the radius at the low and high ends, in pixels |
| `brightness` | the opacity at the low and high ends, 0 to 1 |

A square-root or log scale keeps a handful of very large values from flattening everything else.

## `sizes`

| Value | Widths and radii are |
| --- | --- |
| `"pixels"` | pixels of the picture, everywhere |
| `"globe"` | pixels at the equator, scaled by one over the cosine of latitude elsewhere |

`"globe"` is for pictures that will be wrapped round a sphere, where a flat picture is stretched unevenly. In tiles the scaling is both ways; in the overview it is east to west. Shapes then come out round and equally large on the sphere.

## How shapes are drawn

- **Antialiased** by exact area coverage.
- **Simplified** to a quarter of a pixel at each zoom.
- **Seamless.** A shape is drawn identically by every tile it touches, including across the date line.
- **Indexed PNG** when a tile has 256 colors or fewer.

## Limits on files

Files are read with limits: 64 MB, a million positions and 100,000 features by default. A [job](../pyramid-jobs/#vector) raises them for a large file. A position up to 0.0001 degrees past the edge of the world is taken as on the edge.
