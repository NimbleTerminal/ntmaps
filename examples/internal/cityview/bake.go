package cityview

import (
	"image/color"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

// The glb and 3D Tiles writers, the building colors and the street ribbons
// live in nimbleterminal.dev/ntmaps/city/bake, where any program can
// import them. These names keep the viewer's own code reading as before.

// ColorMode selects how buildings are colored.
type ColorMode = bake.ColorMode

const (
	ColorsArchitectural = bake.ColorsArchitectural
	ColorsProvenance    = bake.ColorsProvenance
)

// TilesetOptions configures OGC 3D Tiles 1.1 baking.
type TilesetOptions = bake.TilesetOptions

var (
	WriteGLB          = bake.WriteGLB
	EncodeGLB         = bake.EncodeGLB
	Bake3DTiles       = bake.Bake3DTiles
	Write3DTiles      = bake.Write3DTiles
	SceneGroundBounds = bake.SceneGroundBounds

	driveableColor = bake.DriveableColor
	footwayColor   = bake.FootwayColor
	plazaColor     = bake.PlazaColor
	crosswalkColor = bake.CrosswalkColor
)

func buildingColors(b city.Volume, mode ColorMode) (wallTop, wallBottom, roof color.RGBA) {
	return bake.BuildingColors(b, mode)
}

func mixRGB(a, b color.RGBA, t float64) color.RGBA { return bake.MixRGB(a, b, t) }

func buildStreetRibbonMesh(scene city.Scene) city.Mesh { return bake.StreetRibbonMesh(scene) }
