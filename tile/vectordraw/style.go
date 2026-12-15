// Package vectordraw draws GeoJSON polygons, lines and points into map
// tiles, colored by a style that is plain data: an ordered list of layers,
// each naming a file, an optional attribute filter, and its colors. There
// are no expressions. Shapes are antialiased, simplified for each zoom,
// and drawn identically by every tile they touch, so tiles join without a
// seam, including across the date line.
package vectordraw

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io/fs"
	"math"
	"strconv"
)

// ErrStyle is wrapped by every error that a style is wrong.
var ErrStyle = errors.New("vectordraw: invalid style")

const (
	maxStyleBytes = 1 << 20
	maxLayers     = 64
	maxWidth      = 64.0 // pixels, for a stroke width or a point radius
	maxZoom       = 24
)

// Style is the whole picture: a background and layers drawn in order,
// later ones over earlier ones.
//
//	{
//	  "background": "#0b1d2e",
//	  "layers": [
//	    {"file": "land.geojson", "fill": "#24402b"},
//	    {"file": "coast.geojson", "stroke": "#9fb8c8", "width": 1},
//	    {"file": "places.geojson",
//	     "filter": {"attribute": "POP_MAX", "min": 100000},
//	     "point": {"color": "#ffe9a8", "radius": 1,
//	               "scale": {"attribute": "POP_MAX", "type": "sqrt",
//	                         "domain": [100000, 20000000],
//	                         "radius": [0.6, 4], "brightness": [0.4, 1]}}}
//	  ]
//	}
type Style struct {
	// Background fills the tile first. Empty means transparent.
	Background string `json:"background,omitempty"`
	// Sizes says what a stroke width or a point radius measures. Empty or
	// "pixels" means pixels of the picture wherever the shape is. "globe"
	// is for a picture that will be wrapped round a sphere: sizes are
	// pixels at the equator, and are scaled elsewhere so that a shape
	// keeps its size and stays round on the sphere. In a Web Mercator
	// tile that enlarges a shape by one over the cosine of its latitude;
	// in the whole-Earth overview, whose pixels narrow toward the poles,
	// it widens the shape east to west by the same factor.
	Sizes  string  `json:"sizes,omitempty"`
	Layers []Layer `json:"layers"`
}

// Layer draws one file's features. Fill colors polygons; Stroke and Width
// draw lines and polygon outlines; Point draws points. A layer may use
// any of the three, and features it has no color for are not drawn.
// Colors are "#rgb", "#rgba", "#rrggbb" or "#rrggbbaa". Width is in pixels at every
// zoom; zero with a Stroke means 1.
type Layer struct {
	File   string  `json:"file"`
	Filter *Filter `json:"filter,omitempty"`
	Fill   string  `json:"fill,omitempty"`
	Stroke string  `json:"stroke,omitempty"`
	Width  float64 `json:"width,omitempty"`
	Point  *Point  `json:"point,omitempty"`
	// MinZoom and MaxZoom, when set, limit the zooms the layer is drawn
	// at. The whole-Earth overview counts as the zoom whose world is as
	// wide as it or the next narrower: 2,048 pixels of 256-pixel tiles is
	// zoom 3.
	MinZoom *int `json:"min_zoom,omitempty"`
	MaxZoom *int `json:"max_zoom,omitempty"`
	// Off keeps the layer in the file but does not draw it, or read its
	// file.
	Off bool `json:"off,omitempty"`
}

// Filter keeps the features whose attribute passes. Equals compares with a
// string, a number or a boolean; Min and Max bound a numeric attribute,
// inclusive. A feature without the attribute never passes.
type Filter struct {
	Attribute string   `json:"attribute"`
	Equals    any      `json:"equals,omitempty"`
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
}

// Point draws each point as a disc of Radius pixels in Color.
type Point struct {
	Color  string  `json:"color"`
	Radius float64 `json:"radius,omitempty"`
	Scale  *Scale  `json:"scale,omitempty"`
}

