package worldtiles

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"nimbleterminal.dev/ntmaps/city"
)

// Height rule applied to every building and part, first match wins: a
// recorded height of 1 to 1000 m; else num_floors (at least 1) times
// MetersPerFloor, up to 1000 m; else DefaultHeight. Assemble gives a part
// that falls through to DefaultHeight its building's height instead, when
// the building's is recorded or from floors.
const (
	DefaultHeight  = 8.0
	MetersPerFloor = 3.0

	minRecordedHeightM = 1.0
	maxRecordedHeightM = 1000.0

	// maxExtractLine is the longest NDJSON row accepted. Large
	// multipolygons (airports, campuses) run to many megabytes.
	maxExtractLine = 64 << 20

	// metersPerDegree is one degree of latitude on a sphere of the mean
	// Earth radius, 6371008.8 m.
	metersPerDegree = 6371008.8 * math.Pi / 180
)

// Feature is one extract row, as written by the DuckDB extract: JSON keys id,
// type ("building" or "building_part"), building_id, height, min_height,
// num_floors, is_underground, has_parts, subtype, class, name, sources
// (dataset names), outline_source, height_source and geometry (GeoJSON
// Polygon or MultiPolygon, lon/lat). An extract made before name,
// outline_source and height_source were added reads with none of them.
type Feature struct {
	ID, Type, BuildingID    string
	Height, MinHeight       *float64
	NumFloors               *int
	IsUnderground, HasParts bool
	Name                    string // the primary name
	Class                   string // class, or subtype when there is no class
	Sources                 []string
	OutlineSource           string                // the dataset the outline is from, also when it is the row's only one
	HeightSource            string                // the dataset the recorded height is from, when it is not the outline's
	Polygons                [][][]city.Coordinate // each polygon: outer ring then holes, rings closed
}

// HeightRule says which step of the height rule produced a height.
type HeightRule uint8

const (
	HeightRecorded HeightRule = iota // the row's height
	HeightFloors                     // num_floors times MetersPerFloor
	HeightDefault                    // DefaultHeight
)

// ResolveHeight applies the height rule to a feature. A height outside
// [1, 1000] m (or NaN) is not recorded: it falls through to the floor
// count, then to DefaultHeight. A floor count that would make the building
// taller than 1000 m falls through to DefaultHeight too.
func ResolveHeight(f Feature) (meters float64, rule HeightRule) {
	if h := f.Height; h != nil && *h >= minRecordedHeightM && *h <= maxRecordedHeightM {
		return *h, HeightRecorded
	}
	if f.NumFloors != nil && *f.NumFloors >= 1 {
		if h := float64(*f.NumFloors) * MetersPerFloor; h <= maxRecordedHeightM {
			return h, HeightFloors
		}
	}
	return DefaultHeight, HeightDefault
}

// ReadReport counts what ReadExtract saw. Rows is every non-blank line
// read, including the skipped ones. Sources counts, per dataset name, the
// kept rows that name it.
type ReadReport struct {
	Rows, Kept, SkippedBadGeometry, SkippedUnderground int
	Sources                                            map[string]int
}

// extractRow is the JSON shape of one row. The numbers are pointers so that
// null and absent both read as "not given"; num_floors is a float because
// the extract may write 4.0.
type extractRow struct {
	ID            string   `json:"id"`
	Type          string   `json:"type"`
	BuildingID    string   `json:"building_id"`
	Height        *float64 `json:"height"`
	MinHeight     *float64 `json:"min_height"`
	NumFloors     *float64 `json:"num_floors"`
	IsUnderground bool     `json:"is_underground"`
	HasParts      bool     `json:"has_parts"`
	Subtype       string   `json:"subtype"`
	Class         string   `json:"class"`
	Name          string   `json:"name"`
	Sources       []string `json:"sources"`
	OutlineSource string   `json:"outline_source"`
	HeightSource  string   `json:"height_source"`
	Geometry      *struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
	} `json:"geometry"`
}

