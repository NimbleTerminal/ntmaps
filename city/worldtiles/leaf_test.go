package worldtiles

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"
)

// crowd lays n small leaf-level buildings, <prefix>0 to <prefix><n-1>, in
// tile (a level-15 tile), ten to a row 0.0002° apart near its south-west
// corner.
func crowd(prefix string, tile Tile, n int) []Building {
	bs, _ := sampledGrid(prefix, tile, n)
	for _, b := range bs {
		if TileAt(LeafLevel, b.Lat, b.Lon) != tile {
			panic(fmt.Sprintf("building %s is not in tile %s", b.ID, tileName(tile)))
		}
	}
	return bs
}

// checkLeaves checks what holds of any bake: every building is in exactly
// one leaf, where it is a mesh, and in every tile above that leaf down from
// the cell; no tile is below a leaf; a tile's buildings are its children's;
// a leaf has no splats and no leaf is above level 12; each footprint is
// counted once; and no glb holds the other tileset's kind.
func checkLeaves(t *testing.T, cell Tile, buildings []Building, res []TileResult, rep CellReport) {
	t.Helper()
	byTile := map[Tile]TileResult{}
	for _, r := range res {
		if _, dup := byTile[r.Tile]; dup {
			t.Errorf("tile %s has two results", tileName(r.Tile))
		}
		byTile[r.Tile] = r
	}
	footprints := 0
	for _, b := range buildings {
		footprints += len(b.Footprints)
		leaves := 0
		for level := BakeLevel; level <= LeafLevel; level++ {
			r, ok := byTile[TileAt(level, b.Lat, b.Lon)]
			if !ok {
				if leaves == 0 {
					t.Errorf("building %s: no tile at level %d, and no leaf above it", b.ID, level)
				}
				continue
			}
			if leaves > 0 {
				t.Errorf("building %s: tile %s is below its leaf", b.ID, tileName(r.Tile))
			}
			if r.Leaf {
				leaves++
			}
		}
		if leaves != 1 {
			t.Errorf("building %s is in %d leaves, want 1", b.ID, leaves)
		}
	}
	inLeaves := 0
	for _, r := range res {
		name := tileName(r.Tile)
		if r.Tile.Ancestor(BakeLevel) != cell {
			t.Errorf("tile %s is outside the cell", name)
		}
		if r.Leaf {
			inLeaves += r.Buildings
			if r.Tile.Level < MinMeshLevel || r.Meshed != r.Buildings || r.Splats != 0 || r.SplatGLB != nil || r.MeshGLB == nil {
				t.Errorf("leaf %s: %d of %d buildings meshed, %d splats, glbs of %d and %d bytes; want a mesh of all of them and no splats",
					name, r.Meshed, r.Buildings, r.Splats, len(r.MeshGLB), len(r.SplatGLB))
			}
		} else {
			if r.Tile.Level == LeafLevel {
				t.Errorf("tile %s is at the last level and not a leaf", name)
			}
			below := 0
			for _, c := range children(r.Tile) {
				below += byTile[c].Buildings
			}
			if below != r.Buildings {
				t.Errorf("tile %s holds %d buildings, its children %d", name, r.Buildings, below)
			}
		}
		if r.Tile.Level > BakeLevel {
			if parent, ok := byTile[r.Tile.Ancestor(r.Tile.Level-1)]; !ok || parent.Leaf {
				t.Errorf("tile %s: its parent is a leaf, or is not there (%v)", name, ok)
			}
		}
		if r.Meshed+len(r.SplatGLB) == 0 || (r.SplatGLB != nil) != (r.Splats > 0) || (r.MeshGLB != nil) != (r.Meshed > 0) {
			t.Errorf("tile %s: %d meshed, %d splats, glbs of %d and %d bytes", name, r.Meshed, r.Splats, len(r.MeshGLB), len(r.SplatGLB))
		}
		// No splat bytes in the mesh tileset, no mesh bytes in the splat one.
		if bytes.Contains(r.MeshGLB, []byte("KHR_gaussian")) || bytes.Contains(r.SplatGLB, []byte("KHR_mesh_quantization")) || bytes.Contains(r.SplatGLB, []byte(`"indices"`)) {
			t.Errorf("tile %s: a glb holds the other tileset's kind", name)
		}
		if r.MeshGLB != nil && r.Tile.Level < MinMeshLevel || r.SplatGLB != nil && r.Tile.Level > MaxSplatLevel {
			t.Errorf("tile %s: a mesh above level %d or splats below level %d", name, MinMeshLevel, MaxSplatLevel)
		}
		readTile(t, r)
	}
	if inLeaves != len(buildings) || rep.Buildings != len(buildings) || rep.Footprints != footprints {
		t.Errorf("%d buildings in leaves, report %d buildings and %d footprints; want %d, %d and %d: each once",
			inLeaves, rep.Buildings, rep.Footprints, len(buildings), len(buildings), footprints)
	}
}

