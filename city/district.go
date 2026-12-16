package city

import (
	"cmp"
	"errors"
	"fmt"
	"image/color"
	"math"
	"slices"
	"sort"
)

// DistrictOptions configures BuildDistrict.
type DistrictOptions struct {
	// Origin is where the local frame sits: latitude, longitude, and
	// height above the WGS84 ellipsoid. Positions come out in meters
	// east, north and up from it.
	Origin Geodetic

	// Geoid converts the source's elevations to ellipsoidal heights: it
	// returns the height of the source's vertical datum above the
	// ellipsoid at a place (the geoid undulation: about -32 m in New
	// York, +45 m in Paris), which is added to every elevation. Nil means
	// GeoidOffset everywhere, which over a few kilometers is the same to
	// within centimeters.
	Geoid       func(Coordinate) float64
	GeoidOffset float64

	// Ground gives the ground elevation, in the source's datum, for a
	// footprint without one. Nil, or not ok, means DefaultGround.
	Ground        func(Coordinate) (meters float64, ok bool)
	DefaultGround float64

	// DefaultHeight is the height of a footprint without one. Zero means
	// 10 m.
	DefaultHeight float64

	// CellSize is the side in meters of the grid squares the buildings
	// are merged into, one mesh a square, so a renderer can skip squares
	// out of view. Zero means 500.
	CellSize float64

	// MaxTriangles is the budget for the whole district. Zero means no
	// limit. Over budget, outlines are simplified, by up to 4 m, and
	// then the buildings of least volume are dropped; the Report says
	// what was done.
	MaxTriangles int

	// Wall and Roof color the vertices. Zero values mean a light stone
	// wall and a paler roof.
	Wall, Roof color.RGBA
}

// DistrictCell is one grid square's buildings as a single mesh.
type DistrictCell struct {
	Name      string // "cell_<x>_<y>"
	X, Y      int    // the square's column (east) and row (north)
	Buildings int
	Mesh      Mesh
	// Rise has one value per vertex of Mesh: 0 at a building's base and
	// 1 at its roof. A renderer can grow buildings out of the ground
	// with it, or shade them by height.
	Rise []float32
	// Footprint has one value per vertex of Mesh: the index, among the
	// footprints BuildDistrict was given, of the one the vertex is of.
	Footprint []uint32
}

// DistrictReport says what BuildDistrict did with its input.
type DistrictReport struct {
	Footprints int `json:"footprints"`
	Built      int `json:"built"`
	Triangles  int `json:"triangles"`
	Vertices   int `json:"vertices"`

	// Tolerance is how far, in meters, outlines were simplified to meet
	// the budget; SimplifiedAway is how many outline points that removed.
	Tolerance      float64 `json:"simplify_tolerance_m"`
	SimplifiedAway int     `json:"outline_points_simplified_away"`

	// LongOutlines counts outlines of over 512 points, which were
	// simplified to fit the mesher whatever the budget.
	LongOutlines int `json:"long_outlines_simplified"`

	// DroppedForBudget counts buildings left out to meet the budget, the
	// smallest by volume first; LargestDropped is the volume in cubic
	// meters of the biggest of them.
	DroppedForBudget int     `json:"dropped_for_budget"`
	LargestDropped   float64 `json:"largest_dropped_volume_m3"`

	// DroppedInvalid counts footprints that could not be built; Issues
	// names the first hundred and why.
	DroppedInvalid int     `json:"dropped_invalid"`
	Issues         []Issue `json:"issues,omitempty"`

	DefaultHeights int `json:"default_heights"` // footprints given DefaultHeight
	DefaultGrounds int `json:"default_grounds"` // footprints given a ground elevation from Ground or DefaultGround

	// GeoidMin and GeoidMax are the least and greatest offsets applied.
	GeoidMin float64 `json:"geoid_offset_min_m"`
	GeoidMax float64 `json:"geoid_offset_max_m"`
}

// District is a set of flat-roofed buildings in a local east, north, up
// frame, merged into one mesh per grid square.
//
// Positions are true ENU meters from Origin, with heights above the WGS84
// ellipsoid: X is east, Y is north, Z is up along the ellipsoid's normal
// at Origin. The ground falls away from that plane with distance (0.5 m
// at 2.5 km), and positions include it. A point given as latitude,
// longitude and ellipsoidal height is at ENU{Origin}.Project of it.
type District struct {
	Origin   Geodetic
	CellSize float64
	Cells    []DistrictCell
	Min, Max Vec3
	Report   DistrictReport
}