// Scale lets a numeric attribute drive a point's radius, its brightness,
// or both. The attribute is placed between Domain's two values on a
// "linear", "sqrt" or "log" scale, clamped to them, and that position
// picks a value between the two given for Radius (pixels) and for
// Brightness (0 to 1, multiplying the color's opacity, so that a point on
// a dark map dims toward the background). A feature without the attribute
// takes the low end.
type Scale struct {
	Attribute  string      `json:"attribute"`
	Type       string      `json:"type,omitempty"`
	Domain     [2]float64  `json:"domain"`
	Radius     *[2]float64 `json:"radius,omitempty"`
	Brightness *[2]float64 `json:"brightness,omitempty"`
}

// ParseStyle decodes and validates a style. Unknown members are errors, so
// a misspelled one is not silently ignored.
func ParseStyle(data []byte) (Style, error) {
	if len(data) > maxStyleBytes {
		return Style{}, fmt.Errorf("%w: over %d bytes", ErrStyle, maxStyleBytes)
	}
	var s Style
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Style{}, fmt.Errorf("%w: %v", ErrStyle, err)
	}
	if dec.More() {
		return Style{}, fmt.Errorf("%w: text after the style", ErrStyle)
	}
	if err := s.Validate(); err != nil {
		return Style{}, err
	}
	return s, nil
}

func finite(v ...float64) bool {
	for _, f := range v {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
	}
	return true
}

// Validate reports the first thing wrong with the style.
func (s Style) Validate() error {
	if s.Background != "" {
		if _, err := ParseColor(s.Background); err != nil {
			return fmt.Errorf("%w: background: %v", ErrStyle, err)
		}
	}
	switch s.Sizes {
	case "", "pixels", "globe":
	default:
		return fmt.Errorf("%w: sizes %q (want pixels or globe)", ErrStyle, s.Sizes)
	}
	if len(s.Layers) == 0 || len(s.Layers) > maxLayers {
		return fmt.Errorf("%w: %d layers (want 1..%d)", ErrStyle, len(s.Layers), maxLayers)
	}
	for i, l := range s.Layers {
		if err := l.validate(); err != nil {
			return fmt.Errorf("%w: layer %d (%s): %v", ErrStyle, i, l.File, err)
		}
	}
	return nil
}

