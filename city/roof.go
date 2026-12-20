package city

import (
	"fmt"
	"image/color"
	"math"
	"slices"
)

var roofMeshDefaultColor = color.RGBA{R: 255, G: 255, B: 255, A: 255}

type roofWallVert struct {
	pos  Vec3
	topZ float64
}

type roofWalls struct {
	floorPoly []Vec3
	floorTris []uint32
	rings     [][]roofWallVert
}

func uniformWallRing(ring []Vec3, topZ float64) []roofWallVert {
	out := make([]roofWallVert, len(ring))
	for i, p := range ring {
		out[i] = roofWallVert{pos: p, topZ: topZ}
	}
	return out
}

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

// RoofMesh builds the roof geometry above h.Eaves for a local-frame building
// footprint (X east, Y north, Z up), separated from the walls below h.Eaves
// and the floor cap.
//
// outer is a simple footprint ring (open, either winding; an optional closing
// vertex is also stripped) and holes are its optional interior courtyards
// (either winding); input Z values are ignored. h supplies Eaves, Top,
// RoofShape, RoofDirection/HasRoofDirection, and RoofAcross as returned by
// HeightPolicy.Resolve (Eaves == Base is valid).
//
// roof holds the upward/outward-facing roof surfaces from h.Eaves to h.Top
// (including mansard and gambrel lower curb slopes). ends holds the vertical
// wall pieces above h.Eaves (gable triangles on gabled and gambrel roofs, and
// a skillion roof's high side, sloped cheeks, and courtyard upper walls) so a
// caller can texture them with wall materials; shapes whose perimeter rests on
// h.Eaves all around (pyramidal, hipped, mansard, dome) return an empty ends
// mesh. Vertex colors in both meshes are opaque white
// (color.RGBA{R: 255, G: 255, B: 255, A: 255}).
//
// ok is false, with empty meshes, when h.RoofShape is empty or RoofFlat, when
// Top - Eaves <= 1e-4, or when the shape cannot be built for the footprint
// (the cases where Build falls back to a flat roof, such as courtyard holes on
// shapes other than RoofSkillion, non-star-kernel footprints on radial shapes,
// or degenerate/self-intersecting rings). Returned vertex positions and normals
// are always finite.
func RoofMesh(outer []Vec3, holes [][]Vec3, h Height) (roof, ends Mesh, ok bool) {
	if !finite(h.Top) || !finite(h.Eaves) || (h.HasRoofDirection && !finite(h.RoofDirection)) {
		return Mesh{}, Mesh{}, false
	}
	rise := h.Top - h.Eaves
	if h.RoofShape == "" || h.RoofShape == RoofFlat || !finite(rise) || rise <= 1e-4 {
		return Mesh{}, Mesh{}, false
	}
	if len(holes) > 0 && h.RoofShape != RoofSkillion {
		return Mesh{}, Mesh{}, false
	}

	cleanOuter, err := cleanLocalRing(outer)
	if err != nil {
		return Mesh{}, Mesh{}, false
	}
	var cleanHoles [][]Vec3
	if len(holes) > 0 {
		cleanHoles, err = cleanLocalHoles(cleanOuter, holes)
		if err != nil {
			return Mesh{}, Mesh{}, false
		}
	}

	roofPoly := cleanOuter
	if len(cleanHoles) > 0 {
		roofPoly, err = bridgeHoles(cleanOuter, cleanHoles)
		if err != nil {
			return Mesh{}, Mesh{}, false
		}
	}
	roofTris, err := triangulate(roofPoly)
	if err != nil {
		return Mesh{}, Mesh{}, false
	}

	roof, walls, built := buildRoof(roofPoly, roofTris, cleanOuter, cleanHoles, h, roofMeshDefaultColor)
	if !built || len(roof.Indices) == 0 {
		return Mesh{}, Mesh{}, false
	}
	for _, ring := range walls.rings {
		for i, a := range ring {
			b := ring[(i+1)%len(ring)]
			appendEndWall(&ends, a.pos, b.pos, h.Eaves, a.topZ, b.topZ, roofMeshDefaultColor)
		}
	}
	clampMeshZ(&roof, h.Eaves, h.Top)
	clampMeshZ(&ends, h.Eaves, h.Top)
	if !validRoofOutput(roof, h.Eaves, h.Top) || !validRoofOutput(ends, h.Eaves, h.Top) {
		return Mesh{}, Mesh{}, false
	}
	return roof, ends, true
}

func clampMeshZ(m *Mesh, minZ, maxZ float64) {
	for i := range m.Vertices {
		z := m.Vertices[i].Position.Z
		if z < minZ && z >= minZ-1e-9 {
			m.Vertices[i].Position.Z = minZ
		} else if z > maxZ && z <= maxZ+1e-9 {
			m.Vertices[i].Position.Z = maxZ
		}
	}
}

