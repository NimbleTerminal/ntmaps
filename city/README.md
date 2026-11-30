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
`OpenRawURL` plus `RawArchive.ExtractCity` in `nimbleterminal.dev/ntmaps/tile/pmtiles`
decodes Mapbox Vector Tiles (Protomaps Basemaps, OpenMapTiles, Shortbread) directly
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
When boundary-straddling buildings extend outside `Bounds`, `Scene.Ground`
expands around them with a 14-meter apron.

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
