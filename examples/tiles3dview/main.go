// tiles3dview streams an OGC 3D Tiles 1.1 mesh tileset into an nt3d/widget
// scene in WGS84 local ENU meters. Without -tileset, it opens a bundled
// multi-LOD downtown Stamford, CT tileset offline.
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

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"nimbleterminal.dev/nt3d"
	nt3dwidget "nimbleterminal.dev/nt3d/widget"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	picture "nimbleterminal.dev/ntpicture"
)

type tileLoadedMsg struct {
	res tiles3d.LoadResult
}

type model struct {
	ctx        context.Context
	cancel     context.CancelFunc
	widget     *nt3dwidget.Model
	mgr        *tiles3d.Manager
	label      string
	initialCam nt3d.Camera
	inFlight   map[int]bool
	lastErr    error
	width      int
	height     int
}

func newModel(ctx context.Context, cancel context.CancelFunc, mgr *tiles3d.Manager, label string, mode nt3d.RenderMode, medium picture.KittyMedium) *model {
	cam := defaultCameraFor(mgr.RootBound())
	w := nt3dwidget.New(
		mgr.Scene,
		90, 26,
		nt3dwidget.WithRenderMode(mode),
		nt3dwidget.WithGPUFailure(nt3dwidget.FallBackOnGPUFailure),
		nt3dwidget.WithKittyMedium(medium),
		nt3dwidget.WithBackground(color.RGBA{R: 18, G: 27, B: 38, A: 255}),
		nt3dwidget.WithCamera(cam),
		nt3dwidget.WithDefaultKeyBindings(false),
	)
	m := &model{
		ctx:        ctx,
		cancel:     cancel,
		widget:     w,
		mgr:        mgr,
		label:      label,
		initialCam: cam,
		inFlight:   make(map[int]bool),
		width:      90,
		height:     30,
	}
	return m
}

func defaultCameraFor(b tiles3d.Bound) nt3d.Camera {
	c := nt3d.DefaultCamera()
	c.Projection = nt3d.Perspective
	c.YFOV = math.Pi / 4
	c.Alpha, c.Beta = 36, -58
	c.Distance = max(30, min(5000, b.Radius*1.65))
	c.Origin = [3]float64{b.Center.X, b.Center.Y, max(0, b.Min.Z)}
	return c
}

func (m *model) syncSelection() tea.Cmd {
	ids := m.mgr.Select(m.widget.Camera(), max(240, m.height*18))
	var cmds []tea.Cmd
	for _, id := range ids {
		if m.inFlight[id] {
			continue
		}
		m.inFlight[id] = true
		tileID := id
		cmds = append(cmds, func() tea.Msg {
			return tileLoadedMsg{res: m.mgr.FetchTile(m.ctx, tileID)}
		})
	}
	return tea.Batch(cmds...)
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.widget.Init(), m.syncSelection())
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = v.Width, v.Height
		return m, tea.Batch(m.widget.SetSize(v.Width, max(3, v.Height-4)), m.syncSelection())

	case tileLoadedMsg:
		delete(m.inFlight, v.res.TileID)
		if err := m.mgr.Apply(v.res); err != nil {
			m.lastErr = err
		}
		selCmd := m.syncSelection()
		return m, tea.Batch(m.widget.Refresh(), selCmd)

	case tea.MouseMsg:
		if wheel, ok := v.(tea.MouseWheelMsg); ok && wheel.Button != tea.MouseWheelUp && wheel.Button != tea.MouseWheelDown {
			return m, nil
		}
		_, cmd := m.widget.Update(msg)
		return m, tea.Batch(cmd, m.syncSelection())

	case tea.KeyPressMsg:
		c := m.widget.Camera()
		switch v.String() {
		case "q", "ctrl+c":
			m.cancel()
			return m, tea.Sequence(m.widget.Dispose(), tea.Quit)
		case "left", "h":
			c.Beta -= 5
			return m, tea.Batch(m.widget.SetCamera(c), m.syncSelection())
		case "right", "l":
			c.Beta += 5
			return m, tea.Batch(m.widget.SetCamera(c), m.syncSelection())
		case "up", "k":
			c.Alpha = min(88, c.Alpha+5)
			return m, tea.Batch(m.widget.SetCamera(c), m.syncSelection())
		case "down", "j":
			c.Alpha = max(-88, c.Alpha-5)
			return m, tea.Batch(m.widget.SetCamera(c), m.syncSelection())
		case "+", "=":
			c.Distance = max(2, c.Distance*0.85)
			return m, tea.Batch(m.widget.SetCamera(c), m.syncSelection())
		case "-", "_":
			c.Distance = min(50_000, c.Distance/0.85)
			return m, tea.Batch(m.widget.SetCamera(c), m.syncSelection())
		case "w", "a", "s", "d", "e", "f":
			step := max(2.0, c.Distance*0.08)
			az := c.Beta * math.Pi / 180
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
			return m, tea.Batch(m.widget.SetCamera(c), m.syncSelection())
		case "[":
			m.mgr.MaxSSE = max(1, m.mgr.MaxSSE*0.5)
			selCmd := m.syncSelection()
			return m, tea.Batch(m.widget.Refresh(), selCmd)
		case "]":
			m.mgr.MaxSSE = min(512, m.mgr.MaxSSE*2)
			selCmd := m.syncSelection()
			return m, tea.Batch(m.widget.Refresh(), selCmd)
		case "0":
			return m, tea.Batch(m.widget.SetCamera(m.initialCam), m.syncSelection())
		case "t":
			next := nt3d.Software
			switch m.widget.RequestedRenderMode() {
			case nt3d.Software:
				next = nt3d.Wireframe
			case nt3d.Wireframe:
				next = nt3d.WebGPU
			}
			return m, m.widget.SetRenderMode(next)
		case "g":
			// Forward graphics toggle to nt3d/widget with temporary default bindings.
			_, cmd := m.widget.Update(v)
			return m, cmd
		}
	}
	_, cmd := m.widget.Update(msg)
	return m, cmd
}

