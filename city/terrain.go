package city

import (
	"image/color"
	"math"
)

const (
	terrainSurfaceBias    = 0.1
	maxSampledElevation   = 100000.0
	defaultTerrainGrid    = 32
	maxTerrainGrid        = 256
	maxRoadTerrainSubdivs = 32
)

// ElevationFunc samples terrain elevation in meters at a geographic coordinate.
// Returning ok == false or a nonfinite value indicates missing elevation data.
type ElevationFunc func(Coordinate) (meters float64, ok bool)

// HasTerrain reports whether the scene contains a subdivided 3D terrain mesh.
func (s Scene) HasTerrain() bool {
	return s.TerrainGrid > 0 && len(s.Terrain.Vertices) == (s.TerrainGrid+1)*(s.TerrainGrid+1)
}

// GroundElevation returns the local grade elevation in meters at (x, y)
// relative to Scene.Datum (0 when the scene is flat). The rendered ground/terrain
// mesh sits terrainSurfaceBias (0.1 m) below grade to avoid coplanar z-fighting.
func (s Scene) GroundElevation(x, y float64) float64 {
	if !s.HasTerrain() || !finite(x) || !finite(y) {
		return 0
	}
	n := s.TerrainGrid
	stride := n + 1
	minX, minY := s.Ground[0].X, s.Ground[0].Y
	maxX, maxY := s.Ground[2].X, s.Ground[2].Y
	spanX, spanY := maxX-minX, maxY-minY
	if spanX <= 0 || spanY <= 0 {
		return s.Terrain.Vertices[0].Position.Z + terrainSurfaceBias
	}
	fx := max(0, min(float64(n), (x-minX)/spanX*float64(n)))
	fy := max(0, min(float64(n), (y-minY)/spanY*float64(n)))
	col := min(n-1, int(math.Floor(fx)))
	row := min(n-1, int(math.Floor(fy)))
	u := fx - float64(col)
	v := fy - float64(row)

	z00 := s.Terrain.Vertices[row*stride+col].Position.Z + terrainSurfaceBias
	z10 := s.Terrain.Vertices[row*stride+col+1].Position.Z + terrainSurfaceBias
	z11 := s.Terrain.Vertices[(row+1)*stride+col+1].Position.Z + terrainSurfaceBias
	z01 := s.Terrain.Vertices[(row+1)*stride+col].Position.Z + terrainSurfaceBias
	if u >= v {
		return z00 + u*(z10-z00) + v*(z11-z10)
	}
	return z00 + u*(z11-z01) + v*(z01-z00)
}