// ReadExtract reads newline-delimited JSON rows (already decompressed) and
// calls fn with each kept one, in input order. Blank lines are ignored. A
// row that is not valid JSON, or the stream ending in the middle of a row, is
// an error, as is an error from fn; the report so far is returned with it.
// Underground rows and rows with missing, non-polygon or degenerate geometry
// are skipped and counted. Rings are closed if they are not already; a ring
// with fewer than 4 points once closed, or any coordinate outside lon +-180
// and lat +-90, makes its polygon degenerate, and a MultiPolygon keeps its
// other polygons. Lines up to 64 MiB are read.
func ReadExtract(r io.Reader, fn func(Feature) error) (ReadReport, error) {
	rep := ReadReport{Sources: map[string]int{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxExtractLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		rep.Rows++
		var row extractRow
		if err := json.Unmarshal(line, &row); err != nil {
			return rep, fmt.Errorf("worldtiles: extract row %d: %w", rep.Rows, err)
		}
		if row.IsUnderground {
			rep.SkippedUnderground++
			continue
		}
		polygons := parsePolygons(row.Geometry)
		if len(polygons) == 0 {
			rep.SkippedBadGeometry++
			continue
		}
		f := Feature{
			ID: row.ID, Type: row.Type, BuildingID: row.BuildingID,
			Height: row.Height, MinHeight: row.MinHeight, NumFloors: wholeInt(row.NumFloors),
			HasParts: row.HasParts, Sources: row.Sources, Polygons: polygons,
			Name: validText(row.Name), Class: validText(cmp.Or(row.Class, row.Subtype)),
			OutlineSource: validText(row.OutlineSource), HeightSource: validText(row.HeightSource),
		}
		if f.OutlineSource == "" && len(f.Sources) == 1 {
			f.OutlineSource = validText(f.Sources[0])
		}
		rep.Kept++
		seen := map[string]bool{}
		for _, s := range row.Sources {
			if !seen[s] {
				seen[s] = true
				rep.Sources[s]++
			}
		}
		if err := fn(f); err != nil {
			return rep, err
		}
	}
	if err := sc.Err(); err != nil {
		return rep, fmt.Errorf("worldtiles: reading extract: %w", err)
	}
	return rep, nil
}

// validText is s as a tile can say it: UTF-8, with no control characters,
// which a name typed into a terminal would act on, and no space around it.
func validText(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, s))
}

// wholeInt converts a JSON number to an int when it is a whole number of
// sane size; anything else (nil, 2.5, 1e30) is "not given".
func wholeInt(v *float64) *int {
	if v == nil || *v != math.Trunc(*v) || math.Abs(*v) > 1e9 {
		return nil
	}
	n := int(*v)
	return &n
}

// parsePolygons reads a GeoJSON Polygon or MultiPolygon. Degenerate polygons
// are dropped; a nil result means nothing usable.
func parsePolygons(g *struct {
	Type        string          `json:"type"`
	Coordinates json.RawMessage `json:"coordinates"`
}) [][][]city.Coordinate {
	if g == nil {
		return nil
	}
	var raw [][][][]float64
	switch g.Type {
	case "Polygon":
		var one [][][]float64
		if json.Unmarshal(g.Coordinates, &one) != nil {
			return nil
		}
		raw = [][][][]float64{one}
	case "MultiPolygon":
		if json.Unmarshal(g.Coordinates, &raw) != nil {
			return nil
		}
	default:
		return nil
	}
	var out [][][]city.Coordinate
	for _, rings := range raw {
		if poly, ok := convertPolygon(rings); ok {
			out = append(out, poly)
		}
	}
	return out
}

