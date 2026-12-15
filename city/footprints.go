package city

import (
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"math"
	"strconv"
)

// LengthUnit names the unit of a height or elevation attribute.
type LengthUnit string

const (
	Meters       LengthUnit = "m"
	Feet         LengthUnit = "ft"   // the international foot, 0.3048 m
	USSurveyFeet LengthUnit = "ftUS" // 1200/3937 m
)

// ToMeters is how many meters one of the unit is. An empty unit is meters.
func (u LengthUnit) ToMeters() (float64, error) {
	switch u {
	case "", Meters:
		return 1, nil
	case Feet:
		return 0.3048, nil
	case USSurveyFeet:
		return 1200.0 / 3937.0, nil
	}
	return 0, fmt.Errorf("city: unknown length unit %q (want m, ft or ftUS)", string(u))
}

// Footprint is one building outline with what is known of its height. It
// is the input to BuildDistrict, whatever file it came from.
type Footprint struct {
	ID    string
	Outer []Coordinate   // closed: the last point repeats the first
	Holes [][]Coordinate // courtyards, each closed

	// Height is the roof's height above the ground at the building, in
	// meters, when HasHeight.
	Height    float64
	HasHeight bool

	// MinHeight is how far above the ground the block starts, in meters:
	// a raised part of a building. Zero, negative or NaN means it stands
	// on the ground. The readers here leave it zero.
	MinHeight float64

	// Ground is the ground's elevation at the building, in meters above
	// the source's vertical datum, when HasGround.
	Ground    float64
	HasGround bool

	// Roof and Wall color the building's upward faces and all its other
	// faces. A zero value means the district's color.
	Roof, Wall color.RGBA
}

// FootprintOptions says how to read footprints from GeoJSON. Nothing here
// knows any publisher's schema: the caller names the attributes.
type FootprintOptions struct {
	// Bounds keeps the polygons that touch this box. Required.
	Bounds Bounds

	// HeightAttribute is the property holding the roof's height above
	// ground, in HeightUnit. Empty means no footprint has a height.
	HeightAttribute string
	HeightUnit      LengthUnit

	// GroundAttribute is the property holding the ground's elevation, in
	// GroundUnit. Empty means no footprint has one.
	GroundAttribute string
	GroundUnit      LengthUnit

	// IDAttribute is the property used as the footprint's ID. Empty, or a
	// feature without it, means the feature's position in the file.
	IDAttribute string

	// MaxFootprints stops the read with an error past this many kept.
	// Zero means 200,000.
	MaxFootprints int
}

// FootprintReport counts what a read saw and why it skipped things.
type FootprintReport struct {
	Features      int `json:"features"`       // features in the file
	Kept          int `json:"kept"`           // footprints returned
	OutsideBounds int `json:"outside_bounds"` // polygons not touching Bounds
	NotPolygons   int `json:"not_polygons"`   // features with other geometry, or none
	Invalid       int `json:"invalid"`        // polygons with unusable rings or coordinates
	MissingHeight int `json:"missing_height"` // kept, without a usable height
	MissingGround int `json:"missing_ground"` // kept, without a usable ground elevation
}

type footprintFeature struct {
	Type     string `json:"type"`
	Geometry *struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
	} `json:"geometry"`
	Properties map[string]json.RawMessage `json:"properties"`
}

