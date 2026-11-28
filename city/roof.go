package city

import (
	"image/color"
	"math"
	"slices"
)

func clampBuildingHeight(h Height, maxHeight float64) Height {
	roofRise := max(0, h.Top-h.Eaves)
	h.Top = min(h.Top, maxHeight)
	if h.Base >= h.Top {
		h.Base = 0
	}
	if h.RoofShape == "" || h.RoofShape == RoofFlat || roofRise <= 0 {
		h.Eaves = h.Top
		return h
	}
	h.Eaves = max(h.Base, h.Top-min(roofRise, h.Top-h.Base))
	return h
}

func buildBuildingMesh(roofPoly []Vec3, roof []uint32, outer []Vec3, holes [][]Vec3, h Height, c color.RGBA) Mesh {
	rise := h.Top - h.Eaves
	if h.RoofShape == "" || h.RoofShape == RoofFlat || rise <= 1e-4 {
		hFlat := h
		hFlat.Eaves = hFlat.Top
		return extrudeRings(roofPoly, roof, outer, holes, hFlat, c)
	}
	switch h.RoofShape {
	case RoofSkillion:
		if m, ok := extrudeSkillion(roofPoly, roof, outer, holes, h, c); ok {
			return m
		}
	case RoofPyramidal:
		if len(holes) == 0 {
			if m, ok := extrudePyramidal(roofPoly, roof, outer, h, c); ok {
				return m
			}
		}
	case RoofGabled:
		if len(holes) == 0 {
			if m, ok := extrudeGabled(roofPoly, roof, outer, h, c); ok {
				return m
			}
		}
	}
	hFlat := h
	hFlat.Eaves = hFlat.Top
	return extrudeRings(roofPoly, roof, outer, holes, hFlat, c)
}

func appendFloorCap(m *Mesh, roofPoly []Vec3, roof []uint32, zBase float64, c color.RGBA) {
	baseOff := uint32(len(m.Vertices))
	n := Vec3{Z: -1}
	for _, p := range roofPoly {
		m.Vertices = append(m.Vertices, Vertex{
			Position: Vec3{X: p.X, Y: p.Y, Z: zBase},
			Normal:   n,
			Color:    c,
		})
	}
	for i := 0; i+2 < len(roof); i += 3 {
		m.Indices = append(m.Indices, baseOff+roof[i+2], baseOff+roof[i+1], baseOff+roof[i])
	}
}

func appendSlopedWallQuad(m *Mesh, a, b Vec3, zBase, zTopA, zTopB float64, c color.RGBA) {
	dx, dy := b.X-a.X, b.Y-a.Y
	l := math.Hypot(dx, dy)
	if l <= 1e-9 {
		return
	}
	hasTri1 := zTopB > zBase+1e-6
	hasTri2 := zTopA > zBase+1e-6
	if !hasTri1 && !hasTri2 {
		return
	}
	normal := Vec3{X: dy / l, Y: -dx / l, Z: 0}
	o := uint32(len(m.Vertices))
	m.Vertices = append(m.Vertices,
		Vertex{Position: Vec3{X: a.X, Y: a.Y, Z: zBase}, Normal: normal, Color: c},
		Vertex{Position: Vec3{X: b.X, Y: b.Y, Z: zBase}, Normal: normal, Color: c},
		Vertex{Position: Vec3{X: b.X, Y: b.Y, Z: max(zBase, zTopB)}, Normal: normal, Color: c},
		Vertex{Position: Vec3{X: a.X, Y: a.Y, Z: max(zBase, zTopA)}, Normal: normal, Color: c},
	)
	if hasTri1 {
		m.Indices = append(m.Indices, o, o+1, o+2)
	}
	if hasTri2 {
		m.Indices = append(m.Indices, o, o+2, o+3)
	}
}

