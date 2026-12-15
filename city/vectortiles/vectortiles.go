// Package vectortiles reads a neighborhood for the city package out of an
// archive of vector tiles: Mapbox Vector Tiles in a PMTiles archive, in
// the Protomaps Basemaps, OpenMapTiles or Shortbread schema, or with plain
// OpenStreetMap tags.
//
// It is apart from tile/pmtiles so that reading an archive does not bring
// in the 3D city code, and apart from city so that building a scene does
// not bring in the tile readers.
package vectortiles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// Options configures Extract.
type Options struct {
	// Zoom selects the MVT zoom level to query, clamped to [MinZoom, MaxZoom].
	// Zero selects Header().MaxZoom.
	Zoom int

	// MaxTiles bounds how many MVT tiles one Extract call may read.
	// Zero selects 64.
	MaxTiles int

	// BuildingLayers names the vector layers searched for building footprints
	// and building parts (case-insensitive). Empty selects
	// ["buildings", "building", "building_part"].
	BuildingLayers []string

	// RoadLayers names the vector layers searched for road, street, and path
	// centerlines (case-insensitive). Empty selects ["roads", "transportation", "streets"].
	RoadLayers []string

	// MVTLimits bounds per-tile MVT decoding. Zero fields use the
	// pmtiles.MVTLimits defaults, and no tile may be larger than the
	// archive's own Options.MaxTileBytes.
	MVTLimits pmtiles.MVTLimits
}

