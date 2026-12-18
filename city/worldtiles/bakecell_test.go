package worldtiles

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
	"nimbleterminal.dev/ntmaps/geoid"
)

// fixtureBuildings returns the Task 4 fixture's buildings in Assemble's
// order (a, b, c, d) and the bake cell that holds all of them. d is a
// level-13 building; a, b and c are level 15. All four lie within 60 m of
// each other and share one tile at every level from 8 to 15.
func fixtureBuildings(t *testing.T) ([]Building, Tile) {
	t.Helper()
	features, _ := readFixture(t)
	buildings, _ := Assemble(features)
	if len(buildings) != 4 {
		t.Fatalf("%d buildings, want 4", len(buildings))
	}
	cell := TileAt(BakeLevel, buildings[0].Lat, buildings[0].Lon)
	for _, b := range buildings {
		if !cell.Contains(b.Lat, b.Lon) {
			t.Fatalf("building %s is not in cell %v", b.Footprints[0].ID, cell)
		}
	}
	return buildings, cell
}

// boxBuilding is a 10 m tall building with one square footprint about 10 m
// on a side, its south-west corner at lat, lon.
func boxBuilding(id string, lat, lon float64, level int) Building {
	const side = 0.0001
	return Building{
		ID:  id,
		Lat: lat + side/2, Lon: lon + side/2, Level: level,
		Footprints: []city.Footprint{{ID: id, Outer: square(lat, lon, side), Height: 10, HasHeight: true}},
	}
}

// twoPartBuilding is a 10 m tall building centred at lat, lon made of two
// parts about 17 m wide, one west and one east of the centre with a gap of
// about 17 m between them; the parts' centres are 0.0002° from the
// building's.
func twoPartBuilding(lat, lon float64) Building {
	const side = 0.0002
	return Building{
		Lat: lat, Lon: lon, Level: LeafLevel,
		Footprints: []city.Footprint{
			{ID: "w", Outer: square(lat-side/2, lon-0.0003, side), Height: 10, HasHeight: true},
			{ID: "e", Outer: square(lat-side/2, lon+0.0001, side), Height: 10, HasHeight: true},
		},
	}
}

// partBases returns the lowest vertex west of lon and the lowest east of it.
func partBases(t *testing.T, g glbTile, lon float64) (west, east city.Geodetic) {
	t.Helper()
	west, east = city.Geodetic{Height: math.Inf(1)}, city.Geodetic{Height: math.Inf(1)}
	for _, v := range g.vertices {
		if v.Lon < lon && v.Height < west.Height {
			west = v
		}
		if v.Lon > lon && v.Height < east.Height {
			east = v
		}
	}
	if math.IsInf(west.Height, 0) || math.IsInf(east.Height, 0) {
		t.Fatalf("vertices on one side only: west %+v, east %+v", west, east)
	}
	return west, east
}

// mustBake bakes a cell. The fixtures are a handful of buildings, which the
// leaf rule would stop at level 12: unless o.leafBuildings is set, only
// the tiles at LeafLevel are leaves, as in a tile with more than
// LeafBuildings buildings, so that every level has its content to check.
// The leaf rule's own tests (TestBakeCellLeaf…) set it, or call BakeCell.
func mustBake(t *testing.T, cell Tile, buildings []Building, o BakeOptions) ([]TileResult, CellReport) {
	t.Helper()
	if o.leafBuildings == 0 {
		o.leafBuildings = -1
	}
	res, rep, err := BakeCell(context.Background(), cell, buildings, o)
	if err != nil {
		t.Fatal(err)
	}
	return res, rep
}

func tileNames(res []TileResult) []string {
	var names []string
	for _, r := range res {
		names = append(names, tileName(r.Tile))
	}
	return names
}

// cellTiles names every tile, levels 8 to 15, that holds a building's
// centre, in level, x, y order.
func cellTiles(bs []Building) []string {
	seen := map[Tile]bool{}
	for _, b := range bs {
		for level := MinContentLevel; level <= LeafLevel; level++ {
			seen[TileAt(level, b.Lat, b.Lon)] = true
		}
	}
	var names []string
	for _, t := range slices.SortedFunc(maps.Keys(seen), compareTiles) {
		names = append(names, tileName(t))
	}
	return names
}

// origin is where a tile's frame sits: its centre, ellipsoid height 0.
func origin(t Tile) city.Geodetic {
	lat, lon := t.Center()
	return city.Geodetic{Lat: lat, Lon: lon}
}

// resultAt returns the result for tile.
func resultAt(t *testing.T, res []TileResult, tile Tile) TileResult {
	t.Helper()
	for _, r := range res {
		if r.Tile == tile {
			return r
		}
	}
	t.Fatalf("no tile %s in %v", tileName(tile), tileNames(res))
	return TileResult{}
}

// glbTile is what the tests read back from a baked tile's glbs: their
// asset strings and extensions, where their nodes put the local frame's
// origin, every mesh vertex where a 3D Tiles runtime places it with its
// COLOR_0, and the splats: how many, the bounds of their positions in the
// tile's glTF frame, in metres, and the SPZ payload.
type glbTile struct {
	generator, copyright string
	origin               city.Geodetic
	meshUsed, meshNeeds  []string // the mesh glb's extensionsUsed and extensionsRequired
	splatUsed, splatNeed []string // the splat glb's
	vertices             []city.Geodetic
	colors               [][4]byte
	splats               int
	splatMin, splatMax   [3]float64
	spz                  []byte
}

// glbDoc is the glTF JSON of a tile's glb, as far as the tests read it.
type glbDoc struct {
	Asset              struct{ Generator, Copyright string }
	ExtensionsUsed     []string
	ExtensionsRequired []string
	Scene              int
	Scenes             []struct{ Nodes []int }
	Nodes              []struct {
		Name                       string
		Children                   []int
		Mesh                       *int
		Matrix, Translation, Scale []float64
	}
	Meshes []struct {
		Primitives []struct {
			Attributes map[string]int
			Mode       *int
			Extensions struct {
				Gaussian *struct {
					Extensions struct {
						SPZ struct{ BufferView int } `json:"KHR_gaussian_splatting_compression_spz_2"`
					}
				} `json:"KHR_gaussian_splatting"`
			}
		}
	}
	BufferViews []struct{ ByteOffset, ByteLength, ByteStride int }
	Accessors   []struct {
		BufferView                       *int
		ByteOffset, ComponentType, Count int
		Min, Max                         []float64
	}
}

// parseGLB splits a glb into its JSON and its BIN chunk, checking that
// every buffer view lies inside the BIN chunk.
func parseGLB(t *testing.T, glb []byte) (glbDoc, []byte) {
	t.Helper()
	if len(glb) < 28 || string(glb[:4]) != "glTF" || int(binary.LittleEndian.Uint32(glb[8:])) != len(glb) {
		t.Fatal("not a glb")
	}
	binAt := 20 + int(binary.LittleEndian.Uint32(glb[12:]))
	if string(glb[16:20]) != "JSON" || binAt+8 > len(glb) || string(glb[binAt+4:binAt+8]) != "BIN\x00" {
		t.Fatal("glb chunks are not JSON then BIN")
	}
	var doc glbDoc
	if err := json.Unmarshal(glb[20:binAt], &doc); err != nil {
		t.Fatal(err)
	}
	bin := glb[binAt+8:]
	for i, v := range doc.BufferViews {
		if v.ByteOffset < 0 || v.ByteLength <= 0 || v.ByteOffset+v.ByteLength > len(bin) {
			t.Fatalf("buffer view %d %+v is outside the %d byte BIN chunk", i, v, len(bin))
		}
	}
	return doc, bin
}

// placeGLB puts a point of a glb's node, whose matrix is m (column-major),
// where a 3D Tiles runtime does: it applies the matrix, turns glTF's Y up
// into 3D Tiles' Z up, (x, y, z) to (x, -z, y), and converts the ECEF
// result to geodetic.
func placeGLB(t *testing.T, m []float64, p [3]float64) city.Geodetic {
	t.Helper()
	var w [3]float64
	for r := range w {
		w[r] = m[r]*p[0] + m[4+r]*p[1] + m[8+r]*p[2] + m[12+r]
	}
	g, ok := city.ECEFToGeodetic(city.Vec3{X: w[0], Y: -w[2], Z: w[1]})
	if !ok {
		t.Fatalf("point at %v", w)
	}
	return g
}

