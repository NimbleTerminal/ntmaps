---
title: "Make your own cartoon Earth"
weight: 20
---

# Make your own cartoon Earth

The repository has a recipe, `recipes/earth`, that bakes a flat-colored Earth from [Natural Earth](https://www.naturalearthdata.com) data, which is in the public domain. This page bakes it as shipped, then changes its colors, its place and its layers.

| Dusk | Day | Dusk with the lights laid over |
| --- | --- | --- |
| ![The dusk surface](../../images/globeview/earth/toon-dusk.png) | ![The day surface](../../images/globeview/earth/toon-day.png) | ![The dusk surface with city lights](../../images/earth/toon-dusk-lights.png) |

Nothing here is special to the Earth or to cartoons. It is an ordinary [pyramid job](../../reference/pyramid-jobs/) over vector files, drawn with a [style file](../../reference/styles/).

## 1. Bake it as shipped

From a checkout of the repository:

```sh
task build-cmds
sh recipes/earth/fetch.sh          # 26 files, about 142 MB, into recipes/earth/data, checksummed
bin/ntmaps-pyramid bake -no-cache -o recipes/earth/out recipes/earth/toon-dusk.json
bin/ntmaps-pyramid bake -no-cache -o recipes/earth/out recipes/earth/toon-lights.json
```

Each bake takes about two seconds and 450 MB of memory.

| File in `recipes/earth/out` | Holds |
| --- | --- |
| `toon-dusk.overview.png` | the whole Earth, 2,048 by 1,024, to wrap round a globe |
| `toon-dusk.pmtiles` | tiles from zoom 0 to 8 around the job's focus point |
| `toon-lights.overview.png`, `toon-lights.pmtiles` | the city lights alone, on a transparent background, lined up with the surface pixel for pixel |
| `*.provenance.json` | what `check` verifies |

Open the overview in any picture viewer, or put it on the globe:

```sh
go -C examples run ./globeview \
    -surface ../recipes/earth/out/toon-dusk.overview.png \
    -lights  ../recipes/earth/out/toon-lights.overview.png
```

The paths start with `../` because `go -C examples` runs inside `examples/`.

## 2. Change the colors

A palette is a file. Copy the style and the job, and point the copy of the job at the copy of the style:

```sh
cd recipes/earth
cp toon-dusk.style.json mine.style.json
sed -e 's/"name": "toon-dusk"/"name": "mine"/' -e 's/toon-dusk.style.json/mine.style.json/' toon-dusk.json > mine.json
```

Edit the colors in `mine.style.json`. Each tone appears on several layers, one per scale of data, so change every occurrence:

| Tone | In the dusk style | In the day style |
| --- | --- | --- |
| Shelf, lakes, rivers (and `background`) | `#1b3a55` | `#7fd0e6` |
| Ocean below 200 m | `#12293f` | `#3fa3d6` |
| Ocean below 3,000 m | `#0b1d2e` | `#2580c3` |
| Land | `#465f4f` | `#8fce6a` |
| Ice | `#e6ebe8` | `#ffffff` |
| Ice shelves | `#cfdadb` | `#e3f3f7` |
| Ink line on the coast | `#04070b` | `#16202b` |
| Lights (`toon-lights.style.json`) | `#ffd980` | |

Bake and look:

```sh
cd ../..
bin/ntmaps-pyramid bake -no-cache -o recipes/earth/out recipes/earth/mine.json
go -C examples run ./globeview \
    -surface ../recipes/earth/out/mine.overview.png,../recipes/earth/out/toon-dusk.overview.png \
    -lights  ../recipes/earth/out/toon-lights.overview.png
```

With two surfaces given, `e` switches between yours and the original.

## 3. Move the focus point

The tile archive is a pyramid around one point. Change `plan.focus` in the job:

```text
"focus": {"lat": 48.8566, "lon": 2.3522, "min_zoom": 0, "max_zoom": 8, "span": 4}
```

Make the same change in the lights job, so the two archives hold the same tiles. The overview does not depend on the plan: it is always the whole Earth.

Leave `max_zoom` at 8. Natural Earth's finest scale stops adding detail there: its coastline points near a typical coast are 3.5 pixels apart at zoom 8 and 14 at zoom 10, where coasts turn into visible straight edges. Below that height a program needs other data.

## 4. Switch layers on and off

Layers draw in the order they are listed. Country borders are in the style, switched off; remove `"off": true` to draw them:

```json
{"file": "data/ne_50m_admin_0_boundary_lines_land.geojson", "stroke": "#93a39a", "width": 1, "max_zoom": 4, "off": true},
{"file": "data/ne_10m_admin_0_boundary_lines_land.geojson", "stroke": "#93a39a", "width": 1, "min_zoom": 5, "off": true}
```

To drop a layer, such as the rivers, add `"off": true` to it. To add one, list another GeoJSON file with a `fill`, a `stroke` or a `point`. [Draw your own vector data](../vector-data/) shows each.

`min_zoom` and `max_zoom` are how one layer hands over to a more detailed file. The recipe uses Natural Earth's three scales this way:

| Zoom | Scale | The overview draws |
| --- | --- | --- |
| 0 and 1 | 1:110m | |
| 2 to 4 | 1:50m | this one: 2,048 pixels wide is zoom 3 |
| 5 to 8 | 1:10m | |

## 5. Choose a size and a format

In the job:

```text
"encode": {"format": "png", "always": true},
"overview": {"width": 2048, "height": 1024}
```

Flat color belongs in a lossless format; JPEG rings along every edge. For the dusk surface, archive plus overview:

| `encode` | Size | |
| --- | --- | --- |
| `{"format": "png", "always": true}` | 1.51 MB + 614 KB | as shipped; exact |
| `{"format": "webp", "quality": 100}` | 749 KB + 375 KB | lossless WebP; exact, half the size |
| `{"format": "webp", "quality": 90}` | 486 KB + 157 KB | lossy |
| `{"format": "jpeg", "quality": 90}` | 810 KB + 240 KB | lossy, and no transparency for the lights |

Lossless WebP is the smallest exact choice if your program can decode it. The globe demo reads PNG.

## 6. Check it, and credit the data

```sh
bin/ntmaps-pyramid check recipes/earth/out/mine.provenance.json
```

`check` works offline. It verifies the hashes of the archive and the overview, and that every planned tile is present.

Natural Earth asks for no credit, and suggests "Made with Natural Earth". The job carries that line into the archive and the provenance file.

## Why the lights are a separate picture

City lights drawn into the surface would show in daylight. Baked apart, on a transparent background, a program can add them on the night side only. The globe demo does exactly that: for each moment it works out where the sun is overhead, shades the night side of the surface, and lays the lights over it there.

## Why shapes are sized for a sphere

The styles set `"sizes": "globe"`. A flat picture wrapped round a sphere is stretched unevenly, so a line of even width in the picture thins out toward the poles on the globe. With this setting, widths and radii are pixels at the equator and are scaled elsewhere so that shapes come out round and equally large on the sphere. Leave it out for a picture that stays flat.

The recipe's [README](https://github.com/NimbleTerminal/ntmaps/blob/main/recipes/earth/README.md) records the measurements behind these choices and the hashes the shipped jobs should give.
