// ntmaps - Copyright (c) 2026 Neomantra Corp.

// globeview shows a flat-colored cartoon Earth on a globe, with day and
// night placed by the sun and city lights on the night side only. Its
// pictures are the overviews baked by the jobs in recipes/earth.
package main

import (
	"flag"
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	chart "github.com/NimbleMarkets/ntcharts3d"
	"github.com/charmbracelet/x/ansi"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	picture "nimbleterminal.dev/ntpicture"
)

const (
	seriesName = "earth"
	// runStep is how far the clock moves on each tick while running, and
	// runEvery how often it ticks: a day goes by in about half a minute.
	runStep  = 10 * time.Minute
	runEvery = 200 * time.Millisecond
)

var space = color.RGBA{0x05, 0x07, 0x0c, 0xff}

type tickMsg struct{ generation int }

type model struct {
	session *picture.TerminalSession
	chart   *chart.Model
	earth   *earth

	at      time.Time // the moment shown, UTC
	palette palette
	lights  bool
	running bool
	// generation numbers the running clock, so a tick left over from
	// before a pause is ignored.
	generation int
	placed     bool // the globe's mesh is in the chart
	err        error
	width      int
}

func newModel(e *earth, at time.Time, medium picture.KittyMedium, renderer chart.RenderMode) *model {
	session := picture.NewTerminalSession(picture.TerminalOptions{})
	hidden := chart.Axis{Hidden: true}
	view := chart.New(80, 21, chart.WithRenderMode(renderer), chart.WithTerminalSession(session), chart.WithKittyMedium(medium),
		chart.WithBackground(space),
		chart.WithAxes(chart.Axes{X: hidden, Y: hidden, Z: hidden}),
		// Only these keys are the chart's; the letters are this program's.
		chart.WithKeyMap(chart.KeyMap{
			OrbitLeft: []string{"left"}, OrbitRight: []string{"right"}, OrbitUp: []string{"up"}, OrbitDown: []string{"down"},
			ZoomIn: []string{"+", "="}, ZoomOut: []string{"-", "_"},
			ToggleRotate: []string{"r"}, ToggleProjection: []string{"o"}, TogglePicture: []string{"g"},
		}))
	view.SetColorLegendVisible(false)
	m := &model{session: session, chart: view, earth: e, at: at.UTC(), lights: true, width: 80}
	view.SetCamera(m.sunsetCamera())
	m.syncTexture()
	return m
}

// sunsetCamera looks at the equator a quarter turn east of the sun, so the
// line between day and night runs down the middle of the globe: day on
// the left, night and its lights on the right.
func (m *model) sunsetCamera() chart.Camera {
	_, sunLon := subsolar(m.at)
	c := chart.DefaultCamera()
	c.Alpha, c.Beta, c.Distance = 18, sunLon+90, 3.2
	c.Projection = chart.Perspective
	return c
}

// onSphere is the point of the unit sphere at a latitude and an east
// longitude in degrees: x toward 0° on the equator, y toward 90° E, z
// toward the north pole.
func onSphere(lat, lon float64) nt3dmath.Vec3 {
	la, lo := lat*math.Pi/180, lon*math.Pi/180
	return nt3dmath.Vec3{X: float32(math.Cos(la) * math.Cos(lo)), Y: float32(math.Cos(la) * math.Sin(lo)), Z: float32(math.Sin(la))}
}

// globe is the sphere as a chart series.
type globe struct{ geometry chart.Geometry }

func (g globe) Name() string                                   { return seriesName }
func (g globe) Geometry(chart.Palette) (chart.Geometry, error) { return g.geometry, nil }

