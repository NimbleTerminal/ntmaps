package worldtiles

import (
	"cmp"
	"context"
	"fmt"
	"image/color"
	"maps"
	"math"
	"slices"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
	"nimbleterminal.dev/ntmaps/geoid"
)

const (
	defaultMaxTileBytes = 20 << 20

	// maxBakeLatitude is the farthest a bake cell may reach north or south:
	// city's coordinates and bounds stop at 85 degrees.
	maxBakeLatitude = 85.0

	// districtCellSize is far wider than any content tile, so the mesher
	// splits a tile only into the four squares around its centre, whose
	// meshes are joined again.
	districtCellSize = 1e6
)

// GroundFunc returns the ground elevation at a place, or ok false where it
// has no value.
type GroundFunc func(city.Coordinate) (meters float64, ok bool) // metres above mean sea level

// BakeOptions configures BakeCell.
type BakeOptions struct {
	// Ground returns a sampler for an area; nil, or a nil sampler, means ground 0 everywhere.
	// It is asked once per level-12 tile that has buildings. The sampler
	// is asked once per building, at its centre (Building.Lat, Lon), which
	// lies in the area; every footprint of the building stands on that
	// ground, at every level.
	Ground func(ctx context.Context, b city.Bounds) (GroundFunc, error)
	// Roofs colours the buildings it has a row for (Roofs.Colors), and
	// through them a cell's fallback colour for the rest; nil means the
	// default colours everywhere.
	Roofs Roofs
	// Copyright is the credit every glb carries (override mode). It is not
	// checked against the buildings' sources.
	Copyright string
	// Credit, when set, turns scoped mode on: each tile's glbs carry
	// Credit.Credit of the sources of the buildings centred in the tile, and
	// a building with no sources, or one not in the credit table, is an
	// error. It and a non-empty Copyright are exclusive.
	Credit    *CreditRule
	Generator string
	// Layout is the dataset's: Single, or the zero value, for one glb per
	// tile (TileResult.GLB), Split for a mesh glb and a splat glb.
	Layout       Layout
	MaxTileBytes int // of one glb; 0 means 20 << 20

	// leafBuildings is the most buildings a tile above LeafLevel holds and
	// is a leaf: 0 means LeafBuildings. Tests set it negative, so that
	// only LeafLevel's tiles are leaves.
	leafBuildings int
}

// TileResult is one tile of a baked cell: a tile with at least one building
// centred in it, and so a tile of every tileset of the dataset, with what
// it holds. Buildings counts the buildings centred in it, Meshed those of
// them drawn as meshes at its level and handed to the mesher, and Splats
// the Gaussians drawn for the rest. Leaf says the tile has no tiles below
// it: every building in it is a mesh.
//
// The glbs are by layout, and only the layout's are set. In a Single
// dataset GLB is the tile's one glb, its mesh and its splats together. In a
// Split dataset MeshGLB is its content in the mesh tileset and SplatGLB its
// content in the splat tileset. Each is nil where the tile has nothing of
// the kind, and a tile whose buildings could not be drawn has none. An
// overview tile (BuildOverview) has splats alone, in GLB or in SplatGLB,
// and counts no buildings.
//
// Squares is set on a bake cell's own tile, the level-8 one, alone: the
// square each of its merged splats stands for, in the splats' order. They
// are what the overview levels above are built from; the caller keeps
// them (WriteSquares) and BuildOverview reads them back.
type TileResult struct {
	Tile                      Tile
	Buildings, Meshed, Splats int
	Leaf                      bool
	GLB, MeshGLB, SplatGLB    []byte
	Squares                   []Square
}

// Content is the tile's glb in tileset kind, nil where it has none.
func (r TileResult) Content(kind Kind) []byte {
	switch kind {
	case Meshes:
		return r.MeshGLB
	case Splats:
		return r.SplatGLB
	}
	return r.GLB
}

// ManifestTile is the entry a cell's manifest keeps for r.
func (r TileResult) ManifestTile() ManifestTile {
	return ManifestTile{
		Level: r.Tile.Level, X: r.Tile.X, Y: r.Tile.Y,
		Buildings: r.Buildings, Bytes: len(r.GLB), MeshBytes: len(r.MeshGLB), SplatBytes: len(r.SplatGLB), Splats: r.Splats, Leaf: r.Leaf,
	}
}