func (l Layer) validate() error {
	if !fs.ValidPath(l.File) || l.File == "." {
		return fmt.Errorf("file %q must be a plain relative path", l.File)
	}
	if l.Fill == "" && l.Stroke == "" && l.Point == nil {
		return errors.New("draws nothing: give a fill, a stroke or a point")
	}
	for what, c := range map[string]string{"fill": l.Fill, "stroke": l.Stroke} {
		if c != "" {
			if _, err := ParseColor(c); err != nil {
				return fmt.Errorf("%s: %v", what, err)
			}
		}
	}
	if !finite(l.Width) || l.Width < 0 || l.Width > maxWidth {
		return fmt.Errorf("width %v (want 0..%v)", l.Width, maxWidth)
	}
	if l.Width != 0 && l.Stroke == "" {
		return errors.New("a width needs a stroke color")
	}
	lo, hi := 0, maxZoom
	if l.MinZoom != nil {
		lo = *l.MinZoom
	}
	if l.MaxZoom != nil {
		hi = *l.MaxZoom
	}
	if lo < 0 || hi > maxZoom || lo > hi {
		return fmt.Errorf("zooms %d..%d (want 0 <= min <= max <= %d)", lo, hi, maxZoom)
	}
	if f := l.Filter; f != nil {
		if f.Attribute == "" {
			return errors.New("filter: no attribute")
		}
		switch f.Equals.(type) {
		case nil, string, float64, bool:
		default:
			return errors.New("filter: equals must be a string, a number or a boolean")
		}
		if f.Equals == nil && f.Min == nil && f.Max == nil {
			return errors.New("filter: give equals, min or max")
		}
		if f.Equals != nil && (f.Min != nil || f.Max != nil) {
			return errors.New("filter: equals cannot be combined with min or max")
		}
		if (f.Min != nil && !finite(*f.Min)) || (f.Max != nil && !finite(*f.Max)) || (f.Min != nil && f.Max != nil && *f.Min > *f.Max) {
			return errors.New("filter: min and max must be numbers with min <= max")
		}
	}
	if p := l.Point; p != nil {
		if _, err := ParseColor(p.Color); err != nil {
			return fmt.Errorf("point color: %v", err)
		}
		if !finite(p.Radius) || p.Radius < 0 || p.Radius > maxWidth {
			return fmt.Errorf("point radius %v (want 0..%v)", p.Radius, maxWidth)
		}
		if sc := p.Scale; sc != nil {
			if sc.Attribute == "" {
				return errors.New("scale: no attribute")
			}
			switch sc.Type {
			case "", "linear", "sqrt", "log":
			default:
				return fmt.Errorf("scale: type %q (want linear, sqrt or log)", sc.Type)
			}
			d := sc.Domain
			if !finite(d[0], d[1]) || d[0] >= d[1] {
				return fmt.Errorf("scale: domain %v (want two rising numbers)", d)
			}
			if (sc.Type == "sqrt" && d[0] < 0) || (sc.Type == "log" && d[0] <= 0) {
				return fmt.Errorf("scale: a %s domain cannot start at %v", sc.Type, d[0])
			}
			if sc.Radius == nil && sc.Brightness == nil {
				return errors.New("scale: give a radius range, a brightness range or both")
			}
			if r := sc.Radius; r != nil && (!finite(r[0], r[1]) || r[0] < 0 || r[1] < 0 || r[0] > maxWidth || r[1] > maxWidth) {
				return fmt.Errorf("scale: radius %v (want 0..%v)", *r, maxWidth)
			}
			if b := sc.Brightness; b != nil && (!finite(b[0], b[1]) || b[0] < 0 || b[1] < 0 || b[0] > 1 || b[1] > 1) {
				return fmt.Errorf("scale: brightness %v (want 0..1)", *b)
			}
		}
	}
	return nil
}

// ParseColor reads "#rgb", "#rgba", "#rrggbb" or "#rrggbbaa".
func ParseColor(s string) (color.NRGBA, error) {
	bad := fmt.Errorf("color %q (want #rgb, #rgba, #rrggbb or #rrggbbaa)", s)
	if len(s) == 0 || s[0] != '#' {
		return color.NRGBA{}, bad
	}
	hex := s[1:]
	if len(hex) == 3 || len(hex) == 4 {
		long := make([]byte, 0, 8)
		for i := range len(hex) {
			long = append(long, hex[i], hex[i])
		}
		hex = string(long)
	}
	if len(hex) == 6 {
		hex += "ff"
	}
	if len(hex) != 8 {
		return color.NRGBA{}, bad
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return color.NRGBA{}, bad
	}
	return color.NRGBA{R: uint8(v >> 24), G: uint8(v >> 16), B: uint8(v >> 8), A: uint8(v)}, nil
}

// pass reports whether a feature's attributes pass the filter.
func (f *Filter) pass(attrs map[string]any) bool {
	if f == nil {
		return true
	}
	v, ok := attrs[f.Attribute]
	if !ok {
		return false
	}
	if f.Equals != nil {
		return v == f.Equals
	}
	n, ok := v.(float64)
	if !ok {
		return false
	}
	return (f.Min == nil || n >= *f.Min) && (f.Max == nil || n <= *f.Max)
}

// at is where v sits in the scale's domain, 0 to 1.
func (s *Scale) at(attrs map[string]any) float64 {
	v, ok := attrs[s.Attribute].(float64)
	if !ok || math.IsNaN(v) {
		return 0
	}
	f := func(x float64) float64 { return x }
	switch s.Type {
	case "sqrt":
		f = func(x float64) float64 { return math.Sqrt(max(x, 0)) }
	case "log":
		f = func(x float64) float64 { return math.Log(max(x, s.Domain[0])) }
	}
	lo, hi := f(s.Domain[0]), f(s.Domain[1])
	t := (f(v) - lo) / (hi - lo)
	if math.IsNaN(t) {
		return 0
	}
	return max(0, min(1, t))
}
