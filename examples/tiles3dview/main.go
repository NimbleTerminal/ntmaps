// tiles3dview streams an OGC 3D Tiles 1.1 tileset into an nt3d/widget scene
// in WGS84 local ENU meters, through nt3d/tiles3d and nt3d/tiles3d/scene.
// Without -tileset or -tileset-id, it opens a bundled multi-LOD downtown
// Stamford, CT tileset offline.
package main

import (
	"context"
	"flag"
	"fmt"
	"image/color"
	"image/png"
	"io/fs"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"nimbleterminal.dev/nt3d"
	nt3dgeo "nimbleterminal.dev/nt3d/geo"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	nt3dwidget "nimbleterminal.dev/nt3d/widget"
	"nimbleterminal.dev/ntmaps/examples/internal/cityview"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	"nimbleterminal.dev/ntmaps/geoid"
	"nimbleterminal.dev/ntmaps/tile"
	picture "nimbleterminal.dev/ntpicture"
)

// streamMsg is the tick on which the tileset is due to follow the camera:
// it does at the end of the cycle if the widget is idle, and when the frame
// under way has been shown if not.
type streamMsg struct{}

func streamTick() tea.Cmd {
	return tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg { return streamMsg{} })
}

type groundLoadedMsg struct {
	generation uint64
	styleIdx   int
	drape      *tiles3d.GroundDrape
	err        error
}

type demLoadedMsg struct {
	generation uint64
	dem        *tile.DEMGrid
	err        error
}

type model struct {
	ctx         context.Context
	cancel      context.CancelFunc
	scene       *nt3d.Scene
	widget      *nt3dwidget.Model
	tiles       *nt3dtiles3dscene.Tileset
	stats       nt3dtiles3dscene.Stats
	label       string
	initialCam  nt3d.Camera
	lastErr     error
	picked      string // what was last clicked, "" for nothing
	width       int
	height      int
	tileLoader  *tile.Loader
	groundPlan  tiles3d.GroundPlan
	groundNode  nt3d.NodeID
	showGround  bool
	drape       *tiles3d.GroundDrape
	styleIdx    int
	drapeGen    uint64
	drapeCancel context.CancelFunc
	demGrid     *tile.DEMGrid
	useTerrain  bool
	terrainGrid int
	demSource   tile.Source
	demEncoding tile.DEMEncoding
	geoURL      string
	demGen      uint64
	demCancel   context.CancelFunc
	// The size in pixels of the last frame drawn, noted where the frame is
	// made; zero until there is one.
	frameWidth  atomic.Int64
	frameHeight atomic.Int64
	// target is the camera the input aims at, and shown the one the widget
	// was last given, on its way there (motion.go). lastPush is when it was
	// given, zero at rest; followDue says the tileset is to follow the
	// camera when the widget next comes idle, and lastFollow when it last
	// did. now is the clock, a test's own when it has one.
	target, shown        nt3d.Camera
	lastPush, lastFollow time.Time
	followDue, quitting  bool
	pushes               int // cameras given to the widget in all
	now                  func() time.Time
	// The widget's size in cells, and a drag of the mouse over it.
	viewWidth, viewHeight int
	drag, dragged         bool
	dragX, dragY          int
	// trace is nil unless -trace is given. followTime is how long the
	// tileset's updates took in the cycle under way, pushed whether the
	// widget was given a camera in it, and traceCam the target camera as the
	// cycle before left it.
	trace      *tiles3d.Trace
	followTime time.Duration
	followed   bool
	pushed     bool
	traceCam   nt3d.Camera
}

// newModel shows tiles in the viewer. With focusExtent zero the ground and
// the first camera fit the tileset's root; with focusExtent positive
// (-focus) the ground is a square of that half-width around the frame's
// origin, and the camera looks at the origin from 1.5 km.
func newModel(ctx context.Context, cancel context.CancelFunc, scene *nt3d.Scene, tiles *nt3dtiles3dscene.Tileset, label string, mode nt3d.RenderMode, medium picture.KittyMedium, focusExtent float64) *model {
	var cam nt3d.Camera
	var plan tiles3d.GroundPlan
	if focusExtent > 0 {
		cam, plan = focusCamera(), tiles3d.PlanGroundAt(tiles.Frame(), focusExtent)
	} else {
		box, hasBox := tiles.Bounds()
		cam, plan = defaultCameraFor(tiles), tiles3d.PlanGround(tiles.Frame(), box, hasBox)
	}
	tileDir := ""
	if runtime.GOOS != "js" {
		tileDir = tile.DefaultDir()
	}
	m := &model{
		ctx:         ctx,
		cancel:      cancel,
		scene:       scene,
		tiles:       tiles,
		label:       label,
		initialCam:  cam,
		width:       90,
		height:      30,
		tileLoader:  tile.NewLoader(tile.Options{Dir: tileDir}),
		groundPlan:  plan,
		showGround:  true,
		styleIdx:    -1,
		terrainGrid: 32,
		geoURL:      demorun.GeoURL(),
		now:         time.Now,
		viewWidth:   90,
		viewHeight:  26,
	}
	m.applyGroundScene()
	m.widget = nt3dwidget.New(
		scene,
		90, 26,
		nt3dwidget.WithRenderMode(mode),
		nt3dwidget.WithGPUFailure(nt3dwidget.FallBackOnGPUFailure),
		nt3dwidget.WithKittyMedium(medium),
		nt3dwidget.WithBackground(color.RGBA{R: 18, G: 27, B: 38, A: 255}),
		nt3dwidget.WithCamera(cam),
		nt3dwidget.WithFrameDecorator(func(f *nt3d.Frame) {
			m.frameWidth.Store(int64(f.Width))
			m.frameHeight.Store(int64(f.Height))
		}),
	)
	m.shown = m.widget.Camera()
	m.target = m.shown
	return m
}

