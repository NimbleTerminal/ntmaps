# Bundled neighborhood data

Three compact OpenStreetMap extracts and a zoom-14 Terrarium elevation archive
live under `../internal/cityview/`:

1. `../internal/cityview/neighborhood.json` — Flatiron, Manhattan, downloaded on
   2026-10-18 (default in `cityview3d`, pre-seeded in `explorer`):
   - South: 40.7400; west: -73.9910
   - North: 40.7430; east: -73.9870
   - Source request:
     https://api.openstreetmap.org/api/0.6/map.json?bbox=-73.9910,40.7400,-73.9870,40.7430

2. `../internal/cityview/stamford.json` — Downtown Stamford, Connecticut,
   downloaded on 2026-11-27 (`-stamford` in `cityview3d`, pre-seeded in `explorer`):
   - South: 41.0445; west: -73.5444
   - North: 41.0485; east: -73.5392
   - Source request:
     https://api.openstreetmap.org/api/0.6/map.json?bbox=-73.5444,41.0445,-73.5392,41.0485

3. `../internal/cityview/heidelberg.json` — Heidelberg Castle & Altstadt,
   Germany, downloaded on 2026-11-28 (`-heidelberg` in `cityview3d`, pre-seeded
   with automatic 3D terrain in `explorer`):
   - South: 49.4094; west: 8.7102
   - North: 49.4130; east: 8.7158
   - Source request:
     https://api.openstreetmap.org/api/0.6/map.json?bbox=8.7102,49.4094,8.7158,49.4130

4. `../internal/cityview/terrain.pmtiles` — Seven zoom-14 Terrarium RGB PNG
   elevation tiles covering the Flatiron, Stamford, and Heidelberg neighborhoods
   for offline 3D terrain (`-dem bundled` / `-heidelberg` in `cityview3d`, and
   `T` / `Heidelberg Castle` in `explorer`). Terrain data: Mapzen, USGS 3DEP,
   SRTM, GMTED, ETOPO1 (https://registry.opendata.aws/terrain-tiles/).

Each extract retains building/building-part and highway ways, their node
coordinates, building relations, and source tags. Unrelated objects and edit
metadata were removed with `city.CompactJSON`. Ways touching the query may
extend beyond its rectangle (`Scene.Ground` expands with a 14 m apron around
boundary-straddling buildings). Road segments are clipped to the rectangle when
the scene is built.

Data © OpenStreetMap contributors, available under the Open Database License
(ODbL): https://www.openstreetmap.org/copyright

This is geographic source data, distinct from the repository's software license.
The viewer displays its attribution. Geometry is an approximation from available
tags, with no terrain or photographic facade textures. A default height is not a
measurement. Building `multipolygon` courtyard relations and `type=building`
part groups are extruded; incomplete or malformed footprints and relations are
omitted and reported in the HUD.

## Exporting the built scene

`-export`, `-export-glb`, and `-export-3dtiles` write the extruded scene
headlessly and exit without opening a terminal or a GPU device:

    go -C examples run ./cityview3d -export /tmp/flatiron.obj
    go -C examples run ./cityview3d -heidelberg -export-glb /tmp/heidelberg.glb
    go -C examples run ./cityview3d -heidelberg -export-3dtiles /tmp/heidelberg-3dtiles

They work with `-file`, `-vector-pmtiles`, `-stamford`, `-heidelberg`, `-osm`,
and `-dem` too:

- `-export FILE.obj` writes a Wavefront OBJ file with one object per building
  (`building <osm id>`), a `ground` quad (or terrain mesh), and a width-scaled
  `roads` ribbon mesh in east/north/up meters about the center of the bounds,
  with vertex colors (`nt3d`'s toon demo embeds an export of the bundled
  neighborhood).
- `-export-glb FILE.glb` writes a single binary glTF 2.0 model with named
  `ground`, `buildings`, and `roads` nodes, architectural facade/roof vertex
  colors (with ground-contact ambient occlusion), analytical normals, and
  OpenStreetMap attribution in `asset.copyright`.
- `-export-3dtiles DIR` bakes a multi-LOD OGC 3D Tiles 1.1 directory in WGS84
  ECEF coordinates (`tileset.json`, a simplified OBB-massing `coarse.glb` root
  with `refine: "REPLACE"`, and quadrant `nw.glb` / `ne.glb` / `sw.glb` /
  `se.glb` leaf tiles), ready to stream in `tiles3dview -tileset DIR` or serve
  from `ntcloud-geo`. Heights are ellipsoidal, as 3D Tiles requires: the
  ground's elevation plus the EGM96 geoid's height. Export again any tileset
  made before that change, or `tiles3dview`'s DEM ground is off from it by
  the local geoid height (about 48 m in Heidelberg).

All three exports produce identical bytes on every run for the same source and
preserve the OpenStreetMap attribution above; anything redistributing the files
must keep it.
