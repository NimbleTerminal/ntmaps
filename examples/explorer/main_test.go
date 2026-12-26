package main

import (
	"context"
	"errors"
	"image"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	chart "github.com/NimbleMarkets/ntcharts3d"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile"
	picture "nimbleterminal.dev/ntpicture"
)

func fixture(t *testing.T) *model {
	t.Helper()
	l, err := newLoader("", true, city.Client{})
	if err != nil {
		t.Fatal(err)
	}
	m := initialModel(0, l, chart.Software, "", true)
	t.Cleanup(m.Close)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	return m
}
func press(s string) tea.KeyPressMsg { return tea.KeyPressMsg{Code: rune(s[0]), Text: s} }

// Execute only the loader branch of a Sequence. Tile HTTP and render commands
// are intentionally not executed in state-transition tests.
func loadReply(t *testing.T, cmd tea.Cmd) cityLoaded {
	t.Helper()
	for i := 0; i < 10; i++ {
		msg := cmd()
		if v, ok := msg.(cityLoaded); ok {
			return v
		}
		value := reflect.ValueOf(msg)
		if value.Kind() != reflect.Slice || value.Len() == 0 {
			t.Fatalf("no load branch: %T", msg)
		}
		cmd = value.Index(value.Len() - 1).Interface().(tea.Cmd)
	}
	t.Fatal("load command did not terminate")
	return cityLoaded{}
}
func enterCity(t *testing.T, m *model) {
	t.Helper()
	_, cmd := m.Update(press("v"))
	reply := loadReply(t, cmd)
	m.Update(reply)
	if m.loadErr != nil || m.loading || m.cityPane == nil {
		t.Fatalf("city load failed: %v", m.loadErr)
	}
}
func TestSwitchingPreservesGroundLocationAndReusesScene(t *testing.T) {
	m := fixture(t)
	lat, lon := m.mv.Center()
	enterCity(t, m)
	if m.mv.RenderMode() != 0 {
		t.Fatal("inactive 2D picture still Kitty")
	}
	pane := m.cityPane
	center := pane.Center()
	if math.Abs(center.Lat-lat) > 1e-6 || math.Abs(center.Lon-lon) > 1e-6 {
		t.Fatal("3D did not start at 2D center")
	}
	m.Update(press("w"))
	moved := pane.Center()
	if moved == center {
		t.Fatal("city did not move")
	}
	m.Update(press("v"))
	a, b := m.mv.Center()
	if math.Abs(a-moved.Lat) > 1e-7 || math.Abs(b-moved.Lon) > 1e-7 {
		t.Fatal("3D center did not reach 2D map")
	}
	m.Update(press("v"))
	if m.loading || m.cityPane != pane {
		t.Fatal("nearby view switch fetched/recreated geometry")
	}
}
func TestLateLoadsAndLeavingWhileLoading(t *testing.T) {
	m := fixture(t)
	enterCity(t, m)
	old := m.cityPane
	m.list.Select(1)
	m.syncMapToSelection()
	generation := m.request
	lat, lon := m.mv.Center()
	if !m.loading {
		t.Fatal("new place did not load")
	}
	m.Update(press("v"))
	a, b := m.mv.Center()
	if a != lat || b != lon {
		t.Fatal("leaving pending load restored the old city's center")
	}
	m.Update(cityLoaded{generation: generation, key: "old", err: errors.New("late")})
	if m.loadErr != nil || m.in3D || m.cityPane != old {
		t.Fatal("late result changed inactive view")
	}
	m.Update(press("v"))
	current := m.request
	m.Update(cityLoaded{generation: current - 1, err: errors.New("stale")})
	if m.loadErr != nil || !m.loading {
		t.Fatal("stale result replaced current request")
	}
	m.Update(cityLoaded{generation: current, err: errors.New("offline")})
	if !strings.Contains(m.View().Content, "Could not load") {
		t.Fatal("load failure is invisible")
	}
}
func TestFilteringAndLayout(t *testing.T) {
	m := fixture(t)
	m.Update(press("/"))
	m.Update(press("v"))
	if m.in3D || m.list.FilterState() != list.Filtering {
		t.Fatal("filter typing changed view")
	}
	m.list.ResetFilter()
	for _, size := range [][2]int{{100, 40}, {100, 20}, {80, 24}, {60, 20}, {120, 30}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := m.View().Content
		if lipgloss.Width(v) > size[0] || lipgloss.Height(v) > size[1] {
			L := m.layout()

			t.Fatalf("view %dx%d exceeds %v; layout=%+v list=%d detail=%d map=%d help=%d", lipgloss.Width(v), lipgloss.Height(v), size, L, lipgloss.Height(m.list.View()), lipgloss.Height(m.detailView(L.leftInnerW, L.detailInnerH)), lipgloss.Height(m.mv.View().Content), lipgloss.Height(m.help.View(m.keys)))
		}
	}
}
func TestReplacementCancelsAndShutdownRejectsLateLoad(t *testing.T) {
	m := fixture(t)
	started := make(chan context.Context, 1)
	m.loader.Fetch = func(ctx context.Context, b city.Bounds) (city.Dataset, error) {
		started <- ctx
		<-ctx.Done()
		return city.Dataset{}, ctx.Err()
	}
	m.in3D = true
	m.mv.SetLatLng(10, 10, 16)
	cmd := m.requestCity(false)
	done := make(chan cityLoaded, 1)
	go func() { done <- loadReply(t, cmd) }()
	var first context.Context
	select {
	case first = <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("fetch did not start")
	}
	if first.Err() != nil {
		t.Fatal("request canceled before replacement")
	}
	m.requestCity(false)
	var reply cityLoaded
	select {
	case reply = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("replacement did not cancel active fetch")
	}
	if first.Err() == nil {
		t.Fatal("active request was not canceled")
	}
	m.Update(press("q"))
	m.Update(reply)
	if !m.closed || m.cityPane != nil {
		t.Fatal("late result reopened closed app")
	}
}
func TestSharedTerminalSessionNotClosedByCity(t *testing.T) {
	for _, term := range []string{"dumb", "xterm-kitty"} {
		t.Run(term, func(t *testing.T) {
			for _, key := range []string{"TERM_PROGRAM", "KITTY_WINDOW_ID", "KITTY_INSTALLATION_DIR", "GHOSTTY_RESOURCES_DIR", "WEZTERM_EXECUTABLE", "WEZTERM_PANE", "TMUX"} {
				t.Setenv(key, "")
			}
			t.Setenv("TERM", term)
			m := fixture(t)
			enterCity(t, m)
			// Opening the city initializes discovery and may legitimately change
			// capability on a headless runner. Only Close must preserve this state.
			before := m.terminal.Snapshot()
			m.cityPane.Close()
			if after := m.terminal.Snapshot(); before != after {
				t.Fatalf("closing city altered shared terminal state: before=%+v after=%+v", before, after)
			}
			// Close leaves the snapshot intact even when it closes a session, so
			// also prove that the host can still update it and receive notifications.
			capability := picture.KittyCapabilitySupported
			if before.Kitty == capability {
				capability = picture.KittyCapabilityUnsupported
			}
			cmd := m.terminal.SetKittyCapability(capability)
			if cmd == nil {
				t.Fatal("shared terminal session stopped accepting updates")
			}
			msg, ok := cmd().(picture.TerminalSessionMsg)
			if !ok || msg.Session != m.terminal || msg.State.Kitty != capability {
				t.Fatalf("shared terminal session did not notify host: %#v", msg)
			}
		})
	}
}