func (m *model) applyGroundScene() {
	if !m.showGround {
		if m.groundNode != 0 {
			_ = m.scene.SetVisible(m.groundNode, false)
		}
		return
	}
	var activeDEM *tile.DEMGrid
	if m.useTerrain {
		activeDEM = m.demGrid
	}
	geom := tiles3d.BuildGroundGeometry(m.groundPlan, activeDEM, m.terrainGrid, m.drape)
	id, err := m.scene.SetGeometry("ground", geom)
	if err != nil {
		m.lastErr = err
		return
	}
	m.groundNode = id
	_ = m.scene.SetNodeOrigin(id, m.groundPlan.Origin())
	_ = m.scene.SetVisible(id, true)
}

func (m *model) syncGround() tea.Cmd {
	m.applyGroundScene()
	if m.widget != nil {
		return m.widget.Refresh()
	}
	return nil
}

func (m *model) stopGroundLoads() {
	m.drapeGen++
	if m.drapeCancel != nil {
		m.drapeCancel()
		m.drapeCancel = nil
	}
	m.demGen++
	if m.demCancel != nil {
		m.demCancel()
		m.demCancel = nil
	}
}

func (m *model) cycleGroundStyle() tea.Cmd {
	if !m.groundPlan.ValidGeo {
		return nil
	}
	m.drapeGen++
	if m.drapeCancel != nil {
		m.drapeCancel()
		m.drapeCancel = nil
	}
	styles := tiles3d.Styles()
	m.styleIdx = (m.styleIdx + 1) % len(styles)
	m.showGround = true
	st := styles[m.styleIdx]
	src := st.Source()
	bounds := m.groundPlan.Bounds
	loader := m.tileLoader
	gen := m.drapeGen
	idx := m.styleIdx
	ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
	m.drapeCancel = cancel
	return func() tea.Msg {
		defer cancel()
		drape, err := tiles3d.RenderGround(ctx, bounds, src, loader, st.Name)
		return groundLoadedMsg{generation: gen, styleIdx: idx, drape: drape, err: err}
	}
}

func (m *model) toggleTerrain() tea.Cmd {
	if !m.groundPlan.ValidGeo {
		return nil
	}
	m.useTerrain = !m.useTerrain
	m.showGround = true
	if !m.useTerrain || m.demGrid != nil {
		m.demGen++
		if m.demCancel != nil {
			m.demCancel()
			m.demCancel = nil
		}
		return m.syncGround()
	}
	m.demGen++
	if m.demCancel != nil {
		m.demCancel()
		m.demCancel = nil
	}
	src := m.demSource
	enc := m.demEncoding
	cleanup := func() {}
	if !tile.Fetchable(src) {
		var err error
		src, enc, cleanup, err = cityview.OpenDEMSource("auto", "", m.geoURL)
		if err != nil || !tile.Fetchable(src) {
			cleanup()
			m.useTerrain = false
			return nil
		}
	}
	b := m.groundPlan.Bounds
	const pad = 0.0005
	south, north := max(-85.0, b.South-pad), min(85.0, b.North+pad)
	west, east := max(-180.0, b.West-pad), min(180.0, b.East+pad)
	loader := m.tileLoader
	gen := m.demGen
	ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
	m.demCancel = cancel
	return func() tea.Msg {
		defer cancel()
		defer cleanup()
		dem, err := tile.LoadDEM(ctx, south, west, north, east, tile.DEMOptions{
			Source:   src,
			Loader:   loader,
			Encoding: enc,
		})
		return demLoadedMsg{generation: gen, dem: dem, err: err}
	}
}

// The viewer's default camera angles, in degrees, and the steepest elevation
// it looks at: straight up or down would leave the azimuth without a meaning.
const (
	defaultAzimuth   = -58
	defaultElevation = 36
	maxElevation     = 88
)

// viewCamera is the viewer's camera, looking from above the south-east at
// the frame's origin from 400 m.
func viewCamera() nt3d.Camera {
	c := nt3d.DefaultCamera()
	c.Projection = nt3d.Perspective
	c.FOV = 45
	c.Elevation, c.Azimuth = defaultElevation, defaultAzimuth
	c.Distance = 400
	return c
}