func buildTerrain(proj Projection, minX, minY, maxX, maxY float64, n int, elev ElevationFunc) (datum float64, mesh Mesh, ok bool) {
	if elev == nil || n <= 0 || maxX <= minX || maxY <= minY {
		return 0, Mesh{}, false
	}
	stride := n + 1
	total := stride * stride
	raw := make([]float64, total)
	valid := make([]bool, total)
	queue := make([]int, 0, total)

	originZ, originOK := elev(proj.Origin)
	validOrigin := originOK && finite(originZ) && math.Abs(originZ) <= maxSampledElevation

	validCount := 0
	validSum := 0.0
	for row := 0; row <= n; row++ {
		y := minY + (maxY-minY)*float64(row)/float64(n)
		for col := 0; col <= n; col++ {
			x := minX + (maxX-minX)*float64(col)/float64(n)
			idx := row*stride + col
			c := proj.Unproject(x, y)
			if !c.Valid() {
				continue
			}
			if z, zOK := elev(c); zOK && finite(z) && math.Abs(z) <= maxSampledElevation {
				raw[idx] = z
				valid[idx] = true
				queue = append(queue, idx)
				validCount++
				validSum += z
			}
		}
	}
	if validCount == 0 && !validOrigin {
		return 0, Mesh{}, false
	}
	if validOrigin {
		datum = originZ
	} else {
		datum = validSum / float64(validCount)
	}

	if validCount == 0 {
		for i := range raw {
			raw[i] = datum
		}
	} else if validCount < total {
		// Propagate nearest valid elevations into any missing coastal/void cells.
		for head := 0; head < len(queue); head++ {
			cur := queue[head]
			cr, cc := cur/stride, cur%stride
			for _, off := range [4][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
				nr, nc := cr+off[0], cc+off[1]
				if nr < 0 || nr > n || nc < 0 || nc > n {
					continue
				}
				nIdx := nr*stride + nc
				if !valid[nIdx] {
					valid[nIdx] = true
					raw[nIdx] = raw[cur]
					queue = append(queue, nIdx)
				}
			}
		}
	}

	grade := make([]float64, total)
	for i, z := range raw {
		grade[i] = z - datum
	}

	dx := (maxX - minX) / float64(n)
	dy := (maxY - minY) / float64(n)
	groundCol := color.RGBA{46, 57, 63, 255}
	mesh.Vertices = make([]Vertex, total)
	for row := 0; row <= n; row++ {
		y := minY + (maxY-minY)*float64(row)/float64(n)
		for col := 0; col <= n; col++ {
			x := minX + (maxX-minX)*float64(col)/float64(n)
			idx := row*stride + col
			var dzdx, dzdy float64
			switch {
			case n == 1 && col == 0:
				dzdx = (grade[row*stride+1] - grade[row*stride]) / dx
			case col == 0:
				dzdx = (grade[row*stride+1] - grade[row*stride]) / dx
			case col == n:
				dzdx = (grade[row*stride+n] - grade[row*stride+n-1]) / dx
			default:
				dzdx = (grade[row*stride+col+1] - grade[row*stride+col-1]) / (2 * dx)
			}
			switch {
			case row == 0:
				dzdy = (grade[stride+col] - grade[col]) / dy
			case row == n:
				dzdy = (grade[n*stride+col] - grade[(n-1)*stride+col]) / dy
			default:
				dzdy = (grade[(row+1)*stride+col] - grade[(row-1)*stride+col]) / (2 * dy)
			}
			nx, ny, nz := -dzdx, -dzdy, 1.0
			inv := 1.0 / math.Sqrt(nx*nx+ny*ny+nz*nz)
			mesh.Vertices[idx] = Vertex{
				Position: Vec3{X: x, Y: y, Z: grade[idx] - terrainSurfaceBias},
				Normal:   Vec3{X: nx * inv, Y: ny * inv, Z: nz * inv},
				Color:    groundCol,
			}
		}
	}

	mesh.Indices = make([]uint32, 0, 6*n*n)
	for row := 0; row < n; row++ {
		for col := 0; col < n; col++ {
			v00 := uint32(row*stride + col)
			v10 := v00 + 1
			v01 := uint32((row+1)*stride + col)
			v11 := v01 + 1
			mesh.Indices = append(mesh.Indices, v00, v10, v11, v00, v11, v01)
		}
	}
	return datum, mesh, true
}

func ringCentroid(ring []Vec3) Vec3 {
	if len(ring) == 0 {
		return Vec3{}
	}
	var sx, sy float64
	for _, p := range ring {
		sx += p.X
		sy += p.Y
	}
	inv := 1.0 / float64(len(ring))
	return Vec3{X: sx * inv, Y: sy * inv}
}