func runGroundDrape(t *testing.T, cmd tea.Cmd) groundDraped {
	t.Helper()
	var found *groundDraped
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil || found != nil {
			return
		}
		msg := c()
		if gd, ok := msg.(groundDraped); ok {
			found = &gd
			return
		}
		v := reflect.ValueOf(msg)
		if v.IsValid() && v.Kind() == reflect.Slice {
			for i := 0; i < v.Len(); i++ {
				if sub, ok := v.Index(i).Interface().(tea.Cmd); ok {
					walk(sub)
				}
			}
		}
	}
	walk(cmd)
	if found == nil {
		t.Fatal("expected groundDraped command in batch")
	}
	return *found
}

func TestOfflineBundledGroundDrapeAndStyleControls(t *testing.T) {
	m := fixture(t)
	_, loadCmd := m.Update(press("v"))
	reply := loadReply(t, loadCmd)
	_, batchCmd := m.Update(reply)
	drapeMsg := runGroundDrape(t, batchCmd)
	if drapeMsg.err != nil || drapeMsg.drape == nil || drapeMsg.drape.Zoom != 18 {
		t.Fatalf("expected offline bundled Flatiron zoom-18 drape, got %+v err=%v", drapeMsg.drape, drapeMsg.err)
	}
	m.Update(drapeMsg)
	if !m.cityPane.GroundShowing() {
		t.Fatal("bundled ground drape not showing in 3D")
	}

	// Lowercase 's' remains backward camera flight in 3D, not style switch.
	beforeCenter := m.cityPane.Center()
	m.Update(press("s"))
	if m.style != 0 || m.cityPane.Center() == beforeCenter {
		t.Fatal("lowercase 's' in 3D must fly backward without changing style")
	}

	// 'm' toggles the 3D ground drape off and back on.
	m.Update(press("m"))
	if m.cityPane.GroundShowing() {
		t.Fatal("'m' did not hide 3D ground drape")
	}
	m.Update(press("m"))
	if !m.cityPane.GroundShowing() {
		t.Fatal("'m' did not restore 3D ground drape")
	}

	// Uppercase 'S' cycles map style in 3D; in offline mode, non-archived styles clear the drape without network I/O.
	m.Update(press("S"))
	if m.style != 1 || m.cityPane.GroundShowing() {
		t.Fatalf("expected style 1 with offline drape cleared, got style=%d showing=%v", m.style, m.cityPane.GroundShowing())
	}
}

