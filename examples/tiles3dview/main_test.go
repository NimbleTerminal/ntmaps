package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/nt3d"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	"nimbleterminal.dev/ntmaps/examples/internal/cityview"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	"nimbleterminal.dev/ntmaps/geoid"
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
	m := newModel(ctx, cancel, scene, tiles, "stamford", nt3d.Software, picture.KittyMediumDirect, 0)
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

// -focus is lat,lon in decimal degrees on the Earth; anything else is
// refused with an error naming the flag.
func TestParseFocus(t *testing.T) {
	for _, tc := range []struct {
		in       string
		lat, lon float64
	}{
		{"41.0534,-73.5387", 41.0534, -73.5387},
		{" 52.0116 , 4.3571 ", 52.0116, 4.3571},
		{"-90,180", -90, 180},
	} {
		lat, lon, err := parseFocus(tc.in)
		if err != nil || lat != tc.lat || lon != tc.lon {
			t.Fatalf("parseFocus(%q) = %g, %g, %v; want %g, %g", tc.in, lat, lon, err, tc.lat, tc.lon)
		}
	}
	for _, bad := range []string{"", "41.05", "41.05,", ",-73.5", "41.05,-73.5,0", "41.05 -73.5", "north,west", "90.5,0", "-91,0", "0,180.5", "0,-181", "NaN,0", "0,Inf"} {
		if _, _, err := parseFocus(bad); err == nil || !strings.Contains(err.Error(), "-focus") {
			t.Fatalf("parseFocus(%q) = %v, want an error naming -focus", bad, err)
		}
	}
}

// -ground-extent is a half-width the ground planner supports: more than 0
// and at most 2500 m. Anything else is refused with an error naming the
// flag.
func TestCheckGroundExtent(t *testing.T) {
	for _, ok := range []float64{0.5, 2000, 2500} {
		if err := checkGroundExtent(ok); err != nil {
			t.Fatalf("checkGroundExtent(%g) = %v", ok, err)
		}
	}
	for _, bad := range []float64{0, -5, 2500.5, 1e7, math.Inf(1), math.NaN()} {
		if err := checkGroundExtent(bad); err == nil || !strings.Contains(err.Error(), "-ground-extent") {
			t.Fatalf("checkGroundExtent(%g) = %v, want an error naming -ground-extent", bad, err)
		}
	}
}

