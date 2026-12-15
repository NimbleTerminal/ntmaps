package tiles3d

import (
	"bytes"
	"context"
	"math"
	"path/filepath"
	"slices"
	"testing"

	"nimbleterminal.dev/nt3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// drawnTile is what a settled view draws at one tile of the quadtree, in
// either tileset: its level and place, whether the mesh tileset's tile is
// drawn there and whether the splat tileset's is, and the splats the
// latter holds. The two tilesets have the same tiles, so one place can be
// drawn from both: a tile with a big building among small ones is a mesh
// in one and splats in the other.
type drawnTile struct {
	level, x, y int
	splats      int
	mesh, cloud bool
}

func (a drawnTile) tile() worldtiles.Tile { return worldtiles.Tile{Level: a.level, X: a.x, Y: a.y} }

// ancestorOf reports whether tile a is above tile b in the quadtree.
func (a drawnTile) ancestorOf(b drawnTile) bool {
	if a.level >= b.level {
		return false
	}
	shift := b.level - a.level
	return b.x>>shift == a.x && b.y>>shift == a.y
}

// settleAt opens the tileset target names, settles a camera distance metres
// from lat, lon, and returns the tiles it draws, with the reader's
// statistics. No tile may fail, no glb may hold both kinds, and the reader
// must have selected as many tiles as are drawn.
func settleAt(t *testing.T, target string, lat, lon, distance float64) ([]drawnTile, nt3dtiles3dscene.Stats) {
	t.Helper()
	return settle(t, false, target, lat, lon, distance)
}

// settleMixed is settleAt for a single dataset, where a glb may hold a mesh
// and splats: a tile then draws both from its one glb.
func settleMixed(t *testing.T, target string, lat, lon, distance float64) ([]drawnTile, nt3dtiles3dscene.Stats) {
	t.Helper()
	return settle(t, true, target, lat, lon, distance)
}

func settle(t *testing.T, mixed bool, target string, lat, lon, distance float64) ([]drawnTile, nt3dtiles3dscene.Stats) {
	t.Helper()
	scene, ts := openWorldTiles(t, target, lat, lon)
	cam := nt3d.DefaultCamera()
	cam.Projection = nt3d.Perspective
	cam.FOV = 45
	cam.Elevation, cam.Azimuth, cam.Distance = 36, -58, distance
	if err := ts.Settle(context.Background(), cam, 1280, 720); err != nil {
		t.Fatal(err)
	}
	st := ts.Stats()
	if st.Failed != 0 || st.Failing != 0 {
		t.Fatalf("at %.0f m: %d tiles failed: %v", distance, st.Failed, st.LastError)
	}
	f, err := scene.StillFrame(cam, 1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	var tiles []drawnTile
	kinds := map[*nt3dtiles3dscene.Tile][2]bool{} // a record's draws: meshes, clouds
	for _, d := range f.Draws {
		rec, ok := d.Data.(*nt3dtiles3dscene.Tile)
		if !ok || d.Hidden {
			continue
		}
		if !rec.Implicit {
			t.Fatalf("at %.0f m: a tile that is not of an implicit tree is drawn: %v", distance, rec.URIs)
		}
		i := -1
		for j, dt := range tiles {
			if dt.level == rec.Coord.Level && dt.x == rec.Coord.X && dt.y == rec.Coord.Y {
				i = j
			}
		}
		if i < 0 {
			tiles = append(tiles, drawnTile{level: rec.Coord.Level, x: rec.Coord.X, y: rec.Coord.Y})
			i = len(tiles) - 1
		}
		k := kinds[rec]
		if _, seen := kinds[rec]; !seen {
			tiles[i].splats += rec.Splats
		}
		k[0] = k[0] || len(d.Geometry.Vertices) > 0
		k[1] = k[1] || len(d.Geometry.Points) > 0
		kinds[rec] = k
		tiles[i].mesh = tiles[i].mesh || k[0]
		tiles[i].cloud = tiles[i].cloud || k[1]
	}
	for rec, k := range kinds {
		if k[0] == k[1] && !(mixed && k[0]) {
			t.Fatalf("at %.0f m: tile %v draws a mesh (%v) and splats (%v): want one kind in a glb, or in a single dataset both", distance, rec.URIs, k[0], k[1])
		}
		if k[1] != (rec.Splats > 0) {
			t.Fatalf("at %.0f m: tile %v holds %d splats and draws a cloud: %v", distance, rec.URIs, rec.Splats, k[1])
		}
	}
	if len(kinds) != st.Selected {
		t.Fatalf("at %.0f m: the frame draws %d tiles, the reader selected %d", distance, len(kinds), st.Selected)
	}
	return tiles, st
}

// checkDrawn checks what a view of a whole dataset, of either layout, draws
// against what was baked: no tile is drawn with a tile above it, in any
// tileset; each drawn tile is drawn whole, its mesh where it has one and
// its splats where it has some, so each of its buildings once; and the drawn tiles hold
// buildings buildings between them. Together: no building twice, and of
// buildings buildings none missing. It returns the count of tiles drawing
// meshes and of tiles drawing splats.
func checkDrawn(t *testing.T, baked map[worldtiles.Tile]worldtiles.TileResult, tiles []drawnTile, st nt3dtiles3dscene.Stats, buildings int) (meshes, clouds int) {
	t.Helper()
	held, splats := 0, 0
	for i, a := range tiles {
		for j, b := range tiles {
			if i != j && a.ancestorOf(b) {
				t.Errorf("tile %d/%d/%d is drawn with its descendant %d/%d/%d", a.level, a.x, a.y, b.level, b.x, b.y)
			}
		}
		r, ok := baked[a.tile()]
		if !ok {
			t.Errorf("tile %d/%d/%d is drawn and was not baked", a.level, a.x, a.y)
			continue
		}
		// The test buildings can all be built, so a tile has a mesh when a
		// building in it is one.
		hasMesh := r.Meshed > 0 && (r.MeshGLB != nil || r.GLB != nil)
		if a.mesh != hasMesh || a.cloud != (r.Splats > 0) || a.splats != r.Splats {
			t.Errorf("tile %d/%d/%d: mesh drawn %v, splats drawn %v (%d); it was baked with a mesh %v and %d splats: want all of it drawn",
				a.level, a.x, a.y, a.mesh, a.cloud, a.splats, hasMesh, r.Splats)
		}
		held += r.Buildings
		splats += a.splats
		if a.mesh {
			meshes++
		}
		if a.cloud {
			clouds++
		}
	}
	if held != buildings {
		t.Errorf("the drawn tiles hold %d buildings, want %d: each once", held, buildings)
	}
	if st.SplatsSelected != splats {
		t.Errorf("the reader counts %d splats drawn, the tiles hold %d", st.SplatsSelected, splats)
	}
	return meshes, clouds
}

// A dataset baked as two tilesets, splats at levels 0 to 14 and meshes at
// 12 to 15, both refining by replacement with the same geometric errors, is
// handed over by nt3d's reader from splats to meshes as the camera comes
// in, opened at the root tileset that names both: from afar only the coarse
// tiles' splats are drawn and no mesh, closer the big building's mesh comes
// in beside the splats of the rest, and close up only meshes. At no
// distance is a tile drawn together with one of its ancestors, in either
// tileset or across them, and at every distance each building is drawn
// once: the two tilesets, each selected on its own by the same
// screen-space error, stop at the same tiles.
//
// The buildings are the fixture's crowd, 64 in one level-15 tile, and a
// handful 3 km east of them, in a level-13 tile of their own: few enough
// for a leaf, so they are meshes from level 13 while the crowd is still
// splats.
//
// The root's geometric error is 409600 m and halves at each level; the
// reader refines a tile whose error, scaled to the screen (720 px high, 45
// degrees), exceeds the default 16 px. That puts the camera within about
// 22000 km / 2^L of a level-L tile, but the arithmetic is only approximate:
// the reader measures from the camera to the nearest point of the tile's
// bounds, not to the fixture, so it can go a level deeper than the formula
// says.
func TestSplatLODTileset(t *testing.T) {
	const lat, lon = fixtureLat, fixtureLon
	dir := t.TempDir()
	crowd := crowdedBuildings(t)
	// The level-13 tile east of the crowd's, under the same level-12 tile.
	here := worldtiles.TileAt(13, lat, lon)
	east := worldtiles.Tile{Level: 13, X: here.X ^ 1, Y: here.Y}
	eastLat, eastLon := east.Center()
	few := boxes("e", eastLat, eastLon, 5, worldtiles.LeafLevel)
	all := append(slices.Clone(crowd), few...)
	baked := bakeWorldTiles(t, worldtiles.Split, all, dir)
	if r := baked[east]; !r.Leaf || r.Meshed != 5 || !baked[here].Tile.Valid() || baked[here].Leaf || baked[here.Ancestor(12)].Buildings != len(all) {
		t.Fatalf("the level-13 tile east of the crowd: %+v; want a leaf of 5 meshes beside the crowd's tile", r.ManifestTile())
	}

	cases := []struct {
		name     string
		distance float64
	}{
		{"far", 100_000},
		{"far, nearer", 20_000},
		{"mid", 5_000},
		{"near", 500},
	}
	deepest := 0
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tiles, st := settleAt(t, dir, lat, lon, c.distance)
			if len(tiles) == 0 {
				t.Fatalf("nothing is drawn (%+v)", st)
			}
			for _, tile := range tiles {
				deepest = max(deepest, tile.level)
			}
			switch c.name {
			case "far", "far, nearer":
				meshes, clouds := checkDrawn(t, baked, tiles, st, len(all))
				for _, tile := range tiles {
					if tile.level >= 12 {
						t.Errorf("tile %d/%d/%d: want a coarse tile", tile.level, tile.x, tile.y)
					}
				}
				if meshes != 0 || clouds != len(tiles) || st.SplatsSelected == 0 {
					t.Errorf("%d tiles with meshes, %d with splats of %d, %d splats: want splats alone", meshes, clouds, len(tiles), st.SplatsSelected)
				}
			case "mid":
				// Past level 12 the tower is a mesh, and the rest of its
				// tile is still splats; the few to the east are meshes in
				// their leaf.
				meshes, clouds := checkDrawn(t, baked, tiles, st, len(all))
				var leaf, mixed bool
				for _, tile := range tiles {
					if tile.level < 13 || tile.level > 14 {
						t.Errorf("tile %d/%d/%d: want a level of 13 or 14", tile.level, tile.x, tile.y)
					}
					leaf = leaf || tile.tile() == east && tile.mesh && !tile.cloud
					mixed = mixed || tile.mesh && tile.cloud
				}
				if meshes == 0 || clouds == 0 || st.SplatsSelected == 0 || !leaf || !mixed {
					t.Errorf("%d tiles with meshes, %d with splats, %d splats, the eastern leaf as meshes %v, a tile with both %v: want all of these", meshes, clouds, st.SplatsSelected, leaf, mixed)
				}
			case "near":
				// The eastern leaf is out of the picture from here.
				meshes, clouds := checkDrawn(t, baked, tiles, st, len(crowd))
				for _, tile := range tiles {
					if tile.level != 15 {
						t.Errorf("tile %d/%d/%d: want a level 15 tile", tile.level, tile.x, tile.y)
					}
				}
				if meshes != len(tiles) || clouds != 0 || st.SplatsSelected != 0 {
					t.Errorf("%d tiles with meshes of %d, %d with splats, %d splats: want meshes alone", meshes, len(tiles), clouds, st.SplatsSelected)
				}
			default:
				t.Fatalf("case %q has no checks", c.name)
			}
		})
	}
	if deepest != 15 {
		t.Errorf("the nearest camera reaches level %d, want 15", deepest)
	}
}

