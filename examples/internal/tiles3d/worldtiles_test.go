package tiles3d

import (
	"context"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"nimbleterminal.dev/nt3d"
	nt3dgeo "nimbleterminal.dev/nt3d/geo"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/worldtiles"
	"nimbleterminal.dev/ntmaps/geoid"
)

// The fixture's buildings stand near here, in Stamford.
const fixtureLat, fixtureLon = 41.0534, -73.5387

// fixtureBuildings are the buildings of the worldtiles fixture: three small
// ones and a 60 m tower, a mesh from level 13, within 60 m of each other.
func fixtureBuildings(t *testing.T) []worldtiles.Building {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "..", "city", "worldtiles", "testdata", "extract_small.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var features []worldtiles.Feature
	if _, err := worldtiles.ReadExtract(f, func(ft worldtiles.Feature) error {
		features = append(features, ft)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	buildings, _ := worldtiles.Assemble(features)
	return buildings
}

// boxes are n buildings of one square footprint about 10 m on a side and
// 10 m tall, <prefix>0 to <prefix><n-1>, ten to a row 0.0003° apart, the
// first with its south-west corner at lat, lon. Each is a mesh from level.
func boxes(prefix string, lat, lon float64, n, level int) []worldtiles.Building {
	const side = 0.0001
	var bs []worldtiles.Building
	for i := range n {
		s, w := lat+float64(i/10)*0.0003, lon+float64(i%10)*0.0003
		id := prefix + strconv.Itoa(i)
		bs = append(bs, worldtiles.Building{
			ID: id, Lat: s + side/2, Lon: w + side/2, Level: level,
			Footprints: []city.Footprint{{ID: id, Height: 10, HasHeight: true, Outer: []city.Coordinate{
				{Lat: s, Lon: w}, {Lat: s, Lon: w + side}, {Lat: s + side, Lon: w + side}, {Lat: s + side, Lon: w}, {Lat: s, Lon: w},
			}}},
		})
	}
	return bs
}

// crowdedBuildings are the fixture's buildings with a crowd of 60 small
// ones around them, all 64 in the fixture's level-15 tile and within 300 m
// of the fixture: too many for a leaf above level 15, so the tiles go down
// to it, with the tower a mesh beside the others' splats at levels 13 and
// 14.
func crowdedBuildings(t *testing.T) []worldtiles.Building {
	t.Helper()
	all := append(fixtureBuildings(t), boxes("n", 41.0522, -73.5402, 60, worldtiles.LeafLevel)...)
	leaf := worldtiles.TileAt(worldtiles.LeafLevel, fixtureLat, fixtureLon)
	for _, b := range all {
		if worldtiles.TileAt(worldtiles.LeafLevel, b.Lat, b.Lon) != leaf {
			t.Fatalf("building %s is not in the fixture's level-15 tile", b.ID)
		}
	}
	return all
}

// layouts are the two layouts of a world buildings dataset: one tileset
// whose tiles hold meshes and splats together, and a mesh tileset and a
// splat tileset under a root that names both.
var layouts = []worldtiles.Layout{worldtiles.Single, worldtiles.Split}

// bakeWorldTiles bakes the buildings into a world buildings dataset of the
// given layout in dir as ntmaps-buildings does, with no DEM: each bake
// cell's glbs at their ContentPath in the layout's tilesets, and its
// manifest; then the overview tiles above the cells, from the squares of
// each cell's own tile, in the tileset with splats; and every tileset.json
// and subtree from every manifest and the overview. It returns what was
// baked, by tile: the cells' tiles and the overview's.
func bakeWorldTiles(t *testing.T, layout worldtiles.Layout, buildings []worldtiles.Building, dir string) map[worldtiles.Tile]worldtiles.TileResult {
	t.Helper()
	var cells []worldtiles.Tile
	for _, b := range buildings {
		if c := worldtiles.TileAt(worldtiles.BakeLevel, b.Lat, b.Lon); !slices.Contains(cells, c) {
			cells = append(cells, c)
		}
	}
	const attribution = "test buildings"
	baked := map[worldtiles.Tile]worldtiles.TileResult{}
	writeTile := func(r worldtiles.TileResult) error {
		baked[r.Tile] = r
		for _, kind := range layout.Kinds() {
			glb := r.Content(kind)
			if glb == nil {
				continue
			}
			p := filepath.Join(dir, filepath.FromSlash(worldtiles.ContentPath(kind, r.Tile)))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, glb, 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	squares := map[worldtiles.Tile][]worldtiles.Square{}
	for _, cell := range cells {
		results, rep, err := worldtiles.BakeCell(context.Background(), cell, buildings, worldtiles.BakeOptions{Copyright: attribution, Generator: "tiles3d test", Layout: layout})
		if err != nil {
			t.Fatal(err)
		}
		m := worldtiles.Manifest{Release: "test", BakeVersion: worldtiles.FormatVersion, Layout: layout, Attribution: attribution, Cell: cell, Report: rep}
		for _, r := range results {
			if err := writeTile(r); err != nil {
				t.Fatal(err)
			}
			if r.Tile == cell && r.Squares != nil {
				squares[cell] = r.Squares
			}
			m.Tiles = append(m.Tiles, r.ManifestTile())
		}
		if err := worldtiles.WriteManifest(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	manifests, err := worldtiles.ReadManifests(dir)
	if err != nil {
		t.Fatal(err)
	}
	var overview []worldtiles.OverviewTile
	err = worldtiles.BuildOverview(context.Background(), slices.Collect(maps.Keys(squares)),
		func(cell worldtiles.Tile) ([]worldtiles.Square, error) { return squares[cell], nil },
		func(r worldtiles.TileResult) error {
			overview = append(overview, worldtiles.OverviewTile{Level: r.Tile.Level, X: r.Tile.X, Y: r.Tile.Y, Bytes: len(r.Content(layout.SplatKind())), Splats: r.Splats})
			return writeTile(r)
		},
		worldtiles.OverviewOptions{Copyright: attribution, Generator: "tiles3d test", Layout: layout})
	if err != nil {
		t.Fatal(err)
	}
	if err := worldtiles.WriteTileset(dir, layout, manifests, overview, worldtiles.TilesetMeta{Copyright: attribution, Generator: "tiles3d test"}); err != nil {
		t.Fatal(err)
	}
	return baked
}

// openWorldTiles opens the tileset target names as tiles3dview -focus opens
// it, in a new scene whose frame stands on the geoid at lat, lon, and closes
// it when the test ends. target is a dataset's directory, for its
// tileset.json (a single dataset's one tileset, or a split dataset's root
// that names both tilesets), or the path of one tileset's tileset.json.
func openWorldTiles(t *testing.T, target string, lat, lon float64) (*nt3d.Scene, *nt3dtiles3dscene.Tileset) {
	t.Helper()
	fetch, uri, err := OpenTarget(target, "test/1.0", "")
	if err != nil {
		t.Fatal(err)
	}
	scene := nt3d.NewScene()
	frame := nt3dgeo.ENU{Origin: nt3dgeo.Geodetic{Lat: lat, Lon: lon, Height: geoid.Height(lat, lon)}}
	ts, err := nt3dtiles3dscene.Open(context.Background(), scene, fetch, uri, nt3dtiles3dscene.Options{Frame: frame})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ts.Close() })
	return scene, ts
}

// A world buildings dataset as the worldtiles packages bake it, in either
// layout, is read back by nt3d's own 3D Tiles reader, opened at its
// tileset.json as tiles3dview -focus opens it: a single dataset's implicit
// subtrees, or a split dataset's root and through it the two external
// tilesets' subtrees, lead the reader to the tiles that were baked, and
// each glb lands where its buildings are, at their heights, after
// quantization. Every tileset refines by replacement and every level's
// tiles are a complete picture of their area, so close up the reader draws
// only the leaf tile's mesh, which holds the fixture's 60 m tower (a mesh
// from level 13 down) and the other buildings, all near 41.0534, -73.5387,
// on ground 0 m above sea level. The coarser tiles, with the tower as a
// mesh at 13 and 14 and the rest as splats, are loaded but replaced: in a
// single dataset by the leaf itself, in a split one the splats by the leaf
// of the splat tileset, which has no content.
func TestWorldTilesRoundTrip(t *testing.T) {
	for _, layout := range layouts {
		t.Run(string(layout), func(t *testing.T) { worldTilesRoundTrip(t, layout) })
	}
}

func worldTilesRoundTrip(t *testing.T, layout worldtiles.Layout) {
	const lat, lon = fixtureLat, fixtureLon
	dir := t.TempDir()
	bakeWorldTiles(t, layout, crowdedBuildings(t), dir)

	ctx := context.Background()
	scene, ts := openWorldTiles(t, dir, lat, lon)

	// About 500 m from the buildings: near enough that the leaf tile is
	// wanted.
	cam := nt3d.DefaultCamera()
	cam.Projection = nt3d.Perspective
	cam.FOV = 45
	cam.Elevation, cam.Azimuth, cam.Distance = 36, -58, 500
	if err := ts.Settle(ctx, cam, 1280, 720); err != nil {
		t.Fatal(err)
	}
	st := ts.Stats()
	if st.Failed != 0 || st.Failing != 0 {
		t.Fatalf("%d tiles failed: %v", st.Failed, st.LastError)
	}
	if st.Selected < 1 {
		t.Fatalf("%d tiles drawn, want the leaf tile with the tower and the others (%+v)", st.Selected, st)
	}
	if credits := ts.Credits(); !slices.Contains(credits, "test buildings") {
		t.Fatalf("credits %q lack the tileset's copyright", credits)
	}

	// What is drawn: every vertex of the shown tiles, placed in the frame
	// by the frame the scene makes for the camera, whose origin is the
	// frame's own.
	f, err := scene.StillFrame(cam, 1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	levels := map[int]bool{}
	splats := 0
	tiles := map[*nt3dtiles3dscene.Tile]bool{}
	lo := [3]float64{math.Inf(1), math.Inf(1), math.Inf(1)}
	hi := [3]float64{math.Inf(-1), math.Inf(-1), math.Inf(-1)}
	for _, d := range f.Draws {
		rec, ok := d.Data.(*nt3dtiles3dscene.Tile)
		if !ok || d.Hidden {
			continue
		}
		tiles[rec] = true
		levels[rec.Coord.Level] = true
		splats += len(d.Geometry.Points)
		for _, v := range d.Geometry.Vertices {
			p := d.World.Point(v.Position)
			for i, c := range [3]float64{float64(p.X), float64(p.Y), float64(p.Z)} {
				lo[i], hi[i] = min(lo[i], c), max(hi[i], c)
			}
		}
	}
	if len(tiles) != st.Selected || !levels[15] || levels[13] || levels[14] {
		t.Fatalf("drawn: %d tiles at levels %v, want %d at level 15 alone, the coarser tiles being replaced", len(tiles), levels, st.Selected)
	}
	if splats != 0 || st.SplatsSelected != 0 {
		t.Fatalf("%d splats drawn (the reader counts %d), want none: the leaf replaces its parent's", splats, st.SplatsSelected)
	}
	t.Logf("drawn bounds in the frame: %.2f .. %.2f", lo, hi)
	for i, axis := range []string{"east", "north"} {
		if lo[i] < -300 || hi[i] > 300 {
			t.Fatalf("the buildings reach %.1f .. %.1f m %s of the frame's origin, want within 300 m", lo[i], hi[i], axis)
		}
	}
	// The frame's origin is on the geoid, where the bake's ground of 0 m
	// above sea level is: a missing or doubled geoid, or a tile upside
	// down, moves the foot or the top by metres.
	if math.Abs(lo[2]) > 0.5 {
		t.Fatalf("the buildings' foot is %.2f m above the frame's origin, which stands on ground 0 m above sea level; want within 0.5 m", lo[2])
	}
	if math.Abs(hi[2]-60) > 0.5 {
		t.Fatalf("the buildings' top is %.2f m above the frame's origin, want the tower's 60 m within 0.5 m", hi[2])
	}
}
