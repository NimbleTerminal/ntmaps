package cityview

import (
	"bytes"
	"context"
	"math"
	"strings"
	"testing"

	"nimbleterminal.dev/nt3d"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	nt3dmesh "nimbleterminal.dev/nt3d/mesh"
	nt3dgltf "nimbleterminal.dev/nt3d/mesh/gltf"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	"nimbleterminal.dev/ntmaps/geoid"
	"nimbleterminal.dev/ntmaps/tile"
)

func bundledOBJ(t *testing.T) ([]byte, city.Scene) {
	t.Helper()
	d, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	scene, err := city.Build(d, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := WriteOBJ(&b, d, scene); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), scene
}

func TestWriteOBJIsDeterministic(t *testing.T) {
	a, _ := bundledOBJ(t)
	b, _ := bundledOBJ(t)
	if !bytes.Equal(a, b) {
		t.Fatal("two exports of the bundled neighborhood differ")
	}
	if !bytes.Contains(a, []byte("OpenStreetMap contributors")) {
		t.Fatal("export lacks the OSM attribution")
	}
}

func TestWriteOBJReadsBackInNt3d(t *testing.T) {
	data, scene := bundledOBJ(t)
	m, err := nt3dmesh.DecodeOBJ(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Warnings) > 0 {
		t.Fatalf("warnings: %v", m.Warnings)
	}
	buildings := map[string]bool{}
	var ground, roads, triangles int
	for _, o := range m.Objects {
		g := o.Geometry
		switch {
		case o.Name == "ground":
			ground++
			if len(g.Indices) != 6 {
				t.Fatalf("ground has %d indices", len(g.Indices))
			}
			for _, v := range g.Vertices {
				if v.Normal.Z < .99 || v.Color.R != groundColor.R {
					t.Fatalf("ground vertex %+v", v)
				}
			}
		case o.Name == "roads":
			roads += len(g.Indices) / 3
		case strings.HasPrefix(o.Name, "building "):
			buildings[o.Name] = true
			triangles += len(g.Indices) / 3
			for _, v := range g.Vertices {
				if v.Position.Z < -.01 {
					t.Fatalf("%s goes below ground: %+v", o.Name, v.Position)
				}
			}
		default:
			t.Fatalf("unexpected object %q", o.Name)
		}
	}
	ids := map[string]bool{}
	want := 0
	for _, b := range scene.Buildings {
		ids["building "+b.ID] = true
		want += len(b.Mesh.Indices) / 3
	}
	if ground != 1 || len(buildings) != len(ids) {
		t.Fatalf("ground=%d buildings=%d, want 1 and %d", ground, len(buildings), len(ids))
	}
	if roads == 0 {
		t.Fatalf("roads ribbon mesh exported 0 triangles for %d road segments", len(scene.Roads))
	}
	if triangles == 0 || triangles > want || triangles < want*99/100 {
		t.Fatalf("triangles=%d, scene has %d", triangles, want)
	}
}

// Faces carry no normals, so the reader derives them from winding. Every
// building triangle must wind the way its source normal points.
func TestWriteOBJWindingMatchesNormals(t *testing.T) {
	_, scene := bundledOBJ(t)
	for _, b := range scene.Buildings {
		v, ix := b.Mesh.Vertices, b.Mesh.Indices
		for i := 0; i+2 < len(ix); i += 3 {
			p, q, r := v[ix[i]].Position, v[ix[i+1]].Position, v[ix[i+2]].Position
			ux, uy, uz := q.X-p.X, q.Y-p.Y, q.Z-p.Z
			wx, wy, wz := r.X-p.X, r.Y-p.Y, r.Z-p.Z
			n := v[ix[i]].Normal
			if dot := (uy*wz-uz*wy)*n.X + (uz*wx-ux*wz)*n.Y + (ux*wy-uy*wx)*n.Z; dot < 0 {
				t.Fatalf("building %s triangle %d winds against its normal", b.ID, i/3)
			}
		}
	}
}