// readTile decodes a tile's glbs, either of which it may lack.
//
// The mesh glb is a root node with a matrix over the one node "tile": each
// position is dequantized with that node's scale and translation and placed
// by the root's matrix. It has no splat primitive.
//
// The splat glb is one node, "splats", the scene's first, with a matrix and
// no other transform: one POINTS primitive whose accessors have no buffer
// view and whose SPZ payload is the buffer view its extension names. Its
// matrix is the tile's root matrix times the uniform scale the payload was
// divided by, so the POSITION bounds times that scale are metres. It has no
// mesh node.
func readTile(t *testing.T, r TileResult) glbTile {
	t.Helper()
	var out glbTile
	asset := func(doc glbDoc, origin city.Geodetic) {
		if out.generator != "" && (out.generator != doc.Asset.Generator || out.copyright != doc.Asset.Copyright) {
			t.Fatalf("tile %s: its two glbs' assets differ", tileName(r.Tile))
		}
		if out.generator != "" && (math.Abs(out.origin.Lat-origin.Lat) > 1e-9 || math.Abs(out.origin.Lon-origin.Lon) > 1e-9 || math.Abs(out.origin.Height-origin.Height) > 1e-4) {
			t.Fatalf("tile %s: its two glbs' frames differ: %+v and %+v", tileName(r.Tile), out.origin, origin)
		}
		out.generator, out.copyright, out.origin = doc.Asset.Generator, doc.Asset.Copyright, origin
	}
	if r.MeshGLB != nil {
		doc, bin := parseGLB(t, r.MeshGLB)
		root := doc.Nodes[doc.Scenes[doc.Scene].Nodes[0]]
		if len(root.Matrix) != 16 || len(root.Children) != 1 || len(doc.Nodes) != 2 || len(doc.Meshes) != 1 || bytes.Contains(r.MeshGLB, []byte("gaussian")) {
			t.Fatalf("tile %s: mesh glb root %+v of %d nodes and %d meshes; want one mesh node under it and no splats", tileName(r.Tile), root, len(doc.Nodes), len(doc.Meshes))
		}
		out.meshUsed, out.meshNeeds = doc.ExtensionsUsed, doc.ExtensionsRequired
		asset(doc, placeGLB(t, root.Matrix, [3]float64{}))
		node := doc.Nodes[root.Children[0]]
		if node.Name != "tile" || node.Mesh == nil {
			t.Fatalf("node %+v under the root", node)
		}
		prim := doc.Meshes[*node.Mesh].Primitives[0]
		pos := doc.Accessors[prim.Attributes["POSITION"]]
		if len(node.Scale) != 3 || len(node.Translation) != 3 || pos.BufferView == nil || pos.Count == 0 {
			t.Fatalf("mesh node %+v, POSITION %+v", node, pos)
		}
		if pos.ComponentType != 5122 {
			t.Fatalf("POSITION componentType %d, want 5122 (int16)", pos.ComponentType)
		}
		col := doc.Accessors[prim.Attributes["COLOR_0"]]
		view := doc.BufferViews[*pos.BufferView]
		for i := range pos.Count {
			at := view.ByteOffset + pos.ByteOffset + i*view.ByteStride
			var p [3]float64
			for k := range p {
				q := int16(binary.LittleEndian.Uint16(bin[at+2*k:]))
				p[k] = float64(q)*node.Scale[k] + node.Translation[k]
			}
			out.vertices = append(out.vertices, placeGLB(t, root.Matrix, p))
			at = view.ByteOffset + col.ByteOffset + i*view.ByteStride
			out.colors = append(out.colors, [4]byte(bin[at:at+4]))
		}
	}
	if r.SplatGLB != nil {
		doc, bin := parseGLB(t, r.SplatGLB)
		if doc.Scene != 0 || len(doc.Scenes) != 1 || !slices.Equal(doc.Scenes[0].Nodes, []int{0}) || len(doc.Nodes) != 1 || len(doc.Meshes) != 1 {
			t.Fatalf("tile %s: splat glb has %d nodes and %d meshes in scenes %+v; want one node, the scene's first", tileName(r.Tile), len(doc.Nodes), len(doc.Meshes), doc.Scenes)
		}
		node := doc.Nodes[0]
		if node.Name != "splats" || node.Mesh == nil || len(node.Matrix) != 16 || node.Translation != nil || node.Scale != nil || node.Children != nil {
			t.Fatalf("tile %s: splat node %+v; want a matrix, a mesh and nothing else", tileName(r.Tile), node)
		}
		out.splatUsed, out.splatNeed = doc.ExtensionsUsed, doc.ExtensionsRequired
		asset(doc, placeGLB(t, node.Matrix, [3]float64{}))
		prim := doc.Meshes[*node.Mesh].Primitives[0]
		pos := doc.Accessors[prim.Attributes["POSITION"]]
		if prim.Mode == nil || *prim.Mode != 0 || prim.Extensions.Gaussian == nil || len(prim.Attributes) != 7 ||
			pos.BufferView != nil || pos.Count == 0 || len(pos.Min) != 3 || len(pos.Max) != 3 {
			t.Fatalf("splat primitive %+v, POSITION %+v", prim, pos)
		}
		for name, i := range prim.Attributes {
			if a := doc.Accessors[i]; a.BufferView != nil || a.Count != pos.Count {
				t.Fatalf("tile %s: splat attribute %s %+v; want %d values and no buffer view", tileName(r.Tile), name, a, pos.Count)
			}
		}
		// The root matrix does not scale, so the length of the node's first
		// column is the scale the payload was divided by.
		scale := math.Round(math.Sqrt(node.Matrix[0]*node.Matrix[0] + node.Matrix[1]*node.Matrix[1] + node.Matrix[2]*node.Matrix[2]))
		out.splats = pos.Count
		for k := range 3 {
			out.splatMin[k], out.splatMax[k] = pos.Min[k]*scale, pos.Max[k]*scale
		}
		v := doc.BufferViews[prim.Extensions.Gaussian.Extensions.SPZ.BufferView]
		out.spz = bin[v.ByteOffset : v.ByteOffset+v.ByteLength]
	}
	return out
}

// spzArrays unzips an SPZ payload and returns each splat's colour bytes
// (the constant harmonic) and the bytes of its first degree-1 harmonic (the
// vertical one).
func spzArrays(t *testing.T, payload []byte) (colors, vertical [][3]byte) {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	// Per splat: position 9, alpha 1, colour 3, scale 3, rotation 3 and
	// harmonics 9 bytes.
	n := int(binary.LittleEndian.Uint32(raw[8:]))
	if len(raw) != 16+28*n {
		t.Fatalf("SPZ of %d splats is %d bytes", n, len(raw))
	}
	for i := range n {
		at := 16 + 10*n + 3*i
		colors = append(colors, [3]byte(raw[at:at+3]))
		at = 16 + 19*n + 9*i
		vertical = append(vertical, [3]byte(raw[at:at+3]))
	}
	return colors, vertical
}

// splatColorBytes is what an SPZ payload holds for a splat in these colours.
func splatColorBytes(t *testing.T, roof, wall color.RGBA) (colors, vertical [3]byte) {
	t.Helper()
	payload, err := bake.EncodeSPZ([]bake.Splat{{Sigma: [3]float64{1, 1, 1}, Opacity: 1, SH: AuthorSH(roof, wall)}})
	if err != nil {
		t.Fatal(err)
	}
	c, v := spzArrays(t, payload)
	return c[0], v[0]
}

// linear is a colour as a baked mesh's COLOR_0 holds it: sRGB to linear,
// opaque.
func linear(c color.RGBA) [4]byte {
	f := func(u uint8) byte {
		v := float64(u) / 255
		if v <= 0.04045 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		return byte(math.Round(v * 255))
	}
	return [4]byte{f(c.R), f(c.G), f(c.B), 255}
}

func TestBakeCellPlacesByLevel(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	d := buildings[3]
	res, rep := mustBake(t, cell, buildings, BakeOptions{Layout: Split, Generator: "ntmaps test", Copyright: "© test"})

	// One tile at each level, 8 to 15, holding all four buildings; levels
	// sort first.
	if len(res) != 8 {
		t.Fatalf("tiles %v, want one at each level 8 to 15", tileNames(res))
	}
	splats, largest := 0, 0
	for i, r := range res {
		level := MinContentLevel + i
		if r.Tile != TileAt(level, d.Lat, d.Lon) {
			t.Fatalf("tile %d is %s, want level %d's", i, tileName(r.Tile), level)
		}
		for _, b := range buildings {
			if TileAt(level, b.Lat, b.Lon) != r.Tile {
				t.Fatalf("building %s is not in tile %s", b.ID, tileName(r.Tile))
			}
		}
		if r.Buildings != 4 || len(r.MeshGLB)+len(r.SplatGLB) == 0 || r.Leaf != (level == LeafLevel) {
			t.Fatalf("tile %s: %d buildings, %d and %d bytes of glb, leaf %v", tileName(r.Tile), r.Buildings, len(r.MeshGLB), len(r.SplatGLB), r.Leaf)
		}
		if mt := r.ManifestTile(); mt != (ManifestTile{Level: r.Tile.Level, X: r.Tile.X, Y: r.Tile.Y, Buildings: 4, MeshBytes: len(r.MeshGLB), SplatBytes: len(r.SplatGLB), Splats: r.Splats, Leaf: r.Leaf}) {
			t.Fatalf("tile %s: manifest entry %+v", tileName(r.Tile), mt)
		}
		// d (60 m) is a mesh from level 13; a, b and c only at 15.
		meshed := 0
		switch {
		case level == LeafLevel:
			meshed = 4
		case level >= 13:
			meshed = 1
		}
		if r.Meshed != meshed || (r.Splats > 0) != (meshed < 4) || (r.MeshGLB != nil) != (meshed > 0) || (r.SplatGLB != nil) != (r.Splats > 0) {
			t.Errorf("tile %s: %d meshed, %d splats, glbs of %d and %d bytes; want %d meshed and splats for the rest, a glb for each kind it has",
				tileName(r.Tile), r.Meshed, r.Splats, len(r.MeshGLB), len(r.SplatGLB), meshed)
		}
		splats += r.Splats
		largest = max(largest, len(r.MeshGLB), len(r.SplatGLB))
	}

	if rep.Buildings != 4 || rep.ByRule[0]+rep.ByRule[1]+rep.ByRule[2] != 4 {
		t.Fatalf("report %+v: want 4 buildings, ByRule summing to 4", rep)
	}
	// a and d recorded, b from floors, c default.
	if rep.ByRule != [3]int{HeightRecorded: 2, HeightFloors: 1, HeightDefault: 1} {
		t.Fatalf("ByRule %v", rep.ByRule)
	}
	// a, b, c, d-p1, d-p2, counted once though d is meshed at three
	// levels; with no Ground each of the 4 buildings stands on 0 m.
	if rep.Footprints != 5 || rep.DroppedInvalid != 0 || rep.GroundDefaults != 4 || rep.SkippedPolar || rep.RoofSampled != 0 {
		t.Fatalf("report %+v", rep)
	}
	if rep.Splats != splats || rep.LargestTileBytes != largest {
		t.Fatalf("report: %d splats, largest tile %d bytes; want %d and %d", rep.Splats, rep.LargestTileBytes, splats, largest)
	}

	for _, r := range res {
		g := readTile(t, r)
		if g.generator != "ntmaps test" || g.copyright != "© test" {
			t.Errorf("tile %v: generator %q, copyright %q", r.Tile, g.generator, g.copyright)
		}
		// The local frame sits at the tile's centre, ellipsoid height 0.
		lat, lon := r.Tile.Center()
		if math.Abs(g.origin.Lat-lat) > 1e-9 || math.Abs(g.origin.Lon-lon) > 1e-9 || math.Abs(g.origin.Height) > 1e-4 {
			t.Errorf("tile %v: origin %+v, want %v, %v, 0", r.Tile, g.origin, lat, lon)
		}
	}

	// Every meshed footprint is in its tile's mesh: a box standing on the
	// ground is 20 vertices (4 roof, 16 wall), and the raised part d-p2
	// adds a 4-vertex underside.
	for _, r := range res[5:] {
		want := 20 + 24
		if r.Tile.Level == LeafLevel {
			want += 3 * 20
		}
		if g := readTile(t, r); len(g.vertices) != want {
			t.Fatalf("tile %s: %d vertices, want %d", tileName(r.Tile), len(g.vertices), want)
		}
	}
	// d's top is d-p2's 60 m roof on ground 0 (mean sea level).
	top := city.Geodetic{Height: math.Inf(-1)}
	for _, v := range readTile(t, res[5]).vertices {
		if v.Height > top.Height {
			top = v
		}
	}
	if want := 60 + geoid.Height(top.Lat, top.Lon); math.Abs(top.Height-want) > 0.1 {
		t.Fatalf("d's top at %.3f m above the ellipsoid, want %.3f", top.Height, want)
	}
}