func (m *model) View() tea.View {
	v := m.widget.View()
	clip := func(s string) string { return ansi.Truncate(s, max(1, m.width), "") }
	st := m.mgr.Stats()
	renderer := m.widget.RenderMode().String()
	if m.widget.RequestedRenderMode() != m.widget.RenderMode() {
		renderer += " (requested " + m.widget.RequestedRenderMode().String() + ")"
	}
	cam := m.widget.Camera()
	focusGeo, _ := m.mgr.ENU.Unproject(city.Vec3{X: cam.Origin[0], Y: cam.Origin[1], Z: cam.Origin[2]})
	credit := st.Attribution
	if credit == "" {
		credit = "OGC 3D Tiles 1.1 viewer (WGS84 / ECEF → local ENU)"
	}
	line1 := fmt.Sprintf("%s · %s · tiles %d drawn / %d loaded (%d loading) · %d tris · SSE ≤ %.0f",
		m.label, renderer, st.SelectedTiles, st.LoadedTiles, st.LoadingTiles, st.TrianglesDrawn, st.MaxSSE)
	if m.lastErr != nil {
		line1 += " · " + m.lastErr.Error()
	} else if err := m.widget.Err(); err != nil {
		line1 += " · " + err.Error()
	}
	line2 := fmt.Sprintf("focus %.5f, %.5f (%.1f m WGS84) · dist %.0f m · %.1f KiB resident",
		focusGeo.Lat, focusGeo.Lon, focusGeo.Height, cam.Distance, float64(st.LoadedBytes)/1024)
	line3 := "arrows orbit · WASD fly · E/F rise/lower · +/- zoom · [/] refine/coarsen SSE · t renderer · 0 reset · q quit"
	v.Content += "\n" + clip(line1) + "\n" + clip(line2) + "\n" + clip(line3) + "\n" + clip(credit)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeAllMotion
	return v
}

func (m *model) Close() error {
	m.cancel()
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

	var fetcher tiles3d.Fetcher
	var rootURI string
	label := "Stamford 3D Tiles (bundled)"
	var opts tiles3d.Options
	opts.MaxSSE = *sseFlag
	if *tilesetFlag == "" {
		fetcher = tiles3d.FSFetcher{FS: tiles3d.SampleFS()}
		rootURI = "tileset.json"
		origin := tiles3d.SampleOrigin
		opts.Origin = &origin
	} else {
		var err error
		fetcher, rootURI, err = tiles3d.OpenTarget(*tilesetFlag, demorun.UserAgent, demorun.GeoTokenFor(*tilesetFlag))
		if err != nil {
			return err
		}
		label = filepath.Base(strings.TrimRight(*tilesetFlag, "/"))
	}

	mgr, err := tiles3d.Open(ctx, nt3d.NewScene(), fetcher, rootURI, opts)
	if err != nil {
		return err
	}
	m := newModel(ctx, cancel, mgr, label, mode, medium)
	defer m.Close()

	if *distanceFlag > 0 {
		c := m.widget.Camera()
		c.Distance = *distanceFlag
		m.initialCam = c
		m.widget.SetCamera(c)
	}

	if *snapshotFlag != "" {
		if err := mgr.LoadSync(ctx, m.widget.Camera(), 720); err != nil {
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
		st := mgr.Stats()
		fmt.Fprintf(os.Stderr, "%s: %d/%d tiles (%d tris); renderer=%s (requested %s); SSE≤%.0f\n",
			*snapshotFlag, st.SelectedTiles, st.LoadedTiles, st.TrianglesDrawn, actual, mode, st.MaxSSE)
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
