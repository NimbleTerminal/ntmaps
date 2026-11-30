package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/nt3d"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	"nimbleterminal.dev/ntmaps/examples/internal/cityview"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	"nimbleterminal.dev/ntmaps/tile"
	picture "nimbleterminal.dev/ntpicture"
)

func TestTiles3DViewBundledSnapshotAndExport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stamford-tileset")
	if err := exportSample(dir); err != nil {
		t.Fatal(err)
	}
	fetcher, rootURI, err := tiles3d.OpenTarget(dir, "test/1.0", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	scene := nt3d.NewScene()
	tiles, err := nt3dtiles3dscene.Open(ctx, scene, fetcher, rootURI, nt3dtiles3dscene.Options{AtCenter: true})
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(ctx, cancel, scene, tiles, "stamford", nt3d.Software, picture.KittyMediumDirect)
	defer m.Close()

	if err := tiles.Settle(ctx, m.widget.Camera(), 640, 360); err != nil {
		t.Fatal(err)
	}
	if s := tiles.Stats(); s.Selected == 0 || s.Failed != 0 {
		t.Fatalf("the exported sample shows %d tiles, %d failed: %v", s.Selected, s.Failed, s.LastError)
	}
	img, actual, err := m.widget.Snapshot(320, 200)
	if err != nil || actual != nt3d.Software {
		t.Fatalf("snapshot failed: mode=%v err=%v", actual, err)
	}
	if img.Bounds().Dx() != 320 || img.Bounds().Dy() != 200 {
		t.Fatalf("unexpected image bounds %v", img.Bounds())
	}

	// Verify keyboard SSE coarsening and camera flight update selection cleanly.
	m.Update(tea.KeyPressMsg{Code: ']', Text: "]"})
	if got := tiles.MaxScreenSpaceError(); got != 32 {
		t.Fatalf("expected a threshold of 32 after ']', got %g", got)
	}
	// The threshold the header reads is the one just set, not the one the
	// next tick will bring.
	if got := m.stats.ScreenSpaceError; got != 32 {
		t.Fatalf("the header reads a threshold of %g after ']', want 32", got)
	}
	m.Update(tea.KeyPressMsg{Code: '[', Text: "["})
	if got := m.stats.ScreenSpaceError; got != 16 {
		t.Fatalf("the header reads a threshold of %g after '[', want 16", got)
	}

	// The tileset is asked for the picture's own size in pixels, as the last
	// frame drawn had it, not a guess from the terminal's cells.
	if w, h := m.viewport(); w != 320 || h != 200 {
		t.Fatalf("the viewport is %dx%d after a 320x200 frame", w, h)
	}

	// The widget's own keys reach it: o changes the projection, and g, which
	// takes the same path, turns the picture to glyphs (a test has no
	// terminal to show that on). r is not passed on, so a stray key cannot
	// start the camera turning.
	m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if got := m.widget.Camera().Projection; got != nt3d.Orthographic {
		t.Fatalf("'o' left the projection %v, want orthographic", got)
	}
	m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	if m.widget.Camera().AutoRotate {
		t.Fatal("'r' started the camera turning")
	}

	beforeOrigin := m.widget.Camera().Origin
	m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if m.widget.Camera().Origin == beforeOrigin {
		t.Fatal("'w' did not translate Camera.Origin in ENU meters")
	}
	if _, err := os.Stat(filepath.Join(dir, "tileset.json")); err != nil {
		t.Fatal(err)
	}
}

type syntheticTiles3DOrtho struct{}

func (syntheticTiles3DOrtho) Info() tile.Info {
	return tile.Info{Name: "test-ortho", Attribution: "Test Ortho Credit", TileSize: 256, MaxZoom: 18}
}

func (syntheticTiles3DOrtho) Tile(_ context.Context, id tile.ID) (image.Image, error) {
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	c := color.RGBA{R: uint8(60 + (id.X*41)%150), G: uint8(90 + (id.Y*67)%140), B: 175, A: 255}
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img, nil
}