// Each level replaces the one above it, in both tilesets: a tile's mesh glb
// holds the buildings big enough for its level and its splat glb splats
// for the rest, so every building is drawn once at every level, and no glb
// holds both kinds.
func TestBakeCellReplacement(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	for i, want := range []int{15, 15, 15, 13} {
		if buildings[i].Level != want {
			t.Fatalf("building %s is level %d, want %d", buildings[i].ID, buildings[i].Level, want)
		}
	}
	small, d := buildings[:3], buildings[3]
	res, _ := mustBake(t, cell, buildings, BakeOptions{Layout: Split})
	if got, want := tileNames(res), cellTiles(buildings); !slices.Equal(got, want) {
		t.Fatalf("tiles %v, want %v", got, want)
	}
	for _, r := range res {
		level := r.Tile.Level
		g := readTile(t, r)
		frame := SplatFrame{Origin: origin(r.Tile)}
		var meshed, vertices, splats int
		switch {
		case level < MinMeshLevel:
			// Every building merged into the squares of the level.
			splats = len(MergedSplats(buildings, frame, MergeSize(level)))
		case level < d.Level:
			for _, b := range buildings {
				splats += len(BuildingSplats(b, frame))
			}
		case level < LeafLevel:
			// d is a mesh, a, b and c one splat each.
			meshed, vertices = 1, 44
			for _, b := range small {
				splats += len(BuildingSplats(b, frame))
			}
		default:
			meshed, vertices = 4, 44+3*20
		}
		if level >= d.Level && level < LeafLevel && splats != 3 {
			t.Fatalf("level %d: a, b and c make %d splats, want 3", level, splats)
		}
		if r.Meshed != meshed || r.Splats != splats || splats == 0 && level < LeafLevel {
			t.Errorf("level %d: %d meshed and %d splats, want %d and %d", level, r.Meshed, r.Splats, meshed, splats)
		}
		if len(g.vertices) != vertices || g.splats != splats {
			t.Errorf("level %d: glb has %d vertices and %d splats, want %d and %d", level, len(g.vertices), g.splats, vertices, splats)
		}
		// Each glb requires the extensions of its own kind and names no
		// other: a mesh glb quantization, a splat glb the two splat ones.
		if (r.MeshGLB != nil) != (meshed > 0) || (r.SplatGLB != nil) != (splats > 0) {
			t.Errorf("level %d: a mesh glb of %d bytes for %d meshed, a splat glb of %d bytes for %d splats", level, len(r.MeshGLB), meshed, len(r.SplatGLB), splats)
		}
		quantization := []string{"KHR_mesh_quantization"}
		meshUses := append(slices.Clone(quantization), "EXT_mesh_features", "EXT_structural_metadata")
		gaussian := []string{"KHR_gaussian_splatting", "KHR_gaussian_splatting_compression_spz_2"}
		if r.MeshGLB != nil && (!slices.Equal(g.meshUsed, meshUses) || !slices.Equal(g.meshNeeds, quantization)) {
			t.Errorf("level %d: mesh glb extensions used %v, required %v", level, g.meshUsed, g.meshNeeds)
		}
		if r.SplatGLB != nil && (!slices.Equal(g.splatUsed, gaussian) || !slices.Equal(g.splatNeed, gaussian)) {
			t.Errorf("level %d: splat glb extensions used %v, required %v", level, g.splatUsed, g.splatNeed)
		}
		// Every splat carries degree-1 harmonics: byte 12 of the SPZ header.
		if r.SplatGLB != nil {
			zr, err := gzip.NewReader(bytes.NewReader(g.spz))
			if err != nil {
				t.Fatal(err)
			}
			if raw, err := io.ReadAll(zr); err != nil || raw[12] != 1 {
				t.Errorf("level %d: the splats' harmonics are of degree %d, want 1 (%v)", level, raw[12], err)
			}
		}
	}
}

// All of a tile's buildings go in one mesh, even when they lie on both
// sides of the tile's centre.
func TestBakeCellOneMeshPerTile(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	tile := TileAt(LeafLevel, buildings[0].Lat, buildings[0].Lon)
	lat, lon := tile.Center()
	sw := boxBuilding("sw", lat-0.001, lon-0.001, LeafLevel)
	ne := boxBuilding("ne", lat+0.0005, lon+0.0005, LeafLevel)
	res, rep := mustBake(t, cell, []Building{sw, ne}, BakeOptions{Layout: Split})
	leaf := resultAt(t, res, tile)
	if len(res) != 8 || leaf.Buildings != 2 || leaf.Meshed != 2 || rep.Footprints != 2 {
		t.Fatalf("tiles %v, leaf %+v, report %+v", tileNames(res), leaf, rep)
	}
	g := readTile(t, leaf)
	if len(g.vertices) != 40 {
		t.Fatalf("%d vertices, want 40", len(g.vertices))
	}
	west, east := 0, 0
	for _, v := range g.vertices {
		if v.Lon < lon {
			west++
		} else {
			east++
		}
	}
	if west != 20 || east != 20 {
		t.Fatalf("%d vertices west of the centre and %d east, want 20 each", west, east)
	}
}

// splatHeight checks that a tile's splats all lie at the height up in it
// that a point at lat, lon and the given ellipsoidal height has.
func splatHeight(t *testing.T, r TileResult, lat, lon, height float64) {
	t.Helper()
	g := readTile(t, r)
	up := city.ENU{Origin: origin(r.Tile)}.Project(city.Geodetic{Lat: lat, Lon: lon, Height: height}).Z
	if g.splats == 0 || math.Abs(g.splatMin[1]-up) > 0.05 || math.Abs(g.splatMax[1]-up) > 0.05 {
		t.Errorf("tile %s: %d splats from %.3f to %.3f m up, want all at %.3f", tileName(r.Tile), g.splats, g.splatMin[1], g.splatMax[1], up)
	}
}

