// Package cityview adapts the experimental geographic scene to a reusable Tea pane.
package cityview

import (
	tea "charm.land/bubbletea/v2"
	"fmt"
	chart "github.com/NimbleMarkets/ntcharts3d"
	"github.com/charmbracelet/x/ansi"
	"image/color"
	"math"
	"nimbleterminal.dev/ntmaps/city"
	picture "nimbleterminal.dev/ntpicture"
	"strings"
)

type Model struct {
	Chart      *chart.Model
	Scene      city.Scene
	Bounds     city.Bounds
	Label      string
	width      int
	Skipped    int
	drape      *GroundDrape
	showGround bool
	colorMode  ColorMode
}

func New(d city.Dataset, scene city.Scene, mode chart.RenderMode, medium picture.KittyMedium, sessions ...*picture.TerminalSession) (*Model, error) {
	var session *picture.TerminalSession
	if len(sessions) > 0 {
		session = sessions[0]
	}
	c := chart.New(90, 28, chart.WithRenderMode(mode), chart.WithTerminalSession(session), chart.WithKittyMedium(medium), chart.WithAutoRotate(false), chart.WithBackground(cityBackground()), chart.WithAxes(chart.Axes{X: chart.Axis{Hidden: true}, Y: chart.Axis{Hidden: true}, Z: chart.Axis{Hidden: true}}))
	c.SetColorLegendVisible(false)
	c.SetSeries(groundSeries{scene: scene})
	c.SetSeries(citySeries{geometry(scene, true, ColorsArchitectural)})
	c.SetCamera(initialCamera(scene))
	if err := c.Err(); err != nil {
		c.Close()
		return nil, err
	}
	return &Model{Chart: c, Scene: scene, Bounds: SceneGroundBounds(scene, d.Bounds), Label: d.Name, width: 90, Skipped: d.SkippedWays + d.SkippedRelations + len(scene.Issues)}, nil
}
func (m *Model) Init() tea.Cmd { return m.Chart.Init() }
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		return m, m.SetSize(v.Width, v.Height)
	case tea.MouseWheelMsg:
		if v.Button != tea.MouseWheelUp && v.Button != tea.MouseWheelDown {
			return m, nil
		}
	case tea.KeyPressMsg:
		switch v.String() {
		case "q", "ctrl+c":
			return m, tea.Sequence(m.Chart.Dispose(), tea.Quit)
		case "left", "h", "right", "l", "up", "k", "down", "j":
			return m, m.look(v.String())
		case "0":
			return m, m.Chart.SetCamera(initialCamera(m.Scene))
		case "t":
			mode := chart.WebGPU
			if m.Chart.RequestedRenderMode() == chart.WebGPU {
				mode = chart.Software
			}
			return m, m.Chart.SetRenderMode(mode)
		case "m":
			return m, m.ToggleGround()
		case "p":
			return m, m.ToggleColorMode()
		case "w", "a", "s", "d", "e", "f":
			c := m.Chart.Camera()
			step := float32(8 * m.Scene.Scale())
			angle := c.Beta * math.Pi / 180
			// Translate the orbit target and eye together; this is inspection flight,
			// with no collision detection or automatic neighborhood loading yet.
			forwardX, forwardY := float32(-math.Cos(angle)), float32(-math.Sin(angle))
			rightX, rightY := float32(-math.Sin(angle)), float32(math.Cos(angle))
			switch v.String() {
			case "w":
				c.Target.X += forwardX * step
				c.Target.Y += forwardY * step
			case "s":
				c.Target.X -= forwardX * step
				c.Target.Y -= forwardY * step
			case "d":
				c.Target.X += rightX * step
				c.Target.Y += rightY * step
			case "a":
				c.Target.X -= rightX * step
				c.Target.Y -= rightY * step
			case "e":
				c.Target.Z += step
			case "f":
				c.Target.Z -= step
			}
			return m, m.Chart.SetCamera(c)
		}
	}
	_, cmd := m.Chart.Update(msg)
	return m, cmd
}
func (m *Model) View() tea.View {
	v := m.Chart.View()
	clip := func(s string) string { return ansi.Truncate(s, max(1, m.width), "") }
	renderer := m.Chart.RenderMode().String()
	if m.Chart.RequestedRenderMode() != m.Chart.RenderMode() {
		renderer += " (requested " + m.Chart.RequestedRenderMode().String() + ")"
	}
	s := m.Scene.Stats
	hasTerrain := m.Scene.HasTerrain()
	groundDesc := "flat ground"
	if hasTerrain {
		groundDesc = fmt.Sprintf("3D terrain (%+.0fm)", m.Scene.Datum)
	}
	controls := "arrows look · WASD move · E/F rise/lower · +/- zoom · p colors · 0 reset · t renderer · g graphics · q quit"
	credit := "© OpenStreetMap contributors · ODbL · experimental city viewer"
	if m.drape != nil {
		controls = "arrows look · WASD move · E/F rise/lower · +/- zoom · m ground · p colors · 0 reset · t renderer · g graphics · q quit"
		if m.showGround {
			if hasTerrain {
				groundDesc = fmt.Sprintf("%s z%d + terrain", m.drape.Label, m.drape.Zoom)
			} else {
				groundDesc = fmt.Sprintf("%s z%d ground", m.drape.Label, m.drape.Zoom)
			}
			if m.drape.Attribution != "" && !strings.Contains(strings.ToLower(m.drape.Attribution), "openstreetmap") {
				credit = "© OpenStreetMap contributors (ODbL) · " + m.drape.Attribution
			}
		} else if hasTerrain {
			groundDesc = "3D terrain (m drapes)"
		} else {
			groundDesc = "flat ground (m drapes)"
		}
	}
	heightLine := fmt.Sprintf("architectural colors (p provenance) · heights: %d recorded · %d floors · %d defaults", s.Recorded, s.Levels, s.Default)
	if m.colorMode == ColorsProvenance {
		heightLine = fmt.Sprintf("heights: orange %d recorded · blue %d from floors · gray %d defaults (p architectural)", s.Recorded, s.Levels, s.Default)
	}
	lines := []string{
		fmt.Sprintf("%s · %s · %d buildings · %d skipped · %s", m.Label, renderer, len(m.Scene.Buildings), m.Skipped, groundDesc),
		heightLine,
		controls,
		credit,
	}
	if err := m.Chart.Err(); err != nil {
		lines[0] += " · " + err.Error()
	}
	for _, line := range lines {
		v.Content += "\n" + clip(line)
	}
	v.AltScreen = false
	return v
}