func TestTiles3DViewGroundDrapeTerrainAndSourceValidation(t *testing.T) {
	for _, style := range []string{"", "slate", "osm", "light", "dark", "topo", "satellite", "usgs"} {
		_, _, show, _, cleanup, err := tiles3d.OpenGroundSource(style, "", "", "", "")
		if err != nil || !show {
			t.Fatalf("style %q failed: show=%v err=%v", style, show, err)
		}
		cleanup()
	}
	if _, _, show, _, cleanup, err := tiles3d.OpenGroundSource("none", "", "", "", ""); err != nil || show {
		cleanup()
		t.Fatalf("expected -ground none to hide ground, got show=%v err=%v", show, err)
	}
	if _, _, _, _, _, err := tiles3d.OpenGroundSource("satellite", "", "https://geo.example/wmts/{TileMatrix}/{TileRow}/{TileCol}", "", ""); err == nil {
		t.Fatal("accepted conflicting -ground and -wmts flags")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	scene := nt3d.NewScene()
	ts, err := nt3dtiles3dscene.Open(ctx, scene, nt3dtiles3d.FS(tiles3d.SampleFS()), "tileset.json", nt3dtiles3dscene.Options{Frame: tiles3d.SampleFrame()})
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(ctx, cancel, scene, ts, "Stamford", nt3d.Software, picture.KittyMediumDirect)
	defer m.Close()
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 36})
	if err := ts.Settle(ctx, m.widget.Camera(), 320, 200); err != nil {
		t.Fatal(err)
	}

	bundledDEM, err := cityview.BundledTerrain()
	if err != nil {
		t.Fatal(err)
	}
	defer bundledDEM.Close()
	m.demSource = bundledDEM

	snap := func() []byte {
		t.Helper()
		img, mode, err := m.widget.Snapshot(320, 200)
		if err != nil || mode != nt3d.Software {
			t.Fatalf("snapshot: mode=%v err=%v", mode, err)
		}
		return bytes.Clone(img.(*image.RGBA).Pix)
	}

	slatePix := snap()

	drape, err := tiles3d.RenderGround(ctx, m.groundPlan.Bounds, syntheticTiles3DOrtho{}, m.tileLoader, "Ortho")
	if err != nil {
		t.Fatal(err)
	}
	m.drape = drape
	m.applyGroundScene()
	drapedPix := snap()
	if bytes.Equal(slatePix, drapedPix) {
		t.Fatal("draped orthoimagery did not alter rendered 3D Tiles scene")
	}
	if view := m.View().Content; !strings.Contains(view, "ground: Ortho") || !strings.Contains(view, "Test Ortho Credit") {
		t.Fatalf("missing ground label or attribution in HUD:\n%s", view)
	}

	// 'm' hides and restores the ground mesh.
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if m.showGround || !strings.Contains(m.View().Content, "ground: hidden") {
		t.Fatal("'m' did not hide ground mesh")
	}
	hiddenPix := snap()
	if bytes.Equal(drapedPix, hiddenPix) {
		t.Fatal("hiding ground mesh did not change rendered scene")
	}
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if !m.showGround || !bytes.Equal(drapedPix, snap()) {
		t.Fatal("second 'm' did not restore draped ground")
	}

	// 'T' loads offline Stamford DEM terrain onto the ground mesh and 'T' again flattens it.
	_, demCmd := m.Update(tea.KeyPressMsg{Code: 'T', Text: "T"})
	if demCmd == nil {
		t.Fatal("expected DEM load command on 'T'")
	}
	demMsg := demCmd()
	m.Update(demMsg)
	if !m.useTerrain || m.demGrid == nil || !strings.Contains(m.View().Content, "+ terrain") {
		t.Fatalf("expected 3D terrain active in HUD:\n%s", m.View().Content)
	}
	if bytes.Equal(drapedPix, snap()) {
		t.Fatal("3D DEM terrain did not alter ground surface")
	}
	m.Update(tea.KeyPressMsg{Code: 'T', Text: "T"})
	if m.useTerrain || strings.Contains(m.View().Content, "+ terrain") {
		t.Fatal("second 'T' did not return to flat ground")
	}
}