// footprintOBB computes the minimum-area oriented bounding box axes of outer:
// along is unit vector parallel to the longer box dimension, across is perpendicular,
// and center is the OBB center in XY.
func footprintOBB(outer []Vec3) (along, across, center Vec3) {
	bestArea := math.Inf(1)
	along = Vec3{X: 1, Y: 0}
	across = Vec3{X: 0, Y: 1}

	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		dx, dy := b.X-a.X, b.Y-a.Y
		l := math.Hypot(dx, dy)
		if l <= 1e-9 {
			continue
		}
		ux, uy := dx/l, dy/l
		vx, vy := -uy, ux
		uMin, uMax := math.Inf(1), math.Inf(-1)
		vMin, vMax := math.Inf(1), math.Inf(-1)
		for _, p := range outer {
			u := p.X*ux + p.Y*uy
			v := p.X*vx + p.Y*vy
			uMin, uMax = min(uMin, u), max(uMax, u)
			vMin, vMax = min(vMin, v), max(vMax, v)
		}
		spanU, spanV := uMax-uMin, vMax-vMin
		area := spanU * spanV
		if area < bestArea {
			bestArea = area
			cu := 0.5 * (uMin + uMax)
			cv := 0.5 * (vMin + vMax)
			center = Vec3{X: cu*ux + cv*vx, Y: cu*uy + cv*vy}
			if spanU >= spanV {
				along = Vec3{X: ux, Y: uy}
				across = Vec3{X: vx, Y: vy}
			} else {
				along = Vec3{X: vx, Y: vy}
				across = Vec3{X: -ux, Y: -uy}
			}
		}
	}
	return along, across, center
}

// extrudeSkillion builds a mono-pitched planar roof sloping down along
// roof:direction (azimuth clockwise from +Y North) or the shorter OBB axis.
func extrudeSkillion(roofPoly []Vec3, roof []uint32, outer []Vec3, holes [][]Vec3, h Height, c color.RGBA) (Mesh, bool) {
	var downX, downY float64
	if h.HasRoofDirection {
		rad := h.RoofDirection * math.Pi / 180.0
		downX, downY = math.Sin(rad), math.Cos(rad)
	} else {
		along, across, _ := footprintOBB(outer)
		if h.RoofAcross {
			downX, downY = along.X, along.Y
		} else {
			downX, downY = across.X, across.Y
		}
	}

	sMin, sMax := math.Inf(1), math.Inf(-1)
	for _, p := range roofPoly {
		s := p.X*downX + p.Y*downY
		sMin = min(sMin, s)
		sMax = max(sMax, s)
	}
	span := sMax - sMin
	if !finite(span) || span <= 1e-4 {
		return Mesh{}, false
	}

	rise := h.Top - h.Eaves
	slope := rise / span
	nx, ny, nz := slope*downX, slope*downY, 1.0
	invN := 1.0 / math.Sqrt(nx*nx+ny*ny+nz*nz)
	roofNormal := Vec3{X: nx * invN, Y: ny * invN, Z: nz * invN}

	zAt := func(p Vec3) float64 {
		t := max(0, min(1, ((p.X*downX+p.Y*downY)-sMin)/span))
		return h.Top - rise*t
	}

	var m Mesh
	for _, p := range roofPoly {
		m.Vertices = append(m.Vertices, Vertex{
			Position: Vec3{X: p.X, Y: p.Y, Z: zAt(p)},
			Normal:   roofNormal,
			Color:    c,
		})
	}
	m.Indices = append(m.Indices, roof...)
	appendFloorCap(&m, roofPoly, roof, h.Base, c)

	addWalls := func(ring []Vec3) {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			appendSlopedWallQuad(&m, a, b, h.Base, zAt(a), zAt(b), c)
		}
	}
	addWalls(outer)
	for _, hole := range holes {
		addWalls(hole)
	}
	return m, len(m.Indices) > 0
}

func areaCentroid(ring []Vec3) (Vec3, bool) {
	var area2, cx, cy float64
	for i, a := range ring {
		b := ring[(i+1)%len(ring)]
		cr := a.X*b.Y - b.X*a.Y
		area2 += cr
		cx += (a.X + b.X) * cr
		cy += (a.Y + b.Y) * cr
	}
	if math.Abs(area2) <= 1e-6 {
		return Vec3{}, false
	}
	inv := 1.0 / (3.0 * area2)
	return Vec3{X: cx * inv, Y: cy * inv}, true
}