func cityBackground() color.Color         { return color.RGBA{18, 27, 38, 255} }
func (m *Model) SetSize(w, h int) tea.Cmd { m.width = w; return m.Chart.SetSize(w, max(3, h-4)) }
func (m *Model) SetScene(d city.Dataset, s city.Scene) tea.Cmd {
	m.Scene, m.Bounds, m.Label, m.Skipped = s, SceneGroundBounds(s, d.Bounds), d.Name, d.SkippedWays+d.SkippedRelations+len(s.Issues)
	m.drape, m.showGround = nil, false
	return tea.Batch(m.syncSeries(), m.Chart.SetCamera(initialCamera(s)))
}

// ReplaceScene swaps a rebuilt scene (for example toggling flat vs. 3D DEM
// terrain for the same neighborhood) while preserving the active ground drape
// and camera orientation/focus.
func (m *Model) ReplaceScene(d city.Dataset, s city.Scene) tea.Cmd {
	focus := m.Center()
	cam := m.Chart.Camera()
	m.Scene, m.Bounds, m.Label, m.Skipped = s, SceneGroundBounds(s, d.Bounds), d.Name, d.SkippedWays+d.SkippedRelations+len(s.Issues)
	x, y := s.Projection.Project(focus)
	norm := s.Normalize(city.Vec3{X: x, Y: y, Z: s.GroundElevation(x, y)})
	cam.Target.X = float32(norm.X)
	cam.Target.Y = float32(norm.Y)
	cam.Target.Z = float32(norm.Z + .12)
	return tea.Batch(m.syncSeries(), m.Chart.SetCamera(cam))
}

// ToggleColorMode switches between architectural facade tones and height-provenance colors.
func (m *Model) ToggleColorMode() tea.Cmd {
	if m.colorMode == ColorsArchitectural {
		m.colorMode = ColorsProvenance
	} else {
		m.colorMode = ColorsArchitectural
	}
	return m.syncSeries()
}

// ColorMode returns the active building coloring mode.
func (m *Model) ColorMode() ColorMode { return m.colorMode }

// SetGround drapes a north-up raster map or orthoimagery texture onto Scene.Ground,
// or restores the flat slate ground when drape is nil.
func (m *Model) SetGround(drape *GroundDrape) tea.Cmd {
	m.drape = drape
	m.showGround = drape != nil && drape.Texture != nil
	return m.syncSeries()
}

// ToggleGround switches between the draped ground texture and the flat ground + road lines.
func (m *Model) ToggleGround() tea.Cmd {
	if m.drape == nil || m.drape.Texture == nil {
		return nil
	}
	m.showGround = !m.showGround
	return m.syncSeries()
}

// GroundShowing reports whether a draped ground texture is currently visible.
func (m *Model) GroundShowing() bool {
	return m.drape != nil && m.drape.Texture != nil && m.showGround
}

func (m *Model) syncSeries() tea.Cmd {
	var active *GroundDrape
	if m.showGround {
		active = m.drape
	}
	return tea.Batch(
		m.Chart.SetSeries(groundSeries{scene: m.Scene, drape: active}),
		m.Chart.SetSeries(citySeries{geometry(m.Scene, active == nil, m.colorMode)}),
	)
}
func (m *Model) Suspend() tea.Cmd {
	c := m.Chart.Camera()
	c.AutoRotate = false
	return tea.Batch(m.Chart.SetCamera(c), m.Chart.SetRenderMode(chart.Wireframe))
}
func (m *Model) Resume(mode chart.RenderMode) tea.Cmd { return m.Chart.SetRenderMode(mode) }
func (m *Model) Dispose() tea.Cmd                     { return m.Chart.Dispose() }
func (m *Model) Close() error                         { return m.Chart.Close() }

// Center converts the camera focus back to geographic coordinates. Looking
// changes the focus; orbiting and zooming keep it fixed.
func (m *Model) Center() city.Coordinate {
	c := m.Chart.Camera()
	k := m.Scene.Scale()
	return m.Scene.Projection.Unproject(float64(c.Target.X)/k+(m.Scene.Min.X+m.Scene.Max.X)/2, float64(c.Target.Y)/k+(m.Scene.Min.Y+m.Scene.Max.Y)/2)
}