// levelsOf lists how many tiles there are at each level, 8 to 15, and how
// many of them are leaves.
func levelsOf(res []TileResult) (tiles, leaves [LeafLevel - BakeLevel + 1]int) {
	for _, r := range res {
		tiles[r.Tile.Level-BakeLevel]++
		if r.Leaf {
			leaves[r.Tile.Level-BakeLevel]++
		}
	}
	return tiles, leaves
}

// A tile at levels 12 to 14 with at most LeafBuildings buildings is a leaf:
// they are all meshes there and nothing is below it. With one building
// more it is not, and its buildings go on down, to level 15 if no tile on
// the way is small enough.
func TestBakeCellLeafRule(t *testing.T) {
	if LeafBuildings != 50 {
		t.Fatalf("LeafBuildings = %d, want 50", LeafBuildings)
	}
	_, cell := fixtureBuildings(t)
	tile := Tile{Level: LeafLevel, X: cell.X<<7 + 10, Y: cell.Y<<7 + 10}
	type counts = [LeafLevel - BakeLevel + 1]int

	// 50 buildings: the level-12 tile is the leaf.
	fifty := crowd("s", tile, 50)
	res, rep, err := BakeCell(context.Background(), cell, fifty, BakeOptions{Layout: Split})
	if err != nil {
		t.Fatal(err)
	}
	checkLeaves(t, cell, fifty, res, rep)
	if tiles, leaves := levelsOf(res); tiles != (counts{1, 1, 1, 1, 1}) || leaves != (counts{0, 0, 0, 0, 1}) {
		t.Fatalf("50 buildings: tiles by level %v, leaves %v; want one tile at each level 8 to 12, the last a leaf", tiles, leaves)
	}
	leaf := res[4]
	if leaf.Tile != tile.Ancestor(MinMeshLevel) || leaf.Meshed != 50 {
		t.Errorf("the leaf is %s with %d meshed, want %s with 50: leaf-sized buildings are meshes in a leaf", tileName(leaf.Tile), leaf.Meshed, tileName(tile.Ancestor(MinMeshLevel)))
	}
	// 20 vertices a box.
	if g := readTile(t, leaf); len(g.vertices) != 50*20 {
		t.Errorf("the leaf's mesh has %d vertices, want %d", len(g.vertices), 50*20)
	}
	for _, r := range res[:4] {
		if r.Meshed != 0 || r.Splats == 0 || r.Buildings != 50 {
			t.Errorf("tile %s above the leaf: %+v; want splats alone", tileName(r.Tile), r.ManifestTile())
		}
	}
	// The option's zero is the constant.
	explicit, explicitRep, err := BakeCell(context.Background(), cell, fifty, BakeOptions{Layout: Split, leafBuildings: LeafBuildings})
	if err != nil || explicitRep != rep || len(explicit) != len(res) {
		t.Fatalf("leafBuildings %d: %d tiles, report %+v, err %v; want the default's", LeafBuildings, len(explicit), explicitRep, err)
	}

	// 51: no tile on the way down is small enough, so the leaf is at 15.
	fiftyOne := crowd("s", tile, 51)
	res, rep, err = BakeCell(context.Background(), cell, fiftyOne, BakeOptions{Layout: Split})
	if err != nil {
		t.Fatal(err)
	}
	checkLeaves(t, cell, fiftyOne, res, rep)
	if tiles, leaves := levelsOf(res); tiles != (counts{1, 1, 1, 1, 1, 1, 1, 1}) || leaves != (counts{7: 1}) {
		t.Fatalf("51 buildings: tiles by level %v, leaves %v; want one tile at each level 8 to 15, the last a leaf", tiles, leaves)
	}
	for _, r := range res[4:7] {
		if r.Meshed != 0 || r.Splats != 51 || r.MeshGLB != nil {
			t.Errorf("tile %s: %+v; want 51 splats and no mesh: the buildings are leaf-sized and the tile is no leaf", tileName(r.Tile), r.ManifestTile())
		}
	}
}