// Extract reads the vector tiles of a that cover bounds and
// translates Protomaps Basemaps, OpenMapTiles, Shortbread, and OSM-tagged
// building polygons (including courtyard holes and building parts) and road
// polylines into a city.Dataset ready for city.Build / city.BuildWithOptions.
func Extract(ctx context.Context, a *pmtiles.RawArchive, bounds city.Bounds, opts Options) (city.Dataset, error) {
	if a == nil {
		return city.Dataset{}, errors.New("vectortiles: no archive")
	}
	if a.Header().TileType != pmtiles.TypeMVT {
		return city.Dataset{}, fmt.Errorf("%w: tile type %d is not MVT", pmtiles.ErrUnsupported, a.Header().TileType)
	}
	if err := bounds.Validate(); err != nil {
		return city.Dataset{}, err
	}
	if opts.MaxTiles < 0 {
		return city.Dataset{}, pmtiles.ErrMVTLimit
	}
	maxTiles := opts.MaxTiles
	if maxTiles == 0 {
		maxTiles = 64
	}

	h := a.Header()
	zoom := opts.Zoom
	if zoom <= 0 {
		zoom = int(h.MaxZoom)
	}
	zoom = max(int(h.MinZoom), min(int(h.MaxZoom), zoom))
	if zoom > tile.MaxCoverZoom {
		zoom = tile.MaxCoverZoom
	}

	// Project NW and SE corners of bounds into tile grid coordinates at zoom.
	xWest, yNorth, _ := tile.Project(bounds.North, bounds.West, zoom, 1)
	xEast, ySouth, _ := tile.Project(bounds.South, bounds.East, zoom, 1)
	n := 1 << uint(zoom)
	tx0 := max(0, min(n-1, int(math.Floor(xWest))))
	tx1 := max(0, min(n-1, int(math.Floor(math.Nextafter(xEast, -math.MaxFloat64)))))
	if tx1 < tx0 {
		tx1 = tx0
	}
	ty0 := max(0, min(n-1, int(math.Floor(yNorth))))
	ty1 := max(0, min(n-1, int(math.Floor(math.Nextafter(ySouth, -math.MaxFloat64)))))
	if ty1 < ty0 {
		ty1 = ty0
	}
	tileCount := (tx1 - tx0 + 1) * (ty1 - ty0 + 1)
	if tileCount > maxTiles {
		return city.Dataset{}, fmt.Errorf("vectortiles: bounds span %d MVT tiles at zoom %d (max %d)", tileCount, zoom, maxTiles)
	}

	bLayers := opts.BuildingLayers
	if len(bLayers) == 0 {
		bLayers = []string{"buildings", "building", "building_part"}
	}
	rLayers := opts.RoadLayers
	if len(rLayers) == 0 {
		rLayers = []string{"roads", "transportation", "streets"}
	}
	matchLayer := func(name string, targets []string) bool {
		for _, t := range targets {
			if strings.EqualFold(name, t) {
				return true
			}
		}
		return false
	}

	mvtLimits := opts.MVTLimits

	out := city.Dataset{
		Attribution: "© OpenStreetMap contributors (ODbL)",
		Bounds:      bounds,
	}
	if metaBytes, err := a.Metadata(); err == nil && len(metaBytes) > 0 {
		var meta struct {
			Name        string `json:"name"`
			Attribution string `json:"attribution"`
		}
		if json.Unmarshal(metaBytes, &meta) == nil {
			if nm := plainAttribution(meta.Name); nm != "" {
				out.Name = nm
			}
			if attr := plainAttribution(meta.Attribution); attr != "" {
				out.Attribution = attr
			}
		}
	}

	type seenBuilding struct {
		lat, lon float64
	}
	seenByID := map[uint64][]seenBuilding{}
	usedIDs := map[string]int{}
	uniqueID := func(base string) string {
		usedIDs[base]++
		if usedIDs[base] == 1 {
			return base
		}
		return fmt.Sprintf("%s#%d", base, usedIDs[base])
	}

	nodeTable := map[[2]int64]int64{}
	var nextNodeID int64 = 1
	internNode := func(c city.Coordinate) int64 {
		key := [2]int64{
			int64(math.Round(c.Lat * 1e6)),
			int64(math.Round(c.Lon * 1e6)),
		}
		if id, ok := nodeTable[key]; ok {
			return id
		}
		id := nextNodeID
		nextNodeID++
		nodeTable[key] = id
		return id
	}

	var seq int
	for ty := ty0; ty <= ty1; ty++ {
		for tx := tx0; tx <= tx1; tx++ {
			id := tile.ID{Z: zoom, X: tx, Y: ty}
			vt, err := a.ReadMVTWithLimits(ctx, id, mvtLimits)
			if errors.Is(err, tile.ErrNotFound) {
				continue
			}
			if err != nil {
				return city.Dataset{}, fmt.Errorf("pmtiles: read MVT %d/%d/%d: %w", id.Z, id.X, id.Y, err)
			}

			for _, layer := range vt.Layers {
				extent := layer.Extent
				if extent == 0 {
					extent = 4096
				}
				isBuildingLayer := matchLayer(layer.Name, bLayers)
				isRoadLayer := matchLayer(layer.Name, rLayers)
				if !isBuildingLayer && !isRoadLayer {
					continue
				}

				for _, feat := range layer.Features {
					if isBuildingLayer && feat.Type == pmtiles.MVTGeomPolygon {
						tags, isPart, skip := translateMVTBuildingTags(layer.Name, feat.Tags)
						if skip {
							continue
						}
						for _, poly := range feat.Polygons {
							outer, ok := projectMVTRing(id, extent, poly.Outer)
							if !ok {
								out.SkippedWays++
								continue
							}
							if !ringIntersectsBounds(outer, bounds) {
								continue
							}
							cLat, cLon := ringAverageLatLon(outer)
							if feat.ID != 0 {
								dedupKey := feat.ID<<1 | boolBit(isPart)
								dup := false
								for _, prev := range seenByID[dedupKey] {
									if math.Abs(prev.lat-cLat) < 1.5e-5 && math.Abs(prev.lon-cLon) < 1.5e-5 {
										dup = true
										break
									}
								}
								if dup {
									continue
								}
								seenByID[dedupKey] = append(seenByID[dedupKey], seenBuilding{lat: cLat, lon: cLon})
							}

							var holes [][]city.Coordinate
							validHoles := true
							for _, hr := range poly.Holes {
								hc, hOK := projectMVTRing(id, extent, hr)
								if !hOK {
									validHoles = false
									break
								}
								holes = append(holes, hc)
							}
							if !validHoles {
								out.SkippedWays++
								continue
							}

							seq++
							baseID := fmt.Sprintf("mvt/%d/%d/%d/%d", id.Z, id.X, id.Y, seq)
							if feat.ID != 0 {
								if isPart {
									baseID = fmt.Sprintf("part/%d", feat.ID)
								} else {
									baseID = fmt.Sprintf("way/%d", feat.ID)
								}
							}
							out.Buildings = append(out.Buildings, city.Building{
								ID:        uniqueID(baseID),
								Footprint: outer,
								Holes:     holes,
								Tags:      cloneStringMap(tags),
								Part:      isPart,
							})
						}
					}

					if isRoadLayer && feat.Type == pmtiles.MVTGeomLineString {
						hw, name, oneWay, reverse, width, rTags, ok := translateMVTRoadTags(feat.Tags)
						if !ok {
							continue
						}
						for _, line := range feat.Lines {
							clippedPolys := clipMVTLineToTile(line, float64(extent))
							for _, cl := range clippedPolys {
								if len(cl) < 2 || len(cl) > 512 {
									continue
								}
								pts := make([]city.Coordinate, 0, len(cl))
								for _, p := range cl {
									lat, lon := pmtiles.MVTProjectExact(id, float64(extent), p[0], p[1])
									c := city.Coordinate{Lat: lat, Lon: lon}
									if !c.Valid() {
										pts = nil
										break
									}
									if len(pts) == 0 || pts[len(pts)-1] != c {
										pts = append(pts, c)
									}
								}
								if len(pts) < 2 || !lineIntersectsBounds(pts, bounds) {
									continue
								}
								if reverse {
									for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
										pts[i], pts[j] = pts[j], pts[i]
									}
								}
								nodeIDs := make([]int64, len(pts))
								for i, c := range pts {
									nodeIDs[i] = internNode(c)
								}
								seq++
								baseID := fmt.Sprintf("road/%d/%d/%d/%d", id.Z, id.X, id.Y, seq)
								if feat.ID != 0 {
									baseID = fmt.Sprintf("way/%d", feat.ID)
								}
								out.Roads = append(out.Roads, city.Road{
									ID:      uniqueID(baseID),
									Name:    name,
									Highway: hw,
									OneWay:  oneWay,
									Width:   width,
									Points:  pts,
									NodeIDs: nodeIDs,
									Tags:    cloneStringMap(rTags),
								})
							}
						}
					}
				}
			}
		}
	}
	return out, nil
}

