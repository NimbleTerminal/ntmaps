// Package worldtiles holds the cell arithmetic and size classes for a
// world-wide OGC 3D Tiles dataset of buildings, in one of two layouts
// (Layout): one implicit quadtree whose tiles hold meshes and Gaussian
// splats together, or two over the same tiles, one of meshes and one of
// splats (Kind), under a root tileset that names both. Each root covers the
// whole globe as one geographic region; at level L the world is a grid of
// 2^L columns by 2^L rows, so a cell is 360/2^L degrees wide and 180/2^L
// degrees tall, with x counting east from longitude -180 and y counting
// north from latitude -90. Building content lives at levels 8 to 15: a
// building is a mesh from the level LevelFor chooses for it (12 to 15) down
// to its leaf, and Gaussian splats at the levels above. A leaf is a tile at
// level 15, or one at levels 12 to 14 that holds at most LeafBuildings
// buildings, where every building is a mesh. Baking works in level-8 cells
// (1.40625 by 0.703125 degrees), each the root of its own subtree. Levels 0
// to 7 hold an overview, splats merged from the cells below them
// (BuildOverview), so that a country stays in view from far away and a
// continent from orbit.
package worldtiles

import "math"

const (
	BakeLevel          = 8  // unit of work and second subtree level
	MinOverviewLevel   = 0  // the coarsest level with anything to draw: overview tiles are at 0 to 7
	MinContentLevel    = 8  // the coarsest level a cell's bake writes: a bake cell's own tile
	MinMeshLevel       = 12 // the coarsest level LevelFor chooses: below it every building is splats
	MaxSplatLevel      = 14 // the finest level with splats: at LeafLevel every building is a mesh
	LeafLevel          = 15
	LeafBuildings      = 50 // a tile at levels 12 to 14 holding at most this many buildings is a leaf
	AvailableLevels    = 16
	SubtreeLevels      = 8
	RootGeometricError = 409600.0 // metres; halves per level: 100 at 12, 25 at 14

	RootMinHeight, RootMaxHeight = -500.0, 9000.0
)

// Tile is one quadtree cell. X counts east from longitude -180 and Y counts
// north from latitude -90. In JSON, such as a manifest's cell, its keys are
// level, x and y, as in a ManifestTile.
type Tile struct {
	Level int `json:"level"`
	X     int `json:"x"`
	Y     int `json:"y"`
}

// TileAt returns the level-L cell containing the point. Longitude is wrapped
// into [-180, 180), so 180 maps to x 0; latitude is clamped, so 90 (and
// anything beyond) maps to the top row. A NaN coordinate maps to column or
// row 0. level must be in [0, 62].
func TileAt(level int, lat, lon float64) Tile {
	n := 1 << level
	return Tile{Level: level, X: wrapIndex(lon, n), Y: clampIndex(lat, 90, n)}
}

// wrapIndex maps a longitude to a column in [0, n).
func wrapIndex(lon float64, n int) int {
	if math.IsNaN(lon) || math.IsInf(lon, 0) {
		return 0
	}
	f := math.Mod(lon+180, 360)
	if f < 0 {
		f += 360
	}
	// f can round up to exactly 360 for values just west of -180.
	return min(int(f/360*float64(n)), n-1)
}

// clampIndex maps a coordinate in [-half, half] to a cell index in [0, n),
// clamping values outside that range.
func clampIndex(v, half float64, n int) int {
	if math.IsNaN(v) {
		return 0
	}
	f := (v + half) / (2 * half) * float64(n)
	if f <= 0 {
		return 0
	}
	if f >= float64(n) {
		return n - 1
	}
	return int(f)
}

func (t Tile) cols() float64 { return float64(int(1) << t.Level) }

// West is the cell's western edge in degrees longitude.
func (t Tile) West() float64 { return -180 + float64(t.X)*360/t.cols() }

// East is the cell's eastern edge in degrees longitude.
func (t Tile) East() float64 { return -180 + float64(t.X+1)*360/t.cols() }

// South is the cell's southern edge in degrees latitude.
func (t Tile) South() float64 { return -90 + float64(t.Y)*180/t.cols() }

// North is the cell's northern edge in degrees latitude.
func (t Tile) North() float64 { return -90 + float64(t.Y+1)*180/t.cols() }

// Center returns the cell's middle point.
func (t Tile) Center() (lat, lon float64) {
	return (t.South() + t.North()) / 2, (t.West() + t.East()) / 2
}

// Ancestor returns the cell at the given coarser level that contains t.
// level must be in [0, t.Level].
func (t Tile) Ancestor(level int) Tile {
	shift := t.Level - level
	return Tile{Level: level, X: t.X >> shift, Y: t.Y >> shift}
}

// Contains reports whether the point is in the cell. Cells are half-open:
// the south and west edges belong to the cell, the north and east edges to
// the neighbour, except that latitude 90 belongs to the top row and
// longitude 180 wraps to column 0. A NaN coordinate is in no cell.
func (t Tile) Contains(lat, lon float64) bool {
	if math.IsNaN(lat) || math.IsNaN(lon) {
		return false
	}
	return TileAt(t.Level, lat, lon) == t
}

// Valid reports whether t is a real cell: level 0 to LeafLevel, and X and Y
// inside the grid for that level.
func (t Tile) Valid() bool {
	if t.Level < 0 || t.Level > LeafLevel {
		return false
	}
	n := 1 << t.Level
	return t.X >= 0 && t.X < n && t.Y >= 0 && t.Y < n
}

// TilesCovering returns every level-L cell the box touches, row-major (Y
// ascending, then X ascending). Boxes are in degrees; latitudes and
// longitudes outside the world are clamped to it, so east 180 stays in the
// last column. The box must not cross the antimeridian: a box with east <
// west or north < south, or with a NaN edge, returns nil. A box whose edge
// lies exactly on a cell boundary includes the cell beyond it, matching
// TileAt. level must be in [0, 15]; the result has one entry per cell, so
// callers should keep boxes modest at fine levels.
func TilesCovering(level int, west, south, east, north float64) []Tile {
	if !(east >= west) || !(north >= south) {
		return nil
	}
	n := 1 << level
	x0, x1 := clampIndex(west, 180, n), clampIndex(east, 180, n)
	y0, y1 := clampIndex(south, 90, n), clampIndex(north, 90, n)
	tiles := make([]Tile, 0, (x1-x0+1)*(y1-y0+1))
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			tiles = append(tiles, Tile{Level: level, X: x, Y: y})
		}
	}
	return tiles
}
