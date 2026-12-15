package worldtiles

import (
	"image/color"
	"math"
	"sort"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

// Splat rules. Per-building splats are sized from the box they stand in;
// merged splats from the spread of the buildings in a square.
const (
	splatSigmaFraction = 0.7  // one-sigma as a fraction of a box half-extent
	splatMinSigma      = 0.5  // metres, per-building splats
	splatOpacity       = 0.95 // per-building splats; the ceiling for merged ones
	splatMaxCell       = 30.0 // metres, longest side of a splat's footprint
	splatMaxStack      = 8    // splats stacked on one cell
	splatMinBlock      = 1.0  // metres, the shortest block

	mergeSpreadScale   = 1.2 // one-sigma over the spread's standard deviation
	mergeMinSigma      = 3.0 // metres, across the square
	mergeMinSigmaUp    = 2.0 // metres, vertical
	mergeBaseOpacity   = 0.25
	mergeOpacityGain   = 1.5
	mergeSquareDivisor = 4 // square side is the level's geometric error over this

	// minRectEdge is the shortest outline edge that can orient a rectangle.
	minRectEdge = 0.2
	// minRectArea is the smallest rectangle, in m², that counts as having
	// area; a flat outline projects to a sliver of rounding noise.
	minRectArea = 1e-3

	// splatTolerance absorbs rounding when a size is an exact multiple of a
	// limit, so a 100 m tower is five 20 m splats and not six.
	splatTolerance = 1e-6
)

// Harmonic basis constants and the sun: the direction to the sun on the
// ground, south-west on a summer afternoon, as (east, north).
const (
	shY00       = 0.28209479177387814
	shY1        = 0.4886025119029199
	sunStrength = 0.18
	sunEast     = -0.5
	sunNorth    = -0.866
)

// SplatFrame places a tile's splats: Origin is the tile centre at height 0.
// A footprint stands on its own ground above mean sea level, as the mesher
// reads it (Footprint.Ground when HasGround and finite, else 0 m), plus
// Geoid, the height of mean sea level above the ellipsoid, at its
// building's centre; nil Geoid is 0. Colors gives a footprint's roof and
// wall colours; nil, or a zero colour, means the defaults.
type SplatFrame struct {
	Origin city.Geodetic
	Geoid  func(lat, lon float64) float64
	Colors func(fp city.Footprint) (roof, wall color.RGBA)
}

// geoid is f.Geoid at b's centre, or 0.
func (f SplatFrame) geoid(b Building) float64 {
	if f.Geoid == nil {
		return 0
	}
	return f.Geoid(b.Lat, b.Lon)
}

// footprintGround is the ground the mesher stands fp on, above mean sea
// level, with no sampler of its own: Ground when HasGround and finite,
// else 0 m.
func footprintGround(fp city.Footprint) float64 {
	if fp.HasGround && finite(fp.Ground) {
		return fp.Ground
	}
	return 0
}

// MergeSize returns the side in metres of the squares that merged splats
// cover at a level: a quarter of the level's geometric error, 400 m at
// level 8 and 50 m at level 11. It is 0 from level 12, where buildings get
// splats of their own.
func MergeSize(level int) float64 {
	if level < 0 || level >= MinMeshLevel {
		return 0
	}
	return RootGeometricError / float64(int(1)<<level) / mergeSquareDivisor
}

// AuthorSH returns the degree-1 harmonics that show roof from straight
// above, wall from the side, and the walls facing the sun a little
// brighter. They are in a tile's glTF frame (x east, y up, z south) and
// use sRGB colours as 0 to 1 values.
func AuthorSH(roof, wall color.RGBA) [4][3]float64 {
	return authorSH(unit(roof), unit(wall))
}

func authorSH(roof, wall [3]float64) (sh [4][3]float64) {
	for k := range 3 {
		sh[0][k] = (wall[k] - 0.5) / shY00
		sh[1][k] = (roof[k] - wall[k]) / shY1
		sh[2][k] = sunStrength * wall[k] * sunNorth / shY1
		sh[3][k] = sunStrength * wall[k] * sunEast / shY1
	}
	return sh
}

func unit(c color.RGBA) [3]float64 {
	return [3]float64{float64(c.R) / 255, float64(c.G) / 255, float64(c.B) / 255}
}

// colors returns the footprint's roof and wall as 0 to 1 values; the
// defaults are the mesher's own (DefaultColors), so splats and meshes
// agree.
func (f SplatFrame) colors(fp city.Footprint) (roof, wall [3]float64) {
	r, w := DefaultColors()
	if f.Colors != nil {
		if cr, cw := f.Colors(fp); cr != (color.RGBA{}) && cw != (color.RGBA{}) {
			r, w = cr, cw
		}
	}
	return unit(r), unit(w)
}

// footprintBox is a footprint's smallest edge-aligned rectangle, in metres
// east and north of the frame's origin, and its block of height above the
// ground.
type footprintBox struct {
	ring       [][2]float64
	cx, cy     float64
	ha, hb     float64 // half-extents along yaw and across it, ha >= hb
	yaw        float64 // of the long side, in (-pi/2, pi/2]
	low, block float64 // block bottom above ground, block height
}

// boxOf measures a footprint by the mesher's height rules: no usable
// height is DefaultHeight (footprintHeight), a min height that is negative
// or not a number is 0. ok is false for a block the mesher does not build:
// one starting at or above its top, or with an outline it refuses
// (city.CheckOutline: open, crossing itself, with no area).
func boxOf(enu city.ENU, fp city.Footprint) (b footprintBox, ok bool) {
	top := footprintHeight(fp)
	if b.low = fp.MinHeight; math.IsNaN(b.low) || b.low < 0 {
		b.low = 0
	}
	if b.low >= top {
		return b, false
	}
	// An outline the mesher refuses has no splats either: a building
	// drawn from afar and gone up close would be worse than one left out
	// at every distance, where the report counts it.
	if city.CheckOutline(fp.Outer, city.Coordinate{Lat: enu.Origin.Lat, Lon: enu.Origin.Lon}) != nil {
		return b, false
	}
	if b.block = top - b.low; !(b.block >= splatMinBlock) {
		b.block = splatMinBlock
	}
	b.ring = make([][2]float64, 0, len(fp.Outer))
	for _, c := range fp.Outer {
		p := enu.Project(city.Geodetic{Lat: c.Lat, Lon: c.Lon})
		if math.IsNaN(p.X) || math.IsInf(p.X, 0) || math.IsNaN(p.Y) || math.IsInf(p.Y, 0) {
			return b, false
		}
		b.ring = append(b.ring, [2]float64{p.X, p.Y})
	}
	if b.cx, b.cy, b.ha, b.hb, b.yaw, ok = minRect(b.ring); !ok {
		return b, false
	}
	if b.hb > b.ha {
		b.ha, b.hb, b.yaw = b.hb, b.ha, b.yaw+math.Pi/2
	}
	// A rectangle looks the same turned half a circle.
	for b.yaw > math.Pi/2 {
		b.yaw -= math.Pi
	}
	for b.yaw <= -math.Pi/2 {
		b.yaw += math.Pi
	}
	return b, true
}

// BuildingSplats returns the Gaussians that stand in for a building: each
// footprint's block as a grid of cells no wider than 30 m, kept when their
// centre is inside the outline, each a stack tall enough that no splat is
// taller than twice its wider side. A footprint whose outline holds no
// cell's centre, a thin or hollow one, keeps the cell whose centre is
// nearest its edges.
func BuildingSplats(b Building, f SplatFrame) []bake.Splat {
	enu := city.ENU{Origin: f.Origin}
	geoid := f.geoid(b)
	var out []bake.Splat
	for _, fp := range b.Footprints {
		box, ok := boxOf(enu, fp)
		if !ok {
			continue
		}
		ground := footprintGround(fp) + geoid
		roof, wall := f.colors(fp)
		sh := authorSH(roof, wall)
		nx := max(1, ceilTol(2*box.ha/splatMaxCell))
		ny := max(1, ceilTol(2*box.hb/splatMaxCell))
		cellA, cellB := box.ha/float64(nx), box.hb/float64(ny) // half-extents
		nz := min(splatMaxStack, max(1, ceilTol(box.block/(4*math.Max(cellA, cellB)))))
		sigma := [3]float64{
			math.Max(splatSigmaFraction*cellA, splatMinSigma),
			math.Max(splatSigmaFraction*box.block/float64(2*nz), splatMinSigma),
			math.Max(splatSigmaFraction*cellB, splatMinSigma),
		}
		ux, uy := math.Cos(box.yaw), math.Sin(box.yaw)
		centre := func(i, j int) [2]float64 {
			a := -box.ha + (2*float64(i)+1)*cellA
			c := -box.hb + (2*float64(j)+1)*cellB
			return [2]float64{box.cx + a*ux - c*uy, box.cy + a*uy + c*ux}
		}
		var cells [][2]float64
		for i := range nx {
			for j := range ny {
				if p := centre(i, j); nx*ny == 1 || inside(box.ring, p[0], p[1]) {
					cells = append(cells, p)
				}
			}
		}
		// A thin or hollow outline can miss every cell's centre; it keeps
		// the cell nearest its edges rather than vanish at these levels.
		if len(cells) == 0 {
			best := math.Inf(1)
			for i := range nx {
				for j := range ny {
					p := centre(i, j)
					if d := ringDistance(box.ring, p[0], p[1]); d < best {
						best, cells = d, [][2]float64{p}
					}
				}
			}
		}
		for _, p := range cells {
			for k := range nz {
				// The tangent plane falls away from the ellipsoid with distance.
				up := enu.Project(city.Geodetic{Lat: b.Lat, Lon: b.Lon,
					Height: ground + box.low + (2*float64(k)+1)*box.block/float64(2*nz)}).Z
				out = append(out, bake.Splat{
					Position: [3]float64{p[0], up, -p[1]},
					Yaw:      box.yaw,
					Sigma:    sigma,
					Opacity:  splatOpacity,
					SH:       sh,
				})
			}
		}
	}
	return out
}

// Square is the built-up content of one merged square, free of any tile's
// frame: what an overview tile needs of the buildings below it
// (BuildOverview). Lon and Lat are its area-weighted centre in degrees.
// Height is the area-weighted mean height above the ellipsoid of its
// blocks' middles, in metres: ground, geoid and half a block, without the
// drop of any tile's tangent plane. Area is the footprint rectangles' area
// in m². XX, XY and YY are the area-weighted covariance of the footprints
// about the centre, in m², along east and north of the frame the square
// was merged in. Block is the area-weighted mean block height in metres,
// and Roof and Wall the area-weighted mean colours, sRGB as 0 to 1 values.
type Square struct {
	Lon, Lat   float64
	Height     float64
	Area       float64
	XX, XY, YY float64
	Block      float64
	Roof, Wall [3]float64
}

// squareSums are the area-weighted sums over what is merged into one
// square: footprints (addBox) or finer squares (addSquare). base holds the
// drop of the frame's tangent plane as well as ground and geoid; drop is
// that part of it alone, so the square's height above the ellipsoid can be
// had back.
type squareSums struct {
	area, x, y, xx, xy, yy float64
	block, mid, base       float64 // block height, block middle above ground, ground
	drop                   float64
	roof, wall             [3]float64
}

// addBox adds a footprint's rectangle: base is its ground above the
// frame's plane (ground, geoid and the plane's drop at its building) and
// drop the plane's drop alone.
func (s *squareSums) addBox(box footprintBox, base, drop float64, roof, wall [3]float64) {
	area := 4 * box.ha * box.hb
	co, si := math.Cos(box.yaw), math.Sin(box.yaw)
	va, vb := box.ha*box.ha/3, box.hb*box.hb/3 // variance of a uniform rectangle
	s.area += area
	s.x += area * box.cx
	s.y += area * box.cy
	s.xx += area * (box.cx*box.cx + va*co*co + vb*si*si)
	s.yy += area * (box.cy*box.cy + va*si*si + vb*co*co)
	s.xy += area * (box.cx*box.cy + (va-vb)*co*si)
	s.block += area * box.block
	s.mid += area * (box.low + box.block/2)
	s.base += area * base
	s.drop += area * drop
	for k := range 3 {
		s.roof[k] += area * roof[k]
		s.wall[k] += area * wall[k]
	}
}

// addSquare adds a finer square whose centre is at x, y in the frame,
// where the frame's tangent plane has fallen drop metres (negative) from
// the ellipsoid. The square brings its own spread about its centre (the
// parallel-axis rule). Its covariance is taken as it is: the turn between
// its frame's north and this one's (meridian convergence, a few degrees
// across the widest overview tile) is ignored.
func (s *squareSums) addSquare(q Square, x, y, drop float64) {
	s.area += q.Area
	s.x += q.Area * x
	s.y += q.Area * y
	s.xx += q.Area * (x*x + q.XX)
	s.yy += q.Area * (y*y + q.YY)
	s.xy += q.Area * (x*y + q.XY)
	s.block += q.Area * q.Block
	s.mid += q.Area * q.Height
	s.base += q.Area * drop
	s.drop += q.Area * drop
	for k := range 3 {
		s.roof[k] += q.Area * q.Roof[k]
		s.wall[k] += q.Area * q.Wall[k]
	}
}

// covariance is the spread about the mean position: xx, xy, yy.
func (s *squareSums) covariance() (sxx, sxy, syy float64) {
	mx, my := s.x/s.area, s.y/s.area
	return s.xx/s.area - mx*mx, s.xy/s.area - mx*my, s.yy/s.area - my*my
}

// colors are the mean roof and wall colours.
func (s *squareSums) colors() (roof, wall [3]float64) {
	for k := range 3 {
		roof[k], wall[k] = s.roof[k]/s.area, s.wall[k]/s.area
	}
	return roof, wall
}

// splat is the one Gaussian for a square of side sizeM: at the mean
// position and height, as wide as the spread (mergeSpreadScale standard
// deviations, at least minSigma across), as tall as the mean block, and as
// opaque as the square is built up.
func (s *squareSums) splat(sizeM, minSigma float64) bake.Splat {
	mx, my := s.x/s.area, s.y/s.area
	sxx, sxy, syy := s.covariance()
	tr, det := sxx+syy, sxx*syy-sxy*sxy
	d := math.Sqrt(math.Max(tr*tr/4-det, 0))
	l1, l2 := tr/2+d, math.Max(tr/2-d, 0)
	height := s.block / s.area
	roof, wall := s.colors()
	return bake.Splat{
		Position: [3]float64{mx, s.base/s.area + s.mid/s.area, -my},
		Yaw:      0.5 * math.Atan2(2*sxy, sxx-syy),
		Sigma: [3]float64{
			// Cancellation in the sums can never make a NaN of a
			// slightly negative eigenvalue.
			math.Max(mergeSpreadScale*math.Sqrt(max(l1, 0)), minSigma),
			math.Max(splatSigmaFraction*height/2, mergeMinSigmaUp),
			math.Max(mergeSpreadScale*math.Sqrt(l2), minSigma),
		},
		Opacity: splatOpacity * math.Min(1, mergeBaseOpacity+mergeOpacityGain*s.area/(sizeM*sizeM)),
		SH:      authorSH(roof, wall),
	}
}

// square is the sums as a Square: enu is the frame they were added in.
func (s *squareSums) square(enu city.ENU) Square {
	sxx, sxy, syy := s.covariance()
	q := Square{
		Height: (s.base + s.mid - s.drop) / s.area,
		Area:   s.area,
		// Cancellation in the sums can leave a variance slightly negative.
		XX: math.Max(sxx, 0), XY: sxy, YY: math.Max(syy, 0),
		Block: s.block / s.area,
	}
	q.Lat, q.Lon = groundPoint(enu, s.x/s.area, s.y/s.area)
	q.Roof, q.Wall = s.colors()
	return q
}

// groundPoint is the place on the ellipsoid that enu projects to x, y: the
// inverse of projecting a point at height 0, as footprints are.
func groundPoint(enu city.ENU, x, y float64) (lat, lon float64) {
	var g city.Geodetic
	z := 0.0
	// The plane's point above or below the place is found by stepping
	// along the frame's up until its height is 0. Each step leaves a small
	// fraction of the last one's error (1 − the cosine of the tilt between
	// the frame's up and the place's), so a few are plenty.
	for range 8 {
		g, _ = enu.Unproject(city.Vec3{X: x, Y: y, Z: z})
		z -= g.Height
	}
	return g.Lat, g.Lon
}

// squareGrid gathers sums by square: the square of side sizeM, aligned to
// a frame's east and north at its origin, that holds each thing added.
type squareGrid struct {
	sizeM   float64
	squares map[[2]int]*squareSums
}

// at returns the sums of the square holding x, y, starting them if need be.
func (g *squareGrid) at(x, y float64) *squareSums {
	key := [2]int{int(math.Floor(x / g.sizeM)), int(math.Floor(y / g.sizeM))}
	s := g.squares[key]
	if s == nil {
		if g.squares == nil {
			g.squares = map[[2]int]*squareSums{}
		}
		s = &squareSums{}
		g.squares[key] = s
	}
	return s
}

// sorted returns the occupied squares' sums in order of their index, east
// first.
func (g *squareGrid) sorted() []*squareSums {
	keys := make([][2]int, 0, len(g.squares))
	for k := range g.squares {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	out := make([]*squareSums, len(keys))
	for i, k := range keys {
		out[i] = g.squares[k]
	}
	return out
}

// MergedSplats returns one Gaussian per occupied square of side sizeM
// metres, aligned to the frame's east and north at its origin: the
// buildings centred in the square as one Gaussian with their spread, mean
// height and mean colours, as opaque as the square is built up. Squares
// come out in order of their index, east first.
func MergedSplats(bs []Building, f SplatFrame, sizeM float64) []bake.Splat {
	splats, _ := MergedSquares(bs, f, sizeM)
	return splats
}

// MergedSquares returns MergedSplats' Gaussians and, for each, the square
// it stands for: squares[i] is what splats[i] was made from, with its
// place as longitude, latitude and height above the ellipsoid in place of
// a position in the frame.
func MergedSquares(bs []Building, f SplatFrame, sizeM float64) (splats []bake.Splat, squares []Square) {
	if !(sizeM > 0) {
		return nil, nil
	}
	enu := city.ENU{Origin: f.Origin}
	grid := squareGrid{sizeM: sizeM}
	for _, b := range bs {
		// Heights are raised by the geoid and lowered by the tangent
		// plane's drop at the building.
		drop := enu.Project(city.Geodetic{Lat: b.Lat, Lon: b.Lon}).Z
		offset := f.geoid(b) + drop
		for _, fp := range b.Footprints {
			box, ok := boxOf(enu, fp)
			if !ok {
				continue
			}
			roof, wall := f.colors(fp)
			grid.at(box.cx, box.cy).addBox(box, footprintGround(fp)+offset, drop, roof, wall)
		}
	}
	sums := grid.sorted()
	if len(sums) == 0 {
		return nil, nil
	}
	splats = make([]bake.Splat, 0, len(sums))
	squares = make([]Square, 0, len(sums))
	for _, s := range sums {
		splats = append(splats, s.splat(sizeM, mergeMinSigma))
		squares = append(squares, s.square(enu))
	}
	return splats, squares
}

// ceilTol is ceil, forgiving a value a rounding error above a whole number.
func ceilTol(v float64) int { return int(math.Ceil(v - splatTolerance)) }

// minRect returns the centre, half-extents and yaw of the smallest
// rectangle around pts that has a side along one of its edges. ok is false
// when no edge is long enough to orient it or the rectangle has no area
// (under minRectArea).
func minRect(pts [][2]float64) (cx, cy, ha, hb, yaw float64, ok bool) {
	best := math.Inf(1)
	for i := 0; i+1 < len(pts); i++ {
		dx, dy := pts[i+1][0]-pts[i][0], pts[i+1][1]-pts[i][1]
		l := math.Hypot(dx, dy)
		if !(l >= minRectEdge) {
			continue
		}
		ux, uy := dx/l, dy/l
		loA, hiA, loB, hiB := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
		for _, p := range pts {
			a, b := p[0]*ux+p[1]*uy, -p[0]*uy+p[1]*ux
			loA, hiA, loB, hiB = math.Min(loA, a), math.Max(hiA, a), math.Min(loB, b), math.Max(hiB, b)
		}
		if area := (hiA - loA) * (hiB - loB); area < best {
			best = area
			ma, mb := (loA+hiA)/2, (loB+hiB)/2
			cx, cy = ma*ux-mb*uy, ma*uy+mb*ux
			ha, hb, yaw = (hiA-loA)/2, (hiB-loB)/2, math.Atan2(uy, ux)
		}
	}
	return cx, cy, ha, hb, yaw, best >= minRectArea && !math.IsInf(best, 1)
}

// ringDistance is the distance from x, y to the nearest edge of the closed
// ring pts.
func ringDistance(pts [][2]float64, x, y float64) float64 {
	best := math.Inf(1)
	for i, j := 0, len(pts)-1; i < len(pts); j, i = i, i+1 {
		ax, ay := pts[j][0], pts[j][1]
		dx, dy := pts[i][0]-ax, pts[i][1]-ay
		t := 0.0
		if l2 := dx*dx + dy*dy; l2 > 0 {
			t = math.Max(0, math.Min(1, ((x-ax)*dx+(y-ay)*dy)/l2))
		}
		best = math.Min(best, math.Hypot(x-ax-t*dx, y-ay-t*dy))
	}
	return best
}

// inside reports whether x, y is inside the closed ring pts.
func inside(pts [][2]float64, x, y float64) bool {
	in := false
	for i, j := 0, len(pts)-1; i < len(pts); j, i = i, i+1 {
		if (pts[i][1] > y) != (pts[j][1] > y) && x < (pts[j][0]-pts[i][0])*(y-pts[i][1])/(pts[j][1]-pts[i][1])+pts[i][0] {
			in = !in
		}
	}
	return in
}