func isStarKernel(outer []Vec3, apex Vec3) bool {
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		if cross(a, b, apex) <= 1e-5 {
			return false
		}
	}
	return true
}

// extrudePyramidal builds a faceted pyramid meeting at an interior apex at h.Top
// with perimeter eaves at h.Eaves.
func extrudePyramidal(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, bool) {
	apex, ok := areaCentroid(outer)
	if !ok || !isStarKernel(outer, apex) {
		_, _, obbCenter := footprintOBB(outer)
		if !isStarKernel(outer, obbCenter) {
			return Mesh{}, false
		}
		apex = obbCenter
	}

	var m Mesh
	apexPos := Vec3{X: apex.X, Y: apex.Y, Z: h.Top}
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		va := Vec3{X: a.X, Y: a.Y, Z: h.Eaves}
		vb := Vec3{X: b.X, Y: b.Y, Z: h.Eaves}
		ux, uy := vb.X-va.X, vb.Y-va.Y
		wx, wy, wz := apexPos.X-va.X, apexPos.Y-va.Y, apexPos.Z-va.Z
		nx, ny, nz := uy*wz, -ux*wz, ux*wy-uy*wx
		normLen := math.Sqrt(nx*nx + ny*ny + nz*nz)
		if normLen <= 1e-9 || nz <= 0 {
			return Mesh{}, false
		}
		faceNormal := Vec3{X: nx / normLen, Y: ny / normLen, Z: nz / normLen}
		o := uint32(len(m.Vertices))
		m.Vertices = append(m.Vertices,
			Vertex{Position: va, Normal: faceNormal, Color: c},
			Vertex{Position: vb, Normal: faceNormal, Color: c},
			Vertex{Position: apexPos, Normal: faceNormal, Color: c},
		)
		m.Indices = append(m.Indices, o, o+1, o+2)
	}

	appendFloorCap(&m, roofPoly, roof, h.Base, c)
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		appendSlopedWallQuad(&m, a, b, h.Base, h.Eaves, h.Eaves, c)
	}
	return m, len(m.Indices) > 0
}