// CellReport counts what BakeCell did. Buildings counts the buildings whose
// centre is in the cell, and ByRule splits them by the rule that gave their
// height. Footprints counts the footprints handed to the mesher in the
// leaf tiles, where every building is a mesh, so each footprint once.
// DroppedInvalid adds the buildings skipped for a centre that is not a
// finite number to the footprints the mesher could not build in the leaf
// tiles. GroundDefaults counts the buildings that got no ground value at
// their centre (no sampler, ok false, or not a number) and so stand at 0
// m. RoofSampled counts the buildings with at least one footprint coloured
// from a Roofs row. HasFallbackRoof is set when at least 50 of the cell's
// footprints were coloured from a row; FallbackRoof is then the roof colour
// its other footprints took, the per-channel median of the sampled roofs
// (sRGB). Splats counts the Gaussians written in all the cell's tiles, and
// LargestTileBytes is the size of its biggest glb, of any tileset. SkippedPolar is set, and
// nothing else, for a cell that reaches beyond 85 degrees.
type CellReport struct {
	Buildings, Footprints, DroppedInvalid, GroundDefaults int
	RoofSampled, Splats, LargestTileBytes                 int
	ByRule                                                [3]int // indexed by HeightRule
	FallbackRoof                                          [3]uint8
	HasFallbackRoof                                       bool
	SkippedPolar                                          bool
	// Sources, in scoped mode (BakeOptions.Credit) only, is the union of the
	// sources of every building in the cell, meshed or not.
	Sources Sources `json:",omitempty"`
}

// Polar reports whether t reaches beyond 85 degrees north or south, where
// BakeCell bakes nothing.
func (t Tile) Polar() bool {
	return t.South() < -maxBakeLatitude || t.North() > maxBakeLatitude
}

