package cityview

import (
	"image/color"

	chart "github.com/NimbleMarkets/ntcharts3d"
	m3 "nimbleterminal.dev/nt3d/math"
	"nimbleterminal.dev/ntmaps/city"
)

var (
	groundColor = color.RGBA{46, 57, 63, 255}
	roadColor   = color.RGBA{99, 119, 130, 255}
)

type groundSeries struct {
	ground [4]city.Vec3
	drape  *GroundDrape
}

func (groundSeries) Name() string { return "ground" }
func (s groundSeries) Geometry(chart.Palette) (chart.Geometry, error) {
	c := groundColor
	var mat *chart.Material
	var uv []chart.UV
	if s.drape != nil && s.drape.Texture != nil {
		c = color.RGBA{255, 255, 255, 255}
		mat = &chart.Material{Texture: s.drape.Texture, Unlit: true}
		uv = append([]chart.UV(nil), s.drape.UV[:]...)
	}
	g := chart.Geometry{
		Vertices: make([]chart.Vertex, 4),
		Indices:  []uint32{0, 1, 2, 0, 2, 3},
		Material: mat,
		UV:       uv,
	}
	n := vector(city.Vec3{Z: 1})
	for i, p := range s.ground {
		pos := vector(p)
		g.Vertices[i] = chart.Vertex{Position: pos, Normal: n, Color: c}
		g.Bounds.Include(pos)
	}
	return g, nil
}

type citySeries struct{ geometry chart.Geometry }

func (citySeries) Name() string                                     { return "city" }
func (s citySeries) Geometry(chart.Palette) (chart.Geometry, error) { return s.geometry, nil }
func vector(v city.Vec3) m3.Vec3                                    { return m3.Vec3{X: float32(v.X), Y: float32(v.Y), Z: float32(v.Z)} }
func geometry(scene city.Scene, showRoads bool, colorMode ColorMode) chart.Geometry {
	g := chart.Geometry{LineWidth: 2}
	for _, p := range scene.Ground {
		g.Bounds.Include(vector(p))
	}
	vertex := func(p, n city.Vec3, c color.RGBA) {
		v := chart.Vertex{Position: vector(p), Normal: vector(n), Color: c}
		g.Vertices = append(g.Vertices, v)
		g.Bounds.Include(v.Position)
	}
	addPlinthRing := func(ring []city.Vec3, z float64) {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			g.Lines = append(g.Lines,
				chart.Vertex{Position: vector(city.Vec3{X: a.X, Y: a.Y, Z: z}), Color: plinthColor},
				chart.Vertex{Position: vector(city.Vec3{X: b.X, Y: b.Y, Z: z}), Color: plinthColor},
			)
		}
	}
	for _, b := range scene.Buildings {
		wallTop, wallBottom, roof := buildingColors(b, colorMode)
		spanZ := max(0.1, b.Height.Top-b.Height.Base)
		offset := uint32(len(g.Vertices))
		for _, v := range b.Mesh.Vertices {
			var c color.RGBA
			switch {
			case v.Normal.Z > 0.5:
				c = roof
			case v.Normal.Z < -0.5:
				c = wallBottom
			default:
				t := max(0, min(1, (v.Position.Z-b.Height.Base)/spanZ))
				c = mixRGB(wallBottom, wallTop, t)
			}
			vertex(v.Position, v.Normal, c)
		}
		for _, i := range b.Mesh.Indices {
			g.Indices = append(g.Indices, offset+i)
		}
		if b.Height.Base <= 1.0 {
			z := b.Height.Base + 0.04
			addPlinthRing(b.Footprint, z)
			for _, hole := range b.Holes {
				addPlinthRing(hole, z)
			}
		}
	}
	if showRoads || len(scene.Buildings) == 0 {
		for _, road := range scene.Roads {
			for _, p := range road {
				g.Lines = append(g.Lines, chart.Vertex{Position: vector(p), Color: roadColor})
			}
		}
	}
	return g
}

func initialCamera(scene city.Scene) chart.Camera {
	c := chart.DefaultCamera()
	c.Alpha, c.Beta, c.Distance = 38, -65, 3.1
	c.Projection = chart.Perspective
	ground := scene.Normalize(city.Vec3{})
	c.Target = m3.Vec3{X: float32(ground.X), Y: float32(ground.Y), Z: float32(ground.Z + .12)}
	return c
}
