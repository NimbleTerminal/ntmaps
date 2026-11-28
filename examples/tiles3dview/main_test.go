package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/nt3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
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
