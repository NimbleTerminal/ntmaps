package cityview

import (
	"image/color"
	"math"

	chart "github.com/NimbleMarkets/ntcharts3d"
	m3 "nimbleterminal.dev/nt3d/math"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

var (
	groundColor = bake.GroundColor
	roadColor   = bake.RoadColor
	plinthColor = bake.PlinthColor
)

type groundSeries struct {
	scene city.Scene
	drape *GroundDrape
}

func (groundSeries) Name() string { return "ground" }
func (s groundSeries) Geometry(chart.Palette) (chart.Geometry, error) {
	if s.scene.HasTerrain() {
		return s.terrainGeometry(), nil
	}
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
	for i, p := range s.scene.Ground {
		pos := vector(p)
		g.Vertices[i] = chart.Vertex{Position: pos, Normal: n, Color: c}
		g.Bounds.Include(pos)
	}
	return g, nil
}

func (s groundSeries) terrainGeometry() chart.Geometry {
	tm := s.scene.Terrain
	n := s.scene.TerrainGrid
	stride := n + 1
	textured := s.drape != nil && s.drape.Texture != nil

	var mat *chart.Material
	var uv []chart.UV
	if textured {
		mat = &chart.Material{Texture: s.drape.Texture, Unlit: true}
		uv = make([]chart.UV, len(tm.Vertices))
	}

	g := chart.Geometry{
		Vertices: make([]chart.Vertex, len(tm.Vertices)),
		Indices:  append([]uint32(nil), tm.Indices...),
		Material: mat,
		UV:       uv,
	}

	// Normalized sun vector (0.45, -0.40, 0.80) for subtle relief shading on
	// unlit draped imagery; flat normals (0,0,1) evaluate to shade = 1.0.
	const sunX, sunY, sunZ = 0.4494, -0.3995, 0.7990
	var uWest, vSouth, uEast, vNorth float32
	if textured {
		uWest, vSouth = s.drape.UV[0].U, s.drape.UV[0].V
		uEast, vNorth = s.drape.UV[2].U, s.drape.UV[2].V
	}

	for row := 0; row <= n; row++ {
		ty := float32(row) / float32(n)
		for col := 0; col <= n; col++ {
			idx := row*stride + col
			tv := tm.Vertices[idx]
			pos := vector(tv.Position)
			norm := vector(tv.Normal)
			colRGBA := groundColor
			if textured {
				tx := float32(col) / float32(n)
				uv[idx] = chart.UV{
					U: uWest + tx*(uEast-uWest),
					V: vSouth + ty*(vNorth-vSouth),
				}
				ndotl := max(0, tv.Normal.X*sunX+tv.Normal.Y*sunY+tv.Normal.Z*sunZ)
				shade := max(0.72, min(1.0, 0.68+0.405*ndotl))
				v8 := uint8(math.Round(shade * 255))
				colRGBA = color.RGBA{R: v8, G: v8, B: v8, A: 255}
			}
			g.Vertices[idx] = chart.Vertex{Position: pos, Normal: norm, Color: colRGBA}
			g.Bounds.Include(pos)
		}
	}
	return g
}

type citySeries struct{ geometry chart.Geometry }

func (citySeries) Name() string                                     { return "city" }
func (s citySeries) Geometry(chart.Palette) (chart.Geometry, error) { return s.geometry, nil }
func vector(v city.Vec3) m3.Vec3                                    { return m3.Vec3{X: float32(v.X), Y: float32(v.Y), Z: float32(v.Z)} }
func geometry(scene city.Scene, showRoads bool, colorMode ColorMode) chart.Geometry {
	g := chart.Geometry{LineWidth: 2}
	g.Bounds.Include(vector(scene.Min))
	g.Bounds.Include(vector(scene.Max))
	for _, p := range scene.Ground {
		g.Bounds.Include(vector(p))
	}
	vertex := func(p, n city.Vec3, c color.RGBA) {
		v := chart.Vertex{Position: vector(p), Normal: vector(n), Color: c}
		g.Vertices = append(g.Vertices, v)
		g.Bounds.Include(v.Position)
	}
	addFlatPlinthRing := func(ring []city.Vec3, z float64) {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			g.Lines = append(g.Lines,
				chart.Vertex{Position: vector(city.Vec3{X: a.X, Y: a.Y, Z: z}), Color: plinthColor},
				chart.Vertex{Position: vector(city.Vec3{X: b.X, Y: b.Y, Z: z}), Color: plinthColor},
			)
		}
	}
	addTerrainPlinthRing := func(ring []city.Vec3) {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			steps := max(1, min(16, int(math.Ceil(math.Hypot(b.X-a.X, b.Y-a.Y)/8.0))))
			prev := city.Vec3{X: a.X, Y: a.Y, Z: scene.GroundElevation(a.X, a.Y) + 0.04}
			for k := 1; k <= steps; k++ {
				t := float64(k) / float64(steps)
				x := a.X + (b.X-a.X)*t
				y := a.Y + (b.Y-a.Y)*t
				cur := city.Vec3{X: x, Y: y, Z: scene.GroundElevation(x, y) + 0.04}
				g.Lines = append(g.Lines,
					chart.Vertex{Position: vector(prev), Color: plinthColor},
					chart.Vertex{Position: vector(cur), Color: plinthColor},
				)
				prev = cur
			}
		}
	}
	hasTerrain := scene.HasTerrain()
	for _, b := range scene.Buildings {
		wallTop, wallBottom, roof := buildingColors(b, colorMode)
		spanZ := max(0.1, b.Height.Top-b.Height.Base)
		offset := uint32(len(g.Vertices))
		for _, v := range b.Mesh.Vertices {
			var c color.RGBA
			switch {
			case v.Normal.Z > 0.01:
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
		if hasTerrain {
			if b.Tags["min_height"] == "" && b.Tags["building:min_level"] == "" {
				addTerrainPlinthRing(b.Footprint)
				for _, hole := range b.Holes {
					addTerrainPlinthRing(hole)
				}
			}
		} else if b.Height.Base <= 1.0 {
			z := b.Height.Base + 0.04
			addFlatPlinthRing(b.Footprint, z)
			for _, hole := range b.Holes {
				addFlatPlinthRing(hole, z)
			}
		}
	}
	if showRoads || len(scene.Buildings) == 0 {
		ribbons := buildStreetRibbonMesh(scene)
		offset := uint32(len(g.Vertices))
		for _, v := range ribbons.Vertices {
			vertex(v.Position, v.Normal, v.Color)
		}
		for _, idx := range ribbons.Indices {
			g.Indices = append(g.Indices, offset+idx)
		}
	}
	return g
}

func initialCamera(scene city.Scene) chart.Camera {
	c := chart.DefaultCamera()
	c.Alpha, c.Beta, c.Distance = 38, -65, 3.1
	c.Projection = chart.Perspective
	ground := scene.Normalize(city.Vec3{Z: scene.GroundElevation(0, 0)})
	c.Target = m3.Vec3{X: float32(ground.X), Y: float32(ground.Y), Z: float32(ground.Z + .12)}
	return c
}