func cleanLocalRing(in []Vec3) ([]Vec3, error) {
	if len(in) < 3 || len(in) > maxRingPoints {
		return nil, fmt.Errorf("unsupported open/oversized ring")
	}
	r := make([]Vec3, 0, len(in))
	for _, p := range in {
		if !finite(p.X) || !finite(p.Y) {
			return nil, fmt.Errorf("invalid coordinate")
		}
		v := Vec3{X: p.X, Y: p.Y}
		if len(r) == 0 || r[len(r)-1] != v {
			r = append(r, v)
		}
	}
	if len(r) > 1 && r[0] == r[len(r)-1] {
		r = r[:len(r)-1]
	}
	return cleanRing(r)
}

func cleanLocalHoles(outer []Vec3, rawHoles [][]Vec3) ([][]Vec3, error) {
	if len(rawHoles) > 32 {
		return nil, fmt.Errorf("too many courtyard holes")
	}
	out := make([][]Vec3, 0, len(rawHoles))
	for _, hr := range rawHoles {
		h, err := cleanLocalRing(hr)
		if err != nil {
			return nil, err
		}
		// Reverse CCW -> CW so hole interiors lie on the right and wall normals face inward.
		slices.Reverse(h)
		for _, v := range h {
			if !strictlyContains(outer, v) {
				return nil, fmt.Errorf("hole outside outer footprint")
			}
		}
		if ringsIntersect(outer, h) {
			return nil, fmt.Errorf("hole intersects outer footprint")
		}
		for _, prev := range out {
			if ringsIntersect(prev, h) || contains(prev, h[0]) || contains(h, prev[0]) {
				return nil, fmt.Errorf("overlapping courtyard holes")
			}
		}
		out = append(out, h)
	}
	return out, nil
}

func validRoofOutput(m Mesh, minZ, maxZ float64) bool {
	if len(m.Indices)%3 != 0 {
		return false
	}
	for _, idx := range m.Indices {
		if int(idx) >= len(m.Vertices) {
			return false
		}
	}
	for _, v := range m.Vertices {
		if !finiteVec(v.Position) || !finiteVec(v.Normal) {
			return false
		}
		if v.Position.Z < minZ || v.Position.Z > maxZ {
			return false
		}
		nl := math.Hypot(math.Hypot(v.Normal.X, v.Normal.Y), v.Normal.Z)
		if !finite(nl) || math.Abs(nl-1) > 1e-4 {
			return false
		}
	}
	return true
}

func buildRoof(roofPoly []Vec3, roofTris []uint32, outer []Vec3, holes [][]Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
	if !finite(h.Top) || !finite(h.Eaves) || (h.HasRoofDirection && !finite(h.RoofDirection)) {
		return Mesh{}, roofWalls{}, false
	}
	rise := h.Top - h.Eaves
	if h.RoofShape == "" || h.RoofShape == RoofFlat || !finite(rise) || rise <= 1e-4 {
		return Mesh{}, roofWalls{}, false
	}
	switch h.RoofShape {
	case RoofSkillion:
		return roofSkillion(roofPoly, roofTris, outer, holes, h, c)
	case RoofPyramidal:
		if len(holes) == 0 {
			return roofPyramidal(roofPoly, roofTris, outer, h, c)
		}
	case RoofGabled:
		if len(holes) == 0 {
			return roofGabled(roofPoly, roofTris, outer, h, c)
		}
	case RoofHipped:
		if len(holes) == 0 {
			if r, w, ok := roofHipped(roofPoly, roofTris, outer, h, c); ok {
				return r, w, true
			}
			return roofPyramidal(roofPoly, roofTris, outer, h, c)
		}
	case RoofMansard:
		if len(holes) == 0 {
			return roofMansard(roofPoly, roofTris, outer, h, c)
		}
	case RoofDome:
		if len(holes) == 0 {
			return roofDome(roofPoly, roofTris, outer, h, c)
		}
	case RoofGambrel:
		if len(holes) == 0 {
			if r, w, ok := roofGambrel(roofPoly, roofTris, outer, h, c); ok {
				return r, w, true
			}
			return roofGabled(roofPoly, roofTris, outer, h, c)
		}
	}
	return Mesh{}, roofWalls{}, false
}