// BakeCell bakes every building whose centre is inside cell (a BakeLevel
// tile) into the tile holding its centre at each level from
// MinContentLevel down to the building's leaf tile, and encodes what each
// tile draws: a mesh of the buildings drawn as meshes at its level, those
// whose Level is at most its own, and Gaussian splats for the rest: one per
// occupied square of MergeSize(level) metres below MinMeshLevel
// (MergedSplats), each building's own from there (BuildingSplats). So each
// tile replaces its parent: a building is splats down to its Level and a
// mesh from there to its leaf. In a Single dataset (o.Layout) the two are
// one glb (bake.EncodeTileFeatures); in a Split dataset they are a glb each, one
// for each tileset (bake.EncodeQuantizedTileFeatures,
// bake.EncodeSplatTile). The
// mesh's bytes and the splats' SPZ payload are the same in both. A mesh
// says which building each vertex is of and carries a table of them, a row
// each (FeatureClass), so a viewer can name the one under the pointer.
//
// A leaf is a tile with no tiles below it, in which every building is a
// mesh whatever its Level. Every tile at LeafLevel is one, and so is a tile
// at MinMeshLevel or finer that holds at most LeafBuildings buildings: the
// coarsest such tile over a building is its leaf, and the tiles below it
// do not exist. The tiles above a leaf are built as they would be without
// it.
//
// There is a result for every tile that holds a building, down to the
// leaves, sorted by level, x, y: a tile of every tileset of the dataset,
// whether or not it has content. A glb over MaxTileBytes is an error naming
// the tile. An o.Layout that is not a layout is an error.
//
// Buildings outside the cell are ignored. Each tile is drawn in a frame at
// its centre, ellipsoid height 0.
// Every footprint of a building stands on the ground o.Ground gives at the
// building's centre, sampled once and used at every level, so its parts
// share one base on a slope, plus the EGM96 geoid: at the footprint's
// centre for a mesh, at the building's for splats. Each footprint takes
// the colours o.Roofs.Colors gives for its Overture id (its ID without a
// "#n" piece suffix), its building's ID and its height. When at least 50 of
// the cell's footprints were sampled that way, the others (no row, or 50 m
// or taller) take their median roof colour and the wall derived from it
// instead of the defaults (CellReport.FallbackRoof). The mesh, the
// splats and the colours read one height per footprint, by the mesher's
// rules, so a footprint the mesher does not build (a block starting at or
// above its top, or an outline that is open or crosses itself) has no
// splats either, and an outline of over 512 points is simplified for the
// mesh. A cell that reaches beyond 85
// degrees latitude is not baked: it returns no tiles and SkippedPolar. A
// building level outside MinMeshLevel to LeafLevel, an error from
// o.Ground, or ctx ending (checked between level-12 areas and between
// tiles) fails the cell; the report so far comes back with the error.
func BakeCell(ctx context.Context, cell Tile, buildings []Building, o BakeOptions) ([]TileResult, CellReport, error) {
	var rep CellReport
	if cell.Level != BakeLevel || !cell.Valid() {
		return nil, rep, fmt.Errorf("worldtiles: bake cell: %s is not a level-%d cell", tileName(cell), BakeLevel)
	}
	if o.MaxTileBytes < 0 {
		return nil, rep, fmt.Errorf("worldtiles: bake cell: tile size limit %d is negative", o.MaxTileBytes)
	}
	limit := o.MaxTileBytes
	if limit == 0 {
		limit = defaultMaxTileBytes
	}
	o.Layout = o.Layout.orSingle()
	if o.Layout != Single && o.Layout != Split {
		return nil, rep, fmt.Errorf("worldtiles: bake cell: layout %q is not %q or %q", o.Layout, Single, Split)
	}
	if o.Credit != nil && o.Copyright != "" {
		return nil, rep, fmt.Errorf("worldtiles: bake cell: both a credit rule and a fixed copyright %q are set", o.Copyright)
	}
	if cell.Polar() {
		rep.SkippedPolar = true
		return nil, rep, nil
	}

	var in []Building
	for _, b := range buildings {
		// TileAt and Contains would put a NaN or infinite centre in row
		// or column 0.
		if !finite(b.Lat) || !finite(b.Lon) {
			rep.DroppedInvalid++
			continue
		}
		if !cell.Contains(b.Lat, b.Lon) {
			continue
		}
		if b.Level < MinMeshLevel || b.Level > LeafLevel {
			return nil, rep, fmt.Errorf("worldtiles: bake cell: building %q: level %d is not a building level (%d to %d)", firstFootprintID(b), b.Level, MinMeshLevel, LeafLevel)
		}
		if int(b.Rule) >= len(rep.ByRule) {
			return nil, rep, fmt.Errorf("worldtiles: bake cell: building %q: unknown height rule %d", firstFootprintID(b), b.Rule)
		}
		if o.Credit != nil {
			src, err := ParseSources(b.Sources)
			if err != nil {
				return nil, rep, fmt.Errorf("worldtiles: bake cell: building %q: %w", buildingName(b), err)
			}
			if src == 0 {
				return nil, rep, fmt.Errorf("worldtiles: bake cell: building %q: the extract row lists no source datasets, so it cannot be credited: fix the extract, or bake with -attribution to write one fixed credit", buildingName(b))
			}
			b.sources = src
			rep.Sources |= src
		}
		in = append(in, b)
		rep.Buildings++
		rep.ByRule[b.Rule]++
	}
	if err := prepareBuildings(ctx, in, o, &rep); err != nil {
		return nil, rep, err
	}

	leafBuildings := o.leafBuildings
	if leafBuildings == 0 {
		leafBuildings = LeafBuildings
	}
	var results []TileResult
	// The buildings not yet in a leaf, in the order they were given, which
	// a tile's splats are written in.
	for level := MinContentLevel; level <= LeafLevel && len(in) > 0; level++ {
		byTile := map[Tile][]Building{}
		for _, b := range in {
			t := TileAt(level, b.Lat, b.Lon)
			byTile[t] = append(byTile[t], b)
		}
		leaves := map[Tile]bool{}
		for _, t := range slices.SortedFunc(maps.Keys(byTile), compareTiles) {
			if err := ctx.Err(); err != nil {
				return nil, rep, err
			}
			leaf := level == LeafLevel || level >= MinMeshLevel && len(byTile[t]) <= leafBuildings
			res, err := bakeTile(t, byTile[t], leaf, o, limit, &rep)
			if err != nil {
				return nil, rep, err
			}
			results = append(results, res)
			leaves[t] = leaf
		}
		in = slices.DeleteFunc(in, func(b Building) bool { return leaves[TileAt(level, b.Lat, b.Lon)] })
	}
	return results, rep, nil
}

