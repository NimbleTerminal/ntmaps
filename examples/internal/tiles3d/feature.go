package tiles3d

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// DescribeFeature is a line about a picked feature. A building of
// ntmaps-buildings (worldtiles.FeatureClass) is named, measured and
// credited; of anything else, every property is listed by name. Nil is "".
func DescribeFeature(e *nt3dtiles3d.Entity) string {
	if e == nil {
		return ""
	}
	if _, ok := e.Float64(worldtiles.PropertyHeight); e.Class != worldtiles.FeatureClass || !ok {
		var parts []string
		for _, name := range slices.Sorted(maps.Keys(e.Properties)) {
			parts = append(parts, printable(fmt.Sprintf("%s %v", name, e.Properties[name])))
		}
		return strings.Join(parts, " · ")
	}
	text := func(name string) string {
		s, _ := e.String(name)
		return printable(s)
	}
	name := text(worldtiles.PropertyName)
	if name == "" {
		name = "unnamed building"
	}
	parts := []string{name}
	if class := text(worldtiles.PropertyClass); class != "" {
		parts = append(parts, strings.ReplaceAll(class, "_", " "))
	}
	height, _ := e.Float64(worldtiles.PropertyHeight)
	tall := fmt.Sprintf("%.1f m", height)
	switch source := text(worldtiles.PropertyHeightSource); text(worldtiles.PropertyHeightFrom) {
	case worldtiles.HeightFloors.String():
		tall += " (from its floors)"
	case worldtiles.HeightDefault.String():
		tall += " (assumed)"
	default:
		if source != "" {
			tall += " (" + source + ")"
		}
	}
	parts = append(parts, tall)
	if source := text(worldtiles.PropertyOutlineSource); source != "" {
		parts = append(parts, "outline "+source)
	}
	if id, ok := e.Floats(worldtiles.PropertyID); ok && len(id) == 16 {
		var b [16]byte
		for i, v := range id {
			b[i] = byte(v)
		}
		if b != [16]byte{} {
			parts = append(parts, fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]))
		}
	}
	return strings.Join(parts, " · ")
}

// printable is s without the control and formatting characters a terminal
// would act on: the text comes from whoever made the tileset.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r >= 0x7f && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, s)
}