// flagCamera is c with the camera flags applied: -distance when positive
// (zero keeps the camera's own, which fits the tileset), and -azimuth and
// -elevation always, the elevation clamped to maxElevation either way. The
// result is the viewer's initial camera, the one its reset key returns to.
func flagCamera(c nt3d.Camera, distance, azimuth, elevation float64) nt3d.Camera {
	if distance > 0 {
		c.Distance = distance
	}
	c.Azimuth = azimuth
	c.Elevation = max(-maxElevation, min(maxElevation, elevation))
	return c
}

// focusCamera looks at the frame's origin, the place -focus names, from
// 1.5 km.
func focusCamera() nt3d.Camera {
	c := viewCamera()
	c.Distance = 1500
	return c
}

// defaultCameraFor looks at the tileset's root from above its south-east,
// far enough to hold it: the camera's own place is kept in float64, in
// Camera.Origin, at the foot of the root's bounds.
func defaultCameraFor(tiles *nt3dtiles3dscene.Tileset) nt3d.Camera {
	c := viewCamera()
	if box, ok := tiles.Bounds(); ok {
		foot := box.Center.Z
		for _, corner := range box.Corners() {
			foot = min(foot, corner.Z)
		}
		c.Distance = max(30, min(5000, box.Radius()*1.65))
		c.Origin = [3]float64{box.Center.X, box.Center.Y, max(0, foot)}
	}
	return c
}

// viewport is the picture's size in pixels, what a tile's error on screen is
// measured against: the last frame's own size, which is exact for Kitty
// graphics, glyphs and a browser alike, or a guess from the terminal's cells
// before any frame is drawn.
func (m *model) viewport() (width, height int) {
	if w, h := int(m.frameWidth.Load()), int(m.frameHeight.Load()); w > 0 && h > 0 {
		return w, h
	}
	return max(320, m.width*9), max(240, m.height*18)
}

// follow makes the scene show what the widget's camera needs now, and
// reports whether what is shown or loading changed. It changes the scene, so
// but for a threshold the user just set it is called from advance alone,
// between frames.
func (m *model) follow() bool {
	width, height := m.viewport()
	var began time.Time
	if m.trace != nil {
		began = time.Now()
	}
	err := m.tiles.Update(m.widget.Camera(), width, height)
	if m.trace != nil {
		m.followTime, m.followed = m.followTime+time.Since(began), true
	}
	if err != nil {
		m.lastErr = err
		return false
	}
	stats := m.tiles.Stats()
	changed := stats.Selected != m.stats.Selected || stats.Resident != m.stats.Resident || stats.Loading != m.stats.Loading
	m.stats = stats
	if stats.LastError != nil {
		m.lastErr = stats.LastError
	}
	return changed
}

// retarget follows the camera at once after the threshold changed, so the
// header and the tiles shown do not wait for the next tick.
func (m *model) retarget() tea.Cmd {
	if m.follow() {
		return m.widget.Refresh()
	}
	return nil
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.widget.Init(), streamTick())
}

// Update is one cycle of the viewer: every message comes through here, and
// with -trace each is recorded with what it was and what it cost.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.trace == nil {
		return m.update(msg)
	}
	began := time.Now()
	m.followTime, m.followed, m.pushed = 0, false, false
	next, cmd := m.update(msg)
	cause, detail := traceCause(msg)
	shown := cause == "presented" || (cause == "rendered" && m.widget.RenderMode() == nt3d.Wireframe)
	m.traceCycle(cause, detail, time.Since(began), m.widget.RenderTime(), shown)
	return next, cmd
}

// traceCycle records a cycle that took cycle, for cause. The camera it
// records is the target, which the input moves, with how far behind it the
// widget's camera is.
func (m *model) traceCycle(cause, detail string, cycle, render time.Duration, shown bool) {
	cam := m.target
	lagDegrees, lagZoom, lagPosition := cameraLag(m.widget.Camera(), cam)
	m.trace.Frame(tiles3d.FrameSample{
		Cause: cause, Detail: detail, Cycle: cycle, Update: m.followTime, Followed: m.followed,
		Render: render, Shown: shown, Moved: cam != m.traceCam,
		Pushed: m.pushed, LagDegrees: lagDegrees, LagZoom: lagZoom, LagPosition: lagPosition,
		Distance: cam.Distance, Azimuth: cam.Azimuth, Elevation: cam.Elevation, Origin: cam.Origin,
		MaxSSE: m.tiles.MaxScreenSpaceError(), Stats: m.tiles.Stats(),
	})
	m.traceCam = cam
}

// traceCause names what a message is, for the trace: the tick the tileset
// follows the camera on, an input, or a step of the widget's drawing, whose
// messages are its own and are known by their types' names.
func traceCause(msg tea.Msg) (cause, detail string) {
	switch v := msg.(type) {
	case streamMsg:
		return "tick", ""
	case tea.KeyPressMsg:
		return "key", v.String()
	case tea.KeyMsg:
		return "key", "release"
	case tea.MouseWheelMsg:
		return "mouse", "wheel"
	case tea.MouseMotionMsg:
		return "mouse", "motion"
	case tea.MouseClickMsg:
		return "mouse", "click"
	case tea.MouseMsg:
		return "mouse", "release"
	case tea.WindowSizeMsg:
		return "resize", ""
	case groundLoadedMsg, demLoadedMsg:
		return "ground", ""
	case picture.PresentedMsg:
		return "presented", ""
	case nil:
		return "other", "nil"
	}
	name := reflect.TypeOf(msg).String()
	switch {
	case strings.HasSuffix(name, "widget.rendered"):
		return "rendered", ""
	case strings.HasSuffix(name, "widget.wakeMsg"):
		return "wake", ""
	}
	return "other", name
}

