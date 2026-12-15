package main

import (
	"context"
	"io"
	"os"
	"strconv"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/nt3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	picture "nimbleterminal.dev/ntpicture"
)

// TestScriptedSession flies the viewer through a real Bubble Tea program
// with no terminal: the widget, the GPU renderer and the picture's encoding
// all run, the output is thrown away, and wheel, key and drag messages
// arrive at the rates a person makes them. It is a measurement, not a
// check, and runs only when asked:
//
//	NT_KITTY=1 TILES3DVIEW_SCRIPT_TILESET=http://127.0.0.1:18095/v1/geo/3dtiles/buildings/tileset.json \
//	TILES3DVIEW_SCRIPT_FOCUS=40.7580,-73.9855 TILES3DVIEW_SCRIPT_TRACE=/tmp/fly.ndjson \
//	go test ./tiles3dview -run TestScriptedSession -count=1 -v
//
// NT_KITTY=1 makes the picture encode Kitty graphics as it would for a
// terminal that takes them; without it the picture is glyphs. The trace's
// summary is printed. TILES3DVIEW_SCRIPT_WORKERS and
// TILES3DVIEW_SCRIPT_SPLAT_BUDGET set the tileset's options, as -workers
// and -splat-budget do.
func TestScriptedSession(t *testing.T) {
	target := os.Getenv("TILES3DVIEW_SCRIPT_TILESET")
	file := os.Getenv("TILES3DVIEW_SCRIPT_TRACE")
	if target == "" || file == "" {
		t.Skip("set TILES3DVIEW_SCRIPT_TILESET and TILES3DVIEW_SCRIPT_TRACE to fly a scripted session")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	opts := nt3dtiles3dscene.Options{AtCenter: true}
	opts.Workers, _ = strconv.Atoi(os.Getenv("TILES3DVIEW_SCRIPT_WORKERS"))
	opts.SplatBudget, _ = strconv.Atoi(os.Getenv("TILES3DVIEW_SCRIPT_SPLAT_BUDGET"))
	focusExtent := 0.0
	if focus := os.Getenv("TILES3DVIEW_SCRIPT_FOCUS"); focus != "" {
		lat, lon, err := parseFocus(focus)
		if err != nil {
			t.Fatal(err)
		}
		opts.Frame, opts.AtCenter, focusExtent = focusFrame(lat, lon), false, 2000
	}
	fetcher, rootURI, err := tiles3d.OpenTarget(target, demorun.UserAgent, "")
	if err != nil {
		t.Fatal(err)
	}
	trace := tiles3d.NewTrace(map[string]any{
		"tileset": target, "renderer": "gpu", "scripted": true, "kitty": os.Getenv("NT_KITTY"),
		"workers": opts.Workers, "splat_budget": opts.SplatBudget,
	})
	fetcher = trace.Fetcher(fetcher)
	opts.OnTileLoaded, opts.OnTileUnloaded = trace.TileLoaded, trace.TileUnloaded

	scene := nt3d.NewScene()
	if opts.SplatBudget > 0 {
		scene.SetSplatBudget(opts.SplatBudget)
	}
	tiles, err := nt3dtiles3dscene.Open(ctx, scene, fetcher, rootURI, opts)
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(ctx, cancel, scene, tiles, "scripted", nt3d.WebGPU, picture.KittyMediumDirect, focusExtent)
	defer m.Close()
	m.trace = trace

	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 50), tea.WithoutSignals())
	go func() {
		const x, y = 60, 20
		every := func(n int, rate float64, msg func(i int) tea.Msg) {
			for i := range n {
				p.Send(msg(i))
				time.Sleep(time.Duration(float64(time.Second) / rate))
			}
		}
		wheel := func(b tea.MouseButton) func(int) tea.Msg {
			return func(int) tea.Msg { return tea.MouseWheelMsg{X: x, Y: y, Button: b} }
		}
		key := func(code rune, text string) func(int) tea.Msg {
			return func(int) tea.Msg { return tea.KeyPressMsg{Code: code, Text: text} }
		}
		time.Sleep(3 * time.Second)
		every(40, 12, wheel(tea.MouseWheelDown)) // out, about 67 times as far
		time.Sleep(500 * time.Millisecond)
		every(48, 12, wheel(tea.MouseWheelUp)) // and in again, closer than before
		time.Sleep(500 * time.Millisecond)
		every(90, 30, key(tea.KeyRight, "")) // a held arrow key
		time.Sleep(500 * time.Millisecond)
		every(60, 30, key('w', "w")) // a held flight key
		time.Sleep(500 * time.Millisecond)
		p.Send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		every(90, 30, func(i int) tea.Msg { return tea.MouseMotionMsg{X: x + i + 1, Y: y, Button: tea.MouseLeft} })
		p.Send(tea.MouseReleaseMsg{X: x + 90, Y: y, Button: tea.MouseLeft})
		time.Sleep(1500 * time.Millisecond)
		p.Send(tea.KeyPressMsg{Code: 'q', Text: "q"})
	}()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if err := trace.Close(file, os.Stdout); err != nil {
		t.Fatal(err)
	}
}