// Each tileset can be opened on its own, and the root that names both as
// one: the same view of the same dataset draws, from the splat tileset its
// splats, from the mesh tileset its meshes, and from the root both, tile
// for tile.
//
// The fixture's four buildings alone are few enough for a leaf at level
// 12: splats down to level 11, and then all four as meshes, with nothing
// below. That leaf is in the splat tileset too, with no content and no
// children, and replaces its parent's splats with nothing: close up the
// splat tileset draws nothing at all, where without it the level-11 splats
// would stay under the meshes.
func TestTilesetsOpenApartAndTogether(t *testing.T) {
	const lat, lon = fixtureLat, fixtureLon
	dir := t.TempDir()
	buildings := fixtureBuildings(t)
	baked := bakeWorldTiles(t, worldtiles.Split, buildings, dir)
	leaf := worldtiles.TileAt(worldtiles.MinMeshLevel, lat, lon)
	if r := baked[leaf]; !r.Leaf || r.SplatGLB != nil || r.Meshed != 4 || len(baked) != 5+8 {
		t.Fatalf("the level-12 tile %+v of %d baked tiles; want a leaf of 4 meshes, under four tiles of splats and the overview's eight", r.ManifestTile(), len(baked))
	}
	meshes := filepath.Join(dir, filepath.FromSlash(worldtiles.TilesetPath(worldtiles.Meshes)))
	splats := filepath.Join(dir, filepath.FromSlash(worldtiles.TilesetPath(worldtiles.Splats)))

	for _, c := range []struct {
		name     string
		distance float64
		level    int
		mesh     bool
	}{
		{"far", 20_000, 11, false},
		{"near", 500, 12, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			both, st := settleAt(t, dir, lat, lon, c.distance)
			checkDrawn(t, baked, both, st, len(buildings))
			if len(both) != 1 || both[0].level != c.level || both[0].mesh != c.mesh || both[0].cloud == c.mesh {
				t.Fatalf("the root tileset draws %+v; want one tile at level %d, a mesh %v", both, c.level, c.mesh)
			}
			onlyMeshes, meshStats := settleAt(t, meshes, lat, lon, c.distance)
			onlySplats, splatStats := settleAt(t, splats, lat, lon, c.distance)
			if c.mesh {
				// The leaf: the mesh tileset draws it, and the splat tileset,
				// where it has no content and no children, draws nothing.
				if !slices.Equal(onlyMeshes, both) || len(onlySplats) != 0 || splatStats.SplatsSelected != 0 || splatStats.Selected != 0 {
					t.Errorf("the mesh tileset draws %+v and the splat tileset %+v (%d splats); want %+v and nothing", onlyMeshes, onlySplats, splatStats.SplatsSelected, both)
				}
			} else if !slices.Equal(onlySplats, both) || len(onlyMeshes) != 0 || meshStats.Selected != 0 || splatStats.SplatsSelected != st.SplatsSelected {
				t.Errorf("the splat tileset draws %+v and the mesh tileset %+v; want %+v and nothing", onlySplats, onlyMeshes, both)
			}
		})
	}
}