func TestBakeCellGround(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	a := buildings[0]
	area := TileAt(MinMeshLevel, a.Lat, a.Lon)
	for _, c := range []struct {
		name     string
		sample   GroundFunc
		ground   float64 // metres above mean sea level the building should stand on
		defaults int
	}{
		{"50 m", func(city.Coordinate) (float64, bool) { return 50, true }, 50, 0},
		{"no value", func(city.Coordinate) (float64, bool) { return 50, false }, 0, 1},
		{"not a number", func(city.Coordinate) (float64, bool) { return math.NaN(), true }, 0, 1},
		{"nil sampler", nil, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked []city.Bounds
			o := BakeOptions{Layout: Split, Ground: func(_ context.Context, b city.Bounds) (GroundFunc, error) {
				asked = append(asked, b)
				return c.sample, nil
			}}
			res, rep := mustBake(t, cell, []Building{a}, o)
			if len(res) != 8 {
				t.Fatalf("tiles %v", tileNames(res))
			}
			if len(asked) != 1 || asked[0] != boundsOf(area) {
				t.Fatalf("Ground asked for %v, want once for %v", asked, boundsOf(area))
			}
			// The mesh, at the leaf, stands on the ground plus the geoid.
			low := city.Geodetic{Height: math.Inf(1)}
			for _, v := range readTile(t, res[7]).vertices {
				if v.Height < low.Height {
					low = v
				}
			}
			if want := c.ground + geoid.Height(low.Lat, low.Lon); math.Abs(low.Height-want) > 0.1 {
				t.Fatalf("lowest vertex %.3f m above the ellipsoid, want %.3f", low.Height, want)
			}
			// So do the splats at every coarser level: the middle of a's
			// 12 m block, alone in its square at level 8 and its own splat
			// at level 14.
			mid := c.ground + geoid.Height(a.Lat, a.Lon) + 6
			for _, r := range res[:7] {
				splatHeight(t, r, a.Lat, a.Lon, mid)
			}
			if rep.GroundDefaults != c.defaults {
				t.Fatalf("GroundDefaults %d, want %d", rep.GroundDefaults, c.defaults)
			}
		})
	}

	t.Run("once per building, at its centre", func(t *testing.T) {
		// Ground rising 4 m every 0.0002° east: the two parts' centres are
		// 4 m below and above the building's.
		tile := TileAt(LeafLevel, a.Lat, a.Lon)
		lat, lon := tile.Center()
		b := twoPartBuilding(lat, lon)
		var asked []city.Coordinate
		sample := func(c city.Coordinate) (float64, bool) {
			asked = append(asked, c)
			return 100 + (c.Lon-lon)*2e4, true
		}
		res, rep := mustBake(t, cell, []Building{b}, BakeOptions{Layout: Split, Ground: func(context.Context, city.Bounds) (GroundFunc, error) { return sample, nil }})
		if len(res) != 8 || rep.Footprints != 2 || rep.GroundDefaults != 0 {
			t.Fatalf("tiles %v, report %+v", tileNames(res), rep)
		}
		if want := []city.Coordinate{{Lat: lat, Lon: lon}}; !reflect.DeepEqual(asked, want) {
			t.Fatalf("ground asked at %v, want only at the building's centre %v", asked, want)
		}
		west, east := partBases(t, readTile(t, resultAt(t, res, tile)), lon)
		for side, low := range map[string]city.Geodetic{"west": west, "east": east} {
			if want := 100 + geoid.Height(low.Lat, low.Lon); math.Abs(low.Height-want) > 0.1 {
				t.Errorf("%s part's base %.3f m above the ellipsoid, want %.3f: the ground at the building's centre", side, low.Height, want)
			}
		}
		// Both parts' splats at level 14 are the middle of their 10 m
		// blocks on that same ground.
		splatHeight(t, resultAt(t, res, TileAt(14, lat, lon)), lat, lon, 100+geoid.Height(lat, lon)+5)
	})

	t.Run("no value at the building's centre", func(t *testing.T) {
		// The ground has a value under both parts, but not at the centre
		// between them: the whole building stands on 0 m, counted once.
		tile := TileAt(LeafLevel, a.Lat, a.Lon)
		lat, lon := tile.Center()
		b := twoPartBuilding(lat, lon)
		sample := func(c city.Coordinate) (float64, bool) { return 50, math.Abs(c.Lon-lon) > 0.0001 }
		res, rep := mustBake(t, cell, []Building{b}, BakeOptions{Layout: Split, Ground: func(context.Context, city.Bounds) (GroundFunc, error) { return sample, nil }})
		if len(res) != 8 || rep.Footprints != 2 || rep.GroundDefaults != 1 {
			t.Fatalf("tiles %v, report %+v; want 1 ground default for the one building", tileNames(res), rep)
		}
		west, east := partBases(t, readTile(t, resultAt(t, res, tile)), lon)
		for side, low := range map[string]city.Geodetic{"west": west, "east": east} {
			if want := geoid.Height(low.Lat, low.Lon); math.Abs(low.Height-want) > 0.1 {
				t.Errorf("%s part's base %.3f m above the ellipsoid, want the geoid's %.3f", side, low.Height, want)
			}
		}
	})

	t.Run("once per level-12 area", func(t *testing.T) {
		// The fixture shares one level-12 area; a building in the cell's
		// south-west area adds a second.
		other := Tile{Level: MinMeshLevel, X: cell.X << 4, Y: cell.Y << 4}
		if other == area {
			t.Fatal("pick another area")
		}
		lat, lon := other.Center()
		all := append([]Building{boxBuilding("sw", lat, lon, LeafLevel)}, buildings...)
		asked := map[city.Bounds]int{}
		res, _ := mustBake(t, cell, all, BakeOptions{Layout: Split, Ground: func(_ context.Context, b city.Bounds) (GroundFunc, error) {
			asked[b]++
			return nil, nil
		}})
		if got, want := tileNames(res), cellTiles(all); !slices.Equal(got, want) {
			t.Fatalf("tiles %v, want %v", got, want)
		}
		if len(asked) != 2 || asked[boundsOf(area)] != 1 || asked[boundsOf(other)] != 1 {
			t.Fatalf("Ground asked %v, want once each for %v and %v", asked, boundsOf(area), boundsOf(other))
		}
	})

	t.Run("error", func(t *testing.T) {
		offline := errors.New("dem offline")
		res, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{
			Layout: Split,
			Ground: func(context.Context, city.Bounds) (GroundFunc, error) { return nil, offline },
		})
		if !errors.Is(err, offline) || !strings.Contains(err.Error(), tileName(area)) || res != nil {
			t.Fatalf("err %v, %d tiles; want %v naming %s", err, len(res), offline, tileName(area))
		}
	})
}

func TestBakeCellOutside(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	east := Tile{Level: BakeLevel, X: cell.X + 1, Y: cell.Y}
	res, rep := mustBake(t, east, buildings, BakeOptions{Layout: Split})
	if len(res) != 0 || rep != (CellReport{}) {
		t.Fatalf("tiles %v, report %+v; want nothing", tileNames(res), rep)
	}
	// The centre decides, not the footprint: a keeps its footprint but its
	// centre moves into the next cell.
	moved := buildings[0]
	moved.Lat, moved.Lon = east.Center()
	d := buildings[3]
	res, rep = mustBake(t, cell, []Building{moved, d}, BakeOptions{Layout: Split})
	if got, want := tileNames(res), cellTiles([]Building{d}); !slices.Equal(got, want) || rep.Buildings != 1 || rep.Footprints != 2 {
		t.Fatalf("tiles %v, report %+v; want only d's %v", got, rep, want)
	}
	for _, r := range res {
		if r.Buildings != 1 {
			t.Fatalf("tile %s holds %d buildings, want only d", tileName(r.Tile), r.Buildings)
		}
	}
}

func TestBakeCellPolar(t *testing.T) {
	for _, c := range []struct {
		lat   float64
		polar bool
	}{
		{88, true},
		{-88, true},
		{84.9, true},   // row 248 reaches 85.078 N
		{-84.9, true},  // and its mirror 85.078 S
		{84.3, false},  // row 247 ends at 84.375 N
		{-84.3, false}, // row 8 starts at 84.375 S
	} {
		cell := TileAt(BakeLevel, c.lat, 0)
		if cell.Polar() != c.polar {
			t.Errorf("lat %v: cell %v Polar() = %v", c.lat, cell, cell.Polar())
		}
		b := boxBuilding("x", c.lat, 0.5, LeafLevel)
		if !cell.Contains(b.Lat, b.Lon) {
			t.Fatalf("lat %v: building not in cell %v", c.lat, cell)
		}
		res, rep, err := BakeCell(context.Background(), cell, []Building{b}, BakeOptions{
			Layout:        Split,
			leafBuildings: -1,
			Ground: func(context.Context, city.Bounds) (GroundFunc, error) {
				if c.polar {
					t.Errorf("lat %v: Ground asked for a polar cell", c.lat)
				}
				return nil, nil
			},
		})
		if err != nil {
			t.Fatalf("lat %v: %v", c.lat, err)
		}
		if c.polar && (len(res) != 0 || rep != (CellReport{SkippedPolar: true})) {
			t.Errorf("lat %v: tiles %v, report %+v; want skipped", c.lat, tileNames(res), rep)
		}
		if !c.polar && (len(res) != 8 || rep.SkippedPolar || rep.Buildings != 1) {
			t.Errorf("lat %v: tiles %v, report %+v; want baked at every level", c.lat, tileNames(res), rep)
		}
	}
}

func TestBakeCellTooLarge(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	full, rep := mustBake(t, cell, buildings, BakeOptions{Layout: Split})
	largest := rep.LargestTileBytes

	res, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, MaxTileBytes: 100, leafBuildings: -1})
	if err == nil || res != nil {
		t.Fatalf("err %v, %d tiles; want an error and no tiles", err, len(res))
	}
	named := false
	for _, r := range full {
		for _, glb := range [][]byte{r.MeshGLB, r.SplatGLB} {
			if glb != nil && strings.Contains(err.Error(), tileName(r.Tile)+" ") && strings.Contains(err.Error(), strconv.Itoa(len(glb))+" bytes") {
				named = true
			}
		}
	}
	if !named || !strings.Contains(err.Error(), "100 byte") {
		t.Fatalf("error %q does not name a tile as level/x/y with its size and the 100 byte limit", err)
	}

	// The limit is inclusive.
	if _, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, MaxTileBytes: largest, leafBuildings: -1}); err != nil {
		t.Fatalf("limit %d: %v", largest, err)
	}
	if _, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, MaxTileBytes: largest - 1, leafBuildings: -1}); err == nil {
		t.Fatalf("limit %d: no error", largest-1)
	}
	if _, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, MaxTileBytes: -1}); err == nil {
		t.Fatal("negative limit: no error")
	}
}

