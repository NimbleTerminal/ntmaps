package cityview

import (
	"hash/fnv"
	"image/color"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
)

// ColorMode selects how 3D buildings are colored in the viewer.
type ColorMode uint8

const (
	// ColorsArchitectural uses muted limestone, stone, brick, and curtain-wall
	// glass tones (honoring OSM building:colour / building:material tags) with
	// vertical ground-contact ambient occlusion and base plinth outlines.
	ColorsArchitectural ColorMode = iota
	// ColorsProvenance colors buildings by OSM height source (orange recorded
	// height, blue floor count, gray default height).
	ColorsProvenance
)

var (
	plinthColor = color.RGBA{R: 26, G: 32, B: 38, A: 255}

	namedColors = map[string]color.RGBA{
		"white":      {232, 230, 224, 255},
		"ivory":      {228, 222, 208, 255},
		"cream":      {226, 218, 200, 255},
		"beige":      {214, 202, 182, 255},
		"tan":        {204, 186, 162, 255},
		"sandstone":  {208, 190, 166, 255},
		"limestone":  {214, 208, 196, 255},
		"yellow":     {214, 196, 152, 255},
		"gold":       {204, 182, 136, 255},
		"orange":     {198, 148, 112, 255},
		"brown":      {158, 126, 104, 255},
		"brick":      {176, 118, 98, 255},
		"terracotta": {184, 122, 98, 255},
		"red":        {174, 112, 96, 255},
		"maroon":     {142, 94, 88, 255},
		"grey":       {184, 188, 194, 255},
		"gray":       {184, 188, 194, 255},
		"lightgray":  {206, 210, 214, 255},
		"lightgrey":  {206, 210, 214, 255},
		"silver":     {198, 204, 210, 255},
		"darkgray":   {136, 142, 150, 255},
		"darkgrey":   {136, 142, 150, 255},
		"charcoal":   {104, 110, 118, 255},
		"slate":      {122, 132, 142, 255},
		"black":      {86, 92, 98, 255},
		"blue":       {146, 172, 196, 255},
		"lightblue":  {168, 190, 210, 255},
		"navy":       {112, 132, 156, 255},
		"teal":       {132, 166, 168, 255},
		"green":      {136, 164, 142, 255},
		"copper":     {134, 170, 156, 255},
	}
)

func buildingColors(b city.Volume, mode ColorMode) (wallTop, wallBottom, roof color.RGBA) {
	if mode == ColorsProvenance {
		base := color.RGBA{151, 161, 172, 255}
		if len(b.Mesh.Vertices) > 0 {
			base = b.Mesh.Vertices[0].Color
		}
		return scaleRGB(base, 0.96), scaleRGB(base, 0.72), scaleRGB(base, 1.05)
	}

	neutral := defaultArchitecturalTone(b)
	wall := neutral
	if tagged, ok := parseOSMColor(firstTag(b.Tags, "building:colour", "building:color")); ok {
		// Soften raw CSS/hex primaries toward architectural stone so facades read naturally.
		wall = mixRGB(tagged, neutral, 0.58)
	} else if mat, ok := materialTone(firstTag(b.Tags, "building:material", "facade:material")); ok {
		wall = mixRGB(mat, neutral, 0.70)
	}

	roof = scaleRGB(wall, 1.07)
	if b.Height.RoofShape != "" && b.Height.RoofShape != city.RoofFlat {
		// Default pitched roofs to a muted architectural slate/shingle contrast
		// when no explicit roof:colour or roof:material tag is recorded.
		roof = mixRGB(color.RGBA{146, 152, 162, 255}, wall, 0.48)
	}
	if taggedRoof, ok := parseOSMColor(firstTag(b.Tags, "roof:colour", "roof:color")); ok {
		roof = mixRGB(taggedRoof, roof, 0.62)
	} else if matRoof, ok := materialTone(b.Tags["roof:material"]); ok {
		roof = mixRGB(matRoof, roof, 0.68)
	}

	return wall, scaleRGB(wall, 0.68), roof
}

func defaultArchitecturalTone(b city.Volume) color.RGBA {
	h := fnv.New32a()
	_, _ = h.Write([]byte(b.ID))
	jitter := int(h.Sum32()%15) - 7 // subtle +/-7 per-building separation

	height := b.Height.Top - b.Height.Base
	var base color.RGBA
	switch {
	case height >= 45:
		// High-rise curtain-wall glass & cool granite
		base = color.RGBA{186, 198, 212, 255}
	case height >= 18:
		// Mid-rise architectural limestone & precast concrete
		base = color.RGBA{204, 202, 196, 255}
	default:
		// Low-rise warm stone / brick-sand massing
		base = color.RGBA{208, 198, 186, 255}
	}
	return color.RGBA{
		R: clampByte(int(base.R) + jitter),
		G: clampByte(int(base.G) + jitter),
		B: clampByte(int(base.B) + jitter),
		A: 255,
	}
}

func materialTone(s string) (color.RGBA, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "brick":
		return color.RGBA{184, 134, 114, 255}, true
	case "glass", "mirror":
		return color.RGBA{164, 186, 206, 255}, true
	case "stone", "limestone", "sandstone", "marble", "granite":
		return color.RGBA{212, 204, 192, 255}, true
	case "concrete", "cement_block", "plaster", "stucco":
		return color.RGBA{198, 200, 202, 255}, true
	case "metal", "steel", "aluminium", "aluminum":
		return color.RGBA{178, 186, 194, 255}, true
	case "copper":
		return color.RGBA{136, 172, 158, 255}, true
	case "wood", "timber":
		return color.RGBA{188, 162, 136, 255}, true
	case "slate", "tar_paper", "asphalt":
		return color.RGBA{118, 124, 132, 255}, true
	}
	return color.RGBA{}, false
}

func parseOSMColor(s string) (color.RGBA, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return color.RGBA{}, false
	}
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	if c, ok := namedColors[s]; ok {
		return c, true
	}
	if strings.HasPrefix(s, "#") {
		hex := s[1:]
		switch len(hex) {
		case 3:
			r, e1 := strconv.ParseUint(string([]byte{hex[0], hex[0]}), 16, 8)
			g, e2 := strconv.ParseUint(string([]byte{hex[1], hex[1]}), 16, 8)
			b, e3 := strconv.ParseUint(string([]byte{hex[2], hex[2]}), 16, 8)
			if e1 == nil && e2 == nil && e3 == nil {
				return color.RGBA{uint8(r), uint8(g), uint8(b), 255}, true
			}
		case 6:
			v, err := strconv.ParseUint(hex, 16, 32)
			if err == nil {
				return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}, true
			}
		}
	}
	return color.RGBA{}, false
}

func firstTag(tags map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(tags[k]); v != "" {
			return v
		}
	}
	return ""
}

func mixRGB(a, b color.RGBA, t float64) color.RGBA {
	return color.RGBA{
		R: clampByte(int(float64(a.R)*t + float64(b.R)*(1-t) + 0.5)),
		G: clampByte(int(float64(a.G)*t + float64(b.G)*(1-t) + 0.5)),
		B: clampByte(int(float64(a.B)*t + float64(b.B)*(1-t) + 0.5)),
		A: 255,
	}
}

func scaleRGB(c color.RGBA, k float64) color.RGBA {
	return color.RGBA{
		R: clampByte(int(float64(c.R)*k + 0.5)),
		G: clampByte(int(float64(c.G)*k + 0.5)),
		B: clampByte(int(float64(c.B)*k + 0.5)),
		A: c.A,
	}
}

func clampByte(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}
