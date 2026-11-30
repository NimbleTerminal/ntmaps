package cityview

import (
	"image/color"
	"math"

	"nimbleterminal.dev/ntmaps/city"
)

var (
	driveableColor = color.RGBA{R: 68, G: 78, B: 88, A: 255}
	plazaColor     = color.RGBA{R: 114, G: 118, B: 122, A: 255}
	footwayColor   = color.RGBA{R: 102, G: 112, B: 120, A: 255}
	crosswalkColor = color.RGBA{R: 150, G: 158, B: 166, A: 255}
)

func defaultHighwayWidth(hw string) float64 {
	switch hw {
	case "motorway", "trunk":
		return 11.0
	case "motorway_link", "trunk_link", "primary":
		return 9.0
	case "primary_link", "secondary":
		return 7.5
	case "secondary_link", "tertiary":
		return 6.5
	case "tertiary_link", "residential", "unclassified", "road", "living_street":
		return 5.5
	case "pedestrian":
		return 4.5
	case "service", "track":
		return 3.6
	case "crossing":
		return 2.4
	default:
		return 1.8
	}
}

func resolveWayWidth(w city.Way, fallback float64) float64 {
	if w.Width > 0 && !math.IsNaN(w.Width) && !math.IsInf(w.Width, 0) {
		return max(1.0, min(32.0, w.Width))
	}
	if fallback > 0 {
		return fallback
	}
	return defaultHighwayWidth(w.Highway)
}