// A tile of the splat tileset with no content replaces its parent's splats
// with nothing whether or not it has children. Here 51 big buildings, each
// a mesh from level 12, stand in one tile: too many for a leaf, so the
// tiles go down to level 15, and at every level from 12 all of them are
// meshes. In the splat tileset those tiles are there with no content, and
// tiles below them: once the level-12 tile is wanted the level-11 splats
// go, and the buildings are drawn once, as meshes.
func TestSplatTileWithNoContentReplacesItsParent(t *testing.T) {
	const lat, lon = fixtureLat, fixtureLon
	dir := t.TempDir()
	big := boxes("b", 41.0522, -73.5402, 51, worldtiles.MinMeshLevel)
	baked := bakeWorldTiles(t, worldtiles.Split, big, dir)
	for level := worldtiles.MinMeshLevel; level <= worldtiles.LeafLevel; level++ {
		r, ok := baked[worldtiles.TileAt(level, lat, lon)]
		if !ok || r.Buildings != 51 || r.Meshed != 51 || r.SplatGLB != nil || r.Leaf != (level == worldtiles.LeafLevel) {
			t.Fatalf("level %d: %+v (baked %v); want 51 meshes, no splats, a leaf at level 15 alone", level, r.ManifestTile(), ok)
		}
	}
	splats := filepath.Join(dir, filepath.FromSlash(worldtiles.TilesetPath(worldtiles.Splats)))

	// From afar, splats; the splat tileset draws them.
	far, st := settleAt(t, dir, lat, lon, 20_000)
	if meshes, clouds := checkDrawn(t, baked, far, st, 51); meshes != 0 || clouds != 1 || far[0].level != 11 {
		t.Fatalf("at 20 km: %+v; want the level-11 tile's splats", far)
	}
	if only, _ := settleAt(t, splats, lat, lon, 20_000); !slices.Equal(only, far) {
		t.Errorf("at 20 km the splat tileset draws %+v, want %+v", only, far)
	}
	// Nearer, at each level from 12 to 15: meshes from the root, and from
	// the splat tileset nothing, though its tile at 12 to 14 has children.
	levels := map[int]bool{}
	for _, distance := range []float64{8_000, 3_500, 1_800, 500} {
		near, st := settleAt(t, dir, lat, lon, distance)
		if meshes, clouds := checkDrawn(t, baked, near, st, 51); meshes != 1 || clouds != 0 || len(near) != 1 || near[0].level < 12 {
			t.Errorf("at %.0f m: %+v; want one tile of meshes at level 12 or finer", distance, near)
			continue
		}
		levels[near[0].level] = true
		if only, splatStats := settleAt(t, splats, lat, lon, distance); len(only) != 0 || splatStats.SplatsSelected != 0 {
			t.Errorf("at %.0f m the splat tileset draws %+v (%d splats), want nothing: its tile at level %d has no content", distance, only, splatStats.SplatsSelected, near[0].level)
		}
	}
	if !levels[15] || len(levels) < 3 {
		t.Errorf("the nearer cameras stop at levels %v; want level 15 and tiles above it that have children", levels)
	}
}

