# City geometry

Import `nimbleterminal.dev/ntmaps/city` for OSM decoding, local projection,
building extrusion, street geometry, and footprint queries. The package uses
only the Go standard library. Rendering adapters remain in
`examples/internal/cityview`.

```go
data, err := city.Decode(reader) // reads the document's bounds
if err != nil {
    return err
}
scene, err := city.BuildWithOptions(data, city.DefaultHeightPolicy(), city.BuildOptions{
    MaxBuildings: 10000,
    MaxRoads:     20000,
    MaxTriangles: 1000000,
    MaxHeight:    1500,
})
if err != nil {
    return err
}
blocked := scene.InsideBuilding(city.Vec3{X: 10, Y: 20}, 0.5)
_ = blocked
```

Coordinates are WGS84 latitude/longitude degrees. `Around(center, radius)`
accepts a positive radius in meters using WGS84 meridional and prime-vertical
radii of curvature; bounds must remain within ±85° latitude and may not cross
the antimeridian. `Projection{Origin}.Project` and `Unproject` convert between
geographic coordinates and the local WGS84 East-North tangent plane in meters
(`X = east`, `Y = north`), matching `ENU` and `nt3d`'s Z-up frame. Building
heights remain relative to local ground (`Z = 0`). For 3D georeferencing with
ellipsoidal heights (never orthometric), `Geodetic`, `ECEFToGeodetic`, and `ENU`
convert between WGS84 geodetic coordinates, ECEF meters, and local ENU meters
(plus column-major 4×4 `ENU.Matrix()` for 3D Tiles `transform` chains).

## Sources and offline extracts

`Decode` accepts OSM Map API node references or full Overpass way geometry.
Its JSON document must include
`"bounds":{"south":40.74,"west":-73.991,"north":40.743,"east":-73.987}` or
OSM Map API v0.6 `"bounds":{"minlat":40.74,"minlon":-73.991,"maxlat":40.743,"maxlon":-73.987}`.
Use `DecodeWithBounds(reader, bounds)` to supply or override bounds. For offline
or HTTP-Range vector tile archives (`.pmtiles`), `pmtiles.OpenRaw` /
`OpenRawURL` in `nimbleterminal.dev/ntmaps/tile/pmtiles` plus `vectortiles.Extract`
in `nimbleterminal.dev/ntmaps/city/vectortiles` decodes Mapbox Vector Tiles (Protomaps Basemaps, OpenMapTiles, Shortbread) directly
into a `city.Dataset` without Overpass.

