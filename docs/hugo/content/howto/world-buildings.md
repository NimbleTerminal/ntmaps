---
title: "Bake world building tiles"
weight: 55
---

# Bake world building tiles

`ntmaps-buildings` turns Overture Maps buildings into a 3D Tiles 1.1 dataset.
Start with one area and add others to the same output directory. The viewer
shows Gaussian splats at a distance and switches to building meshes up close.
For a single GLB from your own footprints, see [Bake a district](../district/).

## 1. Prepare the tools

Run `task build` from the repository root to build the baker and viewer in
`bin/`. The extract script also needs DuckDB 1.3 or newer on your path and
network access to the public Overture bucket. If you already have the
extracts, you can install just the baker with
`go install nimbleterminal.dev/ntmaps/cmd/ntmaps-buildings@latest`.

## 2. Extract the buildings

This example opens over Stamford, Connecticut. Both commands take bounds in
**west, south, east, north** order. The baker takes whole level-8 cells and
reads a margin around each one to include building parts across the edges.
The larger extract box covers the four one-degree files needed here.

```sh
release=2026-11-18.0
scripts/overture-extract.sh -release "$release" \
  -bounds -75,40,-73,42 -out extract
```

Each file goes under `extract/$release/`. The download can take several
minutes per file. Rerun the command to resume. For another area, check the
baker's opening `needs` line for the required files.

## 3. Bake and inspect

```sh
bin/ntmaps-buildings -extract extract -release "$release" \
  -bounds -73.56,41.04,-73.52,41.07 -out buildings
bin/ntmaps-tiles3dview -tileset buildings -focus 41.0534,-73.5387 -dem none
```

Click a building to see its name, use, height and sources. Only buildings
drawn as meshes can be picked, so zoom in first.

The viewer takes **latitude, longitude** for `-focus`. The example places
buildings at mean sea level. For terrain, pass the same Terrarium PMTiles
archive to both commands with `-dem`. For sampled roof colors, run
`scripts/naip-roofs.py` before baking as described in `scripts/naip-roofs.md`.
Each tile credits the sources of its buildings. On the first bake, add a
`-credit` for each other input, such as `-credit 'Roof colours: USDA NAIP'`.

## 4. Resume or publish

Rerun the bake to skip completed cells and rebuild those with changed roof
sidecars. A cell baked with `-allow-missing` while one of its extract files
did not exist is rebuilt once the file is there. Use `-force` for changed
extracts or elevation data.

`-bounds` ends at its east and north edges: a box that stops exactly on a
cell boundary, which whole and half degrees often are, bakes nothing beyond
it. To change the
credit, include every affected cell in `-bounds` and pass `-force` with
the new `-credit` parts. If that run fails, correct the error and repeat
the same command before publishing. Completed cells may already carry the
new credit.

To rebuild the overview and indexes from saved cells, run

```sh
bin/ntmaps-buildings -out buildings -release "$release" -tileset-only
```

Choose the layout on the first bake. Use a fresh output directory for a
different layout, Overture release, or bake version.

| Layout | Viewer | Files to publish after a successful bake |
| --- | --- | --- |
| `single` (default) | `tiles3dview` | `tileset.json`, `content/`, `subtrees/` |
| `-layout split` | CesiumJS | `tileset.json`, `meshes/`, `splats/` |

Keep `state/` locally for later bakes. Both layouts open at the top-level
`tileset.json`.

A dataset's credit contains `; `. To serve it with ntcloud, let
`ntcloud geo 3dtiles pack` take the credit from `tileset.json`, and do not
pass it in ntcloud's `-tiles3d id=src;attribution=…` spec, which splits on
`;`.