// Above the bake cells a dataset of either layout holds an overview: splats
// alone at levels 0 to 7, merged from the cells below. From farther than a level-8 tile is
// wanted the reader draws one overview tile, coarser the farther the camera
// is, up to the one tile of level 0, so the buildings stay in view from any
// distance.
//
// By the arithmetic above TestSplatLODTileset a level-L tile is wanted
// within about 22000 km / 2^L, but the reader measures to the nearest point
// of a tile's bounds, which for tiles this wide is much nearer than the
// fixture: it draws level 8 to some 250 km, level 7 to 500 km, level 6 to
// 900 km, level 5 to 2200 km and level 4 to 5000 km. The cases are in the
// middle of those ranges.
func TestOverviewLODTileset(t *testing.T) {
	for _, layout := range layouts {
		t.Run(string(layout), func(t *testing.T) { overviewLODTileset(t, layout) })
	}
}

func overviewLODTileset(t *testing.T, layout worldtiles.Layout) {
	const lat, lon = 41.0534, -73.5387
	dir := t.TempDir()
	bakeWorldTiles(t, layout, fixtureBuildings(t), dir)

	// Near enough, the cell's own tile is still the one drawn.
	if tiles, _ := settleAt(t, dir, lat, lon, 150_000); len(tiles) != 1 || tiles[0].level != 8 {
		t.Fatalf("at 150 km: %+v, want the level-8 tile", tiles)
	}
	for _, c := range []struct {
		distance float64
		level    int
	}{
		{350_000, 7},
		{700_000, 6},
		{1_500_000, 5},
		{3_500_000, 4},
	} {
		tiles, st := settleAt(t, dir, lat, lon, c.distance)
		if len(tiles) != 1 {
			t.Fatalf("at %.0f km: %d tiles drawn, want one overview tile (%+v)", c.distance/1000, len(tiles), st)
		}
		tile := tiles[0]
		if tile.level != c.level || tile.splats == 0 || !tile.cloud || tile.mesh || st.SplatsSelected != tile.splats {
			t.Errorf("at %.0f km: tile %d/%d/%d (%d splats, mesh %v, cloud %v), %d splats drawn; want the level-%d overview tile, of splats alone",
				c.distance/1000, tile.level, tile.x, tile.y, tile.splats, tile.mesh, tile.cloud, st.SplatsSelected, c.level)
		}
	}
	// Farther still, level 3 and then level 2 take over and something is
	// always drawn. nt3d's camera goes no farther than 10000 km, where a view
	// this tall wants level 2; a shorter one wants levels 1 and 0.
	last := 4
	for _, distance := range []float64{5.5e6, 6e6, 7e6, 8e6, 9e6, 1e7} {
		tiles, st := settleAt(t, dir, lat, lon, distance)
		if len(tiles) != 1 || tiles[0].splats == 0 || !tiles[0].cloud || tiles[0].mesh || st.SplatsSelected != tiles[0].splats {
			t.Fatalf("at %.0f km: %+v (%+v), want one overview tile", distance/1000, tiles, st)
		}
		if tiles[0].level > last {
			t.Errorf("at %.0f km: level %d, finer than level %d nearer by", distance/1000, tiles[0].level, last)
		}
		last = tiles[0].level
	}
	if last != 2 {
		t.Errorf("from the farthest the reader draws level %d, want 2", last)
	}
}