// districtBuilding is a footprint ready to mesh.
type districtBuilding struct {
	index       uint32 // among the footprints given
	id          string
	outer       []Vec3 // counterclockwise, on the tangent plane at height 0
	holes       [][]Vec3
	base, top   float64    // ellipsoidal heights
	raised      bool       // base is above the ground: the block needs an underside
	roof, wall  color.RGBA // the footprint's own colors, resolved against the district's
	volume      float64
	cellX       int
	cellY       int
	points      int // outline points before simplifying
	mesh        Mesh
	rise        []float32
	usedPoints  int
	tried       int // outline points at the last meshing attempt
	built, drop bool
}

// maxBridgedPoints bounds the outline joined to its courtyards before
// triangulating, which costs the cube of its length. A building over it
// has its courtyards filled in.
const maxBridgedPoints = 768

func ringArea(r []Vec3) float64 {
	a := 0.0
	for i, p := range r {
		q := r[(i+1)%len(r)]
		a += p.X*q.Y - p.Y*q.X
	}
	return a / 2
}

// simplifyRing drops the points of a closed ring that stand less than tol
// from the line between their kept neighbors (Douglas-Peucker, anchored at
// the first point and the point farthest from it).
func simplifyRing(r []Vec3, tol float64) []Vec3 {
	s, _ := simplifyRingWithin(r, tol, nil)
	return s
}

// simplifyRingWithin is simplifyRing that stops, with ok false, once it
// has measured *work points, and takes what it measured off *work. A ring
// drawn to defeat it costs the square of its length; nil is no limit.
func simplifyRingWithin(r []Vec3, tol float64, work *int) (out []Vec3, ok bool) {
	if tol <= 0 || len(r) <= 4 {
		return r, true
	}
	far, best := 0, -1.0
	for i, p := range r {
		if d := math.Hypot(p.X-r[0].X, p.Y-r[0].Y); d > best {
			far, best = i, d
		}
	}
	if far == 0 {
		return r, true
	}
	keep := make([]bool, len(r)+1)
	keep[0], keep[far], keep[len(r)] = true, true, true
	at := func(i int) Vec3 { return r[i%len(r)] }
	stack := [][2]int{{0, far}, {far, len(r)}}
	for len(stack) > 0 {
		a, b := stack[len(stack)-1][0], stack[len(stack)-1][1]
		stack = stack[:len(stack)-1]
		if work != nil {
			if *work -= b - a; *work < 0 {
				return nil, false
			}
		}
		pa, pb := at(a), at(b)
		dx, dy := pb.X-pa.X, pb.Y-pa.Y
		l := math.Hypot(dx, dy)
		worst, wi := -1.0, -1
		for i := a + 1; i < b; i++ {
			p := at(i)
			d := math.Hypot(p.X-pa.X, p.Y-pa.Y)
			if l > 0 {
				d = math.Abs((p.X-pa.X)*dy-(p.Y-pa.Y)*dx) / l
			}
			if d > worst {
				worst, wi = d, i
			}
		}
		if worst > tol {
			keep[wi] = true
			stack = append(stack, [2]int{a, wi}, [2]int{wi, b})
		}
	}
	out = make([]Vec3, 0, len(r))
	for i := range r {
		if keep[i] {
			out = append(out, r[i])
		}
	}
	if len(out) < 3 {
		return r, true
	}
	return out, true
}

// longRingWork is how many points districtOuter measures in simplifying
// one outline before it gives the outline up: a few tenths of a second,
// and several times what a sawtooth of the longest outline taken needs.
const longRingWork = 1 << 27

// maxLongRingPoints is the longest outline BuildDistrict simplifies to fit
// the mesher. One longer is not a building's.
const maxLongRingPoints = 1 << 16