// extrudeGabled splits outer along its central ridge chord into two symmetric
// roof slopes and extrudes watertight eaves and 5-sided gable end-walls.
func extrudeGabled(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, bool) {
	along, across, center := footprintOBB(outer)
	var slopeAxis Vec3
	switch {
	case h.HasRoofDirection:
		rad := h.RoofDirection * math.Pi / 180.0
		slopeAxis = Vec3{X: math.Sin(rad), Y: math.Cos(rad)}
		// Center the ridge between the min and max projections along slopeAxis.
		vMin, vMax := math.Inf(1), math.Inf(-1)
		for _, p := range outer {
			v := p.X*slopeAxis.X + p.Y*slopeAxis.Y
			vMin, vMax = min(vMin, v), max(vMax, v)
		}
		midV := 0.5 * (vMin + vMax)
		curV := center.X*slopeAxis.X + center.Y*slopeAxis.Y
		center.X += (midV - curV) * slopeAxis.X
		center.Y += (midV - curV) * slopeAxis.Y
	case h.RoofAcross:
		slopeAxis = along
	default:
		slopeAxis = across
	}

	signedV := func(p Vec3) float64 {
		v := (p.X-center.X)*slopeAxis.X + (p.Y-center.Y)*slopeAxis.Y
		if math.Abs(v) <= 1e-7 {
			return 0
		}
		return v
	}

	maxAbsV := 0.0
	for _, p := range outer {
		maxAbsV = max(maxAbsV, math.Abs(signedV(p)))
	}
	if maxAbsV <= 1e-4 {
		return Mesh{}, false
	}

	type splitVert struct {
		pos Vec3
		v   float64
	}
	sub := make([]splitVert, 0, len(outer)+2)
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		va, vb := signedV(a), signedV(b)
		sub = append(sub, splitVert{pos: a, v: va})
		if (va > 0 && vb < 0) || (va < 0 && vb > 0) {
			t := -va / (vb - va)
			m := Vec3{X: a.X + (b.X-a.X)*t, Y: a.Y + (b.Y-a.Y)*t}
			sub = append(sub, splitVert{pos: m, v: 0})
		}
	}

	var zeroIdx []int
	for i, sv := range sub {
		if sv.v == 0 {
			zeroIdx = append(zeroIdx, i)
		}
	}
	if len(zeroIdx) != 2 {
		return Mesh{}, false
	}
	i0, i1 := zeroIdx[0], zeroIdx[1]
	if sameXY(sub[i0].pos, sub[i1].pos) {
		return Mesh{}, false
	}
	midChord := Vec3{X: 0.5 * (sub[i0].pos.X + sub[i1].pos.X), Y: 0.5 * (sub[i0].pos.Y + sub[i1].pos.Y)}
	if !strictlyContains(outer, midChord) {
		return Mesh{}, false
	}

	rawA := sub[i0 : i1+1]
	rawB := append(slices.Clone(sub[i1:]), sub[:i0+1]...)
	if len(rawA) < 3 || len(rawB) < 3 || len(rawA) > 512 || len(rawB) > 512 {
		return Mesh{}, false
	}

	signOf := func(verts []splitVert) int {
		s := 0
		for _, sv := range verts {
			if sv.v > 0 {
				if s < 0 {
					return 0
				}
				s = 1
			} else if sv.v < 0 {
				if s > 0 {
					return 0
				}
				s = -1
			}
		}
		return s
	}
	signA, signB := signOf(rawA), signOf(rawB)
	if signA == 0 || signB == 0 || signA == signB {
		return Mesh{}, false
	}

	toRing := func(verts []splitVert) []Vec3 {
		out := make([]Vec3, 0, len(verts))
		for _, sv := range verts {
			if len(out) == 0 || !sameXY(out[len(out)-1], sv.pos) {
				out = append(out, sv.pos)
			}
		}
		if len(out) > 1 && sameXY(out[0], out[len(out)-1]) {
			out = out[:len(out)-1]
		}
		return out
	}
	ringA, ringB := toRing(rawA), toRing(rawB)
	if len(ringA) < 3 || len(ringB) < 3 {
		return Mesh{}, false
	}
	triA, errA := triangulate(ringA)
	triB, errB := triangulate(ringB)
	if errA != nil || errB != nil {
		return Mesh{}, false
	}

	rise := h.Top - h.Eaves
	slope := rise / maxAbsV
	zAt := func(p Vec3) float64 {
		t := min(1, math.Abs(signedV(p))/maxAbsV)
		return h.Top - rise*t
	}
	slopeNormal := func(sign float64) Vec3 {
		nx, ny, nz := sign*slope*slopeAxis.X, sign*slope*slopeAxis.Y, 1.0
		inv := 1.0 / math.Sqrt(nx*nx+ny*ny+nz*nz)
		return Vec3{X: nx * inv, Y: ny * inv, Z: nz * inv}
	}

	var m Mesh
	addSlope := func(ring []Vec3, tris []uint32, sign float64) {
		n := slopeNormal(sign)
		off := uint32(len(m.Vertices))
		for _, p := range ring {
			m.Vertices = append(m.Vertices, Vertex{
				Position: Vec3{X: p.X, Y: p.Y, Z: zAt(p)},
				Normal:   n,
				Color:    c,
			})
		}
		for _, idx := range tris {
			m.Indices = append(m.Indices, off+idx)
		}
	}
	addSlope(ringA, triA, float64(signA))
	addSlope(ringB, triB, float64(signB))

	subRing := toRing(sub)
	if subTris, err := triangulate(subRing); err == nil {
		appendFloorCap(&m, subRing, subTris, h.Base, c)
	} else {
		appendFloorCap(&m, roofPoly, roof, h.Base, c)
	}
	for i, sv := range sub {
		next := sub[(i+1)%len(sub)]
		appendSlopedWallQuad(&m, sv.pos, next.pos, h.Base, zAt(sv.pos), zAt(next.pos), c)
	}
	return m, len(m.Indices) > 0
}
