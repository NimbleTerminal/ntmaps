// tiles3dview streams an OGC 3D Tiles 1.1 tileset into an nt3d/widget scene
// in WGS84 local ENU meters, through nt3d/tiles3d and nt3d/tiles3d/scene.
// Without -tileset, it opens a bundled multi-LOD downtown Stamford, CT
// tileset offline.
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
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"nimbleterminal.dev/nt3d"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	nt3dwidget "nimbleterminal.dev/nt3d/widget"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	picture "nimbleterminal.dev/ntpicture"
)

// streamMsg is the tick on which the tileset follows the camera.
type streamMsg struct{}

func streamTick() tea.Cmd {
	return tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg { return streamMsg{} })
}

type model struct {
	ctx        context.Context
	cancel     context.CancelFunc
	widget     *nt3dwidget.Model
	tiles      *nt3dtiles3dscene.Tileset
	stats      nt3dtiles3dscene.Stats
	label      string
	initialCam nt3d.Camera
	lastErr    error
	width      int
	height     int
	// The size in pixels of the last frame drawn, noted where the frame is
	// made; zero until there is one.
	frameWidth  atomic.Int64
	frameHeight atomic.Int64
}

func newModel(ctx context.Context, cancel context.CancelFunc, scene *nt3d.Scene, tiles *nt3dtiles3dscene.Tileset, label string, mode nt3d.RenderMode, medium picture.KittyMedium) *model {
	cam := defaultCameraFor(tiles)
	m := &model{ctx: ctx, cancel: cancel, tiles: tiles, label: label, initialCam: cam, width: 90, height: 30}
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
	return m
}