`Client.Fetch(ctx, bounds)` retains the small-area editing Map API provider,
limited to a 1.5 km neighborhood and a 25-second deadline.
`Client.FetchOverpass(ctx, bounds)` explicitly selects Overpass for larger
extracts, with a 60-second server query budget and a 90-second client deadline.
It selects building/building-part ways, highway ways, and building relations,
then recurses to their ways and nodes using
[Overpass QL](https://wiki.openstreetmap.org/wiki/Overpass_API/Overpass_QL).
Set `HTTP`, `Endpoint` (Map API), or `OverpassEndpoint` to customize the client.
There are no retries or automatic fetches on movement.

`NewNTCloudClient(baseURL, token)` configures `Fetch` for the cached NTCloud
`/neighborhood` route. Empty baseURL selects
`https://geo.nimbleterminal.com/v1/geo`; custom roots should end in `/v1/geo`.
The route uses the same bbox order and compact OSM schema, and retains Fetch's
small-neighborhood limit. `Client.Token` is sent as Bearer authentication only
to Fetch's configured Endpoint, never to Overpass. The client does not read
environment variables or set a User-Agent in browsers. The examples wire
`-geo-url`, `NTMAPS_GEO_URL`, and native `NTCLOUD_TOKEN` configuration.

`CompactJSON(reader, bounds)` removes unrelated elements, unreferenced nodes,
and editing metadata. It preserves city tags, relation roles, and referenced
members, and embeds bounds for a later `Decode` or `//go:embed`.
Bounds describe the scene, not a geographic filtering operation: full
footprints and way geometry remain intact. Attribute OSM data to
© OpenStreetMap contributors (ODbL); `Dataset.Attribution` supplies this text.

Decoding is capped at 64 MiB, but does not impose building/road counts or
silently truncate roads. Build budgets apply separately.

## Buildings and queries

Height resolution prefers `height`, then `building:levels` plus roof estimates,
then the policy default (3 meters per floor, 9 meters per building).
`Height.Source` retains the provenance. When `roof:shape` is `pyramidal`,
`gabled`, `skillion`, `hipped` (`half-hipped`), `mansard`, `dome` (`onion`), or
`gambrel` (`RoofPyramidal`, `RoofGabled`, `RoofSkillion`, `RoofHipped`,
`RoofMansard`, `RoofDome`, `RoofGambrel`),
`Height.Eaves` separates the top of the vertical facade walls from the roof
peak `Height.Top` using `roof:height`, `roof:levels`, or a single default roof
level, honoring `roof:direction` (degrees or 16-point compass azimuths) and
`roof:orientation` (`along` or `across`). `MaxHeight` clamps the resolved top;
a base at or above that top resets to ground.

`Volume` retains ID, Name, copied Tags, the cleaned counterclockwise Footprint
(without a duplicated closing point, Z=0), optional clockwise courtyard `Holes`
(Z=0), its three-dimensional Min/Max AABB, Height, and Mesh. Concave simple
rings, either input winding, `multipolygon` courtyard relations (closed or
multi-way stitched `outer` and `inner` rings, extruded with inward-facing
courtyard walls), `type=building` part relations, and `flat` / `pyramidal` /
`gabled` / `skillion` / `hipped` / `mansard` / `dome` / `gambrel` roof meshes
(falling back cleanly to simpler pitched or flat roofs when courtyard holes or
non-chordable concave footprints prevent a single crown) are supported. Building parts take precedence over containing outlines.
The outline way of a `type=building` relation that has parts stays in the
`Dataset`, marked `Building.Outline`: a scene draws the parts in its place,
and `DatasetFootprints` takes the outline, one block per building, and skips
the parts.
When boundary-straddling buildings extend outside `Bounds`, `Scene.Ground`
expands around them with a 14-meter apron.

For callers that build and texture their own facade walls, `ParseRoofShape`
maps an OpenStreetMap `roof:shape` tag to a modeled `RoofShape` (`round`, an
S3DB barrel vault, resolves to `RoofFlat`, not `RoofDome`),
`ParseRoofDirection` parses `roof:direction` compass names or degree azimuths
into degrees clockwise from north in `[0, 360)`, and
`RoofMesh(outer, holes, h)` builds the geometry above `h.Eaves` alone as two
opaque-white meshes without walls below `h.Eaves` or a floor: `roof` (the
pitched or curved roof surfaces, including mansard and gambrel lower curb
slopes) and `ends` (the vertical gable triangles and skillion upper walls above
`h.Eaves`), returning `ok == false` with empty meshes when the shape is flat or
cannot be built for that footprint.

When `BuildOptions.Elevation` (`ElevationFunc`) is supplied, `BuildWithOptions`
subdivides `Scene.Ground` into a `TerrainGrid × TerrainGrid` heightfield mesh
(`Scene.Terrain`, default `32`, max `256`) with smooth central-difference
normals, offsets local `Z` relative to `Scene.Datum` at `Projection.Origin` so
the neighborhood center stays near `Z = 0`, drapes `Scene.Roads` and `Way`
endpoints onto `Scene.GroundElevation(x, y)`, and seats ground-level buildings
onto local terrain elevation (tucking downhill foundations below sloped cells
and sharing a common vertical datum across multi-part building outlines).

`PolygonContains` includes polygon boundaries. `Scene.InsideBuilding` tests
footprint containment (excluding open interior `Volume.Holes` courtyards) and
Euclidean wall clearance in XY against both outer and inner walls, ignoring Z
even for raised parts. A positive margin expands the collision region; negative
margins act as zero. This linear scan is suitable for placing objects or
building a navigation grid; it is not a spatial index.

## Streets

`Dataset.Roads` retains ID, Name, Highway, OneWay, Width (meters), Tags, and
NodeIDs alongside geographic Points. An unspecified width is zero.
`oneway=-1` reverses points and IDs into travel direction.

`Scene.Roads` remains all clipped two-point highway segments for rendering.
Categorized projected `Way` segments are available as `Driveable`, `Footways`,
`Sidewalks`, `Plazas`, and `Crosswalks`:

- Common motor-road highway classes enter Driveable.
- Footways and paths/steps enter Footways; `footway=sidewalk` enters Sidewalks.
- `highway=pedestrian` enters Plazas; these are boundary segments, not filled areas.
- `footway=crossing` (on a footway) or `highway=crossing` enters Crosswalks.
- Living streets enter both Driveable and Footways.

Categories describe highway classes; access restrictions remain in Tags for
callers to interpret. Each segment retains its way metadata and aligned node
IDs. A clipped or unknown endpoint has ID zero; only nonzero IDs should be
used to weld intersection graphs.

`SynthesizeSidewalks(roads)`, also enabled by the BuildOptions flag, creates
approximate two-meter sidewalks parallel to roads (six-meter road width when
missing). Synthetic paths carry no real OSM node IDs. They do not join corners,
avoid obstacles, or establish access rights.
`BuildRibbonMesh(segments, width, zLift, color)` creates upward-facing quads
with butt caps for rendering polylines; it does not join corners.

## World building tiles

`city/worldtiles` and `cmd/ntmaps-buildings` bake Overture Maps buildings
into a 3D Tiles 1.1 dataset for the whole world, of quantised meshes and
Gaussian splats: by default one tileset whose tiles hold both, or, with
`-layout split`, a tileset of each under a root tileset that names both.

1. `scripts/overture-extract.sh` writes one `c_<lon>_<lat>.ndjson.gz` per
   1° cell under `<extract>/<release>/`.
2. `scripts/naip-roofs.py` (optional, continental US) writes a roof colour
   per building to `<extract>/<release>/roofs/` with the same file names.
   See `scripts/naip-roofs.md`.
3. `ntmaps-buildings -extract <extract> -release <release> -out <dir>
   -bounds w,s,e,n -dem <terrarium.pmtiles>` bakes every level-8 cell the
   bounds touch, resumes from per-cell manifests, and rebakes a cell whose
   roof sidecars changed. It then builds the overview levels above the
   cells. Each glb credits exactly the sources of its buildings, and each
   `tileset.json` those of the whole dataset (see [Credits](#credits)). Add
   a `-credit` for each other input, such as roof colours or elevation.
   Subsequent bakes and `-tileset-only` reuse the credit recorded in the
   manifests when neither `-credit` nor `-attribution` is given.
   `-layout single` (the default for a new dataset) or `-layout split`
   chooses the layout below. It is recorded in every cell's manifest and in
   `state/overview.json`: later bakes and `-tileset-only` keep it when the
   flag is omitted, and a run that names the other layout is refused, so
   bake the other layout into a new `-out`.

### Layout

A building is splats from far away and a mesh from the level its size
gives it (12 to 15) down to its leaf. A tile at level L draws the buildings
centred in it: a quantised mesh (`KHR_mesh_quantization`) of those that are
meshes at L, and splats (`KHR_gaussian_splatting` with an SPZ payload) for
the rest, one per occupied square at levels 8 to 11 and per building at 12
to 14. Levels 0 to 7 are the overview, splats alone, so that a country
stays in view from far away and a continent from orbit. The tiles are an
implicit quadtree over the whole globe, refined by replacement: every tile
is a complete picture of its area.

That much is the same in both layouts, and so are the bytes: a tile's mesh
(its vertices and indices) and the SPZ payload of its splats are identical
in the two. What differs is how they are put into glbs and tilesets.

#### Single (the default)

```
<out>/tileset.json
<out>/content/<L>/<x>/<y>.glb              levels 0 to 15
<out>/subtrees/<L>/<x>/<y>.subtree
<out>/state/                               the generator's own: manifests, squares, the overview's record
```

One tileset. A tile's glb holds its mesh and its splats together, so a
viewer swaps both for the tile's children in one step: at no moment is a
tile's area shown with its splats gone and its meshes not yet there. This
is the layout nt3d's reader and `tiles3dview` are best served by
(`tiles3dview -tileset <out> -focus lat,lon`).

A glb is one root node, `ecef`, whose matrix places the tile, over up to
two nodes: `tile`, the mesh, and `splats`, a `POINTS` primitive that
declares the attributes its SPZ payload fills (see CesiumJS below for the
set). Overview and merged tiles (levels 0 to 11) are splats alone, tiles
at 12 to 14 are a mesh, splats or both, and a leaf, like every tile at
level 15, is a mesh alone. The glTF extensions a glb lists say what a
reader needs for that tile:

| glb | `extensionsUsed` | `extensionsRequired` |
| :-- | :-- | :-- |
| mesh alone | `KHR_mesh_quantization` | `KHR_mesh_quantization` |
| mesh and splats | all three | `KHR_mesh_quantization` |
| splats alone | the two splat extensions | the two splat extensions |

So a reader with no splat support still draws the mesh of a mixed tile. A
tile of a mesh alone is the same file as the split layout's mesh glb. Where
a tile's splats need a uniform scale (see the overview levels) the `splats`
node carries it as a 16-element `matrix`; otherwise that node has no
transform.

`tileset.json` declares all three extensions, as used and as required,
through `3DTILES_content_gltf` (which is itself listed in `extensionsUsed`
and, as that extension asks of a 3D Tiles 1.1 tileset, not in
`extensionsRequired`). That declaration is of the tileset, not of a tile:
no glb requires all three, but a client must support all three to load all
of the content, since the tiles of splats alone, every one at levels 0 to
11, require the splat extensions, and the tiles with a mesh the
quantization.

A tile is in the subtrees with content when it has a glb, which is every
tile with something to draw. A tile whose buildings the mesher could not
build (footprints with no usable outline) is there with no content, and
replaces its parent with nothing. Such a footprint, one whose outline is
open or crosses itself, has no splats at the levels above either, so it is
left out at every distance and counted in the report, never drawn from
afar and gone up close. An outline of more than 512 points is simplified
for the mesh, by 0.1 m or as much more as it takes to fit.

#### Split (`-layout split`), for CesiumJS

```
<out>/tileset.json                         the root: both tilesets, as external tilesets
<out>/meshes/tileset.json                  the mesh tileset
<out>/meshes/content/<L>/<x>/<y>.glb       levels 12 to 15
<out>/meshes/subtrees/<L>/<x>/<y>.subtree
<out>/splats/tileset.json                  the splat tileset
<out>/splats/content/<L>/<x>/<y>.glb       levels 0 to 14
<out>/splats/subtrees/<L>/<x>/<y>.subtree
<out>/state/                               the generator's own
```

Two tilesets over the same tiles, and a root that names both. CesiumJS
decides for a whole tileset whether its glbs are splats, so it cannot draw
a tileset that mixes the two kinds; this layout gives it one of each. The
two are implicit quadtrees with the same root region, levels, subtree
layout and geometric errors, both refined by replacement, so each is a
complete picture of its own kind at every level, and a viewer that gives
both the same screen-space error hands over from splats to meshes at the
same camera distance, with no logic of its own.

- **Meshes** (`meshes/`): a tile has content when a building centred in it
  is a mesh at its level. Its glb is one quantised mesh. Levels 0 to 11
  have none.
- **Splats** (`splats/`): a tile's glb holds the splats of the buildings
  that are not yet meshes, and the overview at levels 0 to 7. A tile in
  which every building is a mesh, as every leaf is, is in the tileset with
  no content: under replacement it takes its parent's splats away and puts
  nothing in their place.
- **Root** (`tileset.json`): a tile with no content over the whole globe
  whose two children are `meshes/tileset.json` and `splats/tileset.json`,
  external tilesets with the root's region and geometric error. It refines
  by addition: the children are two halves of one picture and both are
  drawn. It is the one URL for a client that draws both kinds, as nt3d's
  reader does; either tileset's own `tileset.json` opens too.

The same tiles are available in both tilesets; only what has content
differs. A glb is a mesh or splats, never both. Each of the two tilesets
declares the glTF extensions its glbs require through
`3DTILES_content_gltf`.

The caveats are those of two trees that load independently:

- A viewer selects and loads each tileset on its own. While a mesh tile is
  still loading, the splat tileset may already have replaced the splats of
  the same area with a tile that has none, so the hand-over can show
  tile-shaped holes for a moment. The single layout has no such moment.
- CesiumJS is given the two tilesets separately, not the root (see
  CesiumJS below), and is told the same `maximumScreenSpaceError` for both.
- It is more files and requests: two glbs for a tile that holds both
  kinds, three `tileset.json` files and two trees of subtrees.

#### Both

A glb names the bake version without the release (`ntmaps-buildings b6`),
so a tile that a new release leaves unchanged is the same bytes; each
`tileset.json` names the release too.

Buildings without a sampled colour, and those 50 m or taller, take the
median sampled roof colour of their level-8 cell, and the wall a sampled
roof would get, when at least 50 of the cell's footprints were sampled;
otherwise they take the default colours.

### Building features

Every mesh says which building each vertex is of (`EXT_mesh_features`,
attribute `_FEATURE_ID_0`) and its glb has a table with a row per building
(`EXT_structural_metadata`, class `building`), so a viewer can name the
building under the pointer without another request. Neither extension is
required: a reader that knows neither draws the same mesh. Splats have no
features, so a building can be picked from the level where it is a mesh.

| Property | Type | Value |
| --- | --- | --- |
| `id` | 16 `UINT8` | the Overture id (a UUID) as its bytes |
| `name` | `STRING` | the primary name |
| `class` | `STRING` | the Overture class, or the subtype when there is none |
| `height` | `FLOAT32` | metres from the ground to the highest roof, to 0.1 m |
| `height_from` | `STRING` | `recorded`, `floors` (3 m each) or `default` (8 m: none known) |
| `height_source` | `STRING` | the dataset a recorded height is from |
| `outline_source` | `STRING` | the dataset the outline is from |

An empty string is "not known", and a tile leaves out a property none of
its buildings has. A building drawn from its parts is one row, with its own
name and the height of its tallest part. Names and sources need an extract
made by this version of `scripts/overture-extract.sh`; an older one bakes
without them. Baked over the continental United States, the
features made the compressed dataset about 12% larger.

### Leaves

A leaf is a tile with no tiles below it, where every building is a mesh
whatever its size. Every tile at level 15 is one. So is a tile at levels 12
to 14 that holds at most 50 buildings (`worldtiles.LeafBuildings`), so that
open country does not cost three more levels of nearly empty tiles: the
rule is applied from the top down, the coarsest such tile over a building
is its leaf, and the tiles below it do not exist. The tiles above a leaf,
and levels 0 to 11, are what they would be without the rule. A leaf's glb
is a mesh alone; in the split layout that is its glb in `meshes/`, and it
is there with no content in `splats/`. The report and the manifests count
each building's footprints once, at its leaf.

### CesiumJS

CesiumJS (1.148) reads the split layout, whose splat glbs are shaped for
it. It does not read the single layout: its `tileset.json` declares the
splat extensions, by which CesiumJS takes every glb of a tileset to be
splats, and its glbs keep the splats under a root node.

- CesiumJS decides for a whole tileset, from `3DTILES_content_gltf` in its
  `tileset.json`, that every glb is splats. So it is given the two
  tilesets, not the root, with the same `maximumScreenSpaceError`:

  ```js
  const options = { maximumScreenSpaceError: 16 };
  const meshes = await Cesium.Cesium3DTileset.fromUrl(base + "/meshes/tileset.json", options);
  const splats = await Cesium.Cesium3DTileset.fromUrl(base + "/splats/tileset.json", options);
  viewer.scene.primitives.add(meshes);
  viewer.scene.primitives.add(splats);
  ```

- It reads the first node of a splat glb's scene, that node's `matrix` and
  nothing above or beside it. A splat glb is one node whose matrix is the
  whole transform: the tile's place in ECEF, times a uniform scale where
  the tile needs one (see the overview levels). No node has a
  `translation`, `rotation` or `scale`.
- It copies an SPZ payload onto the attributes the primitive declares, and
  takes the harmonics' degree from how many of them name `SH_DEGREE_`. The
  primitive, in both layouts, declares `POSITION`, `COLOR_0`, `KHR_gaussian_splatting:SCALE`,
  `KHR_gaussian_splatting:ROTATION` and the three
  `KHR_gaussian_splatting:SH_DEGREE_1_COEF_*`, each an accessor that counts
  the splats and has no buffer view. It does not declare
  `KHR_gaussian_splatting:OPACITY` or `SH_DEGREE_0_COEF_0`, which the
  ratified `KHR_gaussian_splatting` asks for and which break CesiumJS's
  count: a known departure, to look at again when CesiumJS is upgraded.
- It unpacks SPZ with no change of axes. The payload's positions,
  rotations and harmonics are in the glTF frame of the tile's node as they
  stand (x east, y up, z south), which is also how nt3d reads them.
- Both splat extensions are in a splat glb's `extensionsRequired`.

### Overview levels

A tile at levels 0 to 7, splats alone (in the split layout, a tile of the
splat tileset alone), spans several bake cells, so it is not baked with a
cell. Each cell's bake keeps the squares its level-8 tile was merged into
(`worldtiles.Square`: centre, height above the ellipsoid, built-up area,
spread, block height and colours of one 400 m square) in
`state/overview/8-<x>-<y>.squares.gz`, written with the cell's manifest; a
cell with no buildings keeps none. After the cells, `worldtiles.BuildOverview`
merges them upward: level 7 from the cells' squares into squares of 800 m,
then level 6 (1.6 km), 5 (3.2 km) and 4 (6.4 km), each from the merged
squares of the level below. Levels 3 (12.8 km) to 0 (102.4 km) go on from
those, but their tiles reach around the globe, where one flat plane no
longer follows the ground: their squares are laid out on the planes of the
level-4 tiles below, and each splat is then moved into the coarse tile,
a ball as wide as its square is spread, with its colours turned to match. A tile gets one splat per occupied square, by
the rules of levels 8 to 11, except that a splat is at least an eighth of
its square across, so that a lone building is not too small to see. An SPZ
payload holds a one-sigma size of at most about 379, and these splats are
wider: a tile with a splat too wide for it stores its splats' places and
sizes divided by a power of two (the least that brings the widest to 256
or under) and carries that as a uniform scale in its splat node's matrix
(in the single layout a matrix that is the scale alone, under the node
that places the tile; in the split layout the one node's matrix, the
tile's place times the scale), which a glTF reader applies to both. A tile whose splats all fit has no scale,
and its payload is in metres: every splat tile at levels 8 to 14 except a
level 8 to 11 tile holding a square that spreads over about 390 m one
sigma, in practice a single footprint a kilometre long.

The overview is built from every cell in the dataset that has a manifest,
not only the cells of the run, and recorded in `state/overview.json`. It is
built in full when a run baked a cell, when there is no record, and by
`-tileset-only`; a run that baked nothing keeps it. Overview glbs that are
no longer made are deleted. If the overview fails, the run fails with the
cells baked and in the dataset without levels 0 to 7, and the next run
builds it without baking a cell.

This is bake version 6, in both layouts. Version 5, which v0.8.0 wrote,
gave every tile one credit naming every Overture source. Version 4, which
v0.7.0 wrote, also had no features in its meshes and no overview above
level 4. The vertices, indices and splats of a tile are otherwise what
version 4 made of the same input. A dataset of an earlier version is
refused: bake it again into a new `-out`.

A cell's manifest (`state/cells/8-<x>-<y>.json`) names the dataset's
`layout` and lists each tile with `buildings`, `splats`, `leaf` and its
glb sizes: `bytes`, the one glb of a single dataset's tile, or
`mesh_bytes` and `splat_bytes`, the two of a split dataset's; the sizes of
the other layout are 0. A manifest with no `layout`, written before there
was a choice, is a split dataset's. A dataset with scoped credits records
its `credit`, `table` (the credit table's version) and `extra` (the
`-credit` parts, in order), and each cell's sources in `report.Sources`;
one baked with `-attribution` records its `attribution`.

### Credits

Each glb's `asset.copyright` credits the buildings in it, from the sources
that each building's row and parts name (`sources[].dataset`), by the
credit table in `city/worldtiles/credits.go`. The credit is parts joined
with `; `: OpenStreetMap's if a building is from it, `Overture Maps
Foundation`, the other sources in table order, `Buildings: ODbL`, and then
the `-credit` parts in the order given. A tile whose buildings are all
OpenStreetMap's says

```text
© OpenStreetMap contributors; Overture Maps Foundation; Buildings: ODbL
```

An overview tile credits every cell whose buildings went into it, and each
`tileset.json` the whole dataset: every source of every cell, as the
cells' manifests record them. The report's `credit` line gives the
dataset's credit.

A building whose row names no source, or a source the table does not have,
stops its cell's bake with an error naming the building; fix the extract,
or bake with `-attribution` to write one fixed credit. Compare the table
with [Overture's attribution](https://docs.overturemaps.org/attribution/)
for each new release; a new source is a new row, and a changed table a new
`CreditTableVersion`. A `-credit` part is one line with no `;` and no leading or trailing white
space.

`-attribution` instead writes one fixed credit into every glb and
`tileset.json`, checked against nothing. It is the whole credit, so it is
not given with `-credit`. A run whose credit differs from the one a
dataset's cells were baked with (scoped or fixed, the `-credit` parts or
the credit table) is refused, unless it rebakes those cells with `-force`
and `-bounds` covering them.

### Publishing an Overture, NAIP and Mapterhorn dataset

For a deployment using all three inputs, credit the roof colours and the
elevation on the first bake; later runs keep the credits.

```sh
ntmaps-buildings -extract "$extract" -release "$release" -out "$out" \
  -bounds "$bounds" -dem "$dem" \
  -credit 'Roof colours: USDA NAIP' \
  -credit 'Elevation: © Mapterhorn (mapterhorn.com/attribution)'
```

A dataset's credit contains `; `, so when serving it with ntcloud, let
`ntcloud geo 3dtiles pack` take the credit from `tileset.json`, and do not
pass it in ntcloud's `-tiles3d id=src;attribution=…` spec, which splits on
`;`.

The files a viewer needs are `tileset.json`, `content/` and `subtrees/`,
which the report's `upload` line counts. For a deployment using rclone, set
`remote` to its destination and copy those files after a successful bake.
Never upload `state/`: keep the cell manifests there with the baker for
future runs.

```sh
rclone copy --checksum "$out" "$remote" \
  --include 'tileset.json' --include 'content/**' --include 'subtrees/**'
```

A dataset baked with `-layout split` is uploaded as `tileset.json`,
`meshes/` and `splats/` instead: the three `tileset.json` files, both
content trees and both subtree trees.

```sh
rclone copy --checksum "$out" "$remote" \
  --include 'tileset.json' --include 'meshes/**' --include 'splats/**'
```

## Budgets and remaining limits

`Build` uses default budgets. `BuildWithOptions` accepts MaxBuildings (2,000),
MaxRoads (4,000), MaxTriangles (200,000 building triangles), and MaxHeight
(1,000 meters). Zero selects the default; negative/nonfinite limits fail.
Count budgets fail rather than truncate. Standalone ribbon meshes are outside
the building triangle budget.

Ways and stitched relation rings are limited to 512 source points. Outer and
inner building rings must be closed and simple. Missing nodes, malformed ways,
and incomplete or self-intersecting building relations are recorded through
skipped counts or `Scene.Issues`. Unmodeled curved roof forms (such as `round`
or `saltbox`), courtyard roofs other than `skillion`/`flat`, and nested
island-in-courtyard (`outer` inside `inner`) multipolygons fall back to flat
roofs or are omitted.

Scenes are caller-owned; treat them as immutable when shared with a renderer.
Scene.Scale and Normalize provide uniform centering for chart adapters.

Bearer tokens require HTTPS, and neighborhood redirects cannot change origin.
Native example URL overrides do not receive `NTCLOUD_TOKEN` unless their HTTPS
origin matches `NTMAPS_GEO_TOKEN_ORIGIN` (default: `https://geo.nimbleterminal.com`).
Neighborhood bounds leave the application and may appear in service access logs.
