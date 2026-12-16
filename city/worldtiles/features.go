package worldtiles

import (
	"encoding/hex"
	"math"
	"strings"

	"nimbleterminal.dev/ntmaps/city/bake"
)

// The class and the properties of the feature table in every tile with a
// mesh: a row for each building drawn as a mesh there. A tile leaves out a
// property none of its buildings has.
const (
	FeatureClass = "building"

	PropertyID            = "id"             // the building's Overture id, as its 16 bytes
	PropertyName          = "name"           // its primary name
	PropertyClass         = "class"          // its Overture class, or its subtype when it has no class
	PropertyHeight        = "height"         // metres from the ground to its highest roof, to 0.1 m
	PropertyHeightFrom    = "height_from"    // "recorded", "floors" (counted) or "default" (none known)
	PropertyHeightSource  = "height_source"  // the dataset a recorded height is from
	PropertyOutlineSource = "outline_source" // the dataset its outline is from
)

// String is the rule as a tile's height_from names it.
func (r HeightRule) String() string {
	switch r {
	case HeightRecorded:
		return "recorded"
	case HeightFloors:
		return "floors"
	}
	return "default"
}

// meshFeatures are the features of a tile's mesh, one per building:
// vertex has the index in buildings of each vertex's building. Features are
// numbered as the mesh comes to them, so that the numbers run in order and
// compress well; a building the mesher did not build is none. The buildings
// are prepareBuildings', whose footprints have their final heights.
func meshFeatures(buildings []Building, vertex []uint32) *bake.Features {
	f := &bake.Features{Class: FeatureClass, Vertex: make([]uint32, len(vertex))}
	number := make([]uint32, len(buildings)) // from 1; 0 is not met yet
	var ids [][16]byte
	var heights []float32
	var names, classes, froms, heightSources, outlineSources []string
	for i, at := range vertex {
		if number[at] == 0 {
			b := buildings[at]
			number[at] = uint32(len(ids) + 1)
			top := 0.0
			for _, fp := range b.Footprints {
				top = math.Max(top, footprintHeight(fp))
			}
			ids = append(ids, uuidOf(b.ID))
			heights = append(heights, float32(math.Round(top*10)/10))
			names = append(names, b.Name)
			classes = append(classes, b.Class)
			froms = append(froms, b.Rule.String())
			heightSources = append(heightSources, b.HeightSource)
			outlineSources = append(outlineSources, b.OutlineSource)
		}
		f.Vertex[i] = number[at] - 1
	}
	f.Count = len(ids)
	f.Properties = []bake.FeatureProperty{
		{Name: PropertyID, UUIDs: ids},
		{Name: PropertyName, Strings: names},
		{Name: PropertyClass, Strings: classes},
		{Name: PropertyHeight, Numbers: heights},
		{Name: PropertyHeightFrom, Strings: froms},
		{Name: PropertyHeightSource, Strings: heightSources},
		{Name: PropertyOutlineSource, Strings: outlineSources},
	}
	return f
}

// uuidOf is an Overture id's 16 bytes, or zeros for one that is not a UUID.
func uuidOf(id string) (out [16]byte) {
	raw, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	if err == nil && len(raw) == len(out) {
		copy(out[:], raw)
	}
	return out
}