// buildBuildingMesh shares buildRoof with RoofMesh on Build's pre-cleaned rings,
// attaching the floor cap and unsplit walls from h.Base so Scene meshes stay unchanged.
func buildBuildingMesh(roofPoly []Vec3, roof []uint32, outer []Vec3, holes [][]Vec3, h Height, c color.RGBA) Mesh {
	if m, walls, ok := buildRoof(roofPoly, roof, outer, holes, h, c); ok {
		appendFloorCap(&m, walls.floorPoly, walls.floorTris, h.Base, c)
		for _, ring := range walls.rings {
			for i, a := range ring {
				b := ring[(i+1)%len(ring)]
				appendSlopedWallQuad(&m, a.pos, b.pos, h.Base, a.topZ, b.topZ, c)
			}
		}
		if len(m.Indices) > 0 {
			return m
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
	if !finite(l) || l <= 1e-9 {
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

func appendEndWall(m *Mesh, a, b Vec3, zBase, zTopA, zTopB float64, c color.RGBA) {
	dx, dy := b.X-a.X, b.Y-a.Y
	l := math.Hypot(dx, dy)
	if !finite(l) || l <= 1e-9 {
		return
	}
	hasTri1 := zTopB > zBase+1e-6
	hasTri2 := zTopA > zBase+1e-6
	if !hasTri1 && !hasTri2 {
		return
	}
	normal := Vec3{X: dy / l, Y: -dx / l, Z: 0}
	o := uint32(len(m.Vertices))
	p0 := Vec3{X: a.X, Y: a.Y, Z: zBase}
	p1 := Vec3{X: b.X, Y: b.Y, Z: zBase}
	p2 := Vec3{X: b.X, Y: b.Y, Z: max(zBase, zTopB)}
	p3 := Vec3{X: a.X, Y: a.Y, Z: max(zBase, zTopA)}
	switch {
	case hasTri1 && hasTri2:
		m.Vertices = append(m.Vertices,
			Vertex{Position: p0, Normal: normal, Color: c},
			Vertex{Position: p1, Normal: normal, Color: c},
			Vertex{Position: p2, Normal: normal, Color: c},
			Vertex{Position: p3, Normal: normal, Color: c},
		)
		m.Indices = append(m.Indices, o, o+1, o+2, o, o+2, o+3)
	case hasTri1:
		m.Vertices = append(m.Vertices,
			Vertex{Position: p0, Normal: normal, Color: c},
			Vertex{Position: p1, Normal: normal, Color: c},
			Vertex{Position: p2, Normal: normal, Color: c},
		)
		m.Indices = append(m.Indices, o, o+1, o+2)
	default:
		m.Vertices = append(m.Vertices,
			Vertex{Position: p0, Normal: normal, Color: c},
			Vertex{Position: p1, Normal: normal, Color: c},
			Vertex{Position: p3, Normal: normal, Color: c},
		)
		m.Indices = append(m.Indices, o, o+1, o+2)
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
		if !finite(l) || l <= 1e-9 {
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

// roofSkillion builds a mono-pitched planar roof sloping down along
// roof:direction (azimuth clockwise from +Y North) or the shorter OBB axis.
func roofSkillion(roofPoly []Vec3, roof []uint32, outer []Vec3, holes [][]Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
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
		return Mesh{}, roofWalls{}, false
	}

	rise := h.Top - h.Eaves
	slope := rise / span
	nx, ny, nz := slope*downX, slope*downY, 1.0
	invN := 1.0 / math.Sqrt(nx*nx+ny*ny+nz*nz)
	if !finite(invN) {
		return Mesh{}, roofWalls{}, false
	}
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
	if len(m.Indices) == 0 {
		return Mesh{}, roofWalls{}, false
	}

	addRing := func(ring []Vec3) []roofWallVert {
		out := make([]roofWallVert, len(ring))
		for i, p := range ring {
			out[i] = roofWallVert{pos: p, topZ: zAt(p)}
		}
		return out
	}
	rings := make([][]roofWallVert, 0, 1+len(holes))
	rings = append(rings, addRing(outer))
	for _, hole := range holes {
		rings = append(rings, addRing(hole))
	}
	return m, roofWalls{floorPoly: roofPoly, floorTris: roof, rings: rings}, true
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
	if !finite(area2) || !finite(cx) || !finite(cy) || math.Abs(area2) <= 1e-6 {
		return Vec3{}, false
	}
	inv := 1.0 / (3.0 * area2)
	return Vec3{X: cx * inv, Y: cy * inv}, true
}

func isStarKernel(outer []Vec3, apex Vec3) bool {
	if !finite(apex.X) || !finite(apex.Y) {
		return false
	}
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		if cross(a, b, apex) <= 1e-5 {
			return false
		}
	}
	return true
}

// roofPyramidal builds a faceted pyramid meeting at an interior apex at h.Top
// with perimeter eaves at h.Eaves.
func roofPyramidal(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
	apex, ok := areaCentroid(outer)
	if !ok || !isStarKernel(outer, apex) {
		_, _, obbCenter := footprintOBB(outer)
		if !isStarKernel(outer, obbCenter) {
			return Mesh{}, roofWalls{}, false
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
		if !finite(normLen) || normLen <= 1e-9 || nz <= 0 {
			return Mesh{}, roofWalls{}, false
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
	if len(m.Indices) == 0 {
		return Mesh{}, roofWalls{}, false
	}
	return m, roofWalls{
		floorPoly: roofPoly,
		floorTris: roof,
		rings:     [][]roofWallVert{uniformWallRing(outer, h.Eaves)},
	}, true
}

// roofGabled splits outer along its central ridge chord into two symmetric
// roof slopes with perimeter eaves and gable end-walls.
func roofGabled(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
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
	if !finite(maxAbsV) || maxAbsV <= 1e-4 {
		return Mesh{}, roofWalls{}, false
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
		return Mesh{}, roofWalls{}, false
	}
	i0, i1 := zeroIdx[0], zeroIdx[1]
	if sameXY(sub[i0].pos, sub[i1].pos) {
		return Mesh{}, roofWalls{}, false
	}
	midChord := Vec3{X: 0.5 * (sub[i0].pos.X + sub[i1].pos.X), Y: 0.5 * (sub[i0].pos.Y + sub[i1].pos.Y)}
	if !strictlyContains(outer, midChord) {
		return Mesh{}, roofWalls{}, false
	}

	rawA := sub[i0 : i1+1]
	rawB := append(slices.Clone(sub[i1:]), sub[:i0+1]...)
	if len(rawA) < 3 || len(rawB) < 3 || len(rawA) > 512 || len(rawB) > 512 {
		return Mesh{}, roofWalls{}, false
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
		return Mesh{}, roofWalls{}, false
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
		return Mesh{}, roofWalls{}, false
	}
	triA, errA := triangulate(ringA)
	triB, errB := triangulate(ringB)
	if errA != nil || errB != nil {
		return Mesh{}, roofWalls{}, false
	}

	rise := h.Top - h.Eaves
	slope := rise / maxAbsV
	if !finite(slope) {
		return Mesh{}, roofWalls{}, false
	}
	zAt := func(p Vec3) float64 {
		t := min(1, math.Abs(signedV(p))/maxAbsV)
		return h.Top - rise*t
	}
	slopeNormal := func(sign float64) (Vec3, bool) {
		nx, ny, nz := sign*slope*slopeAxis.X, sign*slope*slopeAxis.Y, 1.0
		inv := 1.0 / math.Sqrt(nx*nx+ny*ny+nz*nz)
		if !finite(inv) {
			return Vec3{}, false
		}
		return Vec3{X: nx * inv, Y: ny * inv, Z: nz * inv}, true
	}

	nA, okA := slopeNormal(float64(signA))
	nB, okB := slopeNormal(float64(signB))
	if !okA || !okB {
		return Mesh{}, roofWalls{}, false
	}

	var m Mesh
	addSlope := func(ring []Vec3, tris []uint32, n Vec3) {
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
	addSlope(ringA, triA, nA)
	addSlope(ringB, triB, nB)
	if len(m.Indices) == 0 {
		return Mesh{}, roofWalls{}, false
	}

	floorPoly, floorTris := roofPoly, roof
	subRing := toRing(sub)
	if subTris, err := triangulate(subRing); err == nil {
		floorPoly, floorTris = subRing, subTris
	}
	wallRing := make([]roofWallVert, len(sub))
	for i, sv := range sub {
		wallRing[i] = roofWallVert{pos: sv.pos, topZ: zAt(sv.pos)}
	}
	return m, roofWalls{
		floorPoly: floorPoly,
		floorTris: floorTris,
		rings:     [][]roofWallVert{wallRing},
	}, true
}

func starKernelCenter(outer []Vec3) (Vec3, bool) {
	if c, ok := areaCentroid(outer); ok && isStarKernel(outer, c) {
		return c, true
	}
	_, _, obbCenter := footprintOBB(outer)
	if isStarKernel(outer, obbCenter) {
		return obbCenter, true
	}
	return Vec3{}, false
}

func appendFrustumBand(m *Mesh, outer []Vec3, center Vec3, r0, z0, r1, z1 float64, c color.RGBA) bool {
	scalePt := func(p Vec3, r, z float64) Vec3 {
		return Vec3{
			X: center.X + r*(p.X-center.X),
			Y: center.Y + r*(p.Y-center.Y),
			Z: z,
		}
	}
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		v0 := scalePt(a, r0, z0)
		v1 := scalePt(b, r0, z0)
		v2 := scalePt(b, r1, z1)
		v3 := scalePt(a, r1, z1)
		ux, uy, uz := v1.X-v0.X, v1.Y-v0.Y, v1.Z-v0.Z
		wx, wy, wz := v3.X-v0.X, v3.Y-v0.Y, v3.Z-v0.Z
		nx, ny, nz := uy*wz-uz*wy, uz*wx-ux*wz, ux*wy-uy*wx
		normLen := math.Sqrt(nx*nx + ny*ny + nz*nz)
		if !finite(normLen) || normLen <= 1e-9 || nz <= 0 {
			return false
		}
		n := Vec3{X: nx / normLen, Y: ny / normLen, Z: nz / normLen}
		o := uint32(len(m.Vertices))
		m.Vertices = append(m.Vertices,
			Vertex{Position: v0, Normal: n, Color: c},
			Vertex{Position: v1, Normal: n, Color: c},
			Vertex{Position: v2, Normal: n, Color: c},
			Vertex{Position: v3, Normal: n, Color: c},
		)
		m.Indices = append(m.Indices, o, o+1, o+2, o, o+2, o+3)
	}
	return true
}

// roofMansard builds a steep 4-/N-sided curb frustum from h.Eaves up to a
// homothetic flat upper deck (scale 0.68) at h.Top.
func roofMansard(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
	center, ok := starKernelCenter(outer)
	if !ok {
		return Mesh{}, roofWalls{}, false
	}
	const deckScale = 0.68
	var m Mesh
	if !appendFrustumBand(&m, outer, center, 1.0, h.Eaves, deckScale, h.Top, c) {
		return Mesh{}, roofWalls{}, false
	}
	topOff := uint32(len(m.Vertices))
	up := Vec3{Z: 1}
	for _, p := range outer {
		m.Vertices = append(m.Vertices, Vertex{
			Position: Vec3{
				X: center.X + deckScale*(p.X-center.X),
				Y: center.Y + deckScale*(p.Y-center.Y),
				Z: h.Top,
			},
			Normal: up,
			Color:  c,
		})
	}
	for _, idx := range roof {
		m.Indices = append(m.Indices, topOff+idx)
	}
	if len(m.Indices) == 0 {
		return Mesh{}, roofWalls{}, false
	}
	return m, roofWalls{
		floorPoly: roofPoly,
		floorTris: roof,
		rings:     [][]roofWallVert{uniformWallRing(outer, h.Eaves)},
	}, true
}

// roofDome builds a 4-tier quarter-circle cupola frustum stack crowned at h.Top.
func roofDome(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
	center, ok := starKernelCenter(outer)
	if !ok {
		return Mesh{}, roofWalls{}, false
	}
	const tiers = 4
	rise := h.Top - h.Eaves
	var m Mesh
	for k := 0; k < tiers-1; k++ {
		t0 := (math.Pi * 0.5) * float64(k) / float64(tiers)
		t1 := (math.Pi * 0.5) * float64(k+1) / float64(tiers)
		r0, z0 := math.Cos(t0), h.Eaves+math.Sin(t0)*rise
		r1, z1 := math.Cos(t1), h.Eaves+math.Sin(t1)*rise
		if !appendFrustumBand(&m, outer, center, r0, z0, r1, z1, c) {
			return Mesh{}, roofWalls{}, false
		}
	}
	// Top polar cap from ring (tiers-1) to apex.
	tLast := (math.Pi * 0.5) * float64(tiers-1) / float64(tiers)
	rLast, zLast := math.Cos(tLast), h.Eaves+math.Sin(tLast)*rise
	apexPos := Vec3{X: center.X, Y: center.Y, Z: h.Top}
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		va := Vec3{X: center.X + rLast*(a.X-center.X), Y: center.Y + rLast*(a.Y-center.Y), Z: zLast}
		vb := Vec3{X: center.X + rLast*(b.X-center.X), Y: center.Y + rLast*(b.Y-center.Y), Z: zLast}
		ux, uy, uz := vb.X-va.X, vb.Y-va.Y, vb.Z-va.Z
		wx, wy, wz := apexPos.X-va.X, apexPos.Y-va.Y, apexPos.Z-va.Z
		nx, ny, nz := uy*wz-uz*wy, uz*wx-ux*wz, ux*wy-uy*wx
		normLen := math.Sqrt(nx*nx + ny*ny + nz*nz)
		if !finite(normLen) || normLen <= 1e-9 || nz <= 0 {
			return Mesh{}, roofWalls{}, false
		}
		fn := Vec3{X: nx / normLen, Y: ny / normLen, Z: nz / normLen}
		o := uint32(len(m.Vertices))
		m.Vertices = append(m.Vertices,
			Vertex{Position: va, Normal: fn, Color: c},
			Vertex{Position: vb, Normal: fn, Color: c},
			Vertex{Position: apexPos, Normal: fn, Color: c},
		)
		m.Indices = append(m.Indices, o, o+1, o+2)
	}
	if len(m.Indices) == 0 {
		return Mesh{}, roofWalls{}, false
	}
	return m, roofWalls{
		floorPoly: roofPoly,
		floorTris: roof,
		rings:     [][]roofWallVert{uniformWallRing(outer, h.Eaves)},
	}, true
}

// roofHipped builds a 4-slope hipped roof meeting along an inset central
// ridge segment R- <-> R+ at h.Top, with all perimeter eaves at h.Eaves.
func roofHipped(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
	along, across, center := footprintOBB(outer)
	if h.HasRoofDirection {
		rad := h.RoofDirection * math.Pi / 180.0
		across = Vec3{X: math.Sin(rad), Y: math.Cos(rad)}
		along = Vec3{X: -across.Y, Y: across.X}
	} else if h.RoofAcross {
		along, across = across, Vec3{X: -along.X, Y: -along.Y}
	}

	uMin, uMax := math.Inf(1), math.Inf(-1)
	vMin, vMax := math.Inf(1), math.Inf(-1)
	for _, p := range outer {
		u := p.X*along.X + p.Y*along.Y
		v := p.X*across.X + p.Y*across.Y
		uMin, uMax = min(uMin, u), max(uMax, u)
		vMin, vMax = min(vMin, v), max(vMax, v)
	}
	spanU, spanV := uMax-uMin, vMax-vMin
	if !finite(spanU) || !finite(spanV) {
		return Mesh{}, roofWalls{}, false
	}
	cu, cv := 0.5*(uMin+uMax), 0.5*(vMin+vMax)
	center = Vec3{X: cu*along.X + cv*across.X, Y: cu*along.Y + cv*across.Y}
	if !finite(center.X) || !finite(center.Y) {
		return Mesh{}, roofWalls{}, false
	}

	halfRidge := min(0.38*spanU, 0.5*(spanU-spanV))
	if !finite(halfRidge) {
		return Mesh{}, roofWalls{}, false
	}
	if halfRidge <= 0.25 {
		return roofPyramidal(roofPoly, roof, outer, h, c)
	}

	rNeg := Vec3{X: center.X - halfRidge*along.X, Y: center.Y - halfRidge*along.Y, Z: h.Top}
	rPos := Vec3{X: center.X + halfRidge*along.X, Y: center.Y + halfRidge*along.Y, Z: h.Top}
	if !strictlyContains(outer, rNeg) || !strictlyContains(outer, rPos) {
		return Mesh{}, roofWalls{}, false
	}

	signedU := func(p Vec3) float64 {
		u := (p.X-center.X)*along.X + (p.Y-center.Y)*along.Y
		if math.Abs(u) <= 1e-7 {
			return 0
		}
		return u
	}

	type splitVert struct {
		pos Vec3
		u   float64
	}
	sub := make([]splitVert, 0, len(outer)+2)
	for i, a := range outer {
		b := outer[(i+1)%len(outer)]
		ua, ub := signedU(a), signedU(b)
		sub = append(sub, splitVert{pos: a, u: ua})
		if (ua > 0 && ub < 0) || (ua < 0 && ub > 0) {
			t := -ua / (ub - ua)
			mp := Vec3{X: a.X + (b.X-a.X)*t, Y: a.Y + (b.Y-a.Y)*t}
			sub = append(sub, splitVert{pos: mp, u: 0})
		}
	}

	var zeroIdx []int
	for i, sv := range sub {
		if sv.u == 0 {
			zeroIdx = append(zeroIdx, i)
		}
	}
	if len(zeroIdx) != 2 {
		return Mesh{}, roofWalls{}, false
	}
	i0, i1 := zeroIdx[0], zeroIdx[1]
	if sameXY(sub[i0].pos, sub[i1].pos) {
		return Mesh{}, roofWalls{}, false
	}

	var m Mesh
	emitTri := func(pa, pb, pc Vec3) bool {
		ux, uy, uz := pb.X-pa.X, pb.Y-pa.Y, pb.Z-pa.Z
		wx, wy, wz := pc.X-pa.X, pc.Y-pa.Y, pc.Z-pa.Z
		nx, ny, nz := uy*wz-uz*wy, uz*wx-ux*wz, ux*wy-uy*wx
		normLen := math.Sqrt(nx*nx + ny*ny + nz*nz)
		if !finite(normLen) || normLen <= 1e-8 || nz <= 1e-6 {
			return false
		}
		fn := Vec3{X: nx / normLen, Y: ny / normLen, Z: nz / normLen}
		o := uint32(len(m.Vertices))
		m.Vertices = append(m.Vertices,
			Vertex{Position: pa, Normal: fn, Color: c},
			Vertex{Position: pb, Normal: fn, Color: c},
			Vertex{Position: pc, Normal: fn, Color: c},
		)
		m.Indices = append(m.Indices, o, o+1, o+2)
		return true
	}

	chainA := sub[i0 : i1+1]
	chainB := append(slices.Clone(sub[i1:]), sub[:i0+1]...)
	apexFor := func(chain []splitVert) (Vec3, bool) {
		sign := 0
		for _, sv := range chain {
			if sv.u > 0 {
				if sign < 0 {
					return Vec3{}, false
				}
				sign = 1
			} else if sv.u < 0 {
				if sign > 0 {
					return Vec3{}, false
				}
				sign = -1
			}
		}
		if sign > 0 {
			return rPos, true
		}
		if sign < 0 {
			return rNeg, true
		}
		return Vec3{}, false
	}

	apexA, okA := apexFor(chainA)
	apexB, okB := apexFor(chainB)
	if !okA || !okB || apexA == apexB {
		return Mesh{}, roofWalls{}, false
	}

	for k := 0; k+1 < len(chainA); k++ {
		pa := Vec3{X: chainA[k].pos.X, Y: chainA[k].pos.Y, Z: h.Eaves}
		pb := Vec3{X: chainA[k+1].pos.X, Y: chainA[k+1].pos.Y, Z: h.Eaves}
		if sameXY(pa, pb) {
			continue
		}
		if !emitTri(pa, pb, apexA) {
			return Mesh{}, roofWalls{}, false
		}
	}
	for k := 0; k+1 < len(chainB); k++ {
		pa := Vec3{X: chainB[k].pos.X, Y: chainB[k].pos.Y, Z: h.Eaves}
		pb := Vec3{X: chainB[k+1].pos.X, Y: chainB[k+1].pos.Y, Z: h.Eaves}
		if sameXY(pa, pb) {
			continue
		}
		if !emitTri(pa, pb, apexB) {
			return Mesh{}, roofWalls{}, false
		}
	}

	// Connect the two ridge endpoints across the split midpoints:
	// chainA ends at i1 with apexA, chainB starts at i1 with apexB -> (m1, apexB, apexA);
	// chainB ends at i0 with apexB, chainA starts at i0 with apexA -> (m0, apexA, apexB).
	m0 := Vec3{X: sub[i0].pos.X, Y: sub[i0].pos.Y, Z: h.Eaves}
	m1 := Vec3{X: sub[i1].pos.X, Y: sub[i1].pos.Y, Z: h.Eaves}
	if !emitTri(m0, apexA, apexB) || !emitTri(m1, apexB, apexA) {
		return Mesh{}, roofWalls{}, false
	}

	subRing := make([]Vec3, 0, len(sub))
	for _, sv := range sub {
		if len(subRing) == 0 || !sameXY(subRing[len(subRing)-1], sv.pos) {
			subRing = append(subRing, sv.pos)
		}
	}
	if len(subRing) > 1 && sameXY(subRing[0], subRing[len(subRing)-1]) {
		subRing = subRing[:len(subRing)-1]
	}
	subTris, err := triangulate(subRing)
	if err != nil || len(m.Indices) == 0 {
		return Mesh{}, roofWalls{}, false
	}
	return m, roofWalls{
		floorPoly: subRing,
		floorTris: subTris,
		rings:     [][]roofWallVert{uniformWallRing(subRing, h.Eaves)},
	}, true
}

func isConvexRing(ring []Vec3) bool {
	if len(ring) < 3 {
		return false
	}
	for i := range ring {
		prev := ring[(i+len(ring)-1)%len(ring)]
		cur := ring[i]
		next := ring[(i+1)%len(ring)]
		if cross(prev, cur, next) < -1e-7 {
			return false
		}
	}
	return true
}

// clipConvexStrip clips a CCW polygon (which already contains exact vertices on
// v == vLo and v == vHi) to the strip [vLo, vHi].
func clipConvexStrip(poly []Vec3, evalV func(Vec3) float64, vLo, vHi float64) []Vec3 {
	clipHalf := func(in []Vec3, keep func(float64) bool, bound float64) []Vec3 {
		if len(in) == 0 {
			return nil
		}
		var out []Vec3
		for i, a := range in {
			b := in[(i+1)%len(in)]
			va, vb := evalV(a), evalV(b)
			inA, inB := keep(va), keep(vb)
			if inA {
				out = append(out, a)
			}
			if inA != inB && math.Abs(va-bound) > 1e-7 && math.Abs(vb-bound) > 1e-7 {
				t := (bound - va) / (vb - va)
				out = append(out, Vec3{X: a.X + (b.X-a.X)*t, Y: a.Y + (b.Y-a.Y)*t})
			}
		}
		dedup := make([]Vec3, 0, len(out))
		for _, p := range out {
			if len(dedup) == 0 || !sameXY(dedup[len(dedup)-1], p) {
				dedup = append(dedup, p)
			}
		}
		if len(dedup) > 1 && sameXY(dedup[0], dedup[len(dedup)-1]) {
			dedup = dedup[:len(dedup)-1]
		}
		return dedup
	}
	res := clipHalf(poly, func(v float64) bool { return v >= vLo-1e-7 }, vLo)
	return clipHalf(res, func(v float64) bool { return v <= vHi+1e-7 }, vHi)
}

// roofGambrel builds a dual-pitch Dutch barn/curb roof on convex footprints
// with steep lower slopes up to +/-0.55*W at 68% rise and gentler upper slopes
// meeting at the central ridge at h.Top, plus 7-sided gable walls.
func roofGambrel(roofPoly []Vec3, roof []uint32, outer []Vec3, h Height, c color.RGBA) (Mesh, roofWalls, bool) {
	_ = roofPoly
	_ = roof
	if !isConvexRing(outer) {
		return Mesh{}, roofWalls{}, false
	}
	along, across, center := footprintOBB(outer)
	slopeAxis := across
	switch {
	case h.HasRoofDirection:
		rad := h.RoofDirection * math.Pi / 180.0
		slopeAxis = Vec3{X: math.Sin(rad), Y: math.Cos(rad)}
	case h.RoofAcross:
		slopeAxis = along
	}

	vMin, vMax := math.Inf(1), math.Inf(-1)
	for _, p := range outer {
		v := p.X*slopeAxis.X + p.Y*slopeAxis.Y
		vMin, vMax = min(vMin, v), max(vMax, v)
	}
	midV := 0.5 * (vMin + vMax)
	curV := center.X*slopeAxis.X + center.Y*slopeAxis.Y
	center.X += (midV - curV) * slopeAxis.X
	center.Y += (midV - curV) * slopeAxis.Y
	halfW := 0.5 * (vMax - vMin)
	if !finite(halfW) || halfW <= 0.25 {
		return Mesh{}, roofWalls{}, false
	}

	const kneeFrac = 0.55
	const kneeHeightFrac = 0.68
	kneeV := kneeFrac * halfW
	breaks := [3]float64{-kneeV, 0, kneeV}

	evalV := func(p Vec3) float64 {
		v := (p.X-center.X)*slopeAxis.X + (p.Y-center.Y)*slopeAxis.Y
		for _, br := range breaks {
			if math.Abs(v-br) <= 1e-7 {
				return br
			}
		}
		return v
	}

	// Insert exact crossings for all three parallel break lines into outer so
	// walls, floor, and the 4 roof strips share identical vertices.
	sub := slices.Clone(outer)
	for _, br := range breaks {
		nextSub := make([]Vec3, 0, len(sub)+2)
		for i, a := range sub {
			b := sub[(i+1)%len(sub)]
			va, vb := evalV(a)-br, evalV(b)-br
			nextSub = append(nextSub, a)
			if (va > 1e-7 && vb < -1e-7) || (va < -1e-7 && vb > 1e-7) {
				t := -va / (vb - va)
				mp := Vec3{X: a.X + (b.X-a.X)*t, Y: a.Y + (b.Y-a.Y)*t}
				if !sameXY(a, mp) && !sameXY(b, mp) {
					nextSub = append(nextSub, mp)
				}
			}
		}
		sub = nextSub
	}

	rise := h.Top - h.Eaves
	zKnee := h.Eaves + kneeHeightFrac*rise
	zAt := func(p Vec3) float64 {
		av := min(halfW, math.Abs(evalV(p)))
		if av <= kneeV {
			return h.Top - (h.Top-zKnee)*(av/kneeV)
		}
		return zKnee - (zKnee-h.Eaves)*((av-kneeV)/(halfW-kneeV))
	}

	strips := [4]struct {
		vLo, vHi float64
		dzdv     float64 // signed dZ/dV inside this strip
	}{
		{-halfW - 1.0, -kneeV, (zKnee - h.Eaves) / (halfW - kneeV)},
		{-kneeV, 0, (h.Top - zKnee) / kneeV},
		{0, kneeV, -(h.Top - zKnee) / kneeV},
		{kneeV, halfW + 1.0, -(zKnee - h.Eaves) / (halfW - kneeV)},
	}

	var m Mesh
	for _, st := range strips {
		poly := clipConvexStrip(sub, evalV, st.vLo, st.vHi)
		if len(poly) < 3 {
			return Mesh{}, roofWalls{}, false
		}
		tris, err := triangulate(poly)
		if err != nil {
			return Mesh{}, roofWalls{}, false
		}
		nx, ny, nz := -st.dzdv*slopeAxis.X, -st.dzdv*slopeAxis.Y, 1.0
		inv := 1.0 / math.Sqrt(nx*nx+ny*ny+nz*nz)
		if !finite(inv) {
			return Mesh{}, roofWalls{}, false
		}
		n := Vec3{X: nx * inv, Y: ny * inv, Z: nz * inv}
		off := uint32(len(m.Vertices))
		for _, p := range poly {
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

	subTris, err := triangulate(sub)
	if err != nil || len(m.Indices) == 0 {
		return Mesh{}, roofWalls{}, false
	}
	wallRing := make([]roofWallVert, len(sub))
	for i, p := range sub {
		wallRing[i] = roofWallVert{pos: p, topZ: zAt(p)}
	}
	return m, roofWalls{
		floorPoly: sub,
		floorTris: subTris,
		rings:     [][]roofWallVert{wallRing},
	}, true
}