func (s Scene) footprintGrades(ring []Vec3, holes [][]Vec3) (minGrade, maxGrade, centroidGrade float64) {
	c := ringCentroid(ring)
	centroidGrade = s.GroundElevation(c.X, c.Y)
	minGrade, maxGrade = centroidGrade, centroidGrade
	include := func(x, y float64) {
		g := s.GroundElevation(x, y)
		minGrade = min(minGrade, g)
		maxGrade = max(maxGrade, g)
	}
	loX, hiX := ring[0].X, ring[0].X
	loY, hiY := ring[0].Y, ring[0].Y
	for _, p := range ring {
		include(p.X, p.Y)
		loX, hiX = min(loX, p.X), max(hiX, p.X)
		loY, hiY = min(loY, p.Y), max(hiY, p.Y)
	}
	for _, hole := range holes {
		for _, p := range hole {
			include(p.X, p.Y)
		}
	}
	// Also sample interior terrain grid vertices inside the footprint's XY box
	// so local hill crests or saddle troughs inside wide buildings are respected.
	if s.HasTerrain() {
		n := s.TerrainGrid
		gMinX, gMinY := s.Ground[0].X, s.Ground[0].Y
		gMaxX, gMaxY := s.Ground[2].X, s.Ground[2].Y
		spanX, spanY := gMaxX-gMinX, gMaxY-gMinY
		if spanX > 0 && spanY > 0 {
			c0 := max(0, int(math.Ceil((loX-gMinX)/spanX*float64(n))))
			c1 := min(n, int(math.Floor((hiX-gMinX)/spanX*float64(n))))
			r0 := max(0, int(math.Ceil((loY-gMinY)/spanY*float64(n))))
			r1 := min(n, int(math.Floor((hiY-gMinY)/spanY*float64(n))))
			stride := n + 1
			for row := r0; row <= r1; row++ {
				for col := c0; col <= c1; col++ {
					gp := s.Terrain.Vertices[row*stride+col].Position
					if containsWithHoles(ring, holes, Vec3{X: gp.X, Y: gp.Y}) {
						g := gp.Z + terrainSurfaceBias
						minGrade = min(minGrade, g)
						maxGrade = max(maxGrade, g)
					}
				}
			}
		}
	}
	return minGrade, maxGrade, centroidGrade
}

func groundBuildingHeight(rel Height, minGrade, maxGrade, refGrade float64) Height {
	h := rel
	roofRise := max(0, rel.Top-rel.Eaves)
	if rel.Base == 0 {
		h.Top = max(refGrade+rel.Top, maxGrade+min(rel.Top, 2.0))
		h.Base = minGrade
		if maxGrade-minGrade > 1e-6 {
			// Tuck downhill foundations 5 cm below the rendered terrain mesh
			// (which sits at minGrade - 0.10 m) so sloped cells show no gap.
			h.Base = minGrade - 0.15
		}
		if h.Base >= h.Top {
			h.Top = h.Base + max(1.0, rel.Top)
		}
	} else {
		h.Base = refGrade + rel.Base
		h.Top = refGrade + rel.Top
		if h.Top <= maxGrade {
			span := max(1.0, rel.Top-rel.Base)
			h.Base = maxGrade
			h.Top = maxGrade + span
		}
	}
	if h.RoofShape == "" || h.RoofShape == RoofFlat || roofRise <= 0 {
		h.Eaves = h.Top
	} else {
		h.Eaves = max(h.Base, h.Top-min(roofRise, h.Top-h.Base))
	}
	return h
}

func (s Scene) drapeRoadSegment(a, b Vec3) [][]Vec3 {
	if !s.HasTerrain() {
		return [][]Vec3{{a, b}}
	}
	cellStep := max(4.0, max(s.Ground[2].X-s.Ground[0].X, s.Ground[2].Y-s.Ground[0].Y)/float64(s.TerrainGrid))
	dist := math.Hypot(b.X-a.X, b.Y-a.Y)
	steps := max(1, min(maxRoadTerrainSubdivs, int(math.Ceil(dist/cellStep))))
	const roadLift = 0.02
	segs := make([][]Vec3, 0, steps)
	prev := Vec3{X: a.X, Y: a.Y, Z: s.GroundElevation(a.X, a.Y) + roadLift}
	for k := 1; k <= steps; k++ {
		t := float64(k) / float64(steps)
		nx := a.X + (b.X-a.X)*t
		ny := a.Y + (b.Y-a.Y)*t
		cur := Vec3{X: nx, Y: ny, Z: s.GroundElevation(nx, ny) + roadLift}
		if prev != cur {
			segs = append(segs, []Vec3{prev, cur})
			prev = cur
		}
	}
	return segs
}