// convertPolygon converts one polygon's rings, reporting false when it has
// no rings or any ring is degenerate.
func convertPolygon(rings [][][]float64) ([][]city.Coordinate, bool) {
	if len(rings) == 0 {
		return nil, false
	}
	poly := make([][]city.Coordinate, 0, len(rings))
	for _, ring := range rings {
		pts := make([]city.Coordinate, 0, len(ring)+1)
		for _, p := range ring {
			if len(p) < 2 {
				return nil, false
			}
			lon, lat := p[0], p[1]
			if !(math.Abs(lon) <= 180) || !(math.Abs(lat) <= 90) {
				return nil, false
			}
			pts = append(pts, city.Coordinate{Lat: lat, Lon: lon})
		}
		if len(pts) > 0 && pts[0] != pts[len(pts)-1] {
			pts = append(pts, pts[0])
		}
		if len(pts) < 4 {
			return nil, false
		}
		poly = append(poly, pts)
	}
	return poly, true
}

// Building is one unit of placement: every Footprint of it goes in the same
// tile.
type Building struct {
	ID         string           // the building's own Overture id, also when its parts stand for it
	Lat, Lon   float64          // centre of the parent outline's bounding box
	Level      int              // LevelFor(max height of its footprints, parent outline area in m²)
	Footprints []city.Footprint // ID "<overture id>" or "<id>#<n>" for multipolygon pieces
	Rule       HeightRule       // the rule that gave the tallest footprint its height

	// What a tile says of the building besides its height: the row's own,
	// also when its parts stand for it. HeightSource is the dataset the
	// tallest footprint's height is from, when Rule is HeightRecorded.
	Name, Class, OutlineSource, HeightSource string

	// Sources are the distinct dataset names of the building's own row and of
	// every part that stands for it, sorted; nil when there are none.
	Sources []string

	// sources is Sources parsed against the credit table, set by BakeCell on
	// its own copy of a building in scoped mode.
	sources Sources
}

// Assemble groups features into buildings. A building with HasParts and at
// least one part (matching BuildingID) present is represented by its parts
// only; otherwise by its own outline. Parts whose building is absent are
// dropped and counted as orphanParts; so are parts of a building that is
// underground, since underground features are dropped first. Parts of a
// building that does not have HasParts are ignored, not counted. Every
// footprint gets HasHeight with its resolved height; MinHeight is the row's
// min_height when positive. A part whose own height falls to DefaultHeight
// takes its building's resolved height instead, when the building's comes
// from a recorded height or a floor count, and counts under the building's
// rule. Output is sorted by building ID, whatever the input order.
func Assemble(features []Feature) (buildings []Building, orphanParts int) {
	sorted := make([]Feature, 0, len(features))
	for _, f := range features {
		if !f.IsUnderground && hasRings(f) {
			sorted = append(sorted, f)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })

	parents := map[string]Feature{}
	var order []string
	for _, f := range sorted {
		if f.Type != "building" {
			continue
		}
		if _, dup := parents[f.ID]; !dup {
			parents[f.ID] = f
			order = append(order, f.ID)
		}
	}
	parts := map[string][]Feature{}
	for _, f := range sorted {
		if f.Type != "building_part" {
			continue
		}
		parent, ok := parents[f.BuildingID]
		switch {
		case !ok:
			orphanParts++
		case parent.HasParts:
			parts[f.BuildingID] = append(parts[f.BuildingID], f)
		}
	}

	for _, id := range order {
		parent := parents[id]
		source, fromParts := []Feature{parent}, parent.HasParts && len(parts[id]) > 0
		if fromParts {
			source = parts[id]
		}
		parentHeight, parentRule := ResolveHeight(parent)
		b := Building{ID: id, Name: parent.Name, Class: parent.Class, OutlineSource: parent.OutlineSource}
		sources := map[string]struct{}{}
		for _, s := range parent.Sources {
			sources[s] = struct{}{}
		}
		maxHeight := math.Inf(-1)
		for _, f := range source {
			for _, s := range f.Sources {
				sources[s] = struct{}{}
			}
			h, rule := ResolveHeight(f)
			from := f
			// A part with no height of its own is as tall as its building.
			if fromParts && rule == HeightDefault && parentRule != HeightDefault {
				h, rule, from = parentHeight, parentRule, parent
			}
			if h > maxHeight {
				maxHeight, b.Rule, b.HeightSource = h, rule, ""
				if rule == HeightRecorded {
					b.HeightSource = cmp.Or(from.HeightSource, from.OutlineSource)
				}
			}
			b.Footprints = append(b.Footprints, footprintsOf(f, h)...)
		}
		if len(sources) > 0 {
			b.Sources = slices.Sorted(maps.Keys(sources))
		}
		b.Lat, b.Lon = boxCentre(parent.Polygons)
		b.Level = LevelFor(maxHeight, polygonsAreaM2(parent.Polygons))
		buildings = append(buildings, b)
	}
	return buildings, orphanParts
}

