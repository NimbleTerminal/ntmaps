package cityview

import (
	"bytes"
	"strings"
	"testing"

	nt3dmesh "nimbleterminal.dev/nt3d/mesh"
	"nimbleterminal.dev/ntmaps/city"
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