func projectMVTRing(id tile.ID, extent uint32, ring []pmtiles.MVTPoint) ([]city.Coordinate, bool) {
	if len(ring) < 4 || len(ring) > 512 {
		return nil, false
	}
	pts := make([]city.Coordinate, 0, len(ring))
	for _, p := range ring {
		lat, lon := pmtiles.MVTProject(id, extent, p)
		c := city.Coordinate{Lat: lat, Lon: lon}
		if !c.Valid() {
			return nil, false
		}
		if len(pts) == 0 || pts[len(pts)-1] != c {
			pts = append(pts, c)
		}
	}
	if len(pts) < 3 {
		return nil, false
	}
	if pts[0] != pts[len(pts)-1] {
		pts = append(pts, pts[0])
	}
	if len(pts) < 4 || len(pts) > 512 {
		return nil, false
	}
	return pts, true
}

func ringIntersectsBounds(ring []city.Coordinate, b city.Bounds) bool {
	minLat, maxLat := ring[0].Lat, ring[0].Lat
	minLon, maxLon := ring[0].Lon, ring[0].Lon
	for _, c := range ring[1:] {
		minLat, maxLat = min(minLat, c.Lat), max(maxLat, c.Lat)
		minLon, maxLon = min(minLon, c.Lon), max(maxLon, c.Lon)
	}
	return maxLat >= b.South && minLat <= b.North && maxLon >= b.West && minLon <= b.East
}

