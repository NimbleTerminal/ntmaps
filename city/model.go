// Package city decodes geographic city data and builds local meter-space geometry.
// It depends only on the standard library.
package city

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Coordinate uses degrees. Scenes use a local east/north/up frame in meters.
type Coordinate struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

func (p Coordinate) Valid() bool {
	return finite(p.Lat) && finite(p.Lon) && math.Abs(p.Lat) <= 85 && math.Abs(p.Lon) <= 180
}
func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func finiteVec(v Vec3) bool { return finite(v.X) && finite(v.Y) && finite(v.Z) }

type Bounds struct {
	South float64 `json:"south"`
	West  float64 `json:"west"`
	North float64 `json:"north"`
	East  float64 `json:"east"`
}

// UnmarshalJSON accepts both city.Bounds keys (south, west, north, east) and
// OpenStreetMap Map API v0.6 bounds keys (minlat, minlon, maxlat, maxlon).
func (b *Bounds) UnmarshalJSON(data []byte) error {
	var raw struct {
		South  *float64 `json:"south"`
		West   *float64 `json:"west"`
		North  *float64 `json:"north"`
		East   *float64 `json:"east"`
		MinLat *float64 `json:"minlat"`
		MinLon *float64 `json:"minlon"`
		MaxLat *float64 `json:"maxlat"`
		MaxLon *float64 `json:"maxlon"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch {
	case raw.South != nil && raw.West != nil && raw.North != nil && raw.East != nil:
		b.South, b.West, b.North, b.East = *raw.South, *raw.West, *raw.North, *raw.East
	case raw.MinLat != nil && raw.MinLon != nil && raw.MaxLat != nil && raw.MaxLon != nil:
		b.South, b.West, b.North, b.East = *raw.MinLat, *raw.MinLon, *raw.MaxLat, *raw.MaxLon
	default:
		*b = Bounds{}
	}
	return nil
}

func (b Bounds) Validate() error {
	if !(Coordinate{b.South, b.West}).Valid() || !(Coordinate{b.North, b.East}).Valid() || b.North <= b.South || b.East <= b.West {
		return fmt.Errorf("city: invalid bounds (antimeridian bounds are unsupported)")
	}
	return nil
}
func (b Bounds) Center() Coordinate {
	return Coordinate{(b.South + b.North) / 2, (b.West + b.East) / 2}
}
func Around(center Coordinate, radius float64) (Bounds, error) {
	if !center.Valid() || !finite(radius) || radius <= 0 {
		return Bounds{}, fmt.Errorf("city: radius must be positive meters at a valid latitude/longitude")
	}
	sinLat, cosLat := sincosDeg(center.Lat)
	w2 := 1 - wgs84E2*sinLat*sinLat
	w := math.Sqrt(w2)
	meridional := WGS84A * (1 - wgs84E2) / (w2 * w)
	parallel := WGS84A * cosLat / w
	lat := radius / meridional * 180 / math.Pi
	lon := radius / parallel * 180 / math.Pi
	b := Bounds{center.Lat - lat, center.Lon - lon, center.Lat + lat, center.Lon + lon}
	return b, b.Validate()
}

// Projection projects WGS84 coordinates onto the local East-North tangent
// plane at Origin (ellipsoidal height 0), matching ENU X (east) and Y (north).
// It is intended for neighborhood extents; building heights remain local Z.
type Projection struct{ Origin Coordinate }

func (p Projection) Project(c Coordinate) (x, y float64) {
	v := (ENU{Origin: Geodetic{Lat: p.Origin.Lat, Lon: p.Origin.Lon}}).Project(Geodetic{Lat: c.Lat, Lon: c.Lon})
	return v.X, v.Y
}

type HeightSource string

const (
	HeightTag     HeightSource = "height"
	HeightLevels  HeightSource = "levels"
	HeightDefault HeightSource = "default"
)

type RoofShape string

const (
	RoofFlat      RoofShape = "flat"
	RoofPyramidal RoofShape = "pyramidal"
	RoofGabled    RoofShape = "gabled"
	RoofSkillion  RoofShape = "skillion"
	RoofHipped    RoofShape = "hipped"
	RoofMansard   RoofShape = "mansard"
	RoofDome      RoofShape = "dome"
	RoofGambrel   RoofShape = "gambrel"
)

type Height struct {
	Top, Eaves, Base float64
	Source           HeightSource
	RoofShape        RoofShape
	RoofDirection    float64 // degrees clockwise from North [0, 360) when HasRoofDirection is true
	RoofAcross       bool    // true when roof:orientation=across
	HasRoofDirection bool
}
type HeightPolicy struct{ MetersPerLevel, DefaultHeight float64 }

func DefaultHeightPolicy() HeightPolicy { return HeightPolicy{3, 9} }
func (p HeightPolicy) Validate() error {
	if !finite(p.MetersPerLevel) || p.MetersPerLevel <= 0 || p.MetersPerLevel > 10 || !finite(p.DefaultHeight) || p.DefaultHeight <= 0 || p.DefaultHeight > 1000 {
		return fmt.Errorf("city: invalid height policy")
	}
	return nil
}
func meters(s string) (float64, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	factor := 1.0
	for _, u := range []string{"meters", "metres", "meter", "metre", "m", "feet", "foot", "ft", "'"} {
		if strings.HasSuffix(s, u) {
			if u == "feet" || u == "foot" || u == "ft" || u == "'" {
				factor = .3048
			}
			s = strings.TrimSpace(strings.TrimSuffix(s, u))
			break
		}
	}
	v, e := strconv.ParseFloat(s, 64)
	v *= factor
	return v, e == nil && finite(v) && v >= 0
}
func positive(s string) (float64, bool) {
	v, e := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v, e == nil && finite(v) && v > 0 && v <= 200
}

// ParseRoofShape maps an OpenStreetMap Simple 3D Buildings roof:shape tag
// (trimmed and case-insensitive) to a modeled RoofShape: pyramidal, gabled,
// skillion, hipped (and half-hipped), mansard, dome (and onion), or gambrel.
// Empty, flat, and unmodeled values—including "round" (an S3DB barrel vault
// arched along one ridge axis, not a radial dome cupola)—return RoofFlat.
func ParseRoofShape(s string) RoofShape {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pyramidal":
		return RoofPyramidal
	case "gabled":
		return RoofGabled
	case "skillion":
		return RoofSkillion
	case "hipped", "half-hipped":
		return RoofHipped
	case "mansard":
		return RoofMansard
	case "dome", "onion":
		return RoofDome
	case "gambrel":
		return RoofGambrel
	default:
		return RoofFlat
	}
}

var compassDegrees = map[string]float64{
	"n": 0, "north": 0,
	"nne": 22.5,
	"ne":  45, "northeast": 45,
	"ene": 67.5,
	"e":   90, "east": 90,
	"ese": 112.5,
	"se":  135, "southeast": 135,
	"sse": 157.5,
	"s":   180, "south": 180,
	"ssw": 202.5,
	"sw":  225, "southwest": 225,
	"wsw": 247.5,
	"w":   270, "west": 270,
	"wnw": 292.5,
	"nw":  315, "northwest": 315,
	"nnw": 337.5,
}

// ParseRoofDirection parses an OpenStreetMap Simple 3D Buildings roof:direction
// tag into degrees clockwise from North wrapped to [0, 360). It accepts
// 16-point compass abbreviations (N, NNE, ..., NW, NNW), full cardinal and
// intercardinal names (north, northeast, east, southeast, south, southwest,
// west, northwest), or numeric degrees, case-insensitive with surrounding
// whitespace and an optional trailing "°". Empty or unreadable values return
// (0, false), never NaN or Inf.
func ParseRoofDirection(s string) (degrees float64, ok bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimSuffix(s, "°")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	if deg, ok := compassDegrees[s]; ok {
		return deg, true
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !finite(v) {
		return 0, false
	}
	return math.Mod(math.Mod(v, 360)+360, 360), true
}

// Resolve prefers height (which includes the roof), then floors plus roof height,
// then the policy default. When roof:shape is pyramidal, gabled, or skillion,
// Eaves separates the facade wall top from the pitched roof crown.
// Malformed tags never poison the scene with NaN/Inf.
func (p HeightPolicy) Resolve(tags map[string]string) Height {
	shape := ParseRoofShape(tags["roof:shape"])
	h := Height{Top: p.DefaultHeight, Source: HeightDefault, RoofShape: shape}
	if dir, ok := ParseRoofDirection(tags["roof:direction"]); ok {
		h.RoofDirection = dir
		h.HasRoofDirection = true
	}
	if strings.EqualFold(strings.TrimSpace(tags["roof:orientation"]), "across") {
		h.RoofAcross = true
	}

	explicitRoof, hasExplicitRoof := 0.0, false
	if roof, ok := meters(tags["roof:height"]); ok && roof > 0 {
		explicitRoof, hasExplicitRoof = roof, true
	} else if rl, ok := positive(tags["roof:levels"]); ok {
		explicitRoof, hasExplicitRoof = rl*p.MetersPerLevel, true
	}

	var floorsTop float64
	if v, ok := meters(tags["height"]); ok && v > 0 {
		h.Top, h.Source = v, HeightTag
	} else if n, ok := positive(tags["building:levels"]); ok {
		floorsTop = n * p.MetersPerLevel
		h.Top, h.Source = floorsTop, HeightLevels
		if roof, ok := meters(tags["roof:height"]); ok {
			h.Top += roof
		} else if rl, ok := positive(tags["roof:levels"]); ok {
			h.Top += rl * p.MetersPerLevel
		} else if shape != RoofFlat {
			h.Top += p.MetersPerLevel
		}
	} else if shape != RoofFlat && hasExplicitRoof {
		if explicitRoof >= h.Top {
			h.Top = explicitRoof + p.MetersPerLevel
		}
	}

	if base, ok := meters(tags["min_height"]); ok {
		h.Base = base
	} else if n, ok := positive(tags["building:min_level"]); ok {
		h.Base = n * p.MetersPerLevel
	}
	if h.Base >= h.Top {
		h.Base = 0
	} // Retain a valid visible volume for inconsistent tags.

	if shape == RoofFlat {
		h.Eaves = h.Top
		return h
	}

	span := h.Top - h.Base
	switch {
	case hasExplicitRoof:
		roofRise := min(explicitRoof, span)
		h.Eaves = h.Top - roofRise
	case h.Source == HeightLevels && floorsTop > h.Base && floorsTop < h.Top:
		h.Eaves = floorsTop
	default:
		roofRise := min(p.MetersPerLevel, 0.45*span)
		h.Eaves = h.Top - roofRise
	}
	if h.Eaves < h.Base {
		h.Eaves = h.Base
	}
	if h.Eaves > h.Top {
		h.Eaves = h.Top
	}
	return h
}

// Building is a building's outline, or one of its parts, with its tags.
type Building struct {
	ID        string
	Footprint []Coordinate
	Holes     [][]Coordinate `json:"holes,omitempty"`
	Tags      map[string]string
	// Part marks a building:part, a piece of a building with a height
	// and roof of its own.
	Part bool
	// Outline marks the outline of a building whose parts are in the
	// dataset too, as a type=building relation says. A scene draws the
	// parts and not the outline; DatasetFootprints, which wants one
	// block per building, takes the outline and not the parts.
	Outline bool `json:",omitempty"`
}

// Road preserves source order, except oneway=-1 is reversed to travel direction.
// NodeIDs parallels Points when available. Width is meters (zero if unspecified).
type Road struct {
	ID, Name, Highway string
	OneWay            bool
	Width             float64
	Points            []Coordinate
	NodeIDs           []int64
	Tags              map[string]string
}
type Dataset struct {
	Name, Attribution             string
	Bounds                        Bounds
	Buildings                     []Building
	Roads                         []Road
	SkippedRelations, SkippedWays int
}

// Unproject is the inverse of Project on the WGS84 ellipsoid surface (height 0)
// for neighborhood-scale navigation.
func (p Projection) Unproject(x, y float64) Coordinate {
	sinLat, _ := sincosDeg(p.Origin.Lat)
	n := WGS84A / math.Sqrt(1-wgs84E2*sinLat*sinLat)
	f := ENU{Origin: Geodetic{Lat: p.Origin.Lat, Lon: p.Origin.Lon}}
	o, e, north, u := f.basis()
	dx := x*e.X + y*north.X
	dy := x*e.Y + y*north.Y
	dz := x*e.Z + y*north.Z

	const invA2 = 1.0 / (WGS84A * WGS84A)
	const invB2 = 1.0 / (wgs84B * wgs84B)
	a := (u.X*u.X+u.Y*u.Y)*invA2 + u.Z*u.Z*invB2
	b := n*invA2 + dz*u.Z*(invB2-invA2)
	c := (dx*dx+dy*dy)*invA2 + dz*dz*invB2
	disc := b*b - a*c
	var up float64
	switch {
	case disc < 0:
		up = -b / a
	case b >= 0:
		up = -c / (b + math.Sqrt(disc))
	default:
		up = (-b + math.Sqrt(disc)) / a
	}
	g, ok := ECEFToGeodetic(Vec3{
		X: o.X + dx + up*u.X,
		Y: o.Y + dy + up*u.Y,
		Z: o.Z + dz + up*u.Z,
	})
	if !ok {
		return Coordinate{Lat: math.NaN(), Lon: math.NaN()}
	}
	return Coordinate{Lat: g.Lat, Lon: g.Lon}
}