// districtOuter is a footprint's outline in the plane, ready to mesh. An
// outline of over maxRingPoints points, as a stadium's or one traced from
// a laser survey can be, is simplified until it fits, by the least of a
// rising run of tolerances that leaves a ring the mesher takes; long says
// that it was.
func districtOuter(points []Coordinate, p Projection) (ring []Vec3, long bool, err error) {
	if len(points) <= maxRingPoints {
		ring, err = footprint(points, p)
		return ring, false, err
	}
	if points[0] != points[len(points)-1] {
		return nil, false, fmt.Errorf("unsupported open/oversized ring")
	}
	if len(points) > maxLongRingPoints {
		return nil, false, fmt.Errorf("an outline of %d points (the most taken is %d)", len(points), maxLongRingPoints)
	}
	r, err := projectRing(points, p)
	if err != nil {
		return nil, false, err
	}
	if len(r) < maxRingPoints {
		// Repeated points made it long.
		ring, err = cleanRing(r)
		return ring, false, err
	}
	work := longRingWork
	for _, tol := range []float64{0.1, 0.25, 0.5, 1, 2, 4, 8, 16, 32} {
		s, ok := simplifyRingWithin(r, tol, &work)
		if !ok {
			return nil, false, fmt.Errorf("an outline of %d points is too jagged to simplify to under %d", len(points), maxRingPoints)
		}
		if len(s) >= maxRingPoints {
			continue
		}
		// Simplifying can make an outline cross itself; the next
		// tolerance may not.
		if ring, err = cleanRing(slices.Clone(s)); err == nil {
			return ring, true, nil
		}
	}
	if err == nil {
		err = errors.New("still too long at a tolerance of 32 m")
	}
	return nil, false, fmt.Errorf("an outline of %d points could not be simplified to under %d: %w", len(points), maxRingPoints, err)
}

// CheckOutline says why BuildDistrict would leave out a footprint with
// this outline, or nil when it would build it: an open ring, one with a
// coordinate out of range, with no area, or that crosses itself, or one
// too long to simplify. Whatever draws a footprint by other means than
// BuildDistrict's mesh can ask it, so that the two agree on what is there.
// The outline is measured in the tangent plane at origin, as BuildDistrict
// measures it at its own.
func CheckOutline(outer []Coordinate, origin Coordinate) error {
	if !origin.Valid() {
		return errors.New("invalid origin")
	}
	if len(outer) == 0 {
		return errors.New("unsupported open/oversized ring")
	}
	_, _, err := districtOuter(outer, Projection{Origin: origin})
	return err
}