// hasRings reports whether f has at least one polygon and every polygon has
// an outer ring. ReadExtract only produces such features.
func hasRings(f Feature) bool {
	for _, poly := range f.Polygons {
		if len(poly) == 0 {
			return false
		}
	}
	return len(f.Polygons) > 0
}

// footprintsOf makes one Footprint per polygon of f. A single polygon keeps
// the feature's ID; the pieces of a multipolygon are "<id>#<n>".
func footprintsOf(f Feature, height float64) []city.Footprint {
	var minHeight float64
	if f.MinHeight != nil && *f.MinHeight > 0 && !math.IsInf(*f.MinHeight, 1) {
		minHeight = *f.MinHeight
	}
	fps := make([]city.Footprint, 0, len(f.Polygons))
	for i, poly := range f.Polygons {
		id := f.ID
		if len(f.Polygons) > 1 {
			id += "#" + strconv.Itoa(i)
		}
		fps = append(fps, city.Footprint{
			ID:        id,
			Outer:     poly[0],
			Holes:     poly[1:],
			Height:    height,
			HasHeight: true,
			MinHeight: minHeight,
		})
	}
	return fps
}

// boxCentre is the middle of the bounding box of every outer ring.
func boxCentre(polys [][][]city.Coordinate) (lat, lon float64) {
	minLat, maxLat := math.Inf(1), math.Inf(-1)
	minLon, maxLon := math.Inf(1), math.Inf(-1)
	for _, poly := range polys {
		for _, p := range poly[0] {
			minLat, maxLat = math.Min(minLat, p.Lat), math.Max(maxLat, p.Lat)
			minLon, maxLon = math.Min(minLon, p.Lon), math.Max(maxLon, p.Lon)
		}
	}
	return (minLat + maxLat) / 2, (minLon + maxLon) / 2
}

// polygonsAreaM2 is the area in square metres of the polygons (outer rings
// minus holes), on a local equirectangular plane at the latitude of the
// bounding box centre. That is plenty for choosing a size class. A building
// that crosses the antimeridian is not handled.
func polygonsAreaM2(polys [][][]city.Coordinate) float64 {
	lat0, _ := boxCentre(polys)
	kx := metersPerDegree * math.Cos(lat0*math.Pi/180)
	ky := metersPerDegree
	var total float64
	for _, poly := range polys {
		a := ringAreaM2(poly[0], kx, ky)
		for _, hole := range poly[1:] {
			a -= ringAreaM2(hole, kx, ky)
		}
		total += math.Max(a, 0)
	}
	return total
}

// ringAreaM2 is the unsigned shoelace area of a ring, with x metres per
// degree of longitude and y metres per degree of latitude.
func ringAreaM2(ring []city.Coordinate, kx, ky float64) float64 {
	if len(ring) < 3 {
		return 0
	}
	o := ring[0]
	var sum float64
	for i := 1; i < len(ring); i++ {
		x0, y0 := (ring[i-1].Lon-o.Lon)*kx, (ring[i-1].Lat-o.Lat)*ky
		x1, y1 := (ring[i].Lon-o.Lon)*kx, (ring[i].Lat-o.Lat)*ky
		sum += x0*y1 - x1*y0
	}
	return math.Abs(sum) / 2
}