func lineIntersectsBounds(pts []city.Coordinate, b city.Bounds) bool {
	minLat, maxLat := pts[0].Lat, pts[0].Lat
	minLon, maxLon := pts[0].Lon, pts[0].Lon
	for _, c := range pts[1:] {
		minLat, maxLat = min(minLat, c.Lat), max(maxLat, c.Lat)
		minLon, maxLon = min(minLon, c.Lon), max(maxLon, c.Lon)
	}
	return maxLat >= b.South && minLat <= b.North && maxLon >= b.West && minLon <= b.East
}

func ringAverageLatLon(ring []city.Coordinate) (lat, lon float64) {
	n := len(ring)
	if n > 1 && ring[0] == ring[n-1] {
		n--
	}
	for i := 0; i < n; i++ {
		lat += ring[i].Lat
		lon += ring[i].Lon
	}
	return lat / float64(n), lon / float64(n)
}

// clipMVTLineToTile clips a tile-space polyline to [0, extent] × [0, extent]
// so road segments extending into MVT tile buffers do not overlap across adjacent tiles.
func clipMVTLineToTile(line []pmtiles.MVTPoint, extent float64) [][][2]float64 {
	var polylines [][][2]float64
	var cur [][2]float64

	samePt := func(a, b [2]float64) bool {
		return math.Abs(a[0]-b[0]) <= 1e-6 && math.Abs(a[1]-b[1]) <= 1e-6
	}

	for i := 1; i < len(line); i++ {
		x0, y0 := float64(line[i-1].X), float64(line[i-1].Y)
		x1, y1 := float64(line[i].X), float64(line[i].Y)
		cx0, cy0, cx1, cy1, ok := liangBarsky(x0, y0, x1, y1, 0, 0, extent, extent)
		if !ok {
			if len(cur) >= 2 {
				polylines = append(polylines, cur)
			}
			cur = nil
			continue
		}
		p0 := [2]float64{cx0, cy0}
		p1 := [2]float64{cx1, cy1}
		if samePt(p0, p1) {
			continue
		}
		if len(cur) == 0 {
			cur = [][2]float64{p0, p1}
		} else if samePt(cur[len(cur)-1], p0) {
			cur = append(cur, p1)
		} else {
			if len(cur) >= 2 {
				polylines = append(polylines, cur)
			}
			cur = [][2]float64{p0, p1}
		}
	}
	if len(cur) >= 2 {
		polylines = append(polylines, cur)
	}
	return polylines
}

func liangBarsky(x0, y0, x1, y1, xmin, ymin, xmax, ymax float64) (cx0, cy0, cx1, cy1 float64, ok bool) {
	dx, dy := x1-x0, y1-y0
	t0, t1 := 0.0, 1.0
	clip := func(p, q float64) bool {
		if p == 0 {
			return q >= 0
		}
		r := q / p
		if p < 0 {
			if r > t1 {
				return false
			}
			if r > t0 {
				t0 = r
			}
		} else {
			if r < t0 {
				return false
			}
			if r < t1 {
				t1 = r
			}
		}
		return true
	}
	if !clip(-dx, x0-xmin) || !clip(dx, xmax-x0) || !clip(-dy, y0-ymin) || !clip(dy, ymax-y0) {
		return 0, 0, 0, 0, false
	}
	return x0 + t0*dx, y0 + t0*dy, x0 + t1*dx, y0 + t1*dy, true
}

