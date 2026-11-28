package tiles3d

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"nimbleterminal.dev/nt3d"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
)

// The bundled sample is a tileset nt3d reads and streams: from far off only
// its coarse root is drawn, and up close its four quadrants take the root's
// place, with nothing failing on the way.
func TestSampleTilesetRefinesFromRootToQuadrants(t *testing.T) {
	ctx := context.Background()
	scene := nt3d.NewScene()
	ts, err := nt3dtiles3dscene.Open(ctx, scene, nt3dtiles3d.FS(SampleFS()), "tileset.json", nt3dtiles3dscene.Options{Frame: SampleFrame()})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()

	far := nt3d.DefaultCamera()
	far.Projection = nt3d.Perspective
	far.Elevation, far.Azimuth, far.Distance = 40, -60, 2800
	if err := ts.Settle(ctx, far, 1280, 720); err != nil {
		t.Fatal(err)
	}
	if s := ts.Stats(); s.Selected != 1 || s.Resident != 1 || s.Failed != 0 {
		t.Fatalf("from 2.8 km: %+v (%v), want the coarse root alone", s, s.LastError)
	}

	near := far
	near.Distance = 260
	if err := ts.Settle(ctx, near, 1280, 720); err != nil {
		t.Fatal(err)
	}
	if s := ts.Stats(); s.Selected != 4 || s.Resident != 5 || s.Failed != 0 {
		t.Fatalf("from 260 m: %+v (%v), want the four quadrants in the root's place", s, s.LastError)
	}
	if credits := ts.Credits(); len(credits) == 0 {
		t.Fatal("the sample carries no credit")
	}
}

// A tileset is named by a directory, by its tileset.json, or by a URL; a
// URL's requests carry the user agent, and the token only where it is safe.
func TestOpenTarget(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tileset.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{dir, filepath.Join(dir, "tileset.json")} {
		fetch, uri, err := OpenTarget(target, "test/1.0", "")
		if err != nil || uri != "tileset.json" {
			t.Fatalf("%s: uri %q, %v", target, uri, err)
		}
		if data, err := fetch.Fetch(context.Background(), uri); err != nil || string(data) != "{}" {
			t.Fatalf("%s: %q, %v", target, data, err)
		}
	}
	if _, _, err := OpenTarget(filepath.Join(dir, "missing"), "", ""); err == nil {
		t.Fatal("a missing path was opened")
	}
	fetch, uri, err := OpenTarget("https://tiles.example/city/tileset.json", "test/1.0", "secret")
	if err != nil || uri != "https://tiles.example/city/tileset.json" {
		t.Fatalf("uri %q, %v", uri, err)
	}
	prepare := fetch.(*nt3dtiles3d.HTTP).Prepare
	for target, want := range map[string]string{"https://tiles.example/city/0.glb": "Bearer secret", "https://other.example/0.glb": ""} {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		prepare(req)
		if req.Header.Get("User-Agent") != "test/1.0" || req.Header.Get("Authorization") != want {
			t.Fatalf("%s: user agent %q, authorization %q", target, req.Header.Get("User-Agent"), req.Header.Get("Authorization"))
		}
	}
}

func TestNTCloudTilesetURLAndGroundMesh(t *testing.T) {
	u, err := NTCloudTilesetURL("https://geo.example/v1/geo/", "stamford-2026")
	if err != nil || u != "https://geo.example/v1/geo/3dtiles/stamford-2026/tileset.json" {
		t.Fatalf("NTCloudTilesetURL = %q, %v", u, err)
	}
	for _, bad := range []string{"", "..", "a/b", "a\\b", "id?x=1", "id#frag", "two words"} {
		if _, err := NTCloudTilesetURL("", bad); err == nil {
			t.Fatalf("accepted unsafe tileset id %q", bad)
		}
	}

	ctx := context.Background()
	scene := nt3d.NewScene()
	ts, err := nt3dtiles3dscene.Open(ctx, scene, nt3dtiles3d.FS(SampleFS()), "tileset.json", nt3dtiles3dscene.Options{Frame: SampleFrame()})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()

	box, ok := ts.Bounds()
	plan := PlanGround(ts.Frame(), box, ok)
	if !plan.ValidGeo || plan.Extent < 250 {
		t.Fatalf("invalid GroundPlan: %+v", plan)
	}
	geom := BuildGroundGeometry(plan, nil, 16, nil)
	id, err := scene.SetGeometry("ground", geom)
	if err != nil {
		t.Fatal(err)
	}
	if err := scene.SetNodeOrigin(id, plan.Origin()); err != nil {
		t.Fatal(err)
	}
}