// number reads a property that is a number, or a string holding one, as
// some exports write every attribute.
func number(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var v float64
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		v = f
	} else if json.Unmarshal(raw, &v) != nil {
		return 0, false
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func label(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if raw[0] == '"' {
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return ""
	}
	if v, ok := number(raw); ok {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// ring converts GeoJSON positions to a closed ring and reports its box.
func ring(positions [][]float64, box *Bounds) ([]Coordinate, bool) {
	if len(positions) < 3 {
		return nil, false
	}
	out := make([]Coordinate, 0, len(positions)+1)
	for _, p := range positions {
		if len(p) < 2 {
			return nil, false
		}
		c := Coordinate{Lat: p[1], Lon: p[0]}
		if !c.Valid() {
			return nil, false
		}
		out = append(out, c)
		box.South, box.North = min(box.South, c.Lat), max(box.North, c.Lat)
		box.West, box.East = min(box.West, c.Lon), max(box.East, c.Lon)
	}
	if out[0] != out[len(out)-1] {
		out = append(out, out[0])
	}
	return out, len(out) >= 4
}

// ReadFootprints reads building footprints from a GeoJSON feature
// collection of polygons, one feature at a time, keeping only those that
// touch o.Bounds. A citywide file of any size is read in the memory of its
// largest feature plus what is kept. A MultiPolygon gives one footprint
// for each of its polygons.
func ReadFootprints(r io.Reader, o FootprintOptions) ([]Footprint, FootprintReport, error) {
	var rep FootprintReport
	if err := o.Bounds.Validate(); err != nil {
		return nil, rep, fmt.Errorf("city: footprints: bounds: %w", err)
	}
	heightScale, err := o.HeightUnit.ToMeters()
	if err != nil {
		return nil, rep, err
	}
	groundScale, err := o.GroundUnit.ToMeters()
	if err != nil {
		return nil, rep, err
	}
	limit := o.MaxFootprints
	if limit <= 0 {
		limit = 200_000
	}
	fail := func(err error) ([]Footprint, FootprintReport, error) {
		return nil, rep, fmt.Errorf("city: footprints: %w", err)
	}

	dec := json.NewDecoder(r)
	if tok, err := dec.Token(); err != nil {
		return fail(err)
	} else if tok != json.Delim('{') {
		return fail(errors.New("not a GeoJSON object"))
	}
	var out []Footprint
	found := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return fail(err)
		}
		if key != "features" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return fail(err)
			}
			continue
		}
		if tok, err := dec.Token(); err != nil {
			return fail(err)
		} else if tok != json.Delim('[') {
			return fail(errors.New("features is not an array"))
		}
		found = true
		for dec.More() {
			var f footprintFeature
			if err := dec.Decode(&f); err != nil {
				return fail(err)
			}
			rep.Features++
			var polys [][][][]float64
			switch {
			case f.Geometry == nil:
			case f.Geometry.Type == "Polygon":
				var p [][][]float64
				if json.Unmarshal(f.Geometry.Coordinates, &p) == nil {
					polys = [][][][]float64{p}
				} else {
					rep.Invalid++
					continue
				}
			case f.Geometry.Type == "MultiPolygon":
				if json.Unmarshal(f.Geometry.Coordinates, &polys) != nil {
					rep.Invalid++
					continue
				}
			}
			if len(polys) == 0 {
				rep.NotPolygons++
				continue
			}
			id := label(f.Properties[o.IDAttribute])
			if o.IDAttribute == "" || id == "" {
				id = "feature/" + strconv.Itoa(rep.Features-1)
			}
			for pi, poly := range polys {
				if len(poly) == 0 {
					rep.Invalid++
					continue
				}
				box := Bounds{South: math.Inf(1), West: math.Inf(1), North: math.Inf(-1), East: math.Inf(-1)}
				outer, ok := ring(poly[0], &box)
				if !ok {
					rep.Invalid++
					continue
				}
				if box.North < o.Bounds.South || box.South > o.Bounds.North || box.East < o.Bounds.West || box.West > o.Bounds.East {
					rep.OutsideBounds++
					continue
				}
				fp := Footprint{ID: id, Outer: outer}
				if len(polys) > 1 {
					fp.ID = id + "/" + strconv.Itoa(pi)
				}
				bad := false
				for _, h := range poly[1:] {
					var unused Bounds
					hole, ok := ring(h, &unused)
					if !ok {
						bad = true
						break
					}
					fp.Holes = append(fp.Holes, hole)
				}
				if bad {
					rep.Invalid++
					continue
				}
				if v, ok := number(f.Properties[o.HeightAttribute]); o.HeightAttribute != "" && ok && v > 0 {
					fp.Height, fp.HasHeight = v*heightScale, true
				} else {
					rep.MissingHeight++
				}
				if v, ok := number(f.Properties[o.GroundAttribute]); o.GroundAttribute != "" && ok {
					fp.Ground, fp.HasGround = v*groundScale, true
				} else {
					rep.MissingGround++
				}
				if len(out) >= limit {
					return fail(fmt.Errorf("more than %d footprints inside the bounds", limit))
				}
				out = append(out, fp)
			}
		}
		if _, err := dec.Token(); err != nil {
			return fail(err)
		}
	}
	if _, err := dec.Token(); err != nil {
		return fail(err)
	}
	if !found {
		return fail(errors.New("no features array: not a feature collection"))
	}
	rep.Kept = len(out)
	return out, rep, nil
}

// DatasetFootprints turns a Dataset's buildings, as from OpenStreetMap,
// into footprints. Heights come from policy; a building whose height is
// only the policy's default counts as having none. Building parts are
// skipped, since they stand inside their building's outline, which is in
// the dataset beside them (Building.Outline). OpenStreetMap carries no
// ground elevation.
func DatasetFootprints(d Dataset, policy HeightPolicy) []Footprint {
	out := make([]Footprint, 0, len(d.Buildings))
	for _, b := range d.Buildings {
		if b.Part {
			continue
		}
		fp := Footprint{ID: b.ID, Outer: b.Footprint, Holes: b.Holes}
		if h := policy.Resolve(b.Tags); h.Source != HeightDefault && h.Top > 0 {
			fp.Height, fp.HasHeight = h.Top, true
		}
		out = append(out, fp)
	}
	return out
}