// Tiles are baked in level, x, y order, a tile's mesh before its splats,
// and the first glb over the limit fails the cell, naming the tile and the
// tileset. The limit is on each glb, not on a tile's two together.
func TestBakeCellTileLimit(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	full, _ := mustBake(t, cell, buildings, BakeOptions{Layout: Split})
	// The fixture's splat glbs are a little over 1 KiB; the largest of them
	// lets every splat glb through and stops the first mesh glb.
	splats := 0
	for _, r := range full {
		splats = max(splats, len(r.SplatGLB))
	}
	for _, limit := range []int{1024, splats} {
		want := ""
		var over TileResult
		for _, r := range full {
			if len(r.MeshGLB) > limit {
				want = fmt.Sprintf("worldtiles: bake cell: mesh tile %s is %d bytes, over the %d byte limit", tileName(r.Tile), len(r.MeshGLB), limit)
			} else if len(r.SplatGLB) > limit {
				want = fmt.Sprintf("worldtiles: bake cell: splat tile %s is %d bytes, over the %d byte limit", tileName(r.Tile), len(r.SplatGLB), limit)
			}
			if want != "" {
				over = r
				break
			}
		}
		if want == "" {
			t.Fatalf("no glb over %d bytes", limit)
		}
		res, rep, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, MaxTileBytes: limit, leafBuildings: -1})
		if err == nil || err.Error() != want || res != nil {
			t.Fatalf("limit %d: err %v, %d tiles; want %q", limit, err, len(res), want)
		}
		if rep.Buildings != 4 {
			t.Fatalf("limit %d: report %+v; want the report so far", limit, rep)
		}
		if limit == splats && (over.Meshed == 0 || over.Splats == 0 || len(over.MeshGLB)+len(over.SplatGLB) <= limit || !strings.Contains(want, "mesh tile")) {
			t.Fatalf("limit %d stopped at %+v, want the mesh of a tile with a mesh and splats", limit, over)
		}
	}
	// A tile whose two glbs are each within the limit and together over it
	// is baked.
	limit := 0
	for _, r := range full {
		if r.MeshGLB != nil && r.SplatGLB != nil {
			limit = max(limit, len(r.MeshGLB), len(r.SplatGLB))
		}
	}
	for _, r := range full {
		limit = max(limit, len(r.MeshGLB), len(r.SplatGLB))
	}
	if _, _, err := BakeCell(context.Background(), cell, buildings, BakeOptions{Layout: Split, MaxTileBytes: limit, leafBuildings: -1}); err != nil {
		t.Fatalf("limit %d, the largest glb: %v", limit, err)
	}
}

func TestBakeCellDeterministic(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	// Spread more buildings over several tiles, levels and level-12 areas
	// so that any map order would show.
	all := append([]Building(nil), buildings...)
	for i := range 8 {
		area := Tile{Level: MinMeshLevel, X: cell.X<<4 + i, Y: cell.Y<<4 + 2*i}
		lat, lon := area.Center()
		all = append(all,
			boxBuilding(fmt.Sprintf("p%d", i), lat, lon, LeafLevel-i%4),
			boxBuilding(fmt.Sprintf("q%d", i), lat+0.01, lon-0.02, LeafLevel))
	}
	o := BakeOptions{
		Layout: Split,
		Ground: func(_ context.Context, b city.Bounds) (GroundFunc, error) {
			return func(c city.Coordinate) (float64, bool) { return 10 + (c.Lat-b.South)*1000, true }, nil
		},
		Roofs:     Roofs{"p1": {200, 100, 0}, "q2": {10, 20, 30}},
		Generator: "g", Copyright: "c",
	}
	r1, rep1 := mustBake(t, cell, all, o)
	r2, rep2 := mustBake(t, cell, all, o)
	if len(r1) < 10 {
		t.Fatalf("only %d tiles", len(r1))
	}
	if rep1 != rep2 || !reflect.DeepEqual(r1, r2) {
		t.Fatalf("runs differ: %v vs %v", tileNames(r1), tileNames(r2))
	}
	for i := 1; i < len(r1); i++ {
		if compareTiles(r1[i-1].Tile, r1[i].Tile) >= 0 {
			t.Fatalf("tiles not sorted by level, x, y: %v", tileNames(r1))
		}
	}
}

func TestBakeCellInvalidBuildings(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	a := buildings[0]

	// A centre that is not a finite number is skipped and counted.
	nanLat, infLon := a, a
	nanLat.Lat, infLon.Lon = math.NaN(), math.Inf(1)
	res, rep := mustBake(t, cell, []Building{nanLat, infLon, a}, BakeOptions{Layout: Split})
	if got, want := tileNames(res), cellTiles([]Building{a}); !slices.Equal(got, want) || rep.Buildings != 1 || rep.DroppedInvalid != 2 || rep.Footprints != 1 {
		t.Fatalf("tiles %v, report %+v", got, rep)
	}

	// A building with no outline makes no glb at any level and is no
	// error: where it is alone its tiles are there with nothing in either
	// tileset, where it shares a tile with a the tile draws only a, and the
	// mesher's drop is counted once.
	other := Tile{Level: MinMeshLevel, X: cell.X << 4, Y: cell.Y << 4}
	lat, lon := other.Center()
	broken := boxBuilding("broken", lat, lon, LeafLevel)
	broken.Footprints[0].Outer = nil
	res, rep = mustBake(t, cell, []Building{a, broken}, BakeOptions{Layout: Split})
	if got, want := tileNames(res), cellTiles([]Building{a, broken}); !slices.Equal(got, want) || rep.Buildings != 2 || rep.Footprints != 2 || rep.DroppedInvalid != 1 {
		t.Fatalf("tiles %v, report %+v", got, rep)
	}
	for _, r := range res {
		if alone := !r.Tile.Contains(a.Lat, a.Lon); alone && (r.MeshGLB != nil || r.SplatGLB != nil || r.Buildings != 1 || r.Splats != 0) {
			t.Fatalf("tile %s holds the building with no outline alone: %d buildings, %d splats, glbs of %d and %d bytes; want no glb",
				tileName(r.Tile), r.Buildings, r.Splats, len(r.MeshGLB), len(r.SplatGLB))
		}
	}
	if r := res[0]; r.Buildings != 2 || r.Splats != len(MergedSplats([]Building{a}, SplatFrame{Origin: origin(cell)}, MergeSize(BakeLevel))) {
		t.Fatalf("level-8 tile %+v, want both buildings counted and a's splats alone", r)
	}

	// A level outside 12 to 15 is a mistake upstream: an error naming the
	// building's first footprint.
	for _, level := range []int{0, 8, 11, 16} {
		bad := a
		bad.Level = level
		_, _, err := BakeCell(context.Background(), cell, []Building{bad}, BakeOptions{Layout: Split})
		if err == nil || !strings.Contains(err.Error(), `"a"`) {
			t.Errorf("level %d: error %v, want one naming \"a\"", level, err)
		}
	}
	bad := a
	bad.Rule = 3
	if _, _, err := BakeCell(context.Background(), cell, []Building{bad}, BakeOptions{Layout: Split}); err == nil || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("rule 3: error %v, want one naming \"a\"", err)
	}

	// The cell must be a bake-level cell.
	for _, c := range []Tile{{Level: 9, X: 1, Y: 1}, {Level: BakeLevel, X: 256, Y: 0}, {Level: BakeLevel, X: 0, Y: -1}} {
		if _, _, err := BakeCell(context.Background(), c, buildings, BakeOptions{Layout: Split}); err == nil {
			t.Errorf("cell %v: no error", c)
		}
	}
}

func TestBakeCellCancelled(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := BakeCell(ctx, cell, buildings, BakeOptions{Layout: Split}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}

	// Cancelled while the fixture's area is sampled: its buildings are
	// sampled, once each, and no tile is baked.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	sampled := 0
	res, _, err := BakeCell(ctx, cell, buildings, BakeOptions{
		Layout: Split,
		Ground: func(context.Context, city.Bounds) (GroundFunc, error) {
			return func(city.Coordinate) (float64, bool) { sampled++; cancel(); return 0, true }, nil
		},
	})
	if !errors.Is(err, context.Canceled) || res != nil || sampled != 4 {
		t.Fatalf("err %v, %d tiles, ground sampled %d times; want context.Canceled, none and 4", err, len(res), sampled)
	}

	// Cancelled while the first of two areas is read: the second is not
	// asked for.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	other := Tile{Level: MinMeshLevel, X: cell.X << 4, Y: cell.Y << 4}
	lat, lon := other.Center()
	var asked []city.Bounds
	res, _, err = BakeCell(ctx, cell, append([]Building{boxBuilding("sw", lat, lon, LeafLevel)}, buildings...), BakeOptions{
		Layout: Split,
		Ground: func(_ context.Context, b city.Bounds) (GroundFunc, error) {
			asked = append(asked, b)
			cancel()
			return nil, nil
		},
	})
	if !errors.Is(err, context.Canceled) || res != nil || len(asked) != 1 {
		t.Fatalf("err %v, %d tiles, Ground asked for %v; want context.Canceled, none and one area", err, len(res), asked)
	}
}