func TestMapStylesOfferCartoOnlyWithAKey(t *testing.T) {
	names := func(key string) string {
		t.Setenv("CARTO_API_KEY", key)
		var all []string
		for _, s := range mapStyles() {
			all = append(all, s.name)
		}
		return strings.Join(all, ",")
	}
	if got, want := names(""), "OSM,Topo,Satellite,USGS WMTS"; got != want {
		t.Errorf("styles without a key = %s, want %s", got, want)
	}
	if got, want := names("k"), "OSM,Light,Dark,Topo,Satellite,USGS WMTS"; got != want {
		t.Errorf("styles with a key = %s, want %s", got, want)
	}
}

func TestOfflineBundledStamfordLoadsIn3D(t *testing.T) {
	m := fixture(t)
	m.list.Select(1)
	m.syncMapToSelection()
	enterCity(t, m)
	if !m.cached || len(m.cityPane.Scene.Buildings) < 90 {
		t.Fatalf("expected cached offline Stamford 3D scene, got cached=%v buildings=%d", m.cached, len(m.cityPane.Scene.Buildings))
	}
}

type testDEMSource struct{}

func (testDEMSource) Info() tile.Info {
	return tile.Info{Name: "test-dem", Attribution: "Test DEM", TileSize: 64, MaxZoom: 14}
}

func (testDEMSource) Tile(_ context.Context, id tile.ID) (image.Image, error) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	ox, oy := float64(id.X*64), float64(id.Y*64)
	for py := 0; py < 64; py++ {
		for px := 0; px < 64; px++ {
			lat, lng := tile.Unproject(ox+float64(px)+0.5, oy+float64(py)+0.5, id.Z, 64)
			elev := 20.0 + (lat-40.7415)*5000.0 + (lng+73.989)*3000.0
			img.SetNRGBA(px, py, tile.EncodeTerrariumPixel(elev))
		}
	}
	return img, nil
}