// update handles a message and then, in advance, gives the widget what it
// is ready for.
func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.syncCamera()
	_, cmd := m.handle(msg)
	return m, tea.Batch(cmd, m.advance())
}

func (m *model) handle(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		m.viewWidth, m.viewHeight = max(1, v.Width), max(3, v.Height-4)
		return m, m.widget.SetSize(v.Width, max(3, v.Height-4))

	case streamMsg:
		// The tileset is due to follow the camera on every tick; advance
		// sees to it, and the picture is drawn again only when what it
		// shows changed.
		m.followDue = true
		return m, streamTick()

	case groundLoadedMsg:
		if v.generation != m.drapeGen {
			return m, nil
		}
		m.drapeCancel = nil
		if v.err != nil {
			m.lastErr = v.err
			return m, m.widget.Refresh()
		}
		m.drape = v.drape
		m.styleIdx = v.styleIdx
		m.showGround = true
		return m, m.syncGround()

	case demLoadedMsg:
		if v.generation != m.demGen {
			return m, nil
		}
		m.demCancel = nil
		if v.err != nil {
			m.useTerrain = false
			m.lastErr = v.err
			return m, m.widget.Refresh()
		}
		m.demGrid = v.dem
		if !m.useTerrain {
			return m, nil
		}
		return m, m.syncGround()

	case tea.MouseMsg:
		return m, m.mouse(v)

	case nt3dwidget.PickMsg:
		m.picked = m.describe(v.Hit)
		return m, nil

	case tea.KeyPressMsg:
		// A key moves the target by a whole step; the picture glides there.
		c := m.target
		switch v.String() {
		case "q", "ctrl+c":
			m.stopGroundLoads()
			m.cancel()
			m.quitting = true
			return m, tea.Sequence(m.widget.Dispose(), tea.Quit)
		case "m":
			m.showGround = !m.showGround
			return m, m.syncGround()
		case "S":
			return m, m.cycleGroundStyle()
		case "T":
			return m, m.toggleTerrain()
		case "left", "h":
			c.Azimuth -= 5
			m.aim(c)
			return m, nil
		case "right", "l":
			c.Azimuth += 5
			m.aim(c)
			return m, nil
		case "up", "k":
			c.Elevation = min(maxElevation, c.Elevation+5)
			m.aim(c)
			return m, nil
		case "down", "j":
			c.Elevation = max(-maxElevation, c.Elevation-5)
			m.aim(c)
			return m, nil
		case "+", "=":
			c.Distance = max(minDistance, c.Distance*0.85)
			m.aim(c)
			return m, nil
		case "-", "_":
			c.Distance = min(maxDistance, c.Distance/0.85)
			m.aim(c)
			return m, nil
		case "w", "a", "s", "d", "e", "f":
			step := max(2.0, c.Distance*0.08)
			az := c.Azimuth * math.Pi / 180
			fwdX, fwdY := -math.Cos(az), -math.Sin(az)
			rightX, rightY := -math.Sin(az), math.Cos(az)
			switch v.String() {
			case "w":
				c.Origin[0] += fwdX * step
				c.Origin[1] += fwdY * step
			case "s":
				c.Origin[0] -= fwdX * step
				c.Origin[1] -= fwdY * step
			case "d":
				c.Origin[0] += rightX * step
				c.Origin[1] += rightY * step
			case "a":
				c.Origin[0] -= rightX * step
				c.Origin[1] -= rightY * step
			case "e":
				c.Origin[2] += step * 0.6
			case "f":
				c.Origin[2] -= step * 0.6
			}
			m.aim(c)
			return m, nil
		case "[":
			m.tiles.SetMaxScreenSpaceError(max(1, m.tiles.MaxScreenSpaceError()*0.5))
			return m, m.retarget()
		case "]":
			m.tiles.SetMaxScreenSpaceError(min(512, m.tiles.MaxScreenSpaceError()*2))
			return m, m.retarget()
		case "0":
			m.aim(m.initialCam)
			return m, nil
		case "o":
			// The widget's own key, taken here so that the projection goes
			// to it with the next camera and not under a frame being drawn.
			if c.Projection == nt3d.Orthographic {
				c.Projection = nt3d.Perspective
			} else {
				c.Projection = nt3d.Orthographic
			}
			m.aim(c)
			return m, nil
		case "t":
			next := nt3d.Software
			switch m.widget.RequestedRenderMode() {
			case nt3d.Software:
				next = nt3d.Wireframe
			case nt3d.Wireframe:
				next = nt3d.WebGPU
			}
			return m, m.widget.SetRenderMode(next)
		case "r", "c":
			// The widget's turning and fitting keys are not passed on: a
			// stray key should not set the camera turning, and 0 is this
			// viewer's way home. Its g (glyphs) is.
			return m, nil
		}
	}
	_, cmd := m.widget.Update(msg)
	return m, cmd
}