func TestWriteOBJExportsSubdividedTerrainMesh(t *testing.T) {
	d, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	proj := city.Projection{Origin: d.Bounds.Center()}
	scene, err := city.BuildWithOptions(d, city.DefaultHeightPolicy(), city.BuildOptions{
		TerrainGrid: 8,
		Elevation: func(c city.Coordinate) (float64, bool) {
			x, y := proj.Project(c)
			return 15.0 + 0.05*x - 0.04*y, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteOBJ(&buf, d, scene); err != nil {
		t.Fatal(err)
	}
	decoded, err := nt3dmesh.DecodeOBJ(buf.Bytes(), nil)
	if err != nil || len(decoded.Warnings) > 0 {
		t.Fatalf("DecodeOBJ terrain: err=%v warnings=%v", err, decoded.Warnings)
	}
	foundTerrain := false
	for _, o := range decoded.Objects {
		if o.Name == "ground" {
			foundTerrain = true
			if len(o.Geometry.Indices) != 6*8*8 {
				t.Fatalf("expected %d terrain indices, got %d", 6*8*8, len(o.Geometry.Indices))
			}
		}
	}
	if !foundTerrain {
		t.Fatal("missing ground object in terrain OBJ export")
	}
}

func TestWriteGLBIsDeterministicAndReadsBackInNt3d(t *testing.T) {
	d, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	scene, err := city.Build(d, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}

	var a, b bytes.Buffer
	if err := WriteGLB(&a, d, scene); err != nil {
		t.Fatal(err)
	}
	if err := WriteGLB(&b, d, scene); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("two GLB exports of the bundled neighborhood differ")
	}
	if !bytes.Contains(a.Bytes(), []byte("OpenStreetMap contributors")) {
		t.Fatal("GLB export lacks OpenStreetMap attribution")
	}

	model, err := nt3dgltf.Decode(a.Bytes(), nil)
	if err != nil {
		t.Fatalf("nt3dgltf.Decode: %v", err)
	}
	seen := map[string]int{}
	for _, o := range model.Objects {
		seen[o.Name] += len(o.Geometry.Indices) / 3
	}
	if seen["ground"] != 2 || seen["buildings"] < 1500 || seen["roads"] < 50 {
		t.Fatalf("unexpected decoded GLB triangle counts: %+v", seen)
	}

	// Verify >65534-vertex promotion to UNSIGNED_INT (5125) indices.
	var huge city.Mesh
	huge.Vertices = make([]city.Vertex, 66000)
	for i := range huge.Vertices {
		huge.Vertices[i] = city.Vertex{
			Position: city.Vec3{X: float64(i % 256), Y: float64(i / 256), Z: 1},
			Normal:   city.Vec3{Z: 1},
		}
	}
	huge.Indices = []uint32{0, 1, 65999}
	hugeGLB, err := bake.EncodeParts([]bake.Part{{Name: "huge", Mesh: huge}}, "test", "", "huge", nil)
	if err != nil {
		t.Fatalf("encodeGLBParts uint32: %v", err)
	}
	hugeModel, err := nt3dgltf.Decode(hugeGLB, nil)
	if err != nil || len(hugeModel.Objects) != 1 || len(hugeModel.Objects[0].Geometry.Indices) != 3 {
		t.Fatalf("decode uint32 GLB: objs=%d err=%v", len(hugeModel.Objects), err)
	}
}

func TestWrite3DTilesStreamsAndRefinesHeidelbergInNt3d(t *testing.T) {
	d, err := BundledHeidelberg()
	if err != nil {
		t.Fatal(err)
	}
	base, err := city.Build(d, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	demSrc, err := BundledTerrain()
	if err != nil {
		t.Fatal(err)
	}
	defer demSrc.Close()

	ctx := context.Background()
	loader := tile.NewLoader(tile.Options{})
	heidScene, err := BuildTerrainScene(ctx, d, base, demSrc, tile.DEMTerrarium, loader, 24)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := Write3DTiles(dir, d, heidScene, TilesetOptions{Copyright: demSrc.Info().Attribution}); err != nil {
		t.Fatalf("Write3DTiles: %v", err)
	}
	// Deterministic bake check.
	bakeA, err := Bake3DTiles(d, heidScene, TilesetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bakeB, err := Bake3DTiles(d, heidScene, TilesetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tileset.json", "coarse.glb", "nw.glb", "ne.glb", "sw.glb", "se.glb"} {
		fa, errA := bakeA.Open(name)
		fb, errB := bakeB.Open(name)
		if errA != nil || errB != nil {
			t.Fatalf("missing %s: errA=%v errB=%v", name, errA, errB)
		}
		var ba, bb bytes.Buffer
		_, _ = ba.ReadFrom(fa)
		_, _ = bb.ReadFrom(fb)
		_ = fa.Close()
		_ = fb.Close()
		if !bytes.Equal(ba.Bytes(), bb.Bytes()) {
			t.Fatalf("baked %s differs across runs", name)
		}
	}

	fetcher, rootURI, err := tiles3d.OpenTarget(dir, "test/1.0", "")
	if err != nil {
		t.Fatal(err)
	}
	ntScene := nt3d.NewScene()
	ts, err := nt3dtiles3dscene.Open(ctx, ntScene, fetcher, rootURI, nt3dtiles3dscene.Options{AtCenter: true})
	if err != nil {
		t.Fatalf("nt3dtiles3dscene.Open: %v", err)
	}
	defer ts.Close()

	far := nt3d.DefaultCamera()
	far.Projection = nt3d.Perspective
	far.Elevation, far.Azimuth, far.Distance = 38, -60, 3600
	if err := ts.Settle(ctx, far, 1280, 720); err != nil {
		t.Fatal(err)
	}
	if st := ts.Stats(); st.Selected != 1 || st.Resident != 1 || st.Failed != 0 {
		t.Fatalf("far LOD stats = %+v (%v), want coarse root alone", st, st.LastError)
	}

	near := far
	near.Distance = 240
	if err := ts.Settle(ctx, near, 1280, 720); err != nil {
		t.Fatal(err)
	}
	if st := ts.Stats(); st.Selected != 4 || st.Resident != 5 || st.Failed != 0 {
		t.Fatalf("near LOD stats = %+v (%v), want 4 quadrant leaf tiles replacing root", st, st.LastError)
	}
	credits := strings.Join(ts.Credits(), " | ")
	if !strings.Contains(credits, "OpenStreetMap contributors") {
		t.Fatalf("baked tileset missing OSM attribution: %q", credits)
	}

	// Verify tiles3dview's PlanGround + BuildGroundGeometry anchors DEM terrain
	// at true georeferenced Heidelberg elevation (~199 m at center, not valley 110 m),
	// above the ellipsoid as the export is: the DEM's height plus the geoid's.
	box, hasBox := ts.Bounds()
	plan := tiles3d.PlanGround(ts.Frame(), box, hasBox)
	if !plan.ValidGeo {
		t.Fatalf("invalid GroundPlan for baked Heidelberg: %+v", plan)
	}
	demGrid, err := tile.LoadDEM(ctx, plan.Bounds.South-0.0005, plan.Bounds.West-0.0005, plan.Bounds.North+0.0005, plan.Bounds.East+0.0005, tile.DEMOptions{
		Source:   demSrc,
		Loader:   loader,
		Encoding: tile.DEMTerrarium,
	})
	if err != nil {
		t.Fatal(err)
	}
	groundGeom := tiles3d.BuildGroundGeometry(plan, demGrid, 16, nil)
	midIdx := (16/2)*17 + (16 / 2)
	origin := plan.Origin()
	midVert := groundGeom.Vertices[midIdx].Position
	worldENU := nt3dmath.Vec3d{
		X: origin[0] + float64(midVert.X),
		Y: origin[1] + float64(midVert.Y),
		Z: origin[2] + float64(midVert.Z),
	}
	renderedGeo, err := plan.Frame.Geodetic(worldENU)
	if err != nil {
		t.Fatal(err)
	}
	wantSample, ok := demGrid.Sample(plan.CenterLat, plan.CenterLon)
	if !ok {
		t.Fatal("missing DEM sample at Heidelberg center")
	}
	sea := geoid.Height(plan.CenterLat, plan.CenterLon)
	if want := wantSample + sea - 0.15; math.Abs(renderedGeo.Height-want) > 0.25 {
		t.Fatalf("Heidelberg 3D Tiles ground height = %.2f m, want %.2f m (sample %.2f m, geoid %.2f m)", renderedGeo.Height, want, wantSample, sea)
	}
}