func translateMVTBuildingTags(layerName string, src map[string]pmtiles.MVTValue) (tags map[string]string, isPart bool, skip bool) {
	if hide, ok := src["hide_3d"]; ok {
		if b, bOK := hide.Bool(); bOK && b {
			// OpenMapTiles sets hide_3d=true on footprints superseded by building_part features;
			// city.Build already handles part-inside-outline superseding geometrically, so only
			// skip if explicitly non-building underground infrastructure.
			_ = b
		}
	}
	if loc := strings.ToLower(tagStr(src, "location")); loc == "underground" {
		return nil, false, true
	}

	tags = make(map[string]string, 8)
	kind := strings.ToLower(firstMVTStr(src, "pmap:kind", "kind", "class", "type"))
	partVal := strings.ToLower(firstMVTStr(src, "building:part", "part"))
	if strings.EqualFold(layerName, "building_part") || kind == "building_part" || (partVal != "" && partVal != "no" && partVal != "false") {
		isPart = true
		tags["building:part"] = "yes"
	} else {
		if bVal := firstMVTStr(src, "building"); bVal != "" && bVal != "no" {
			tags["building"] = bVal
		} else if kind != "" && kind != "building" {
			tags["building"] = kind
		} else {
			tags["building"] = "yes"
		}
	}

	setNumTag := func(dstKey string, keys ...string) {
		for _, k := range keys {
			if v, ok := src[k]; ok {
				if f, fOK := v.Float64(); fOK && f > 0 {
					tags[dstKey] = strconv.FormatFloat(f, 'f', -1, 64)
					return
				}
				if s := strings.TrimSpace(v.String()); s != "" {
					tags[dstKey] = s
					return
				}
			}
		}
	}
	setStrTag := func(dstKey string, keys ...string) {
		if s := firstMVTStr(src, keys...); s != "" {
			tags[dstKey] = s
		}
	}

	setNumTag("height", "height", "render_height")
	setNumTag("min_height", "min_height", "render_min_height")
	setNumTag("building:levels", "building:levels", "levels")
	setNumTag("building:min_level", "building:min_level", "min_levels", "min_level")
	setStrTag("roof:shape", "roof:shape", "roof_shape")
	setNumTag("roof:height", "roof:height", "roof_height")
	setNumTag("roof:levels", "roof:levels", "roof_levels")
	setStrTag("roof:direction", "roof:direction", "roof_direction")
	setStrTag("roof:orientation", "roof:orientation", "roof_orientation")
	setStrTag("building:colour", "building:colour", "building:color", "colour", "color")
	setStrTag("building:material", "building:material", "facade:material", "material")
	setStrTag("roof:colour", "roof:colour", "roof:color", "roof_colour", "roof_color")
	setStrTag("roof:material", "roof:material", "roof_material")
	setStrTag("name", "name", "name:en")
	return tags, isPart, false
}