// describe is a line about what a click hit: the feature there, when its
// tile says anything of it. A click on nothing clears the line.
func (m *model) describe(hit *nt3d.Hit) string {
	if hit == nil {
		return ""
	}
	t, ok := hit.Data.(*nt3dtiles3dscene.Tile)
	if !ok {
		return "" // the ground
	}
	if picked, ok := t.FeaturesAt(m.scene, hit).First(""); ok && picked.Entity != nil {
		return tiles3d.DescribeFeature(picked.Entity)
	}
	if t.Splats > 0 {
		return "too far away to tell buildings apart: zoom in and click again"
	}
	return "this tileset says nothing of what is here"
}

func (m *model) groundStatus() string {
	if !m.showGround {
		return "ground: hidden"
	}
	suffix := ""
	if m.useTerrain && m.demGrid != nil {
		suffix = " + terrain"
	}
	if m.drape != nil {
		return fmt.Sprintf("ground: %s z%d%s", m.drape.Label, m.drape.Zoom, suffix)
	}
	return "ground: slate" + suffix
}

func (m *model) View() tea.View {
	if m.trace != nil {
		began := time.Now()
		defer func() { m.trace.View(time.Since(began)) }()
	}
	v := m.widget.View()
	clip := func(s string) string { return ansi.Truncate(s, max(1, m.width), "") }
	st := m.tiles.Stats()
	renderer := m.widget.RenderMode().String()
	if m.widget.RequestedRenderMode() != m.widget.RenderMode() {
		renderer += " (requested " + m.widget.RequestedRenderMode().String() + ")"
	}
	cam := m.widget.Camera()
	focusGeo, _ := m.tiles.Frame().Geodetic(nt3dmath.Vec3d{X: cam.Origin[0], Y: cam.Origin[1], Z: cam.Origin[2]})
	credit := strings.Join(m.tiles.Credits(), " · ")
	if credit == "" {
		credit = "OGC 3D Tiles 1.1 viewer (WGS84 / ECEF → local ENU)"
	}
	if m.showGround && m.drape != nil && m.drape.Attribution != "" {
		credit += " · " + m.drape.Attribution
	}
	line1 := fmt.Sprintf("%s · %s · tiles %d drawn / %d loaded (%d loading) · %d splats · SSE ≤ %.0f",
		m.label, renderer, st.Selected, st.Resident, st.Loading, st.SplatsSelected, st.ScreenSpaceError)
	if m.lastErr != nil {
		line1 += " · " + m.lastErr.Error()
	} else if err := m.widget.Err(); err != nil {
		line1 += " · " + err.Error()
	}
	line2 := fmt.Sprintf("focus %.5f, %.5f (%.1f m WGS84) · dist %.0f m · %.1f KiB resident · %s",
		focusGeo.Lat, focusGeo.Lon, focusGeo.Height, cam.Distance, float64(st.ResidentBytes)/1024, m.groundStatus())
	line3 := "click a building · arrows orbit · WASD fly · E/F rise/lower · +/- zoom · [/] SSE · m ground · S style · T terrain · t renderer · g glyphs · o proj · 0 reset · q quit"
	if m.picked != "" {
		line3 = "▸ " + m.picked
	}
	v.Content += "\n" + clip(line1) + "\n" + clip(line2) + "\n" + clip(line3) + "\n" + clip(credit)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeAllMotion
	return v
}

func (m *model) Close() error {
	m.stopGroundLoads()
	m.cancel()
	m.tiles.Close()
	return m.widget.Close()
}

// maxRootSpan is the most degrees of longitude or latitude a tileset's root
// region may span for the viewer to open the tileset around its middle.
// The middle of a world-wide tileset's root is the Earth's centre: such a
// tileset is opened over a place with -focus.
const maxRootSpan = 10.0

// parseFocus reads -focus: "lat,lon" in decimal degrees, latitude within
// ±90 and longitude within ±180.
func parseFocus(s string) (lat, lon float64, err error) {
	if parts := strings.Split(s, ","); len(parts) == 2 {
		var latErr, lonErr error
		lat, latErr = strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		lon, lonErr = strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		// NaN and ±Inf fail the range checks.
		if latErr == nil && lonErr == nil && math.Abs(lat) <= 90 && math.Abs(lon) <= 180 {
			return lat, lon, nil
		}
	}
	return 0, 0, fmt.Errorf("-focus wants lat,lon in decimal degrees, latitude within ±90 and longitude within ±180, not %q", s)
}

