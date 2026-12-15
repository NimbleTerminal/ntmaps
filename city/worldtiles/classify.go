package worldtiles

// Size-class thresholds: a building is a mesh from the first (coarsest) level
// whose height or footprint-area threshold it meets.
const (
	level12MinHeightM = 150.0
	level13MinHeightM = 60.0
	level13MinAreaM2  = 20000.0
	level14MinHeightM = 25.0
	level14MinAreaM2  = 3000.0
)

// LevelFor returns the coarsest quadtree level at which a building is a
// mesh: from that level down to the leaves (15) it is a mesh, and at the
// levels above, down from 8, it is splats. So tall or large buildings are
// meshes from far away while small ones only become meshes up close:
// level 12 for height >= 150 m; level 13 for height >= 60 m or footprint
// area >= 20,000 m²; level 14 for height >= 25 m or area >= 3,000 m²;
// level 15 for everything else. NaN compares as "not >=", so a building
// with an unknown measure is classified by the other one alone.
func LevelFor(heightM, areaM2 float64) int {
	switch {
	case heightM >= level12MinHeightM:
		return 12
	case heightM >= level13MinHeightM || areaM2 >= level13MinAreaM2:
		return 13
	case heightM >= level14MinHeightM || areaM2 >= level14MinAreaM2:
		return 14
	default:
		return LeafLevel
	}
}