// newGlobe wraps a whole-Earth picture round a unit sphere: longitude
// across the picture from 180° W, so its two edges meet at the date line,
// and latitude down it from the north pole. The picture is shown as it
// is, without the chart's own lighting.
func newGlobe(texture *chart.Texture) globe {
	const stacks, slices = 48, 96
	var g chart.Geometry
	for i := 0; i <= stacks; i++ {
		lat := -90 + 180*float64(i)/stacks
		for j := 0; j <= slices; j++ {
			p := onSphere(lat, -180+360*float64(j)/slices)
			g.Vertices = append(g.Vertices, chart.Vertex{Position: p, Normal: p, Color: color.RGBA{255, 255, 255, 255}})
			g.UV = append(g.UV, chart.UV{U: float32(j) / slices, V: 1 - float32(i)/stacks})
		}
	}
	for i := range stacks {
		for j := range slices {
			a := uint32(i*(slices+1) + j)
			b := a + slices + 1
			g.Indices = append(g.Indices, a, a+1, b, a+1, b+1, b)
		}
	}
	g.Material = &chart.Material{Texture: texture, Unlit: true}
	g.Bounds = nt3dmath.AABB{Min: nt3dmath.Vec3{X: -1, Y: -1, Z: -1}, Max: nt3dmath.Vec3{X: 1, Y: 1, Z: 1}}
	return globe{g}
}

// syncTexture draws the globe's picture for the moment, palette and
// lights now chosen, and hands it to the chart.
func (m *model) syncTexture() tea.Cmd {
	sunLat, sunLon := subsolar(m.at)
	lights := m.earth.lights
	if !m.lights {
		lights = nil
	}
	texture, err := chart.NewTexture(compose(m.earth.surface[m.palette], lights, sunLat, sunLon))
	if err != nil {
		m.err = err
		return nil
	}
	var cmd tea.Cmd
	if m.placed {
		cmd = m.chart.SetSeriesTexture(seriesName, texture)
	} else {
		cmd = m.chart.SetSeries(newGlobe(texture))
	}
	if m.err = m.chart.Err(); m.err == nil {
		m.placed = true
	}
	return cmd
}

func (m *model) tick() tea.Cmd {
	generation := m.generation
	return tea.Tick(runEvery, func(time.Time) tea.Msg { return tickMsg{generation} })
}

func (m *model) Init() tea.Cmd { return m.chart.Init() }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = v.Width
		return m, m.chart.SetSize(v.Width, max(3, v.Height-3))
	case tickMsg:
		if !m.running || v.generation != m.generation {
			return m, nil
		}
		m.at = m.at.Add(runStep)
		return m, tea.Batch(m.syncTexture(), m.tick())
	case tea.KeyPressMsg:
		switch v.String() {
		case "q", "ctrl+c":
			return m, tea.Sequence(m.chart.Dispose(), tea.Quit)
		case "e":
			m.palette = (m.palette + 1) % palette(len(m.earth.surface))
			return m, m.syncTexture()
		case "l":
			m.lights = !m.lights
			return m, m.syncTexture()
		case "[", "]", "{", "}":
			step := map[string]time.Duration{"[": -time.Hour, "]": time.Hour, "{": -30 * 24 * time.Hour, "}": 30 * 24 * time.Hour}[v.String()]
			m.at = m.at.Add(step)
			return m, m.syncTexture()
		case "n":
			m.at = time.Now().UTC()
			return m, m.syncTexture()
		case "space", " ":
			m.running = !m.running
			m.generation++
			if m.running {
				return m, m.tick()
			}
			return m, nil
		case "0":
			return m, m.chart.SetCamera(m.sunsetCamera())
		case "t":
			renderer := chart.WebGPU
			if m.chart.RequestedRenderMode() == chart.WebGPU {
				renderer = chart.Software
			}
			return m, m.chart.SetRenderMode(renderer)
		}
	}
	_, cmd := m.chart.Update(msg)
	return m, cmd
}

func (m *model) status() string {
	sunLat, sunLon := subsolar(m.at)
	ns, ew := "N", "E"
	if sunLat < 0 {
		ns = "S"
	}
	if sunLon < 0 {
		ew = "W"
	}
	lights := "lights on"
	if !m.lights {
		lights = "lights off"
	}
	clock := ""
	if m.running {
		clock = " · running"
	}
	return fmt.Sprintf("%s UTC · sun over %.1f° %s, %.1f° %s · %s palette · %s%s",
		m.at.Format("2006-01-02 15:04"), math.Abs(sunLat), ns, math.Abs(sunLon), ew, m.earth.names[m.palette], lights, clock)
}