// defaultCameraFor looks at the tileset's root from above its south-east,
// far enough to hold it: the camera's own place is kept in float64, in
// Camera.Origin, at the foot of the root's bounds.
func defaultCameraFor(tiles *nt3dtiles3dscene.Tileset) nt3d.Camera {
	c := nt3d.DefaultCamera()
	c.Projection = nt3d.Perspective
	c.FOV = 45
	c.Elevation, c.Azimuth = 36, -58
	c.Distance = 400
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

// follow makes the scene show what the camera needs now, and reports whether
// what is shown or loading changed.
func (m *model) follow() bool {
	width, height := m.viewport()
	if err := m.tiles.Update(m.widget.Camera(), width, height); err != nil {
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

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		return m, m.widget.SetSize(v.Width, max(3, v.Height-4))

	case streamMsg:
		// The tileset follows the camera on every tick; the picture is
		// drawn again only when what it shows changed.
		if m.follow() {
			return m, tea.Batch(m.widget.Refresh(), streamTick())
		}
		return m, streamTick()

	case tea.MouseMsg:
		if wheel, ok := v.(tea.MouseWheelMsg); ok && wheel.Button != tea.MouseWheelUp && wheel.Button != tea.MouseWheelDown {
			return m, nil
		}
		_, cmd := m.widget.Update(msg)
		return m, cmd

	case tea.KeyPressMsg:
		c := m.widget.Camera()
		switch v.String() {
		case "q", "ctrl+c":
			m.cancel()
			return m, tea.Sequence(m.widget.Dispose(), tea.Quit)
		case "left", "h":
			c.Azimuth -= 5
			return m, m.widget.SetCamera(c)
		case "right", "l":
			c.Azimuth += 5
			return m, m.widget.SetCamera(c)
		case "up", "k":
			c.Elevation = min(88, c.Elevation+5)
			return m, m.widget.SetCamera(c)
		case "down", "j":
			c.Elevation = max(-88, c.Elevation-5)
			return m, m.widget.SetCamera(c)
		case "+", "=":
			c.Distance = max(2, c.Distance*0.85)
			return m, m.widget.SetCamera(c)
		case "-", "_":
			c.Distance = min(50_000, c.Distance/0.85)
			return m, m.widget.SetCamera(c)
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
			return m, m.widget.SetCamera(c)
		case "[":
			m.tiles.SetMaxScreenSpaceError(max(1, m.tiles.MaxScreenSpaceError()*0.5))
			return m, m.retarget()
		case "]":
			m.tiles.SetMaxScreenSpaceError(min(512, m.tiles.MaxScreenSpaceError()*2))
			return m, m.retarget()
		case "0":
			return m, m.widget.SetCamera(m.initialCam)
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
			// viewer's way home. Its g (glyphs) and o (projection) are.
			return m, nil
		}
	}
	_, cmd := m.widget.Update(msg)
	return m, cmd
}

func (m *model) View() tea.View {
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
	line1 := fmt.Sprintf("%s · %s · tiles %d drawn / %d loaded (%d loading) · %d splats · SSE ≤ %.0f",
		m.label, renderer, st.Selected, st.Resident, st.Loading, st.SplatsSelected, st.ScreenSpaceError)
	if m.lastErr != nil {
		line1 += " · " + m.lastErr.Error()
	} else if err := m.widget.Err(); err != nil {
		line1 += " · " + err.Error()
	}
	line2 := fmt.Sprintf("focus %.5f, %.5f (%.1f m WGS84) · dist %.0f m · %.1f KiB resident",
		focusGeo.Lat, focusGeo.Lon, focusGeo.Height, cam.Distance, float64(st.ResidentBytes)/1024)
	line3 := "arrows orbit · WASD fly · E/F rise/lower · +/- zoom · [/] refine/coarsen SSE · t renderer · g glyphs · o projection · 0 reset · q quit"
	v.Content += "\n" + clip(line1) + "\n" + clip(line2) + "\n" + clip(line3) + "\n" + clip(credit)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeAllMotion
	return v
}

func (m *model) Close() error {
	m.cancel()
	m.tiles.Close()
	return m.widget.Close()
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

func run() error {
	defaultMedium := "direct"
	if runtime.GOOS == "js" {
		defaultMedium = "shm"
	}
	tilesetFlag := flag.String("tileset", "", "path or URL to a 3D Tiles 1.1 tileset.json or directory (empty uses bundled Stamford sample)")
	sseFlag := flag.Float64("sse", 16, "maximum screen-space error in pixels before LOD refinement")
	rendererFlag := flag.String("renderer", "gpu", "renderer: gpu, software, or wireframe")
	mediumFlag := flag.String("medium", defaultMedium, "Kitty transport: direct or shm")
	snapshotFlag := flag.String("snapshot", "", "render a 1280x720 PNG after loading selected tiles and exit")
	distanceFlag := flag.Float64("distance", 0, "optional initial camera distance in meters (0 fits the root tile)")
	exportFlag := flag.String("export-sample", "", "write the bundled Stamford 3D Tiles 1.1 sample tree to this directory and exit")
	flag.Parse()

	if *exportFlag != "" {
		if err := exportSample(*exportFlag); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "wrote Stamford 3D Tiles 1.1 sample to %s\n", *exportFlag)
		return nil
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

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	// The bundled sample is drawn in its own frame; a tileset named on the
	// command line is drawn around the middle of its root's bounds.
	fetcher, rootURI := nt3dtiles3d.FS(tiles3d.SampleFS()), "tileset.json"
	label := "Stamford 3D Tiles (bundled)"
	opts := nt3dtiles3dscene.Options{Frame: tiles3d.SampleFrame(), MaxScreenSpaceError: *sseFlag}
	if *tilesetFlag != "" {
		var err error
		fetcher, rootURI, err = tiles3d.OpenTarget(*tilesetFlag, demorun.UserAgent, demorun.GeoTokenFor(*tilesetFlag))
		if err != nil {
			return err
		}
		opts.AtCenter = true
		label = filepath.Base(strings.TrimRight(*tilesetFlag, "/"))
	}

	scene := nt3d.NewScene()
	tiles, err := nt3dtiles3dscene.Open(ctx, scene, fetcher, rootURI, opts)
	if err != nil {
		return err
	}
	m := newModel(ctx, cancel, scene, tiles, label, mode, medium)
	defer m.Close()

	if *distanceFlag > 0 {
		c := m.widget.Camera()
		c.Distance = *distanceFlag
		m.initialCam = c
		m.widget.SetCamera(c)
	}

	if *snapshotFlag != "" {
		if err := tiles.Settle(ctx, m.widget.Camera(), 1280, 720); err != nil {
			return err
		}
		img, actual, err := m.widget.Snapshot(1280, 720)
		if err != nil {
			return err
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
			demorun.Binding("t", "Renderer"),
			demorun.Binding("0", "Reset"),
		},
	})
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, strings.TrimSpace(err.Error()))
		os.Exit(1)
	}
}