// checkGroundExtent checks -ground-extent: a half-width in meters the
// ground planner supports, more than 0 and at most
// tiles3d.MaxGroundExtent.
func checkGroundExtent(meters float64) error {
	// NaN fails both comparisons.
	if !(meters > 0 && meters <= tiles3d.MaxGroundExtent) {
		return fmt.Errorf("-ground-extent must be more than 0 and at most %g meters, not %g", tiles3d.MaxGroundExtent, meters)
	}
	return nil
}

// focusFrame is the frame -focus opens a tileset in: east-north-up at the
// place, on the geoid, where ground 0 m above sea level is.
func focusFrame(lat, lon float64) nt3dgeo.ENU {
	return nt3dgeo.ENU{Origin: nt3dgeo.Geodetic{Lat: lat, Lon: lon, Height: geoid.Height(lat, lon)}}
}

// rootSpan is how many degrees the tileset's root region spans, the more
// of its longitudes and its latitudes; 0 for a root bounded by a box or a
// sphere.
func rootSpan(ts *nt3dtiles3d.Tileset) float64 {
	if ts.Root == nil || ts.Root.Bounds.Kind != nt3dtiles3d.VolumeRegion {
		return 0
	}
	r := ts.Root.Bounds.Region
	lons := r.East - r.West
	if lons < 0 {
		lons += 360 // across the antimeridian
	}
	return max(lons, r.North-r.South)
}

// checkRootSpan reads the tileset at uri and refuses one whose root region
// spans more than maxRootSpan degrees, with a hint to give -focus.
func checkRootSpan(ctx context.Context, fetch nt3dtiles3d.Fetcher, uri string) error {
	data, err := fetch.Fetch(ctx, uri)
	if err != nil {
		return err
	}
	parsed, err := nt3dtiles3d.ParseTileset(data, nil)
	if err != nil {
		return err
	}
	if span := rootSpan(parsed); span > maxRootSpan {
		return fmt.Errorf("the tileset's root spans %.0f°, too much of the Earth to open around its middle: give -focus lat,lon to open it over a place", span)
	}
	return nil
}