func translateMVTRoadTags(src map[string]pmtiles.MVTValue) (highway, name string, oneWay, reverse bool, width float64, tags map[string]string, ok bool) {
	kind := strings.ToLower(firstMVTStr(src, "highway", "pmap:kind", "kind", "class"))
	detail := strings.ToLower(firstMVTStr(src, "pmap:kind_detail", "kind_detail", "subclass", "service"))

	// Exclude rail, ferry, aerialway, and underground transit lines.
	switch kind {
	case "rail", "railway", "transit", "ferry", "aerialway", "pier", "piste":
		return "", "", false, false, 0, nil, false
	}
	switch detail {
	case "rail", "subway", "light_rail", "tram", "monorail", "funicular", "ferry":
		return "", "", false, false, 0, nil, false
	}

	isRamp := false
	if r, exists := src["ramp"]; exists {
		if b, bOK := r.Bool(); bOK && b {
			isRamp = true
		} else if i, iOK := r.Int64(); iOK && i != 0 {
			isRamp = true
		}
	}

	tags = make(map[string]string, 4)
	switch kind {
	case "motorway", "trunk", "primary", "secondary", "tertiary",
		"motorway_link", "trunk_link", "primary_link", "secondary_link", "tertiary_link",
		"residential", "unclassified", "living_street", "service", "pedestrian",
		"footway", "steps", "path", "cycleway", "track", "crossing", "road":
		highway = kind
		if isRamp && !strings.HasSuffix(highway, "_link") {
			switch highway {
			case "motorway", "trunk", "primary", "secondary", "tertiary":
				highway += "_link"
			}
		}
	case "highway": // Protomaps highway class
		switch detail {
		case "motorway", "trunk", "motorway_link", "trunk_link":
			highway = detail
		default:
			highway = "motorway"
		}
	case "major_road": // Protomaps major_road
		switch detail {
		case "primary", "secondary", "tertiary", "trunk",
			"primary_link", "secondary_link", "tertiary_link", "trunk_link":
			highway = detail
		default:
			highway = "primary"
		}
	case "medium_road":
		if detail != "" {
			highway = detail
		} else {
			highway = "secondary"
		}
	case "minor_road", "minor", "street", "street_limited":
		switch detail {
		case "residential", "unclassified", "living_street", "service", "track":
			highway = detail
		default:
			highway = "residential"
		}
	case "other":
		switch detail {
		case "service", "track", "living_street", "footway", "path":
			highway = detail
		default:
			highway = "service"
		}
	default:
		if kind == "" && detail != "" {
			highway = detail
		} else {
			return "", "", false, false, 0, nil, false
		}
	}

	// Preserve sidewalk and crosswalk sub-classifications for city/spatial.go.
	switch detail {
	case "sidewalk":
		highway = "footway"
		tags["footway"] = "sidewalk"
	case "crossing":
		if highway == "footway" || highway == "path" {
			tags["footway"] = "crossing"
		} else {
			highway = "crossing"
		}
	case "pedestrian", "steps", "cycleway", "footway":
		if highway == "path" {
			highway = detail
		}
	}
	if fw := strings.ToLower(tagStr(src, "footway")); fw == "sidewalk" || fw == "crossing" {
		tags["footway"] = fw
	}

	tags["highway"] = highway
	name = firstMVTStr(src, "name", "name:en", "ref")
	if name != "" {
		tags["name"] = name
	}

	if ow, exists := src["oneway"]; exists {
		switch {
		case ow.Kind == pmtiles.MVTBool:
			if b, _ := ow.Bool(); b {
				oneWay = true
				tags["oneway"] = "yes"
			}
		case ow.Kind == pmtiles.MVTInt || ow.Kind == pmtiles.MVTSInt:
			iv, _ := ow.Int64()
			if iv == 1 {
				oneWay = true
				tags["oneway"] = "yes"
			} else if iv == -1 {
				oneWay = true
				reverse = true
				tags["oneway"] = "-1"
			}
		default:
			s := strings.ToLower(strings.TrimSpace(ow.String()))
			if s == "yes" || s == "1" || s == "true" {
				oneWay = true
				tags["oneway"] = "yes"
			} else if s == "-1" || s == "reverse" {
				oneWay = true
				reverse = true
				tags["oneway"] = "-1"
			}
		}
	}

	if wv, exists := src["width"]; exists {
		if wf, wOK := wv.Float64(); wOK && wf > 0 && wf <= 100 {
			width = wf
			tags["width"] = strconv.FormatFloat(wf, 'f', -1, 64)
		}
	}
	return highway, name, oneWay, reverse, width, tags, true
}

func tagStr(src map[string]pmtiles.MVTValue, key string) string {
	if v, ok := src[key]; ok {
		return strings.TrimSpace(v.String())
	}
	return ""
}

func firstMVTStr(src map[string]pmtiles.MVTValue, keys ...string) string {
	for _, k := range keys {
		if s := tagStr(src, k); s != "" {
			return s
		}
	}
	return ""
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func boolBit(v bool) uint64 {
	if v {
		return 1
	}
	return 0
}

// maxAttribution bounds an archive's name and credit, in characters.
const maxAttribution = 500

// plainAttribution makes an archive's name or credit one line of printable
// text: it is shown on a terminal, and an archive someone else made could
// otherwise put escape sequences on the screen.
func plainAttribution(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxAttribution {
		s = string(r[:maxAttribution]) + "…"
	}
	return s
}
