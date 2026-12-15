# Whole-Earth images

Jobs for `ntmaps-pyramid` that each bake a tile archive and, as the `overview`,
one picture of the whole Earth in plain latitude and longitude (180° W at the
left edge, 90° N at the top), ready to wrap round a globe.

| Job | Input | Overview |
| --- | --- | --- |
| `bluemarble.json` | NASA Blue Marble Next Generation, topography and bathymetry, December 2004, 21,600 by 10,800 | `bluemarble.overview.jpg` |
| `naturalearth.json` | Natural Earth 1:50m land, lakes, coastline and populated places, drawn with `style.json` | `naturalearth.overview.png` |
| `toon-dusk.json`, `toon-day.json` | Natural Earth at three scales, drawn flat as a cartoon Earth, in two palettes | `toon-dusk.overview.png`, `toon-day.overview.png` |
| `toon-lights.json` | Natural Earth populated places and urban areas on a transparent background | `toon-lights.overview.png` |

```sh
sh recipes/earth/fetch.sh    # inputs into recipes/earth/data, about 142 MB, checksummed
task build-cmds
for job in bluemarble naturalearth toon-dusk toon-day toon-lights; do
  bin/ntmaps-pyramid bake  -no-cache -o recipes/earth/out recipes/earth/$job.json
  bin/ntmaps-pyramid check recipes/earth/out/$job.provenance.json
done
```

The guide's [Make your own cartoon Earth](https://nimbleterminal.github.io/ntmaps/docs/howto/cartoon-earth/)
walks through changing the colors, the place and the layers; this file keeps
the measurements and the hashes.

`sh recipes/earth/fetch.sh basic` downloads only the 37 MB the first two jobs
need. `data/` and `out/` are ignored by git: the inputs are downloaded, not
committed, and neither are the baked files. The pictures shown below are the
only baked output kept in the repository, at half size, so the look can be
judged without running anything: the two surfaces and the lights are the ones
the [`globeview`](../../examples/globeview) example wraps round a globe, and
`preview/` holds the surface with the lights laid over it.

Change `overview.width` and `overview.height` for another size. The overview
does not depend on the plan. The Blue Marble job needs about 0.5 GB of memory
while the picture is decoded.

## The toon Earth

A flat-colored Earth for a renderer that adds its own lighting, atmosphere and
outline: a surface, and the city lights apart from it so that they can glow on
the night side only.

| Dusk | Day | Dusk with the lights laid over |
| --- | --- | --- |
| ![dusk](../../examples/globeview/earth/toon-dusk.png) | ![day](../../examples/globeview/earth/toon-day.png) | ![dusk and lights](preview/toon-dusk-lights.png) |

To see it on a globe, with day and night placed by the sun and the lights on
the night side only: `go -C examples run ./globeview`. Its `-surface` and
`-lights` flags show the overviews you have just baked.

- **Surface** (`toon-dusk`, `toon-day`). Opaque, no lights: an ocean in three
  flat depth bands (shelf, deeper than 200 m, deeper than 3,000 m), one land
  tone, off-white ice sheets and glaciers, Antarctic ice shelves a shade
  darker, lakes in the shelf tone, major rivers from zoom 6, and a dark ink
  line 1.5 pixels wide along coasts and ice shelf fronts at every zoom.
  Country borders are in the style, switched off (`"off": true`).
- **Lights** (`toon-lights`). Transparent PNG. Far out, a disc for each city of
  300,000 people or more, sized and brightened by the square root of its
  population. From zoom 4 the urban-area polygons come in, and from zoom 7
  they carry the picture, so a city becomes its real footprint.
- **The same plan and sizes** in all three jobs, so surface and lights line up
  pixel for pixel: a focus pyramid of 4 by 4 tiles from zoom 0 to 8, which is
  the whole world down to zoom 2, and a 2,048 by 1,024 overview. The example
  focus is 40.7570 N, 73.9862 W; change `plan.focus` for another place.
- **A palette is a file.** `toon-dusk.style.json` and `toon-day.style.json`
  differ only in their colors. Copy one, change the colors, point a copy of
  the job at it, and bake: each takes about two seconds and 450 MB of memory.

| | Dusk | Day |
| --- | --- | --- |
| Shelf, lakes, rivers | `#1b3a55` | `#7fd0e6` |
| Ocean below 200 m | `#12293f` | `#3fa3d6` |
| Ocean below 3,000 m | `#0b1d2e` | `#2580c3` |
| Land | `#465f4f` | `#8fce6a` |
| Ice | `#e6ebe8` | `#ffffff` |
| Ice shelves | `#cfdadb` | `#e3f3f7` |
| Ink | `#04070b` | `#16202b` |
| Lights (`toon-lights.style.json`) | `#ffd980` | |

### Where the data hands over, and where it runs out

Natural Earth comes at three scales, each generalized differently. Layers
carry `min_zoom` and `max_zoom` to hand over: 1:110m at zoom 0 and 1, 1:50m at
zoom 2 to 4, 1:10m from zoom 5. The overview draws the layers of the zoom its
width matches (2,048 pixels is zoom 3, so 1:50m).

Measured on the coastline in the focus block, in pixels of the finer level:

| Hand-over | Typical move | 9 in 10 under | Largest |
| --- | --- | --- | --- |
| 1:110m to 1:50m, zoom 1 to 2 | 0.2 | 1.0 | 7 |
| 1:50m to 1:10m, zoom 4 to 5 | 0.2 | 0.5 | 1.7 |

The second is hidden under the ink line. The first is not everywhere: at zoom
2 the whole world is in view, and a few small islands and narrow inlets that
1:110m leaves out appear, moving the coast by up to 7 pixels there.

1:10m stops adding detail at zoom 8. Its coastline points near the focus are
3.5 pixels apart at zoom 8, 7.5 at zoom 9 and 14 at zoom 10, where coasts
turn into visible straight edges. The pyramid stops at 8; below that a
consumer needs other data.

### Sizes on a sphere

The styles set `"sizes": "globe"`. A picture wrapped round a sphere is
stretched unevenly, so with that setting a stroke width or point radius is in
pixels at the equator and is scaled elsewhere to come out the same size, and
round, on the sphere: in the overview shapes are widened east to west by one
over the cosine of their latitude; in Web Mercator tiles they are enlarged
both ways by the same factor. There is no size in kilometers; this does the
same job for a globe with one setting.

Checked in the 2,048 by 1,024 overviews, by eye at twelve times and by
comparing the first and last columns: no seam or gap at the date line (the
two columns differ in six rows, each where a coast or a depth band meets the
line), and no pinched shapes at either pole. Antarctica's ink line is widened
in the flat picture, as it must be to keep its weight on the sphere.

### Format

Flat color belongs in a lossless format; JPEG rings along every edge. Edges
stay antialiased, which a renderer's texture filtering needs. For the dusk
surface and the lights, archive plus overview:

| `encode` | Surface | Lights | |
| --- | --- | --- | --- |
| `{"format": "png", "always": true}` | 1.51 MB + 614 KB | 379 KB + 53 KB | as shipped; exact; tiles of 256 colors or fewer are indexed (43 and 71 of 117) |
| `{"format": "webp", "quality": 100}` | 749 KB + 375 KB | 178 KB + 23 KB | lossless WebP; exact, half the size |
| `{"format": "webp", "quality": 90}` | 486 KB + 157 KB | 278 KB + 48 KB | lossy; larger than lossless for the lights |
| `{"format": "jpeg", "quality": 90}` | 810 KB + 240 KB | no transparency | lossy; no transparency |

Lossless WebP is the smallest exact choice if the consumer can decode it.

## What the bakes should give

With one Go toolchain and `ntmaps-pyramid` built with `-tags nodynamic`:

| File | Bytes | SHA-256 |
| --- | --- | --- |
| `bluemarble.overview.jpg` | 343,820 | `b2e9e968459ba7c4580861771d79dd541e12fb5d66ea9c64251df3348c362142` |
| `naturalearth.overview.png` | 359,088 | `94e1bf80f85110d56a1c59e5d6dadf955770a1469948d88b507f687afc6a92d6` |
| `toon-dusk.overview.png` | 613,975 | `68b213ca8f58f9cb9bcf949bfca1c74ca5012bc2ac24cb4ed0352c3ca764bb4b` |
| `toon-dusk.pmtiles` | 1,506,267 | `11065f0e8ed49e053472bbe10e2d7ab431ff662e9e5b9deec176e2fbe4fbb8f1` |
| `toon-day.overview.png` | 729,374 | `98a60562169be83273f7814bfb24fddebc489c2cd96282d575a00cc5ac431601` |
| `toon-day.pmtiles` | 1,770,387 | `6f0f42377ba33701adbdf140d58b6d38bcd107addf775742828e3d2a5be29c0d` |
| `toon-lights.overview.png` | 53,359 | `6259cd576e56dac07afb6a35cb9ed8ff95b728b9c1d25c85bd39a8b3297202ee` |
| `toon-lights.pmtiles` | 379,287 | `c64efc4673388d85f0580a6ec4e59f97b86dc55849515679433d9e6fd85b4325` |

`naturalearth.overview.png` was `e9921231…` (359,086 bytes) before a fix to how
shapes are drawn at the edge of a picture; the two differ in two pixels on the
date line, by one level.

## Sources

- **Blue Marble.** NASA Earth Observatory, *Blue Marble Next Generation with
  Topography and Bathymetry*, `world.topo.bathy.200412.3x21600x10800.jpg`.
  NASA imagery is generally not subject to copyright in the United States.
  NASA asks to be acknowledged as the source, and does not allow its imagery
  to be used to suggest that it endorses a product or service. Credit: NASA
  Earth Observatory. It is a cloud-free composite for December, so the
  northern continents are under snow.
- **Natural Earth.** <https://www.naturalearthdata.com>, as GeoJSON from the
  `master` branch of <https://github.com/nvkelso/natural-earth-vector>. Public
  domain, as Natural Earth itself states; "Made with Natural Earth".
  `fetch.sh` records the checksums of the files as retrieved on 2026-11-30;
  `master` moves, so a later download may differ, and the script says so
  rather than using it. The preview pictures are made from this data alone.