// With no roof colours every building has the default colours.
func TestBakeCellNoRoofs(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	res, rep := mustBake(t, cell, buildings, BakeOptions{Layout: Split})
	if len(res) != 8 || rep.RoofSampled != 0 {
		t.Fatalf("tiles %v, report %+v; want 8 tiles and no roof sampled", tileNames(res), rep)
	}
	// An empty Roofs bakes the same.
	same, sameRep := mustBake(t, cell, buildings, BakeOptions{Layout: Split, Roofs: Roofs{}})
	if sameRep != rep || !reflect.DeepEqual(same, res) {
		t.Fatal("an empty Roofs bakes differently from nil")
	}
	roof, wall := DefaultColors()
	leaf := readTile(t, res[7])
	for i, c := range leaf.colors {
		if c != linear(roof) && c != linear(wall) {
			t.Fatalf("vertex %d colour %v, want the default roof %v or wall %v", i, c, linear(roof), linear(wall))
		}
	}
	wantColor, wantVertical := splatColorBytes(t, roof, wall)
	colors, vertical := spzArrays(t, readTile(t, res[6]).spz)
	for i := range colors {
		if colors[i] != wantColor || vertical[i] != wantVertical {
			t.Fatalf("level-14 splat %d colour %v and vertical %v, want the defaults' %v and %v", i, colors[i], vertical[i], wantColor, wantVertical)
		}
	}
}

