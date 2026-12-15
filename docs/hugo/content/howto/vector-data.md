---
title: "Draw your own vector data"
weight: 40
---

# Draw your own vector data

GeoJSON files become map tiles through a style: a small JSON file that says which file to draw and how. There are no expressions and no fonts; a style is plain data.

## 1. Write a style

Save this as `style.json` beside your GeoJSON files:

```json
{
  "background": "#0b1d2e",
  "layers": [
    {"file": "land.geojson", "fill": "#24402b"},
    {"file": "coast.geojson", "stroke": "#9fb8c8", "width": 1},
    {"file": "places.geojson",
     "filter": {"attribute": "POP_MAX", "min": 100000},
     "point": {"color": "#ffe9a8", "radius": 1,
               "scale": {"attribute": "POP_MAX", "type": "sqrt", "domain": [100000, 20000000],
                         "radius": [0.6, 4], "brightness": [0.4, 1]}}}
  ]
}
```

Layers draw in order, the first at the bottom.

| To draw | Use |
| --- | --- |
| Filled polygons | `fill` |
| Lines and polygon outlines | `stroke` and `width` in pixels |
| A disc at each point | `point` with a `color` and a `radius` |
| Only some features | `filter` on one attribute |
| Bigger or brighter discs for bigger numbers | `scale` inside `point` |
| A layer at some zooms only | `min_zoom`, `max_zoom` |

[Style files](../../reference/styles/) lists every member.

## 2. Write a job that uses it

```json
{
  "plan": {"name": "mymap", "boxes": [{"south": -85, "west": -180, "north": 85, "east": 180, "min_zoom": 0, "max_zoom": 4}]},
  "source": {"name": "mine", "kind": "vector", "style_file": "style.json",
             "attribution": "© Me", "terms": "all rights reserved"},
  "encode": {"format": "png", "always": true},
  "overview": {"width": 2048, "height": 1024}
}
```

Paths in the job are relative to the job file, and paths in the style to the style file.

## 3. Bake and look

```sh
bin/ntmaps-pyramid bake -no-cache -o out job.json
./bin/ntmaps-mapview -pmtiles out/mymap.pmtiles
```

## If a file is refused

| Message is about | Do |
| --- | --- |
| Too many positions, features or bytes | raise the limit in the job's source: `"limits": {"positions": 4000000}` |
| A color, a member or a number | fix the style; unknown members are errors, so a typo is caught |

The default limits are 64 MB, a million positions and 100,000 features for each file.

## What to expect

Shapes are antialiased, simplified to a quarter of a pixel at each zoom, and drawn identically by every tile they touch, so tiles join without a seam, including across the date line. Tiles with 256 colors or fewer are written as indexed PNG, which suits drawn maps.