// A tileset whose root region spans more than 10 degrees, such as a
// world-wide one whose middle is the Earth's centre, is not opened around
// its middle: the viewer asks for -focus instead.
func TestWideRootNeedsFocus(t *testing.T) {
	region := func(west, south, east, north float64) nt3dtiles3d.Fetcher {
		r := math.Pi / 180
		doc := fmt.Sprintf(`{"asset":{"version":"1.1"},"geometricError":1000,"root":{"boundingVolume":{"region":[%g,%g,%g,%g,-500,9000]},"geometricError":100,"refine":"ADD"}}`,
			west*r, south*r, east*r, north*r)
		return nt3dtiles3d.FS(fstest.MapFS{"tileset.json": {Data: []byte(doc)}})
	}
	for _, tc := range []struct {
		name  string
		fetch nt3dtiles3d.Fetcher
		wide  bool
	}{
		{"the whole world", region(-180, -90, 180, 90), true},
		{"9 degrees square", region(0, 40, 9, 49), false},
		{"11 degrees across the antimeridian", region(175, -10, -174, -5), true},
		{"12 degrees of latitude", region(4, 40, 6, 52), true},
		{"the bundled sample", nt3dtiles3d.FS(tiles3d.SampleFS()), false},
	} {
		err := checkRootSpan(context.Background(), tc.fetch, "tileset.json")
		if tc.wide && (err == nil || !strings.Contains(err.Error(), "-focus")) {
			t.Fatalf("%s: %v, want a hint naming -focus", tc.name, err)
		}
		if !tc.wide && err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

// -focus opens a tileset in a frame on the geoid at the place: the ground
// is a square of -ground-extent around it, at true heights, and the camera
// looks at it from 1.5 km. Without -focus both fit the tileset's root.
func TestFocusFramesGroundAndCamera(t *testing.T) {
	const lat, lon = 41.0534, -73.5387
	frame := focusFrame(lat, lon)
	if want := geoid.Height(lat, lon); frame.Origin.Lat != lat || frame.Origin.Lon != lon || frame.Origin.Height != want {
		t.Fatalf("the focus frame's origin is %+v, want %g, %g on the geoid at %.2f m", frame.Origin, lat, lon, want)
	}
	open := func(o nt3dtiles3dscene.Options, focusExtent float64) *model {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		scene := nt3d.NewScene()
		ts, err := nt3dtiles3dscene.Open(ctx, scene, nt3dtiles3d.FS(tiles3d.SampleFS()), "tileset.json", o)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		m := newModel(ctx, cancel, scene, ts, "test", nt3d.Software, picture.KittyMediumDirect, focusExtent)
		t.Cleanup(func() { _ = m.Close() })
		return m
	}

	m := open(nt3dtiles3dscene.Options{Frame: frame}, 1200)
	if want := tiles3d.PlanGroundAt(frame, 1200); m.groundPlan != want {
		t.Fatalf("the ground plan is %+v, want %+v", m.groundPlan, want)
	}
	if cam := m.widget.Camera(); cam.Distance != 1500 || cam.Origin != [3]float64{} || cam.Target != (nt3dmath.Vec3{}) || m.initialCam.Distance != 1500 {
		t.Fatalf("the camera looks at %v + %v from %g m (reset %g m), want the frame's origin from 1500 m", cam.Origin, cam.Target, cam.Distance, m.initialCam.Distance)
	}

	fitted := open(nt3dtiles3dscene.Options{Frame: tiles3d.SampleFrame()}, 0)
	if fitted.groundPlan.Ellipsoidal || fitted.groundPlan.Extent == 1200 || fitted.widget.Camera().Distance == 1500 {
		t.Fatalf("without -focus the ground %+v and camera %+v do not fit the root", fitted.groundPlan, fitted.widget.Camera())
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

func TestGroundStylesOfferCartoOnlyWithAKey(t *testing.T) {
	names := func() (all []string) {
		for _, s := range tiles3d.Styles() {
			all = append(all, s.Name)
		}
		return all
	}
	t.Setenv("CARTO_API_KEY", "")
	if got, want := strings.Join(names(), ","), "OSM,Topo,Satellite,USGS WMTS"; got != want {
		t.Errorf("styles without a key = %s, want %s", got, want)
	}
	for _, style := range []string{"light", "dark"} {
		_, _, _, _, cleanup, err := tiles3d.OpenGroundSource(style, "", "", "", "")
		cleanup()
		if !errors.Is(err, tile.ErrKeyRequired) || !strings.Contains(err.Error(), "CARTO_API_KEY") {
			t.Errorf("-ground %s without a key: %v, want ErrKeyRequired naming CARTO_API_KEY", style, err)
		}
	}
	t.Setenv("CARTO_API_KEY", "k")
	if got, want := strings.Join(names(), ","), "OSM,Light,Dark,Topo,Satellite,USGS WMTS"; got != want {
		t.Errorf("styles with a key = %s, want %s", got, want)
	}
	for _, style := range []string{"osm", "light", "dark", "topo", "satellite", "usgs"} {
		_, label, _, idx, cleanup, err := tiles3d.OpenGroundSource(style, "", "", "", "")
		cleanup()
		if err != nil || !strings.HasPrefix(strings.ToLower(label), style) || tiles3d.Styles()[idx].Name != label {
			t.Errorf("-ground %s opened %q at %d: %v", style, label, idx, err)
		}
	}
}

func TestTiles3DViewGroundDrapeTerrainAndSourceValidation(t *testing.T) {
	t.Setenv("CARTO_API_KEY", "k")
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
	m := newModel(ctx, cancel, scene, ts, "Stamford", nt3d.Software, picture.KittyMediumDirect, 0)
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

// The camera flags change the viewer's initial camera: -distance when given,
// -azimuth and -elevation always, the elevation held to ±88 degrees, and
// everything else, such as where the camera looks, as it was.
func TestFlagCamera(t *testing.T) {
	base := viewCamera()
	base.Origin = [3]float64{10, 20, 30}
	base.Distance = 1234
	tests := []struct {
		name                           string
		distance, azimuth, elevation   float64
		wantDistance, wantAz, wantElev float64
	}{
		{"defaults keep the camera", 0, defaultAzimuth, defaultElevation, 1234, -58, 36},
		{"distance", 800, defaultAzimuth, defaultElevation, 800, -58, 36},
		{"angles", 0, 30, 10, 1234, 30, 10},
		{"all three", 500, 120, -20, 500, 120, -20},
		{"elevation clamped above", 0, 0, 120, 1234, 0, 88},
		{"elevation clamped below", 0, 0, -120, 1234, 0, -88},
		{"negative distance is ignored", -5, 0, 0, 1234, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := flagCamera(base, tc.distance, tc.azimuth, tc.elevation)
			if got.Distance != tc.wantDistance || got.Azimuth != tc.wantAz || got.Elevation != tc.wantElev {
				t.Errorf("distance %g, azimuth %g, elevation %g; want %g, %g, %g", got.Distance, got.Azimuth, got.Elevation, tc.wantDistance, tc.wantAz, tc.wantElev)
			}
			if got.Origin != base.Origin || got.FOV != base.FOV || got.Projection != base.Projection {
				t.Errorf("origin, field of view or projection changed: %+v, was %+v", got, base)
			}
		})
	}
}

// With -trace every message through the viewer is a recorded cycle, named
// for what it was, with the camera's step and the tileset's update timed;
// the snapshot's settle and render are cycles too.
func TestTiles3DViewTrace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	trace := tiles3d.NewTrace(map[string]any{"tileset": "sample"})
	scene := nt3d.NewScene()
	tiles, err := nt3dtiles3dscene.Open(ctx, scene, trace.Fetcher(nt3dtiles3d.FS(tiles3d.SampleFS())), "tileset.json",
		nt3dtiles3dscene.Options{Frame: tiles3d.SampleFrame(), OnTileLoaded: trace.TileLoaded, OnTileUnloaded: trace.TileUnloaded})
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(ctx, cancel, scene, tiles, "stamford", nt3d.Software, picture.KittyMediumDirect, 0)
	defer m.Close()
	m.trace = trace

	if err := snapshotSettle(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m.Update(streamMsg{})
	m.Update(tea.MouseMotionMsg{})
	m.Update(struct{ odd int }{})
	m.View()
	for msg, want := range map[tea.Msg]string{picture.PresentedMsg{}: "presented", tea.WindowSizeMsg{}: "resize", groundLoadedMsg{}: "ground", tea.MouseWheelMsg{}: "mouse"} {
		if got, _ := traceCause(msg); got != want {
			t.Errorf("traceCause(%T) = %q, want %q", msg, got, want)
		}
	}

	file := filepath.Join(t.TempDir(), "trace.ndjson")
	var summary bytes.Buffer
	if err := trace.Close(file, &summary); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var frames []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if e["kind"] == "frame" {
			frames = append(frames, e)
		}
	}
	if len(frames) != 5 {
		t.Fatalf("%d cycles recorded, want 5:\n%s", len(frames), data)
	}
	if f := frames[0]; f["cause"] != "settle" || f["followed"] != true || f["resident"].(float64) < 1 {
		t.Errorf("settle: %v", f)
	}
	// The key moves the camera aimed at by its whole step; the widget, idle,
	// is given a camera part of the way there, and the tileset follows it.
	if f := frames[1]; f["cause"] != "key" || f["detail"] != "right" || f["moved"] != true || f["d_azimuth"] != 5.0 ||
		f["followed"] != true || f["pushed"] != true || !(f["lag_degrees"].(float64) > 0 && f["lag_degrees"].(float64) < 5) {
		t.Errorf("key: %v", f)
	}
	if f := frames[2]; f["cause"] != "tick" || f["followed"] != true || f["moved"] != false || f["moving"] != true {
		t.Errorf("tick: %v", f)
	}
	if f := frames[3]; f["cause"] != "mouse" || f["detail"] != "motion" {
		t.Errorf("mouse: %v", f)
	}
	if f := frames[4]; f["cause"] != "other" || !strings.Contains(f["detail"].(string), "odd") {
		t.Errorf("other: %v", f)
	}
	if !strings.Contains(summary.String(), "1 camera steps") {
		t.Errorf("summary:\n%s", summary.String())
	}
}