func TestTerrainToggleIn3DPreservesDrapeAndRestoresFlat(t *testing.T) {
	m := fixture(t)
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	m.demSource = testDEMSource{}
	m.demLocal = true

	_, loadCmd := m.Update(press("v"))
	reply := loadReply(t, loadCmd)
	_, batchCmd := m.Update(reply)
	drapeMsg := runGroundDrape(t, batchCmd)
	m.Update(drapeMsg)
	if m.cityPane.Scene.HasTerrain() {
		t.Fatal("expected flat ground before pressing T")
	}

	_, terrainCmd := m.Update(press("T"))
	if terrainCmd == nil {
		t.Fatal("expected terrain build command on T")
	}
	msg, ok := terrainCmd().(terrainBuilt)
	if !ok || msg.err != nil {
		t.Fatalf("terrain build failed: %#v", msg)
	}
	m.Update(msg)
	if !m.cityPane.Scene.HasTerrain() || !m.cityPane.GroundShowing() {
		t.Fatalf("expected draped 3D terrain scene, hasTerrain=%v showing=%v", m.cityPane.Scene.HasTerrain(), m.cityPane.GroundShowing())
	}
	if !strings.Contains(m.cityPane.View().Content, "OSM z18 + terrain") || !strings.Contains(m.View().Content, "· terrain") {
		t.Fatalf("expected terrain indicator in 3D HUD and footer:\n%s", m.View().Content)
	}

	// Pressing T again restores the flat ground mesh while keeping the drape.
	m.Update(press("T"))
	if m.cityPane.Scene.HasTerrain() || !m.cityPane.GroundShowing() {
		t.Fatalf("expected flat draped scene after second T, hasTerrain=%v showing=%v", m.cityPane.Scene.HasTerrain(), m.cityPane.GroundShowing())
	}
}

func runTerrainBuild(t *testing.T, cmd tea.Cmd) terrainBuilt {
	t.Helper()
	var found *terrainBuilt
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil || found != nil {
			return
		}
		msg := c()
		if tb, ok := msg.(terrainBuilt); ok {
			found = &tb
			return
		}
		v := reflect.ValueOf(msg)
		if v.IsValid() && v.Kind() == reflect.Slice {
			for i := 0; i < v.Len(); i++ {
				if sub, ok := v.Index(i).Interface().(tea.Cmd); ok {
					walk(sub)
				}
			}
		}
	}
	walk(cmd)
	if found == nil {
		t.Fatal("expected terrainBuilt command in batch")
	}
	return *found
}

func TestOfflineBundledHeidelbergHillsideAndRoofsIn3D(t *testing.T) {
	m := fixture(t)
	m.list.Select(2) // Heidelberg Castle
	m.syncMapToSelection()
	_, loadCmd := m.Update(press("v"))
	reply := loadReply(t, loadCmd)
	_, batchCmd := m.Update(reply)
	tb := runTerrainBuild(t, batchCmd)
	if tb.err != nil || !tb.scene.HasTerrain() {
		t.Fatalf("expected offline bundled 3D terrain for Heidelberg, err=%v", tb.err)
	}
	m.Update(tb)
	if !m.cityPane.Scene.HasTerrain() || len(m.cityPane.Scene.Buildings) < 350 {
		t.Fatalf("expected Heidelberg 3D hillside scene, hasTerrain=%v buildings=%d", m.cityPane.Scene.HasTerrain(), len(m.cityPane.Scene.Buildings))
	}
	shapes := map[city.RoofShape]int{}
	for _, b := range m.cityPane.Scene.Buildings {
		shapes[b.Height.RoofShape]++
	}
	if shapes[city.RoofGabled] < 40 || shapes[city.RoofSkillion] < 5 || shapes[city.RoofPyramidal] < 2 {
		t.Fatalf("expected rich pitched roofs in Heidelberg showcase, got %v", shapes)
	}
}