// A footprint's colours are looked up by its Overture id without any "#n"
// piece suffix, then by its building's ID, and used for its mesh and its
// splats.
func TestBakeCellRoofs(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	a, d := buildings[0], buildings[3]
	// m is a piece of a multipolygon, in a building with no ID.
	other := Tile{Level: MinMeshLevel, X: cell.X << 4, Y: cell.Y << 4}
	lat, lon := other.Center()
	m := boxBuilding("m#1", lat, lon, LeafLevel)
	m.ID = ""
	roofs := Roofs{"a": {200, 100, 0}, "d": {50, 60, 70}, "m": {10, 200, 30}}
	res, rep := mustBake(t, cell, []Building{a, buildings[1], buildings[2], d, m}, BakeOptions{Layout: Split, Roofs: roofs})
	// a by its own row, d by its building's row through its 40 m part d-p1
	// (its 60 m part is too tall for a sampled colour), and m by "m".
	if rep.RoofSampled != 3 {
		t.Fatalf("RoofSampled %d, want 3", rep.RoofSampled)
	}
	colors := func(id string, height float64) (roof, wall color.RGBA) {
		roof, wall, _ = roofs.Colors(id, "", height)
		return roof, wall
	}
	aRoof, aWall := colors("a", 12)
	dRoof, dWall := colors("d", 40)
	mRoof, mWall := colors("m", 10)
	defRoof, defWall := DefaultColors()

	// The leaf meshes: a's, d-p1's and m's sampled colours; b, c and d-p2
	// in the defaults.
	for _, c := range []struct {
		tile Tile
		want []color.RGBA
	}{
		{TileAt(LeafLevel, a.Lat, a.Lon), []color.RGBA{aRoof, aWall, dRoof, dWall, defRoof, defWall}},
		{TileAt(LeafLevel, m.Lat, m.Lon), []color.RGBA{mRoof, mWall}},
	} {
		got := map[[4]byte]bool{}
		for _, v := range readTile(t, resultAt(t, res, c.tile)).colors {
			got[v] = true
		}
		want := map[[4]byte]bool{}
		for _, w := range c.want {
			want[linear(w)] = true
		}
		if !maps.Equal(got, want) {
			t.Errorf("tile %s: vertex colours %v, want %v", tileName(c.tile), slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
		}
	}

	// At level 14, a, b and c are a splat each, in that order: a's in its
	// sampled colours, b's and c's in the defaults.
	l14 := resultAt(t, res, TileAt(14, a.Lat, a.Lon))
	gotColor, gotVertical := spzArrays(t, readTile(t, l14).spz)
	if len(gotColor) != 3 {
		t.Fatalf("level 14: %d splats, want 3", len(gotColor))
	}
	for i, w := range [][2]color.RGBA{{aRoof, aWall}, {defRoof, defWall}, {defRoof, defWall}} {
		wantColor, wantVertical := splatColorBytes(t, w[0], w[1])
		if gotColor[i] != wantColor || gotVertical[i] != wantVertical {
			t.Errorf("level-14 splat %d: colour %v and vertical %v, want %v and %v", i, gotColor[i], gotVertical[i], wantColor, wantVertical)
		}
	}
	// The merged splats at level 8 mix the sampled colours in.
	plain, _ := mustBake(t, cell, []Building{a, buildings[1], buildings[2], d, m}, BakeOptions{Layout: Split})
	if bytes.Equal(res[0].SplatGLB, plain[0].SplatGLB) {
		t.Error("the level-8 tile is the same with roof colours as without")
	}
}

// sampledGrid lays n small leaf-level buildings, <prefix>0 to <prefix><n-1>,
// ten to a row 0.0002° apart near the south-west corner of tile (a level-15
// tile), and gives building i a row with the roof colour (i, 120, 110).
func sampledGrid(prefix string, tile Tile, n int) ([]Building, Roofs) {
	var bs []Building
	roofs := Roofs{}
	for i := range n {
		id := fmt.Sprintf("%s%d", prefix, i)
		bs = append(bs, boxBuilding(id, tile.South()+0.0005+float64(i/10)*0.0002, tile.West()+0.0005+float64(i%10)*0.0002, LeafLevel))
		roofs[id] = RoofColor{uint8(i), 120, 110}
	}
	return bs, roofs
}

// meshColorSet is the set of mesh vertex colours in tile's result.
func meshColorSet(t *testing.T, res []TileResult, tile Tile) map[[4]byte]bool {
	t.Helper()
	got := map[[4]byte]bool{}
	for _, c := range readTile(t, resultAt(t, res, tile)).colors {
		got[c] = true
	}
	return got
}

// wantSplatColors checks that every splat in tile's result has the colour
// and vertical harmonic bytes of roof and wall.
func wantSplatColors(t *testing.T, res []TileResult, tile Tile, roof, wall color.RGBA) {
	t.Helper()
	wantColor, wantVertical := splatColorBytes(t, roof, wall)
	colors, vertical := spzArrays(t, readTile(t, resultAt(t, res, tile)).spz)
	if len(colors) == 0 {
		t.Fatalf("tile %s has no splats", tileName(tile))
	}
	for i := range colors {
		if colors[i] != wantColor || vertical[i] != wantVertical {
			t.Errorf("tile %s splat %d: colour %v and vertical %v, want %v and %v", tileName(tile), i, colors[i], vertical[i], wantColor, wantVertical)
		}
	}
}

// A cell with at least 50 sampled footprints gives the others, those with
// no row and those 50 m or taller, the median of the sampled roof colours
// and the wall a sampled roof gets, on their meshes and their splats. The
// sampled keep their own.
func TestBakeCellFallbackRoof(t *testing.T) {
	_, cell := fixtureBuildings(t)
	leaf := func(dx, dy int) Tile { return Tile{Level: LeafLevel, X: cell.X<<7 + dx, Y: cell.Y<<7 + dy} }
	// Three leaf tiles that share no tile down to level 14.
	sampledTile, plainTile, tallTile := leaf(10, 10), leaf(40, 40), leaf(70, 70)
	sampled, roofs := sampledGrid("s", sampledTile, 60)
	lat, lon := plainTile.Center()
	plain := boxBuilding("plain", lat, lon, LeafLevel) // no row
	lat, lon = tallTile.Center()
	tall := boxBuilding("tall", lat, lon, LeafLevel)
	tall.Footprints[0].Height = 60 // its row is not used
	roofs["tall"] = RoofColor{200, 30, 30}
	all := append(slices.Clone(sampled), plain, tall)
	o := BakeOptions{Layout: Split, Roofs: roofs}
	res, rep := mustBake(t, cell, all, o)

	// Red 0 to 59: the lower of the middle two is 29.
	if rep.RoofSampled != 60 || !rep.HasFallbackRoof || rep.FallbackRoof != [3]uint8{29, 120, 110} {
		t.Fatalf("report %+v; want 60 sampled and the fallback roof 29, 120, 110", rep)
	}
	fbRoof, fbWall, _ := Roofs{"x": {29, 120, 110}}.Colors("x", "", 10)
	defRoof, _ := DefaultColors()
	if fbRoof == defRoof {
		t.Fatal("the fallback is the default roof")
	}
	for _, b := range []Building{plain, tall} {
		tile := TileAt(LeafLevel, b.Lat, b.Lon)
		if got, want := meshColorSet(t, res, tile), map[[4]byte]bool{linear(fbRoof): true, linear(fbWall): true}; !maps.Equal(got, want) {
			t.Errorf("%s's leaf mesh colours %v, want the fallback's %v", b.ID, slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
		}
		wantSplatColors(t, res, tile.Ancestor(14), fbRoof, fbWall)
	}

	// The sampled buildings: each its own colours in the leaf mesh, and at
	// level 14 a splat each, in order.
	want := map[[4]byte]bool{}
	for i, b := range sampled {
		roof, wall, _ := roofs.Colors(b.ID, "", 10)
		want[linear(roof)], want[linear(wall)] = true, true
		if roof.R != uint8(i) {
			t.Fatalf("building %s roof %v", b.ID, roof)
		}
	}
	if got := meshColorSet(t, res, sampledTile); !maps.Equal(got, want) {
		t.Errorf("sampled leaf mesh colours %v, want their own %v", slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
	}
	colors, vertical := spzArrays(t, readTile(t, resultAt(t, res, sampledTile.Ancestor(14))).spz)
	if len(colors) != len(sampled) {
		t.Fatalf("level 14: %d splats, want %d", len(colors), len(sampled))
	}
	for i, b := range sampled {
		roof, wall, _ := roofs.Colors(b.ID, "", 10)
		if wantColor, wantVertical := splatColorBytes(t, roof, wall); colors[i] != wantColor || vertical[i] != wantVertical {
			t.Errorf("level-14 splat %d: colour %v and vertical %v, want %s's own %v and %v", i, colors[i], vertical[i], b.ID, wantColor, wantVertical)
		}
	}

	// The same inputs bake the same bytes.
	again, rep2 := mustBake(t, cell, all, o)
	if rep2 != rep || !reflect.DeepEqual(again, res) {
		t.Error("a second bake differs")
	}
}

// With fewer than 50 sampled footprints in the cell there is no fallback
// and the others keep the defaults. Buildings centred outside the cell do
// not count, rows or not.
func TestBakeCellFallbackNeedsFifty(t *testing.T) {
	_, cell := fixtureBuildings(t)
	sampledTile := Tile{Level: LeafLevel, X: cell.X<<7 + 10, Y: cell.Y<<7 + 10}
	plainTile := Tile{Level: LeafLevel, X: cell.X<<7 + 40, Y: cell.Y<<7 + 40}
	// Ten more sampled buildings in the next cell east.
	east := Tile{Level: LeafLevel, X: (cell.X+1)<<7 + 10, Y: cell.Y<<7 + 10}
	outside, outsideRoofs := sampledGrid("e", east, 10)
	defRoof, defWall := DefaultColors()
	for _, c := range []struct {
		sampled int
		has     bool
	}{
		{49, false},
		{50, true},
	} {
		t.Run(strconv.Itoa(c.sampled), func(t *testing.T) {
			inside, roofs := sampledGrid("s", sampledTile, c.sampled)
			maps.Copy(roofs, outsideRoofs)
			lat, lon := plainTile.Center()
			plain := boxBuilding("plain", lat, lon, LeafLevel) // no row
			all := slices.Concat(inside, []Building{plain}, outside)
			res, rep := mustBake(t, cell, all, BakeOptions{Layout: Split, Roofs: roofs})
			if rep.Buildings != c.sampled+1 || rep.RoofSampled != c.sampled || rep.HasFallbackRoof != c.has {
				t.Fatalf("report %+v; want %d buildings, %d sampled, HasFallbackRoof %v", rep, c.sampled+1, c.sampled, c.has)
			}
			roof, wall := defRoof, defWall
			if c.has {
				// Red 0 to 49: the 25th value.
				if rep.FallbackRoof != [3]uint8{24, 120, 110} {
					t.Fatalf("FallbackRoof %v, want 24, 120, 110", rep.FallbackRoof)
				}
				roof, wall, _ = Roofs{"x": {24, 120, 110}}.Colors("x", "", 10)
			} else if rep.FallbackRoof != [3]uint8{} {
				t.Fatalf("FallbackRoof %v with no fallback", rep.FallbackRoof)
			}
			if got, want := meshColorSet(t, res, plainTile), map[[4]byte]bool{linear(roof): true, linear(wall): true}; !maps.Equal(got, want) {
				t.Errorf("plain's leaf mesh colours %v, want %v", slices.Collect(maps.Keys(got)), slices.Collect(maps.Keys(want)))
			}
			wantSplatColors(t, res, plainTile.Ancestor(14), roof, wall)
		})
	}
}

// A cell whose buildings are all leaf-sized is splats down to level 14 and
// meshes at 15. No glb is empty: a building with no usable outline adds a
// tile with no glb where it is alone, and no splat where it is not.
func TestBakeCellAllLeafBuildings(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	leaf := buildings[:3]
	other := Tile{Level: MinMeshLevel, X: cell.X << 4, Y: cell.Y << 4}
	lat, lon := other.Center()
	flat := boxBuilding("flat", lat, lon, LeafLevel)
	flat.Footprints[0].Outer = []city.Coordinate{{Lat: lat, Lon: lon}, {Lat: lat, Lon: lon + 0.0001}, {Lat: lat, Lon: lon}}
	res, rep := mustBake(t, cell, append(slices.Clone(leaf), flat), BakeOptions{Layout: Split})
	if got, want := tileNames(res), cellTiles(append(slices.Clone(leaf), flat)); !slices.Equal(got, want) {
		t.Fatalf("tiles %v, want %v", got, want)
	}
	if rep.Footprints != 4 || rep.DroppedInvalid != 1 {
		t.Fatalf("report %+v: want 4 footprints, the flat one dropped", rep)
	}
	for _, r := range res {
		g := readTile(t, r)
		if !r.Tile.Contains(leaf[0].Lat, leaf[0].Lon) {
			// flat alone: counted, and nothing to draw.
			if r.MeshGLB != nil || r.SplatGLB != nil || r.Buildings != 1 || r.Splats != 0 {
				t.Errorf("tile %s holds the flat building alone: %+v; want no glb", tileName(r.Tile), r.ManifestTile())
			}
			continue
		}
		if len(g.vertices) == 0 && g.splats == 0 {
			t.Fatalf("tile %s is empty", tileName(r.Tile))
		}
		if g.splats != r.Splats || (len(g.vertices) > 0) != (r.Meshed > 0) {
			t.Errorf("tile %s: glb %d splats and %d vertices; result %+v", tileName(r.Tile), g.splats, len(g.vertices), r.ManifestTile())
		}
		if r.Tile.Level < LeafLevel && (r.Meshed != 0 || r.Splats == 0) || r.Tile.Level == LeafLevel && (r.Meshed != 3 || r.Splats != 0) {
			t.Errorf("tile %s: %d meshed, %d splats", tileName(r.Tile), r.Meshed, r.Splats)
		}
		for k := range 3 {
			if g.splats > 0 && (!finite(g.splatMin[k]) || !finite(g.splatMax[k])) {
				t.Errorf("tile %s: splat bounds %v .. %v", tileName(r.Tile), g.splatMin, g.splatMax)
			}
		}
	}
	// The cell's tile counts flat, centred in it, but draws only a, b and c.
	if r := res[0]; r.Buildings != 4 || r.Splats != len(MergedSplats(leaf, SplatFrame{Origin: origin(cell)}, MergeSize(BakeLevel))) {
		t.Fatalf("level-8 tile %+v", r)
	}
}

// A footprint the mesher does not build, a block starting at or above its
// top, is drawn at no level: no mesh, no splats and no weight in a merged
// square, so every tile is as it would be without it. A min height far out
// of range does not fail the cell.
func TestBakeCellUnbuildableBlocks(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	a := buildings[0]
	block := func(id string, level int, height, minHeight float64) Building {
		b := boxBuilding(id, a.Lat+0.0002, a.Lon+0.0002, level)
		b.Footprints[0].Height, b.Footprints[0].MinHeight = height, minHeight
		return b
	}
	// high would be splats to level 12 and a mesh from 13; above splats
	// to level 14 and a mesh at 15.
	high, above := block("high", 13, 10, 1e7), block("above", LeafLevel, 10, 15)
	for _, b := range []Building{high, above} {
		if TileAt(LeafLevel, b.Lat, b.Lon) != TileAt(LeafLevel, a.Lat, a.Lon) {
			t.Fatalf("building %s is not in a's leaf tile", b.ID)
		}
	}
	o := BakeOptions{Layout: Split, Ground: func(context.Context, city.Bounds) (GroundFunc, error) {
		return func(city.Coordinate) (float64, bool) { return 30, true }, nil
	}}
	want, wantRep := mustBake(t, cell, buildings, o)
	got, rep := mustBake(t, cell, append(slices.Clone(buildings), high, above), o)
	if !slices.Equal(tileNames(got), tileNames(want)) {
		t.Fatalf("tiles %v, want %v", tileNames(got), tileNames(want))
	}
	for i, r := range got {
		same := bytes.Equal(r.MeshGLB, want[i].MeshGLB) && bytes.Equal(r.SplatGLB, want[i].SplatGLB)
		if r.Buildings != want[i].Buildings+2 || r.Splats != want[i].Splats || !same {
			t.Errorf("tile %s: %d buildings, %d splats, glbs equal %v; want %d buildings and the same %d splats and glbs as without the two",
				tileName(r.Tile), r.Buildings, r.Splats, same, want[i].Buildings+2, want[i].Splats)
		}
	}
	if rep.Buildings != 6 || rep.Footprints != wantRep.Footprints+2 || rep.DroppedInvalid != 2 || rep.Splats != wantRep.Splats {
		t.Errorf("report %+v; want 6 buildings, %d footprints of which 2 dropped, %d splats", rep, wantRep.Footprints+2, wantRep.Splats)
	}
}

// BakeCell works on its own copies of the buildings' footprints: the
// caller's are left as they were.
func TestBakeCellLeavesFootprints(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	a := buildings[0]
	// odd has no height and an infinite min height, which the bake
	// resolves.
	odd := boxBuilding("odd", a.Lat+0.0002, a.Lon+0.0002, LeafLevel)
	odd.Footprints[0].HasHeight, odd.Footprints[0].MinHeight = false, math.Inf(-1)
	all := append(slices.Clone(buildings), odd)
	before := make([]Building, len(all))
	for i, b := range all {
		before[i] = b
		before[i].Footprints = slices.Clone(b.Footprints)
	}
	mustBake(t, cell, all, BakeOptions{
		Layout: Split,
		Ground: func(context.Context, city.Bounds) (GroundFunc, error) {
			return func(city.Coordinate) (float64, bool) { return 30, true }, nil
		},
		Roofs: Roofs{"a": {200, 100, 0}, "odd": {10, 20, 30}},
	})
	if !reflect.DeepEqual(all, before) {
		t.Errorf("BakeCell changed the caller's buildings:\n%+v\nwant\n%+v", all, before)
	}
}

// An outline the mesher refuses, one that crosses itself, is drawn at no
// level, as a block it does not build is: it had splats from afar and
// nothing up close. An outline of more points than the mesher takes is
// simplified and built.
func TestBakeCellOutlinesTheMesherRefusesOrSimplifies(t *testing.T) {
	buildings, cell := fixtureBuildings(t)
	a := buildings[0]
	lat, lon := a.Lat+0.0002, a.Lon+0.0002
	if TileAt(LeafLevel, lat, lon) != TileAt(LeafLevel, a.Lat, a.Lon) {
		t.Fatal("the new buildings are not in a's leaf tile")
	}
	const side = 0.0001
	crossed := Building{ID: "crossed", Lat: lat, Lon: lon, Level: 13, Footprints: []city.Footprint{{
		ID:     "crossed",
		Outer:  []city.Coordinate{{Lat: lat, Lon: lon}, {Lat: lat + side, Lon: lon + side}, {Lat: lat + side, Lon: lon}, {Lat: lat, Lon: lon + side}, {Lat: lat, Lon: lon}},
		Height: 10, HasHeight: true,
	}}}
	o := BakeOptions{Layout: Split}
	want, wantRep := mustBake(t, cell, buildings, o)
	got, rep := mustBake(t, cell, append(slices.Clone(buildings), crossed), o)
	if !slices.Equal(tileNames(got), tileNames(want)) {
		t.Fatalf("tiles %v, want %v", tileNames(got), tileNames(want))
	}
	for i, r := range got {
		if same := bytes.Equal(r.MeshGLB, want[i].MeshGLB) && bytes.Equal(r.SplatGLB, want[i].SplatGLB); r.Splats != want[i].Splats || !same {
			t.Errorf("tile %s: %d splats, glbs equal %v; want the same %d splats and glbs as without the crossed outline",
				tileName(r.Tile), r.Splats, same, want[i].Splats)
		}
	}
	if rep.Footprints != wantRep.Footprints+1 || rep.DroppedInvalid != 1 || rep.Splats != wantRep.Splats {
		t.Errorf("report %+v; want one more footprint, dropped, and the same %d splats", rep, wantRep.Splats)
	}

	// 600 points round a circle of about 100 m, as a stadium is traced.
	var ring []city.Coordinate
	for i := range 600 {
		ang := 2 * math.Pi * float64(i) / 600
		ring = append(ring, city.Coordinate{Lat: lat + 10*side*math.Sin(ang), Lon: lon + 10*side*math.Cos(ang)})
	}
	ring = append(ring, ring[0])
	round := Building{ID: "round", Lat: lat, Lon: lon, Level: 13, Footprints: []city.Footprint{{ID: "round", Outer: ring, Height: 10, HasHeight: true}}}
	got, rep = mustBake(t, cell, append(slices.Clone(buildings), round), o)
	if rep.DroppedInvalid != 0 || rep.Footprints != wantRep.Footprints+1 {
		t.Errorf("a long outline: report %+v; want one more footprint and none dropped", rep)
	}
	leaf := TileAt(LeafLevel, lat, lon)
	if r, w := resultAt(t, got, leaf), resultAt(t, want, leaf); len(r.MeshGLB) <= len(w.MeshGLB) {
		t.Errorf("the leaf's mesh is %d bytes with the long outline and %d without: it was not built", len(r.MeshGLB), len(w.MeshGLB))
	}
	// From afar it is in its merged square, which is not the square it
	// was without it.
	if r, w := resultAt(t, got, cell), resultAt(t, want, cell); bytes.Equal(r.SplatGLB, w.SplatGLB) {
		t.Error("the cell's splats are the same with the long outline as without: it is not drawn from afar")
	}
}

// glbCopyright is the asset.copyright every glb of r carries; it fails when
// r has no glb or its glbs differ.
func glbCopyright(t *testing.T, r TileResult) string {
	t.Helper()
	var got []string
	for _, glb := range [][]byte{r.GLB, r.MeshGLB, r.SplatGLB} {
		if glb != nil {
			doc, _ := parseGLB(t, glb)
			got = append(got, doc.Asset.Copyright)
		}
	}
	if len(got) == 0 || slices.Compare(slices.Compact(slices.Clone(got)), got[:1]) != 0 {
		t.Fatalf("tile %s: glb copyrights %q, want one or more equal", tileName(r.Tile), got)
	}
	return got[0]
}

func TestBakeCellScopedCredits(t *testing.T) {
	_, cell := fixtureBuildings(t)
	south, west := cell.South()+0.1, cell.West()+0.1
	a := boxBuilding("a", south, west, LeafLevel)
	a.Sources = []string{"Microsoft ML Buildings"}
	b := boxBuilding("b", south+0.05, west+0.05, LeafLevel)
	b.Sources = []string{"City of Vancouver", "OpenStreetMap"}
	buildings := []Building{a, b}
	leafA, leafB := TileAt(LeafLevel, a.Lat, a.Lon), TileAt(LeafLevel, b.Lat, b.Lon)
	if leafA == leafB || TileAt(BakeLevel, b.Lat, b.Lon) != cell || TileAt(BakeLevel, a.Lat, a.Lon) != cell {
		t.Fatalf("fixture: leaves %v and %v, cell %v", leafA, leafB, cell)
	}
	rule := CreditRule{Extra: []string{"Extra"}}
	for _, layout := range []Layout{Single, Split} {
		t.Run(string(layout), func(t *testing.T) {
			res, rep := mustBake(t, cell, buildings, BakeOptions{Layout: layout, Credit: &rule})
			for tile, want := range map[Tile]Sources{
				leafA: Microsoft,
				leafB: OSM | Vancouver,
				cell:  OSM | Microsoft | Vancouver,
			} {
				got := glbCopyright(t, resultAt(t, res, tile))
				if got != rule.Credit(want) {
					t.Errorf("tile %s: copyright %q, want %q", tileName(tile), got, rule.Credit(want))
				}
			}
			if got := glbCopyright(t, resultAt(t, res, leafA)); strings.Contains(got, "Vancouver") || strings.Contains(got, "OpenStreetMap") {
				t.Errorf("the Microsoft-only leaf credits %q", got)
			}
			if rep.Sources != OSM|Microsoft|Vancouver {
				t.Errorf("cell sources %v, want OpenStreetMap, Microsoft ML Buildings and City of Vancouver", rep.Sources.Names())
			}
		})
	}
}

func TestBakeCellScopedErrors(t *testing.T) {
	_, cell := fixtureBuildings(t)
	rule := &CreditRule{}
	bake := func(o BakeOptions, bs ...Building) error {
		_, _, err := BakeCell(context.Background(), cell, bs, o)
		return err
	}
	ok := boxBuilding("ok", cell.South()+0.1, cell.West()+0.1, LeafLevel)
	ok.Sources = []string{"OpenStreetMap"}
	if err := bake(BakeOptions{Credit: rule}, ok); err != nil {
		t.Fatal(err)
	}

	none := boxBuilding("no-sources", cell.South()+0.2, cell.West()+0.2, LeafLevel)
	if err := bake(BakeOptions{Credit: rule}, ok, none); err == nil || !strings.Contains(err.Error(), "no-sources") ||
		!strings.Contains(err.Error(), "lists no source datasets") || !strings.Contains(err.Error(), "-attribution") {
		t.Errorf("a building with no sources: error %v, want one naming its id and what to do", err)
	}
	// Override mode does not look at sources.
	if err := bake(BakeOptions{Copyright: "c"}, ok, none); err != nil {
		t.Errorf("override mode: %v", err)
	}

	survey := boxBuilding("surveyed", cell.South()+0.2, cell.West()+0.2, LeafLevel)
	survey.Sources = []string{"OpenStreetMap", "Survey"}
	err := bake(BakeOptions{Credit: rule}, ok, survey)
	if err == nil || !strings.Contains(err.Error(), "Survey") || !strings.Contains(err.Error(), "surveyed") {
		t.Errorf("an unknown source: error %v, want one naming the source and the building", err)
	}
	if err := bake(BakeOptions{Copyright: "c"}, ok, survey); err != nil {
		t.Errorf("override mode: %v", err)
	}

	if err := bake(BakeOptions{Credit: rule, Copyright: "c"}, ok); err == nil {
		t.Error("a credit rule and a copyright: no error")
	}

	// A building outside the cell is ignored, whatever its sources.
	outside := boxBuilding("outside", cell.South()-1, cell.West()-1, LeafLevel)
	if err := bake(BakeOptions{Credit: rule}, ok, outside); err != nil {
		t.Errorf("a building outside the cell: %v", err)
	}
}