// prepareBuildings gives every footprint of the buildings, in place, its
// building's ground, its height resolved by the mesher's rule
// (footprintHeight; HasHeight set), a min height of 0 where it was not a
// finite number, and its own colours, adding to rep. Once every footprint
// has been looked up, those with no sampled colour take the cell's fallback
// roof colour and the wall derived from it, when it has one
// (fallbackRoof). The buildings get new footprint slices; the caller's are
// left alone. The ground is asked of o.Ground once per level-12 area, in
// level, x, y order, and sampled once per building, at its centre, so the
// mesher never samples on its own: the parts of a building on a slope
// share one base, and a part whose own centre lies outside the area the
// sampler covers still gets the building's ground. A building with no
// value there stands on 0 m. The mesh and the splats both read that ground
// from the footprints.
func prepareBuildings(ctx context.Context, in []Building, o BakeOptions, rep *CellReport) error {
	areas := map[Tile][]int{} // indexes into in
	for i, b := range in {
		area := TileAt(MinMeshLevel, b.Lat, b.Lon)
		areas[area] = append(areas[area], i)
	}
	var sampledRoofs []RoofColor    // of the footprints coloured from a row
	var unsampled []*city.Footprint // the others, in the new slices
	for _, area := range slices.SortedFunc(maps.Keys(areas), compareTiles) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var sample GroundFunc
		if o.Ground != nil {
			var err error
			if sample, err = o.Ground(ctx, boundsOf(area)); err != nil {
				return fmt.Errorf("worldtiles: bake cell: ground for %s: %w", tileName(area), err)
			}
		}
		for _, i := range areas[area] {
			b := &in[i]
			var ground float64
			ok := false
			if sample != nil {
				ground, ok = sample(city.Coordinate{Lat: b.Lat, Lon: b.Lon})
			}
			if !ok || !finite(ground) {
				ground = 0
				rep.GroundDefaults++
			}

			footprints := slices.Clone(b.Footprints)
			sampled := false
			for j := range footprints {
				fp := &footprints[j]
				fp.Ground, fp.HasGround = ground, true
				// One height for the mesh, the splats and the colour
				// lookup, by the mesher's rule.
				fp.Height, fp.HasHeight = footprintHeight(*fp), true
				if !finite(fp.MinHeight) {
					fp.MinHeight = 0
				}
				var s bool
				fp.Roof, fp.Wall, s = o.Roofs.Colors(overtureID(fp.ID), b.ID, fp.Height)
				if s {
					sampledRoofs = append(sampledRoofs, RoofColor{fp.Roof.R, fp.Roof.G, fp.Roof.B})
				} else {
					unsampled = append(unsampled, fp)
				}
				sampled = sampled || s
			}
			b.Footprints = footprints
			if sampled {
				rep.RoofSampled++
			}
		}
	}
	if c, ok := fallbackRoof(sampledRoofs); ok {
		rep.FallbackRoof, rep.HasFallbackRoof = [3]uint8{c.R, c.G, c.B}, true
		roof, wall := c.colors()
		for _, fp := range unsampled {
			fp.Roof, fp.Wall = roof, wall
		}
	}
	return nil
}

