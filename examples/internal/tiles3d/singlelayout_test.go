package tiles3d

import (
	"math"
	"slices"
	"testing"

	"nimbleterminal.dev/nt3d"
	nt3dgltf "nimbleterminal.dev/nt3d/mesh/gltf"
	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// A dataset baked as one tileset, whose tiles hold meshes and splats
// together, is refined by nt3d's reader as the camera comes in: from afar
// only the coarse tiles' splats are drawn and no mesh; closer, one tile
// draws the big building's mesh and the splats of the rest, both from its
// one glb; and close up only meshes. At no distance is a tile drawn
// together with one of its ancestors, and at every distance each building
// is drawn once, none twice and none missing: a tile is its buildings'
// whole picture, and replaces its parent's in one step.
//
// The buildings and the distances are TestSplatLODTileset's: the fixture's
// crowd, 64 in one level-15 tile, and five more 3 km east of them, in a
// level-13 tile of their own, a leaf, where they are meshes while the crowd
// is still splats.
func TestSingleLayoutLOD(t *testing.T) {
	const lat, lon = fixtureLat, fixtureLon
	dir := t.TempDir()
	crowd := crowdedBuildings(t)
	here := worldtiles.TileAt(13, lat, lon)
	east := worldtiles.Tile{Level: 13, X: here.X ^ 1, Y: here.Y}
	eastLat, eastLon := east.Center()
	few := boxes("e", eastLat, eastLon, 5, worldtiles.LeafLevel)
	all := append(slices.Clone(crowd), few...)
	baked := bakeWorldTiles(t, worldtiles.Single, all, dir)
	if r := baked[east]; !r.Leaf || r.Meshed != 5 || r.GLB == nil || baked[here].Leaf || baked[here].Meshed != 1 || baked[here].Splats == 0 || baked[here].GLB == nil {
		t.Fatalf("the level-13 tiles: east %+v, the crowd's %+v; want a leaf of 5 meshes beside a tile of one mesh and splats", r.ManifestTile(), baked[here].ManifestTile())
	}
	for tile, r := range baked {
		if r.MeshGLB != nil || r.SplatGLB != nil {
			t.Fatalf("tile %v of a single dataset has a glb of a split one", tile)
		}
	}

	deepest := 0
	for _, c := range []struct {
		name     string
		distance float64
	}{
		{"far", 100_000},
		{"far, nearer", 20_000},
		{"mid", 5_000},
		{"near", 500},
	} {
		t.Run(c.name, func(t *testing.T) {
			tiles, st := settleMixed(t, dir, lat, lon, c.distance)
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
				// One tile per place: the crowd's draws the tower's mesh
				// and the others' splats, the eastern leaf meshes alone.
				meshes, clouds := checkDrawn(t, baked, tiles, st, len(all))
				var leaf, mixed bool
				for _, tile := range tiles {
					if tile.level < 13 || tile.level > 14 {
						t.Errorf("tile %d/%d/%d: want a level of 13 or 14", tile.level, tile.x, tile.y)
					}
					leaf = leaf || tile.tile() == east && tile.mesh && !tile.cloud
					mixed = mixed || tile.mesh && tile.cloud && tile.splats > 0
				}
				if len(tiles) != 2 || meshes != 2 || clouds != 1 || st.Selected != 2 || !leaf || !mixed {
					t.Errorf("%d tiles (%d selected), %d with meshes, %d with splats, the eastern leaf as meshes %v, a tile with both %v: want the leaf and one tile of both", len(tiles), st.Selected, meshes, clouds, leaf, mixed)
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
			}
		})
	}
	if deepest != 15 {
		t.Errorf("the nearest camera reaches level %d, want 15", deepest)
	}
}

// In a single dataset a leaf stops refinement: the fixture's four buildings
// are few enough for a leaf at level 12, so close up the reader draws that
// one tile, all four as meshes with no splats, and goes no deeper however
// near the camera is; from afar it draws the level-11 tile's splats.
func TestSingleLayoutLeaf(t *testing.T) {
	const lat, lon = fixtureLat, fixtureLon
	dir := t.TempDir()
	buildings := fixtureBuildings(t)
	baked := bakeWorldTiles(t, worldtiles.Single, buildings, dir)
	leaf := worldtiles.TileAt(worldtiles.MinMeshLevel, lat, lon)
	if r := baked[leaf]; !r.Leaf || r.Splats != 0 || r.Meshed != 4 || r.GLB == nil || len(baked) != 5+8 {
		t.Fatalf("the level-12 tile %+v of %d baked tiles; want a leaf of 4 meshes, under four tiles of splats and the overview's eight", r.ManifestTile(), len(baked))
	}
	far, st := settleMixed(t, dir, lat, lon, 20_000)
	checkDrawn(t, baked, far, st, len(buildings))
	if len(far) != 1 || far[0].level != 11 || far[0].mesh || !far[0].cloud {
		t.Fatalf("at 20 km: %+v; want the level-11 tile's splats", far)
	}
	for _, distance := range []float64{500, 100, 30} {
		near, st := settleMixed(t, dir, lat, lon, distance)
		checkDrawn(t, baked, near, st, len(buildings))
		if len(near) != 1 || near[0].tile() != leaf || !near[0].mesh || near[0].cloud || st.SplatsSelected != 0 {
			t.Errorf("at %.0f m: %+v (%d splats); want the level-12 leaf alone, as meshes", distance, near, st.SplatsSelected)
		}
	}
}

// A tile's one glb, a mesh and splats together, is read by nt3d's glTF
// decoder as the mesh and the cloud the split dataset's two glbs read as,
// with no warning: the splat primitive's declared accessors with no buffer
// view, the mesh's quantized ones beside them, and both nodes under the
// root that places the tile.
func TestMixedTileReadsAsItsParts(t *testing.T) {
	buildings := crowdedBuildings(t)
	single := bakeWorldTiles(t, worldtiles.Single, buildings, t.TempDir())
	split := bakeWorldTiles(t, worldtiles.Split, buildings, t.TempDir())
	mixed := 0
	for tile, r := range single {
		p := split[tile]
		if p.MeshGLB == nil || p.SplatGLB == nil {
			continue
		}
		mixed++
		got := decodeTile(t, r.GLB)
		mesh, cloud := decodeTile(t, p.MeshGLB), decodeTile(t, p.SplatGLB)
		if len(got.meshes) != 1 || len(got.clouds) != 1 || len(mesh.meshes) != 1 || len(mesh.clouds) != 0 || len(cloud.clouds) != 1 || len(cloud.meshes) != 0 {
			t.Fatalf("tile %v: the one glb reads as %d meshes and %d clouds; want one of each", tile, len(got.meshes), len(got.clouds))
		}
		if a, b := got.meshes[0], mesh.meshes[0]; len(a) == 0 || len(a) != len(b) || farthest(a, b) > 1e-3 {
			t.Errorf("tile %v: the mesh reads as %d vertices, the mesh glb's as %d, up to %.4f m apart", tile, len(a), len(b), farthest(a, b))
		}
		if a, b := got.clouds[0], cloud.clouds[0]; len(a) != r.Splats || len(a) != len(b) || farthest(a, b) > 1e-3 {
			t.Errorf("tile %v: the cloud reads as %d splats of %d, the splat glb's as %d, up to %.4f m apart", tile, len(a), r.Splats, len(b), farthest(a, b))
		}
		if got.sigma == 0 || math.Abs(got.sigma-cloud.sigma) > 1e-6*cloud.sigma {
			t.Errorf("tile %v: the widest splat reads %.4f m wide, the splat glb's %.4f", tile, got.sigma, cloud.sigma)
		}
	}
	if mixed != 2 {
		t.Fatalf("%d tiles hold a mesh and splats, want the crowd's at levels 13 and 14", mixed)
	}
}

// decodedTile is a glb as nt3d's decoder reads it: the ECEF place of every
// vertex of each mesh and of every splat of each Gaussian cloud, and the
// widest axis of any splat.
type decodedTile struct {
	meshes, clouds [][][3]float64
	sigma          float64
}

// decodeTile reads a glb with nt3d's glTF decoder, which must not warn.
func decodeTile(t *testing.T, glb []byte) decodedTile {
	t.Helper()
	model, err := nt3dgltf.Decode(glb, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Warnings) != 0 {
		t.Errorf("warnings %q", model.Warnings)
	}
	var out decodedTile
	for _, o := range model.Objects {
		g := o.Geometry
		var places [][3]float64
		if g.PointStyle.Shape == nt3d.GaussianPoint && len(g.Points) > 0 && len(g.Indices) == 0 {
			for _, p := range g.Points {
				at := p.Position
				places = append(places, [3]float64{model.Origin.X + float64(at.X), model.Origin.Y + float64(at.Y), model.Origin.Z + float64(at.Z)})
				for _, axis := range p.GaussianAxes {
					out.sigma = max(out.sigma, vecLen(axis))
				}
			}
			out.clouds = append(out.clouds, places)
			continue
		}
		for _, v := range g.Vertices {
			at := v.Position
			places = append(places, [3]float64{model.Origin.X + float64(at.X), model.Origin.Y + float64(at.Y), model.Origin.Z + float64(at.Z)})
		}
		out.meshes = append(out.meshes, places)
	}
	return out
}

// farthest is the greatest distance between a point of a and the point of b
// in the same place of the list; the lists are as long as each other.
func farthest(a, b [][3]float64) float64 {
	d := 0.0
	for i := range a {
		d = max(d, math.Sqrt((a[i][0]-b[i][0])*(a[i][0]-b[i][0])+(a[i][1]-b[i][1])*(a[i][1]-b[i][1])+(a[i][2]-b[i][2])*(a[i][2]-b[i][2])))
	}
	return d
}