// The rule is applied from the top down, tile by tile: under one level-12
// tile too full to be a leaf, a level-13 tile with few buildings is a leaf
// and its neighbour with many is not. A big building is a mesh at every
// level from its own, and its footprints are counted once, at its leaf.
// The tiles above the leaves are what they are without the rule.
func TestBakeCellLeafTopDown(t *testing.T) {
	_, cell := fixtureBuildings(t)
	full := Tile{Level: LeafLevel, X: cell.X<<7 + 8, Y: cell.Y<<7 + 8}
	// In the same level-12 tile, another level-13 tile.
	few := Tile{Level: LeafLevel, X: full.X + 4, Y: full.Y}
	if few.Ancestor(12) != full.Ancestor(12) || few.Ancestor(13) == full.Ancestor(13) {
		t.Fatal("the test's tiles are not two level-13 tiles under one level-12 tile")
	}
	lat, lon := few.Center()
	big := boxBuilding("big", lat, lon, MinMeshLevel) // a mesh from level 12
	// In another level-12 tile, a few buildings spread over two level-15
	// tiles: one leaf at level 12 for all of them.
	lone := Tile{Level: LeafLevel, X: cell.X<<7 + 40, Y: cell.Y<<7 + 40}
	all := slices.Concat(crowd("f", full, 51), crowd("g", few, 10), []Building{big}, crowd("l", lone, 3), crowd("m", Tile{Level: LeafLevel, X: lone.X + 1, Y: lone.Y}, 2))

	res, rep, err := BakeCell(context.Background(), cell, all, BakeOptions{Layout: Split})
	if err != nil {
		t.Fatal(err)
	}
	checkLeaves(t, cell, all, res, rep)
	want := map[Tile]ManifestTile{}
	for _, r := range res {
		want[r.Tile] = r.ManifestTile()
	}
	for _, c := range []struct {
		name                        string
		tile                        Tile
		buildings, meshed, vertices int
		leaf, splats                bool
	}{
		{"the level-12 tile over both", full.Ancestor(12), 62, 1, 20, false, true},
		{"the level-13 tile with 51", full.Ancestor(13), 51, 0, 0, false, true},
		{"the level-14 tile with 51", full.Ancestor(14), 51, 0, 0, false, true},
		{"the level-15 tile with 51", full, 51, 51, 51 * 20, true, false},
		{"the level-13 tile with 11", few.Ancestor(13), 11, 11, 11 * 20, true, false},
		{"the level-12 tile with 5", lone.Ancestor(12), 5, 5, 5 * 20, true, false},
	} {
		r := resultAt(t, res, c.tile)
		if r.Buildings != c.buildings || r.Meshed != c.meshed || r.Leaf != c.leaf || (r.Splats > 0) != c.splats || len(readTile(t, r).vertices) != c.vertices {
			t.Errorf("%s, %s: %+v with %d vertices; want %d buildings, %d meshed (%d vertices), leaf %v, splats %v",
				c.name, tileName(c.tile), r.ManifestTile(), len(readTile(t, r).vertices), c.buildings, c.meshed, c.vertices, c.leaf, c.splats)
		}
	}
	for _, gone := range []Tile{few.Ancestor(14), few, lone.Ancestor(13), lone} {
		if _, ok := want[gone]; ok {
			t.Errorf("tile %s is below a leaf and is baked", tileName(gone))
		}
	}
	// big is meshed at 12 and at 13, and its footprint counted once.
	if rep.Footprints != len(all) {
		t.Errorf("%d footprints meshed, want %d: each once, at its building's leaf", rep.Footprints, len(all))
	}

	// Without the rule the tiles above the leaves are the same, byte for
	// byte, and a leaf above level 15 is the only tile that differs.
	deep, _ := mustBake(t, cell, all, BakeOptions{Layout: Split})
	for _, d := range deep {
		r, ok := want[d.Tile]
		if !ok {
			continue
		}
		got := resultAt(t, res, d.Tile)
		same := bytes.Equal(got.MeshGLB, d.MeshGLB) && bytes.Equal(got.SplatGLB, d.SplatGLB)
		if early := r.Leaf && d.Tile.Level < LeafLevel; same == early {
			t.Errorf("tile %s (leaf %v): the same as without the leaf rule: %v", tileName(d.Tile), r.Leaf, same)
		}
	}
}

// What is baked does not depend on the order of the buildings' tiles, and
// the same buildings bake the same bytes, leaves and all.
func TestBakeCellLeafDeterministic(t *testing.T) {
	_, cell := fixtureBuildings(t)
	var all []Building
	for i := range 12 {
		tile := Tile{Level: LeafLevel, X: cell.X<<7 + 9*i, Y: cell.Y<<7 + 5*i}
		all = append(all, crowd(fmt.Sprintf("t%d-", i), tile, 8+9*i)...)
	}
	first, rep, err := BakeCell(context.Background(), cell, all, BakeOptions{Layout: Split, Generator: "g", Copyright: "c"})
	if err != nil {
		t.Fatal(err)
	}
	checkLeaves(t, cell, all, first, rep)
	_, leaves := levelsOf(first)
	if leaves[MinMeshLevel-BakeLevel] == 0 || leaves[LeafLevel-BakeLevel] == 0 {
		t.Fatalf("leaves by level %v: want some at level 12 and some at 15", leaves)
	}
	again, rep2, err := BakeCell(context.Background(), cell, all, BakeOptions{Layout: Split, Generator: "g", Copyright: "c"})
	if err != nil || rep2 != rep || len(again) != len(first) {
		t.Fatalf("a second bake: %d tiles, report %+v, err %v", len(again), rep2, err)
	}
	for i, r := range first {
		if again[i].ManifestTile() != r.ManifestTile() || !bytes.Equal(again[i].MeshGLB, r.MeshGLB) || !bytes.Equal(again[i].SplatGLB, r.SplatGLB) {
			t.Errorf("tile %s differs in a second bake", tileName(r.Tile))
		}
	}
}