// bakeTile encodes one tile: a mesh of the buildings whose level is at most
// the tile's, or of all of them in a leaf, and splats for the others, in
// one glb or two by o.Layout, adding to rep. The buildings are
// prepareBuildings'. A tile with nothing the mesher could build and no
// splats has no glb.
func bakeTile(t Tile, buildings []Building, leaf bool, o BakeOptions, limit int, rep *CellReport) (TileResult, error) {
	var footprints []city.Footprint
	var owners []uint32 // each footprint's building, an index in drawn
	var drawn, rest []Building
	for _, b := range buildings {
		if leaf || b.Level <= t.Level {
			for range b.Footprints {
				owners = append(owners, uint32(len(drawn)))
			}
			drawn = append(drawn, b)
			footprints = append(footprints, b.Footprints...)
		} else {
			rest = append(rest, b)
		}
	}
	lat, lon := t.Center()
	origin := city.Geodetic{Lat: lat, Lon: lon}
	res := TileResult{Tile: t, Buildings: len(buildings), Meshed: len(drawn), Leaf: leaf}

	// Every glb of the tile carries one credit: the fixed copyright, or the
	// sources of every building centred in the tile, meshed or splatted.
	copyright := o.Copyright
	if o.Credit != nil {
		var src Sources
		for _, b := range buildings {
			src |= b.sources
		}
		copyright = o.Credit.Credit(src)
	}

	var m city.Mesh
	var features *bake.Features
	if len(footprints) > 0 {
		d, err := city.BuildDistrict(footprints, city.DistrictOptions{
			Origin:        origin,
			Geoid:         func(c city.Coordinate) float64 { return geoid.Height(c.Lat, c.Lon) },
			DefaultHeight: DefaultHeight,
			CellSize:      districtCellSize,
		})
		if err != nil {
			return TileResult{}, fmt.Errorf("worldtiles: bake cell: tile %s: %w", tileName(t), err)
		}
		// Every footprint is meshed once in its building's leaf.
		if leaf {
			rep.Footprints += len(footprints)
			rep.DroppedInvalid += d.Report.DroppedInvalid
		}
		var vertex []uint32 // each vertex's building, an index in drawn
		for _, c := range d.Cells {
			at := uint32(len(m.Vertices))
			m.Vertices = append(m.Vertices, c.Mesh.Vertices...)
			for _, fp := range c.Footprint {
				vertex = append(vertex, owners[fp])
			}
			for _, i := range c.Mesh.Indices {
				m.Indices = append(m.Indices, at+i)
			}
		}
		if len(m.Indices) == 0 {
			m = city.Mesh{}
		} else {
			features = meshFeatures(drawn, vertex)
		}
	}

	var splats []bake.Splat
	var squares []Square
	if len(rest) > 0 {
		f := SplatFrame{
			Origin: origin,
			Geoid:  geoid.Height,
			Colors: func(fp city.Footprint) (roof, wall color.RGBA) { return fp.Roof, fp.Wall },
		}
		if size := MergeSize(t.Level); size > 0 {
			splats, squares = MergedSquares(rest, f, size)
		} else {
			for _, b := range rest {
				splats = append(splats, BuildingSplats(b, f)...)
			}
		}
	}
	res.Splats = len(splats)
	if len(splats) > 0 && t.Level == BakeLevel {
		res.Squares = squares
	}

	hasMesh := len(m.Indices) > 0
	if o.Layout == Split {
		if hasMesh {
			glb, err := bake.EncodeQuantizedTileFeatures(m, features, origin, o.Generator, copyright)
			if res.MeshGLB, err = checkTile(Meshes, t, glb, err, limit); err != nil {
				return TileResult{}, fmt.Errorf("worldtiles: bake cell: %w", err)
			}
		}
		if len(splats) > 0 {
			glb, err := bake.EncodeSplatTile(splats, origin, o.Generator, copyright)
			if res.SplatGLB, err = checkTile(Splats, t, glb, err, limit); err != nil {
				return TileResult{}, fmt.Errorf("worldtiles: bake cell: %w", err)
			}
		}
	} else if hasMesh || len(splats) > 0 {
		glb, err := bake.EncodeTileFeatures(m, features, splats, origin, o.Generator, copyright)
		if res.GLB, err = checkTile(Tiles, t, glb, err, limit); err != nil {
			return TileResult{}, fmt.Errorf("worldtiles: bake cell: %w", err)
		}
	}

	rep.Splats += res.Splats
	rep.LargestTileBytes = max(rep.LargestTileBytes, len(res.GLB), len(res.MeshGLB), len(res.SplatGLB))
	return res, nil
}

// checkTile is glb, tile t's content in a tileset, as its encoder returned
// it with err. An encoding error, or a glb over limit bytes, is an error
// naming the tile and the tileset.
func checkTile(kind Kind, t Tile, glb []byte, err error, limit int) ([]byte, error) {
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", kind.noun(), tileName(t), err)
	}
	if len(glb) > limit {
		return nil, fmt.Errorf("%s %s is %d bytes, over the %d byte limit", kind.noun(), tileName(t), len(glb), limit)
	}
	return glb, nil
}

// overtureID is a footprint's Overture id: its ID without the "#<n>" that
// marks one piece of a multipolygon.
func overtureID(footprintID string) string {
	i := strings.LastIndexByte(footprintID, '#')
	if i < 0 || i == len(footprintID)-1 || strings.Trim(footprintID[i+1:], "0123456789") != "" {
		return footprintID
	}
	return footprintID[:i]
}

// footprintHeight is the height the mesher gives a footprint.
func footprintHeight(fp city.Footprint) float64 {
	if !fp.HasHeight || !(fp.Height > 0) || math.IsInf(fp.Height, 0) {
		return DefaultHeight
	}
	return fp.Height
}

// tileName is "<level>/<x>/<y>".
func tileName(t Tile) string { return fmt.Sprintf("%d/%d/%d", t.Level, t.X, t.Y) }

// compareTiles orders tiles by level, then x, then y.
func compareTiles(a, b Tile) int {
	return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.X, b.X), cmp.Compare(a.Y, b.Y))
}

func boundsOf(t Tile) city.Bounds {
	return city.Bounds{South: t.South(), West: t.West(), North: t.North(), East: t.East()}
}

// buildingName names b in an error: its id, or its first footprint's.
func buildingName(b Building) string {
	if b.ID != "" {
		return b.ID
	}
	return firstFootprintID(b)
}

func firstFootprintID(b Building) string {
	if len(b.Footprints) == 0 {
		return ""
	}
	return b.Footprints[0].ID
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