func exportSample(dir string) error {
	sample := tiles3d.SampleFS()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return fs.WalkDir(sample, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(sample, name)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

func run() (err error) {
	// Shared memory is asked for by default: ntpicture probes the terminal for
	// it at the start of a session and sends pictures directly instead when
	// the terminal does not answer that it can read the buffer, as one on
	// another machine cannot.
	defaultMedium := "shm"
	geoURLFlag := flag.String("geo-url", demorun.GeoURL(), "NTCloud geo service root (ending in /v1/geo)")
	tilesetFlag := flag.String("tileset", "", "path or URL to a 3D Tiles 1.1 tileset.json or directory (empty uses bundled Stamford sample)")
	tilesetIDFlag := flag.String("tileset-id", "", "NTCloud 3D Tileset identifier (<geo-url>/3dtiles/<id>/tileset.json)")
	groundFlag := flag.String("ground", "", "drape ground imagery under the tileset: none, slate, osm, light, dark, topo, satellite, or usgs; light and dark need a key in CARTO_API_KEY")
	pmtilesFlag := flag.String("pmtiles", "", "drape ground tiles from a local PMTiles archive")
	wmtsFlag := flag.String("wmts", "", "drape ground tiles from a WMTS GetCapabilities URL or RESTful {TileMatrix}/{TileRow}/{TileCol} template")
	wmtsLayerFlag := flag.String("wmts-layer", "", "optional WMTS layer identifier when -wmts points to GetCapabilities")
	ogcFlag := flag.String("ogc-tiles", "", "drape ground tiles from an OGC API - Tiles TileSet/TileSets JSON URL or template")
	demFlag := flag.String("dem", "", "drape ground over 3D DEM terrain: none, bundled, terrarium, ntcloud, auto, a local .pmtiles file, or a tile/WMTS/OGC URL")
	demEncodingFlag := flag.String("dem-encoding", "", "DEM pixel encoding: terrarium or mapbox (default auto/terrarium)")
	terrainGridFlag := flag.Int("terrain-grid", 32, "terrain mesh subdivisions per side when -dem is set (1..256)")
	sseFlag := flag.Float64("sse", 16, "maximum screen-space error in pixels before LOD refinement")
	rendererFlag := flag.String("renderer", "gpu", "renderer: gpu, software, or wireframe")
	mediumFlag := flag.String("medium", defaultMedium, "Kitty transport: shm (falls back to direct when the terminal cannot read shared memory) or direct")
	snapshotFlag := flag.String("snapshot", "", "render a 1280x720 PNG after loading selected tiles and exit")
	distanceFlag := flag.Float64("distance", 0, "optional initial camera distance in meters (0 fits the root tile)")
	azimuthFlag := flag.Float64("azimuth", defaultAzimuth, "initial camera azimuth in degrees")
	elevationFlag := flag.Float64("elevation", defaultElevation, fmt.Sprintf("initial camera elevation in degrees (clamped to ±%d)", maxElevation))
	focusFlag := flag.String("focus", "", "lat,lon in decimal degrees: open the tileset over this place, for a tileset whose root covers the world")
	groundExtentFlag := flag.Float64("ground-extent", 2000, fmt.Sprintf("half-width in meters of the ground square around -focus (at most %g)", tiles3d.MaxGroundExtent))
	splatBudgetFlag := flag.Int("splat-budget", 0, "most Gaussian splats drawn at once: past it whole tiles are left at a coarser level, for a cheaper frame (0 sets no budget)")
	workersFlag := flag.Int("workers", 0, "tiles fetched and decoded at once (0 is nt3d's default, 4)")
	traceFlag := flag.String("trace", "", "write a diagnostic trace of fetches, tiles and frames to this file as newline-delimited JSON, with a summary on stderr at exit and in <file>.summary.txt")
	exportFlag := flag.String("export-sample", "", "write the bundled Stamford 3D Tiles 1.1 sample tree to this directory and exit")
	flag.Parse()

	if *exportFlag != "" {
		if err := exportSample(*exportFlag); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "wrote Stamford 3D Tiles 1.1 sample to %s\n", *exportFlag)
		return nil
	}
	if *tilesetFlag != "" && *tilesetIDFlag != "" {
		return fmt.Errorf("choose at most one of -tileset or -tileset-id")
	}
	if *terrainGridFlag < 1 || *terrainGridFlag > 256 {
		return fmt.Errorf("terrain-grid must be between 1 and 256")
	}
	if err := checkGroundExtent(*groundExtentFlag); err != nil {
		return err
	}
	if *splatBudgetFlag < 0 || *workersFlag < 0 {
		return fmt.Errorf("-splat-budget and -workers must be 0 or more")
	}
	focus := *focusFlag != ""
	var focusLat, focusLon float64
	if focus {
		var err error
		if focusLat, focusLon, err = parseFocus(*focusFlag); err != nil {
			return err
		}
	}

	var mode nt3d.RenderMode
	switch *rendererFlag {
	case "gpu":
		mode = nt3d.WebGPU
	case "software":
		mode = nt3d.Software
	case "wireframe":
		mode = nt3d.Wireframe
	default:
		return fmt.Errorf("renderer must be gpu, software, or wireframe")
	}
	medium := picture.KittyMediumDirect
	if *mediumFlag == "shm" {
		medium = picture.KittyMediumSharedMemory
	} else if *mediumFlag != "direct" {
		return fmt.Errorf("medium must be direct or shm")
	}

	groundSrc, groundLabel, showGround, styleIdx, closeGround, err := tiles3d.OpenGroundSource(
		*groundFlag, *pmtilesFlag, *wmtsFlag, *wmtsLayerFlag, *ogcFlag,
	)
	if err != nil {
		return err
	}
	defer closeGround()

	demSrc, demEnc, closeDEM, err := cityview.OpenDEMSource(*demFlag, *demEncodingFlag, *geoURLFlag)
	if err != nil {
		return err
	}
	defer closeDEM()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	// The bundled sample is drawn in its own frame; a tileset named on the
	// command line is drawn around the middle of its root's bounds.
	fetcher, rootURI := nt3dtiles3d.FS(tiles3d.SampleFS()), "tileset.json"
	label := "Stamford 3D Tiles (bundled)"
	opts := nt3dtiles3dscene.Options{Frame: tiles3d.SampleFrame(), MaxScreenSpaceError: *sseFlag, SplatBudget: *splatBudgetFlag, Workers: *workersFlag}
	switch {
	case *tilesetIDFlag != "":
		targetURL, err := tiles3d.NTCloudTilesetURL(*geoURLFlag, *tilesetIDFlag)
		if err != nil {
			return err
		}
		fetcher, rootURI, err = tiles3d.OpenTarget(targetURL, demorun.UserAgent, demorun.GeoTokenFor(targetURL))
		if err != nil {
			return err
		}
		opts.AtCenter = true
		label = *tilesetIDFlag
	case *tilesetFlag != "":
		var err error
		fetcher, rootURI, err = tiles3d.OpenTarget(*tilesetFlag, demorun.UserAgent, demorun.GeoTokenFor(*tilesetFlag))
		if err != nil {
			return err
		}
		opts.AtCenter = true
		label = filepath.Base(strings.TrimRight(*tilesetFlag, "/"))
	}
	// -trace records every fetch and every tile entering or leaving the
	// scene from here on, and the summary is written last of all, once the
	// screen has been given back.
	var trace *tiles3d.Trace
	if *traceFlag != "" {
		trace = tiles3d.NewTrace(map[string]any{
			"tileset": nt3dtiles3d.Redact(rootURI), "renderer": *rendererFlag, "medium": *mediumFlag, "snapshot": *snapshotFlag != "",
			"sse": *sseFlag, "workers": opts.Workers, "max_bytes": opts.MaxBytes, "splat_budget": opts.SplatBudget,
			"note": "workers, max_bytes and splat_budget of 0 are nt3d's defaults: 4 workers, 512 MiB, no splat budget",
		})
		fetcher = trace.Fetcher(fetcher)
		opts.OnTileLoaded, opts.OnTileUnloaded = trace.TileLoaded, trace.TileUnloaded
		defer func() {
			if closeErr := trace.Close(*traceFlag, os.Stderr); closeErr != nil && err == nil {
				err = fmt.Errorf("trace: %w", closeErr)
			}
		}()
	}
	// -focus draws the tileset in a frame at the place instead, with the
	// ground and the camera around it.
	focusExtent := 0.0
	if focus {
		opts.Frame, opts.AtCenter = focusFrame(focusLat, focusLon), false
		focusExtent = *groundExtentFlag
	} else if err := checkRootSpan(ctx, fetcher, rootURI); err != nil {
		return err
	}

	scene := nt3d.NewScene()
	if opts.SplatBudget > 0 {
		// The tileset keeps the selection within the budget, and the scene
		// the frame.
		scene.SetSplatBudget(opts.SplatBudget)
	}
	tiles, err := nt3dtiles3dscene.Open(ctx, scene, fetcher, rootURI, opts)
	if err != nil {
		return err
	}
	m := newModel(ctx, cancel, scene, tiles, label, mode, medium, focusExtent)
	defer m.Close()
	m.trace = trace

	m.geoURL = *geoURLFlag
	m.terrainGrid = *terrainGridFlag
	m.showGround = showGround
	m.styleIdx = styleIdx
	m.demSource = demSrc
	m.demEncoding = demEnc

	if demSrc != nil && m.groundPlan.ValidGeo {
		b := m.groundPlan.Bounds
		const pad = 0.0005
		dem, err := tile.LoadDEM(ctx, max(-85.0, b.South-pad), max(-180.0, b.West-pad), min(85.0, b.North+pad), min(180.0, b.East+pad), tile.DEMOptions{
			Source:   demSrc,
			Loader:   m.tileLoader,
			Encoding: demEnc,
		})
		if err != nil {
			return fmt.Errorf("terrain DEM: %w", err)
		}
		m.demGrid = dem
		m.useTerrain = true
	}
	if groundSrc != nil && m.groundPlan.ValidGeo {
		drape, err := tiles3d.RenderGround(ctx, m.groundPlan.Bounds, groundSrc, m.tileLoader, groundLabel)
		if err != nil {
			return fmt.Errorf("ground imagery: %w", err)
		}
		m.drape = drape
	}
	m.applyGroundScene()

	m.initialCam = flagCamera(m.widget.Camera(), *distanceFlag, *azimuthFlag, *elevationFlag)
	m.setCameraNow(m.initialCam)

	if *snapshotFlag != "" {
		if err := snapshotSettle(ctx, m); err != nil {
			return err
		}
		began := time.Now()
		img, actual, err := m.widget.Snapshot(1280, 720)
		if err != nil {
			return err
		}
		if m.trace != nil {
			// The first render also starts the renderer and uploads the
			// scene; two more of the same picture say what a frame costs
			// once that is done.
			m.followTime, m.followed = 0, false
			m.traceCycle("snapshot", "first", time.Since(began), time.Since(began), false)
			for range 2 {
				began = time.Now()
				if _, _, err := m.widget.Snapshot(1280, 720); err != nil {
					return err
				}
				m.traceCycle("snapshot", "again", time.Since(began), time.Since(began), false)
			}
		}
		f, err := os.Create(*snapshotFlag)
		if err != nil {
			return err
		}
		encodeErr := png.Encode(f, img)
		closeErr := f.Close()
		if encodeErr != nil {
			return encodeErr
		}
		if closeErr != nil {
			return closeErr
		}
		st := tiles.Stats()
		fmt.Fprintf(os.Stderr, "%s: %d/%d tiles; renderer=%s (requested %s); SSE≤%.0f\n",
			*snapshotFlag, st.Selected, st.Resident, actual, mode, st.ScreenSpaceError)
		return nil
	}

	return demorun.Run(m, "tiles3dview", "Stream OGC 3D Tiles 1.1 in WGS84 ENU", demorun.Keys{
		Primary: []key.Binding{
			demorun.Binding("left", "Orbit left"),
			demorun.Binding("right", "Orbit right"),
			demorun.Binding("w", "Fly forward"),
			demorun.Binding("[", "Refine SSE"),
			demorun.Binding("]", "Coarsen SSE"),
		},
		More: []key.Binding{
			demorun.Binding("+", "Zoom in"),
			demorun.Binding("-", "Zoom out"),
			demorun.Binding("S", "Style"),
			demorun.Binding("m", "Ground"),
			demorun.Binding("T", "Terrain"),
			demorun.Binding("t", "Renderer"),
			demorun.Binding("0", "Reset"),
		},
	})
}

// snapshotSettle loads everything the camera needs for a 1280 by 720
// picture. With -trace the wait is one cycle of the trace, of cause
// "settle".
func snapshotSettle(ctx context.Context, m *model) error {
	began := time.Now()
	err := m.tiles.Settle(ctx, m.widget.Camera(), 1280, 720)
	if m.trace != nil {
		m.followTime, m.followed = time.Since(began), true
		m.traceCycle("settle", "", time.Since(began), 0, false)
	}
	return err
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, strings.TrimSpace(err.Error()))
		os.Exit(1)
	}
}