// BuildDistrict extrudes footprints into flat-roofed blocks in the local
// frame at o.Origin. Footprints that cannot be built, and whatever the
// triangle budget costs, are counted in the Report rather than failing
// the build.
func BuildDistrict(footprints []Footprint, o DistrictOptions) (District, error) {
	if !o.Origin.Valid() {
		return District{}, errors.New("city: district: invalid origin")
	}
	for name, v := range map[string]float64{"geoid offset": o.GeoidOffset, "default ground": o.DefaultGround, "default height": o.DefaultHeight, "cell size": o.CellSize} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return District{}, fmt.Errorf("city: district: %s is not a number", name)
		}
	}
	if o.DefaultHeight < 0 || o.CellSize < 0 || o.MaxTriangles < 0 {
		return District{}, errors.New("city: district: default height, cell size and triangle budget cannot be negative")
	}
	if o.DefaultHeight == 0 {
		o.DefaultHeight = 10
	}
	if o.CellSize == 0 {
		o.CellSize = 500
	}
	if o.Wall == (color.RGBA{}) {
		o.Wall = color.RGBA{178, 176, 168, 255}
	}
	if o.Roof == (color.RGBA{}) {
		o.Roof = color.RGBA{208, 206, 198, 255}
	}
	d := District{Origin: o.Origin, CellSize: o.CellSize}
	rep := &d.Report
	rep.Footprints = len(footprints)
	rep.GeoidMin, rep.GeoidMax = math.Inf(1), math.Inf(-1)
	issue := func(id, reason string) {
		rep.DroppedInvalid++
		if len(rep.Issues) < 100 {
			rep.Issues = append(rep.Issues, Issue{ID: id, Reason: reason})
		}
	}

	plane := Projection{Origin: Coordinate{Lat: o.Origin.Lat, Lon: o.Origin.Lon}}
	frame := ENU{Origin: o.Origin}
	// A district reaches a few kilometers; a footprint a continent away
	// is a mistake in the bounds, and the tangent plane means nothing
	// there.
	const reach = 100_000.0

	var blds []*districtBuilding
	for index, fp := range footprints {
		if len(fp.Outer) == 0 {
			issue(fp.ID, "unsupported open/oversized ring")
			continue
		}
		outer, long, err := districtOuter(fp.Outer, plane)
		if err != nil {
			issue(fp.ID, err.Error())
			continue
		}
		if long {
			rep.LongOutlines++
		}
		holes, err := validateHoles(outer, fp.Holes, plane)
		if err != nil {
			// A bad courtyard is not worth the building: fill it in.
			holes = nil
		}
		cx, cy := 0.0, 0.0
		for _, p := range outer {
			cx += p.X / float64(len(outer))
			cy += p.Y / float64(len(outer))
		}
		if math.Abs(cx) > reach || math.Abs(cy) > reach {
			issue(fp.ID, "more than 100 km from the origin")
			continue
		}
		center := plane.Unproject(cx, cy)
		height := fp.Height
		if !fp.HasHeight || !(height > 0) || math.IsInf(height, 0) {
			height = o.DefaultHeight
			rep.DefaultHeights++
		}
		// A raised part starts MinHeight above the ground.
		minHeight := fp.MinHeight
		if math.IsNaN(minHeight) || minHeight < 0 {
			minHeight = 0
		}
		if minHeight >= height {
			issue(fp.ID, "the block starts at or above its roof")
			continue
		}
		ground := fp.Ground
		if !fp.HasGround || math.IsNaN(ground) || math.IsInf(ground, 0) {
			ground = o.DefaultGround
			if o.Ground != nil {
				if g, ok := o.Ground(center); ok && !math.IsNaN(g) && !math.IsInf(g, 0) {
					ground = g
				}
			}
			rep.DefaultGrounds++
		}
		offset := o.GeoidOffset
		if o.Geoid != nil {
			offset = o.Geoid(center)
			if math.IsNaN(offset) || math.IsInf(offset, 0) {
				issue(fp.ID, "the geoid offset there is not a number")
				continue
			}
		}
		rep.GeoidMin, rep.GeoidMax = min(rep.GeoidMin, offset), max(rep.GeoidMax, offset)
		area := ringArea(outer)
		for _, h := range holes {
			area -= math.Abs(ringArea(h))
		}
		b := &districtBuilding{
			index: uint32(index), id: fp.ID, outer: outer, holes: holes,
			base: ground + offset + minHeight, top: ground + offset + height,
			raised: minHeight > 0,
			roof:   cmp.Or(fp.Roof, o.Roof), wall: cmp.Or(fp.Wall, o.Wall),
			volume: max(area, 0) * (height - minHeight),
			cellX:  int(math.Floor(cx / o.CellSize)),
			cellY:  int(math.Floor(cy / o.CellSize)),
			points: len(outer),
		}
		for _, h := range holes {
			b.points += len(h)
		}
		blds = append(blds, b)
	}
	if rep.GeoidMin > rep.GeoidMax {
		rep.GeoidMin, rep.GeoidMax = o.GeoidOffset, o.GeoidOffset
	}

	// lift places a point of the tangent plane at an ellipsoidal height:
	// back to latitude and longitude, then into the frame with its height.
	lift := func(p Vec3, h float64) Vec3 {
		c := plane.Unproject(p.X, p.Y)
		return frame.Project(Geodetic{Lat: c.Lat, Lon: c.Lon, Height: h})
	}
	mesh := func(b *districtBuilding, tol float64) bool {
		outer := simplifyRing(b.outer, tol)
		holes := make([][]Vec3, 0, len(b.holes))
		for _, h := range b.holes {
			// A courtyard smaller than the tolerance is not worth its
			// triangles.
			if s := simplifyRing(h, tol); tol == 0 || math.Abs(ringArea(s)) > 4*tol*tol {
				holes = append(holes, s)
			}
		}
		points := len(outer)
		for _, h := range holes {
			points += len(h)
		}
		if points > maxBridgedPoints {
			holes, points = nil, len(outer)
		}
		// Nothing was simplified away since the last attempt: the mesh,
		// or the failure, would be the same.
		if tol > 0 && points == b.tried {
			return b.built
		}
		b.tried = points
		poly := outer
		if len(holes) > 0 {
			var err error
			if poly, err = bridgeHoles(outer, holes); err != nil {
				poly, holes = outer, nil
			}
		}
		tris, err := triangulate(poly)
		if err != nil {
			return false
		}
		var m Mesh
		var rise []float32
		up := Vec3{Z: 1}
		for _, p := range poly {
			m.Vertices = append(m.Vertices, Vertex{lift(p, b.top), up, b.roof})
			rise = append(rise, 1)
		}
		m.Indices = append(m.Indices, tris...)
		if b.raised {
			// A block above the ground is seen from below: the roof's
			// triangles again at the base, turned over.
			at := uint32(len(m.Vertices))
			down := Vec3{Z: -1}
			for _, p := range poly {
				m.Vertices = append(m.Vertices, Vertex{lift(p, b.base), down, b.wall})
				rise = append(rise, 0)
			}
			for i := 0; i+2 < len(tris); i += 3 {
				m.Indices = append(m.Indices, at+tris[i], at+tris[i+2], at+tris[i+1])
			}
		}
		used := 0
		wall := func(r []Vec3) {
			used += len(r)
			for i, a := range r {
				c := r[(i+1)%len(r)]
				dx, dy := c.X-a.X, c.Y-a.Y
				l := math.Hypot(dx, dy)
				if l <= 1e-9 {
					continue
				}
				n := Vec3{dy / l, -dx / l, 0}
				at := uint32(len(m.Vertices))
				m.Vertices = append(m.Vertices,
					Vertex{lift(a, b.base), n, b.wall}, Vertex{lift(c, b.base), n, b.wall},
					Vertex{lift(c, b.top), n, b.wall}, Vertex{lift(a, b.top), n, b.wall})
				rise = append(rise, 0, 0, 1, 1)
				m.Indices = append(m.Indices, at, at+1, at+2, at, at+2, at+3)
			}
		}
		wall(outer)
		for _, h := range holes {
			wall(h)
		}
		b.mesh, b.rise, b.usedPoints, b.built = m, rise, used, true
		return true
	}

	total := func() int {
		n := 0
		for _, b := range blds {
			if b.built && !b.drop {
				n += len(b.mesh.Indices) / 3
			}
		}
		return n
	}
	tolerances := []float64{0}
	if o.MaxTriangles > 0 {
		tolerances = []float64{0, 0.25, 0.5, 1, 2, 4}
	}
	for _, tol := range tolerances {
		for _, b := range blds {
			// Simplifying can make an outline cross itself; such a
			// building keeps its last good mesh.
			if !mesh(b, tol) && tol == 0 {
				b.built = false
			}
		}
		rep.Tolerance = tol
		if o.MaxTriangles == 0 || total() <= o.MaxTriangles {
			break
		}
	}
	for _, b := range blds {
		if !b.built {
			issue(b.id, "cannot triangulate footprint")
		}
	}
	if o.MaxTriangles > 0 {
		if n := total(); n > o.MaxTriangles {
			order := make([]*districtBuilding, 0, len(blds))
			for _, b := range blds {
				if b.built {
					order = append(order, b)
				}
			}
			sort.SliceStable(order, func(i, j int) bool { return order[i].volume < order[j].volume })
			for _, b := range order {
				if n <= o.MaxTriangles {
					break
				}
				b.drop = true
				n -= len(b.mesh.Indices) / 3
				rep.DroppedForBudget++
				rep.LargestDropped = max(rep.LargestDropped, b.volume)
			}
		}
	}

	cells := map[[2]int]*DistrictCell{}
	d.Min = Vec3{math.Inf(1), math.Inf(1), math.Inf(1)}
	d.Max = Vec3{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	for _, b := range blds {
		if !b.built || b.drop {
			continue
		}
		key := [2]int{b.cellX, b.cellY}
		c := cells[key]
		if c == nil {
			c = &DistrictCell{Name: fmt.Sprintf("cell_%d_%d", b.cellX, b.cellY), X: b.cellX, Y: b.cellY}
			cells[key] = c
		}
		at := uint32(len(c.Mesh.Vertices))
		c.Mesh.Vertices = append(c.Mesh.Vertices, b.mesh.Vertices...)
		for _, i := range b.mesh.Indices {
			c.Mesh.Indices = append(c.Mesh.Indices, at+i)
		}
		c.Rise = append(c.Rise, b.rise...)
		for range b.mesh.Vertices {
			c.Footprint = append(c.Footprint, b.index)
		}
		c.Buildings++
		rep.Built++
		rep.Triangles += len(b.mesh.Indices) / 3
		rep.Vertices += len(b.mesh.Vertices)
		rep.SimplifiedAway += b.points - b.usedPoints
		for _, v := range b.mesh.Vertices {
			p := v.Position
			d.Min = Vec3{min(d.Min.X, p.X), min(d.Min.Y, p.Y), min(d.Min.Z, p.Z)}
			d.Max = Vec3{max(d.Max.X, p.X), max(d.Max.Y, p.Y), max(d.Max.Z, p.Z)}
		}
	}
	if rep.Built == 0 {
		d.Min, d.Max = Vec3{}, Vec3{}
		rep.Tolerance = 0
	}
	if rep.SimplifiedAway == 0 {
		rep.Tolerance = 0
	}
	for _, c := range cells {
		d.Cells = append(d.Cells, *c)
	}
	slices.SortFunc(d.Cells, func(a, b DistrictCell) int {
		if a.Y != b.Y {
			return a.Y - b.Y
		}
		return a.X - b.X
	})
	return d, nil
}