// buildStreetRibbonMesh compiles categorized street, plaza, sidewalk/footway,
// and crosswalk ways into width-scaled, terrain-draped 3D ribbon geometry
// with smooth intersection caps at shared OSM nodes.
func buildStreetRibbonMesh(scene city.Scene) city.Mesh {
	var out city.Mesh
	hasTerrain := scene.HasTerrain()
	cellStep := 8.0
	if hasTerrain && scene.TerrainGrid > 0 {
		cellSpan := max(scene.Ground[2].X-scene.Ground[0].X, scene.Ground[2].Y-scene.Ground[0].Y) / float64(scene.TerrainGrid)
		cellStep = max(3.0, 0.45*cellSpan)
	}

	type junction struct {
		pos    city.Vec3
		radius float64
		degree int
	}

	emitQuad := func(p0, p1 city.Vec3, halfW, zLift float64, col color.RGBA) {
		dx, dy := p1.X-p0.X, p1.Y-p0.Y
		l := math.Hypot(dx, dy)
		if l <= 1e-6 {
			return
		}
		ox, oy := -dy/l*halfW, dx/l*halfW
		corners := [4]city.Vec3{
			{X: p0.X - ox, Y: p0.Y - oy},
			{X: p1.X - ox, Y: p1.Y - oy},
			{X: p1.X + ox, Y: p1.Y + oy},
			{X: p0.X + ox, Y: p0.Y + oy},
		}
		if hasTerrain {
			for k := range corners {
				corners[k].Z = scene.GroundElevation(corners[k].X, corners[k].Y) + zLift
			}
		} else {
			for k := range corners {
				corners[k].Z = zLift
			}
		}
		ux, uy, uz := corners[1].X-corners[0].X, corners[1].Y-corners[0].Y, corners[1].Z-corners[0].Z
		wx, wy, wz := corners[3].X-corners[0].X, corners[3].Y-corners[0].Y, corners[3].Z-corners[0].Z
		nx, ny, nz := uy*wz-uz*wy, uz*wx-ux*wz, ux*wy-uy*wx
		norm := city.Vec3{Z: 1}
		if nl := math.Sqrt(nx*nx + ny*ny + nz*nz); nl > 1e-9 && nz > 0 {
			norm = city.Vec3{X: nx / nl, Y: ny / nl, Z: nz / nl}
		}
		off := uint32(len(out.Vertices))
		for _, cp := range corners {
			out.Vertices = append(out.Vertices, city.Vertex{Position: cp, Normal: norm, Color: col})
		}
		out.Indices = append(out.Indices, off, off+1, off+2, off, off+2, off+3)
	}

	emitJunctionCap := func(center city.Vec3, radius, zLift float64, col color.RGBA) {
		if radius <= 0.4 {
			return
		}
		const sides = 8
		zc := zLift
		if hasTerrain {
			zc = scene.GroundElevation(center.X, center.Y) + zLift
		}
		base := uint32(len(out.Vertices))
		up := city.Vec3{Z: 1}
		out.Vertices = append(out.Vertices, city.Vertex{
			Position: city.Vec3{X: center.X, Y: center.Y, Z: zc},
			Normal:   up,
			Color:    col,
		})
		for k := 0; k < sides; k++ {
			ang := 2 * math.Pi * float64(k) / sides
			px := center.X + radius*math.Cos(ang)
			py := center.Y + radius*math.Sin(ang)
			pz := zLift
			if hasTerrain {
				pz = scene.GroundElevation(px, py) + zLift
			}
			out.Vertices = append(out.Vertices, city.Vertex{
				Position: city.Vec3{X: px, Y: py, Z: pz},
				Normal:   up,
				Color:    col,
			})
		}
		for k := 0; k < sides; k++ {
			next := (k + 1) % sides
			out.Indices = append(out.Indices, base, base+1+uint32(k), base+1+uint32(next))
		}
	}

	emitWays := func(ways []city.Way, fixedWidth, zLift float64, col color.RGBA, skipLiving bool) {
		if hasTerrain {
			zLift += 0.12
		}
		nodes := map[int64]*junction{}
		var nodeOrder []int64
		for _, w := range ways {
			if skipLiving && w.Highway == "living_street" {
				continue
			}
			width := resolveWayWidth(w, fixedWidth)
			halfW := 0.5 * width
			for i := 1; i < len(w.Points); i++ {
				a, b := w.Points[i-1], w.Points[i]
				steps := 1
				if hasTerrain {
					dist := math.Hypot(b.X-a.X, b.Y-a.Y)
					steps = max(1, min(64, int(math.Ceil(dist/cellStep))))
				}
				for s := 0; s < steps; s++ {
					t0 := float64(s) / float64(steps)
					t1 := float64(s+1) / float64(steps)
					p0 := city.Vec3{X: a.X + (b.X-a.X)*t0, Y: a.Y + (b.Y-a.Y)*t0}
					p1 := city.Vec3{X: a.X + (b.X-a.X)*t1, Y: a.Y + (b.Y-a.Y)*t1}
					emitQuad(p0, p1, halfW, zLift, col)
				}
			}
			if len(w.NodeIDs) == len(w.Points) {
				for idx, nid := range w.NodeIDs {
					if nid == 0 {
						continue
					}
					jn, exists := nodes[nid]
					if !exists {
						jn = &junction{pos: w.Points[idx]}
						nodes[nid] = jn
						nodeOrder = append(nodeOrder, nid)
					}
					jn.degree++
					jn.radius = max(jn.radius, halfW)
				}
			}
		}
		for _, nid := range nodeOrder {
			jn := nodes[nid]
			if jn.degree >= 2 {
				emitJunctionCap(jn.pos, jn.radius, zLift, col)
			}
		}
	}

	emitWays(scene.Driveable, 0, 0.015, driveableColor, false)
	emitWays(scene.Plazas, 4.5, 0.025, plazaColor, false)
	emitWays(scene.Footways, 1.8, 0.032, footwayColor, true)
	emitWays(scene.Sidewalks, 1.8, 0.032, footwayColor, false)
	emitWays(scene.Crosswalks, 2.4, 0.045, crosswalkColor, false)

	// Fallback for datasets containing only uncategorized highway tags (e.g. cycleway/track).
	if len(out.Indices) == 0 && len(scene.Roads) > 0 {
		fallback := city.BuildRibbonMesh(scene.Roads, 2.2, 0.02, roadColor)
		return fallback
	}
	return out
}
