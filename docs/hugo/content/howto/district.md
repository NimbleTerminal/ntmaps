---
title: "Bake a district of buildings"
weight: 50
---

# Bake a district of buildings

`ntmaps-district` turns building footprints into one glb of flat-roofed blocks for a fly-over: a few square kilometers, on the order of ten thousand buildings, merged into one mesh per grid square so a renderer can cull them.

## 1. Install the command

```sh
go install nimbleterminal.dev/ntmaps/cmd/ntmaps-district@latest
```

## 2. Find the facts about your data

| You need | Flag |
| --- | --- |
| A GeoJSON file of building polygons | `-footprints` |
| The area to keep | `-bounds south,west,north,east` |
| An origin for the local frame: latitude, longitude, height above the WGS84 ellipsoid | `-origin lat,lon,height` |
| The attribute holding roof height above ground, and its unit | `-height-attr`, `-height-unit` (`m`, `ft`, `ftUS`) |
| The attribute holding ground elevation, and its unit | `-ground-attr`, `-ground-unit` |
| The geoid's height above the ellipsoid there | `-geoid-offset` |
| The publisher's credit line | `-attribution` |

Nothing in the code knows a publisher's schema, so you name the attributes. A citywide file is fine: features are read one at a time and only those touching the bounds are kept.

Without `-footprints`, buildings come from OpenStreetMap data: `-osm file`, or `-overpass` to fetch the bounds. A building mapped as an outline with `building:part` pieces becomes one block, the outline's, at the outline's height.

## 3. Bake

```sh
ntmaps-district -footprints buildings.geojson \
    -bounds south,west,north,east -origin lat,lon,height \
    -height-attr ROOF -height-unit ft -ground-attr GROUND -ground-unit ft \
    -geoid-offset -32.6 -vertical-datum NAVD88 \
    -max-triangles 400000 -attribution "…" -o district.glb
```

| Output | Holds |
| --- | --- |
| `district.glb` | a node and mesh per grid square (`-cell`, default 500 m), vertex colors, no textures, the attribution in `asset.copyright` |
| `district.district.json` | the origin, the frame and how it maps onto glTF's axes, the vertical datum and offset, the attribution, the cells and a report |

Both files are deterministic. Each vertex also carries `_RISE`, which is 0 at a building's base and 1 at its roof.

## What the numbers mean

- **Frame.** Positions are meters east, north and up from the origin, so the ground curves away from the plane with distance: 0.5 m at 2.5 km. In the glb, glTF's x is east, y is up and z is south.
- **Heights.** Every height in the output is above the ellipsoid. Source elevations are usually above a geoid, so the geoid offset is added to them: about -32 m in New York, +45 m in Paris.
- **Budget.** Over `-max-triangles`, outlines are simplified by up to 4 m, and then the buildings of least volume are dropped. The report says how far it went and lists footprints that could not be built.
- **Long outlines.** An outline of more than 512 points, such as a stadium's or one traced from a laser survey, is simplified until it fits, budget or not: by 0.1 m if that is enough, by more if not. The report counts them as `long_outlines_simplified`. An outline that crosses itself is left out and listed.

In Go, the same work is `city.ReadFootprints` and `city.BuildDistrict`, and the glb and 3D Tiles writers are in `city/bake`.