func (m *model) View() tea.View {
	v := m.chart.View()
	status := m.status()
	if m.err != nil {
		status = m.err.Error()
	}
	renderer := m.chart.RenderMode().String()
	if requested := m.chart.RequestedRenderMode(); requested != m.chart.RenderMode() {
		renderer += fmt.Sprintf(" (requested %s", requested)
		if err := m.chart.Err(); err != nil {
			renderer += ": " + err.Error()
		}
		renderer += ")"
	}
	clip := func(s string) string { return ansi.Truncate(s, max(1, m.width), "") }
	v.Content += "\n" + clip(renderer+" · "+status)
	v.Content += "\n" + clip("arrows turn · +/- zoom · [ ] hour · { } month · space run · n now · e palette · l lights · 0 reset · q quit")
	v.Content += "\n" + clip("t renderer · r rotate · o projection · g graphics · Made with Natural Earth")
	v.AltScreen = true
	return v
}

// openEarth is the bundled Earth with the surfaces, the lights or both
// replaced by pictures on disk: surfacePaths is comma-separated, and each
// picture is named after its file.
func openEarth(surfacePaths, lightsPath string) (*earth, error) {
	surfaces, lights := bundled()
	if surfacePaths != "" {
		surfaces = nil
		for _, path := range strings.Split(surfacePaths, ",") {
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			name := filepath.Base(path)
			for _, suffix := range []string{".png", ".overview"} {
				name = strings.TrimSuffix(name, suffix)
			}
			surfaces = append(surfaces, pictureFile{name, data})
		}
	}
	if lightsPath != "" {
		data, err := os.ReadFile(lightsPath)
		if err != nil {
			return nil, err
		}
		lights = pictureFile{filepath.Base(lightsPath), data}
	}
	return newEarth(surfaces, lights)
}

func main() {
	defaultMedium := "direct"
	if runtime.GOOS == "js" {
		defaultMedium = "shm"
	}
	mediumFlag := flag.String("medium", defaultMedium, "Kitty transport: direct or shm (local terminals)")
	renderFlag := flag.String("renderer", "software", "3D renderer: software or gpu")
	atFlag := flag.String("at", "", "the moment to show, as 2006-01-02T15:04:05Z; now when empty")
	surfaceFlag := flag.String("surface", "", "whole-Earth PNG pictures to wear in place of the bundled surfaces, comma-separated")
	lightsFlag := flag.String("lights", "", "a whole-Earth PNG of city lights on a transparent background, in place of the bundled one")
	flag.Parse()
	medium := picture.KittyMediumDirect
	if *mediumFlag == "shm" {
		medium = picture.KittyMediumSharedMemory
	} else if *mediumFlag != "direct" {
		fmt.Fprintln(os.Stderr, "medium must be direct or shm")
		os.Exit(2)
	}
	renderer := chart.Software
	if *renderFlag == "gpu" {
		renderer = chart.WebGPU
	} else if *renderFlag != "software" {
		fmt.Fprintln(os.Stderr, "renderer must be software or gpu")
		os.Exit(2)
	}
	at := time.Now()
	if *atFlag != "" {
		var err error
		if at, err = time.Parse(time.RFC3339, *atFlag); err != nil {
			fmt.Fprintln(os.Stderr, "at must be a time like 2026-06-21T12:00:00Z")
			os.Exit(2)
		}
	}
	e, err := openEarth(*surfaceFlag, *lightsFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot load the Earth pictures:", err)
		os.Exit(1)
	}
	m := newModel(e, at, medium, renderer)
	err = demorun.Run(m, "globeview", "Turn a cartoon Earth through day and night", demorun.Keys{
		Primary: []key.Binding{demorun.Binding("left", "Turn left"), demorun.Binding("right", "Turn right"), demorun.Binding("]", "Hour later"), demorun.Binding("space", "Run"), demorun.Binding("e", "Palette"), demorun.Binding("l", "Lights")},
		More:    []key.Binding{demorun.Binding("up", "Tilt up"), demorun.Binding("down", "Tilt down"), demorun.Binding("[", "Hour earlier"), demorun.Binding("}", "Month later"), demorun.Binding("{", "Month earlier"), demorun.Binding("n", "Now"), demorun.Binding("+", "Closer"), demorun.Binding("-", "Farther"), demorun.Binding("t", "Renderer")},
	})
	m.session.Close()
	closeErr := m.chart.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