// A level-4 overview splat is at least 800 m across, wider than the SPZ
// payload can hold a sigma (about 379): the bake stores the tile's splats
// smaller and scales their node up, and the reader applies the node's
// scale to places and sizes alike. So the lone fixture's splat is drawn
// 800 m wide, over the fixture, not 379 m wide or somewhere else. In a
// split dataset the scale is in the one node's matrix with the tile's
// place; in a single dataset it is a matrix of its own on the splats node,
// under the node that places the tile.
func TestOverviewSplatNodeScale(t *testing.T) {
	for _, layout := range layouts {
		t.Run(string(layout), func(t *testing.T) { overviewSplatNodeScale(t, layout) })
	}
}

func overviewSplatNodeScale(t *testing.T, layout worldtiles.Layout) {
	const lat, lon = 41.0534, -73.5387
	dir := t.TempDir()
	baked := bakeWorldTiles(t, layout, fixtureBuildings(t), dir)
	// The tile does carry a scale: its glb has a matrix that is not a
	// rigid placement.
	top := worldtiles.TileAt(4, lat, lon)
	if glb := baked[top].Content(layout.SplatKind()); glb == nil || layout == worldtiles.Single && !bytes.Contains(glb, []byte(`"name":"splats","mesh":0,"matrix":[`)) {
		t.Fatalf("the level-4 tile's glb (%d bytes) has no matrix on its splats node", len(glb))
	}

	scene, ts := openWorldTiles(t, dir, lat, lon)
	cam := nt3d.DefaultCamera()
	cam.Projection = nt3d.Perspective
	cam.FOV = 45
	cam.Elevation, cam.Azimuth, cam.Distance = 36, -58, 3_500_000
	if err := ts.Settle(context.Background(), cam, 1280, 720); err != nil {
		t.Fatal(err)
	}
	f, err := scene.StillFrame(cam, 1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	splats := 0
	for _, d := range f.Draws {
		rec, ok := d.Data.(*nt3dtiles3dscene.Tile)
		if !ok || d.Hidden {
			continue
		}
		if rec.Coord.Level != 4 {
			t.Fatalf("tile %d/%d/%d is drawn, want the level-4 tile", rec.Coord.Level, rec.Coord.X, rec.Coord.Y)
		}
		for _, p := range d.Geometry.Points {
			splats++
			// The frame's origin is at the fixture, x east, y north, z up.
			at := d.World.Point(p.Position)
			if h := math.Hypot(float64(at.X), float64(at.Y)); h > 500 || math.Abs(float64(at.Z)) > 500 {
				t.Errorf("the splat is drawn at %v, want within 500 m of the fixture", at)
			}
			widest := 0.0
			for _, axis := range p.GaussianAxes {
				w := d.World.Direction(axis)
				widest = max(widest, math.Sqrt(float64(w.X*w.X+w.Y*w.Y+w.Z*w.Z)))
			}
			// A scale byte is a sixteenth of a natural log: 6.4% a step.
			if widest < 800/1.07 || widest > 800*1.07 {
				t.Errorf("the splat is drawn %.0f m wide (one sigma), want the level's least, 800 m", widest)
			}
		}
	}
	if splats != 1 {
		t.Fatalf("%d splats drawn, want the fixture's one", splats)
	}
}
