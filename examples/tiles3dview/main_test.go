package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/nt3d"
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

	mgr, err := tiles3d.Open(ctx, nt3d.NewScene(), fetcher, rootURI, tiles3d.Options{MaxSSE: 16})
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(ctx, cancel, mgr, "stamford", nt3d.Software, picture.KittyMediumDirect)
	defer m.Close()

	if err := mgr.LoadSync(ctx, m.widget.Camera(), 360); err != nil {
		t.Fatal(err)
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
	if mgr.MaxSSE != 32 {
		t.Fatalf("expected MaxSSE=32 after ']', got %g", mgr.MaxSSE)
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
