package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	chart "github.com/NimbleMarkets/ntcharts3d"
	picture "nimbleterminal.dev/ntpicture"
)

func when(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestSubsolarPoint(t *testing.T) {
	for _, c := range []struct {
		at       string
		lat, lon float64
		tol      float64
	}{
		// The solstices and equinoxes of 2026, to the minute.
		{"2026-03-20T14:46:00Z", 0, -39.6, 0.2},
		{"2026-06-21T08:25:00Z", 23.44, 54.2, 0.2},
		{"2026-09-23T00:05:00Z", 0, 176.9, 0.2},
		{"2026-12-21T20:50:00Z", -23.44, -132.9, 0.2},
		// Noon at Greenwich in mid April and mid June, when sundials and
		// clocks agree to within seconds: the sun is over the meridian.
		{"2026-04-15T12:00:00Z", 9.8, 0, 0.3},
		{"2026-06-13T12:00:00Z", 23.2, 0, 0.3},
		// Early November, when a sundial is 16 minutes fast: the sun
		// crossed the meridian 16 minutes ago and is 4 degrees west.
		{"2026-11-03T12:00:00Z", -15.1, -4.1, 0.3},
	} {
		lat, lon := subsolar(when(t, c.at))
		if math.Abs(lat-c.lat) > c.tol || math.Abs(lon-c.lon) > c.tol {
			t.Errorf("%s: sun over %.2f, %.2f, want %.2f, %.2f", c.at, lat, lon, c.lat, c.lon)
		}
	}
	// A day on, the sun is back over almost the same meridian.
	_, a := subsolar(when(t, "2026-02-01T00:00:00Z"))
	_, b := subsolar(when(t, "2026-02-02T00:00:00Z"))
	if math.Abs(a-b) > 0.1 || a < -180 || a > 180 {
		t.Errorf("a day apart: %v and %v", a, b)
	}
}

func TestComposeShadesNightAndLightsOnlyIt(t *testing.T) {
	const w, h = 360, 180
	surface := image.NewNRGBA(image.Rect(0, 0, w, h))
	lights := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(surface.Pix); i += 4 {
		copy(surface.Pix[i:], []uint8{100, 200, 50, 255})
	}
	// One city under the sun and one on the far side, both on the equator.
	noon, midnight := image.Pt(180+10, 90), image.Pt(180+10-180, 90)
	city := color.NRGBA{255, 220, 120, 255}
	lights.SetNRGBA(noon.X, noon.Y, city)
	lights.SetNRGBA(midnight.X, midnight.Y, city)

	out := compose(surface, lights, 0, 10.5)
	if c := out.RGBAAt(noon.X, noon.Y); c != (color.RGBA{100, 200, 50, 255}) {
		t.Errorf("under the sun: %v, want the surface as it is and no light", c)
	}
	if c := out.RGBAAt(midnight.X, midnight.Y); c != (color.RGBA{255, 220, 120, 255}) {
		t.Errorf("city at midnight: %v, want its light", c)
	}
	dark := out.RGBAAt(midnight.X+5, midnight.Y)
	if want := (color.RGBA{34, 68, 17, 255}); dark != want {
		t.Errorf("night beside the city: %v, want %v", dark, want)
	}
	// Along the equator brightness only falls from noon to midnight, and
	// the line between day and night is a quarter turn from the sun.
	prev := 255
	for dx := 0; dx <= 180; dx++ {
		g := int(out.RGBAAt((noon.X+dx)%w, 91).G)
		if g > prev {
			t.Fatalf("%d degrees from noon: brighter (%d) than a degree before (%d)", dx, g, prev)
		}
		prev = g
	}
	if g := out.RGBAAt(noon.X+80, 91).G; g != 200 {
		t.Errorf("80 degrees from noon: %d, want full day", g)
	}
	if g := out.RGBAAt(noon.X+100, 91).G; g != 68 {
		t.Errorf("100 degrees from noon: %d, want night", g)
	}
	// With the sun over the north pole the north is day and the south night.
	polar := compose(surface, nil, 90, 0)
	if polar.RGBAAt(7, 20).G != 200 || polar.RGBAAt(300, 160).G != 68 {
		t.Errorf("sun over the pole: north %v, south %v", polar.RGBAAt(7, 20), polar.RGBAAt(300, 160))
	}
	// No lights layer: the city is not drawn.
	if c := compose(surface, nil, 0, 10.5).RGBAAt(midnight.X, midnight.Y); c != dark {
		t.Errorf("lights off: %v, want plain night", c)
	}
}

func TestBundledPicturesLineUp(t *testing.T) {
	e, err := loadEarth()
	if err != nil {
		t.Fatal(err)
	}
	if b := e.lights.Bounds(); b.Dx() != 2*b.Dy() || b.Dx() < 512 {
		t.Fatalf("pictures are %v, want twice as wide as tall", b)
	}
	// The lights are transparent over the open ocean and lit over a city;
	// the surface is opaque everywhere.
	at := func(lat, lon float64) (int, int) {
		b := e.lights.Bounds()
		return int((lon + 180) / 360 * float64(b.Dx())), int((90 - lat) / 180 * float64(b.Dy()))
	}
	x, y := at(-30, -130)
	if a := e.lights.NRGBAAt(x, y).A; a != 0 {
		t.Errorf("lights over the South Pacific: alpha %d", a)
	}
	x, y = at(35.68, 139.76)
	if a := e.lights.NRGBAAt(x, y).A; a < 200 {
		t.Errorf("lights over Tokyo: alpha %d", a)
	}
	for _, s := range e.surface {
		for i := 3; i < len(s.Pix); i += 4 {
			if s.Pix[i] != 255 {
				t.Fatal("the surface has a transparent pixel")
			}
		}
	}
	// Land and sea are where they should be: north is up, east is right.
	fx, fy := at(46, 2)  // France
	ax, ay := at(0, -30) // the mid Atlantic
	if f, a := e.surface[paletteDay].NRGBAAt(fx, fy), e.surface[paletteDay].NRGBAAt(ax, ay); !(f.G > f.B) || !(a.B > a.G) {
		t.Errorf("France is %v and the Atlantic %v: want green land and blue sea", f, a)
	}
}

func press(m *model, s string) {
	k := tea.KeyPressMsg{Text: s}
	if r := []rune(s); len(r) == 1 {
		k.Code = r[0]
	}
	m.Update(k)
}

func TestKeysChangeTheMomentThePaletteAndTheLights(t *testing.T) {
	e, err := loadEarth()
	if err != nil {
		t.Fatal(err)
	}
	start := when(t, "2026-06-21T12:00:00Z")
	m := newModel(e, start, picture.KittyMediumDirect, chart.Software)
	defer m.chart.Close()
	if m.err != nil || !m.placed {
		t.Fatalf("the globe was not placed: %v", m.err)
	}
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	// The camera starts a quarter turn east of the sun, on the line
	// between day and night.
	_, sunLon := subsolar(start)
	if c := m.chart.Camera(); math.Abs(c.Beta-(sunLon+90)) > 1e-9 {
		t.Errorf("camera over longitude %v, sun over %v", c.Beta, sunLon)
	}
	if s := m.View().Content; !strings.Contains(s, "2026-06-21 12:00 UTC") || !strings.Contains(s, "dusk palette") || !strings.Contains(s, "lights on") {
		t.Errorf("status: %q", s[strings.LastIndex(s[:len(s)-200], "\n")+1:])
	}
	press(m, "]")
	press(m, "]")
	press(m, "[")
	if !m.at.Equal(start.Add(time.Hour)) {
		t.Errorf("after ] ] [: %v", m.at)
	}
	press(m, "}")
	if !m.at.Equal(start.Add(time.Hour + 30*24*time.Hour)) {
		t.Errorf("after }: %v", m.at)
	}
	press(m, "{")
	press(m, "e")
	press(m, "l")
	if m.palette != paletteDay || m.lights {
		t.Errorf("palette %v, lights %v", m.palette, m.lights)
	}
	if s := m.View().Content; !strings.Contains(s, "day palette") || !strings.Contains(s, "lights off") {
		t.Error("status does not show the day palette with lights off")
	}
	press(m, "e")
	if m.palette != paletteDusk {
		t.Error("the palettes do not cycle")
	}
	// Turning the globe is the chart's, and leaves the moment alone.
	before := m.chart.Camera()
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if m.chart.Camera() == before || !m.at.Equal(start.Add(time.Hour)) {
		t.Error("the right arrow did not turn the globe alone")
	}
	press(m, "0")
	if c := m.chart.Camera(); c.Alpha != 18 || c.Distance != 3.2 {
		t.Errorf("reset camera: %+v", c)
	}
	if m.err != nil || m.chart.Err() != nil {
		t.Fatalf("errors: %v, %v", m.err, m.chart.Err())
	}
}

func TestRunningClockAdvancesAndStopsCleanly(t *testing.T) {
	e, err := loadEarth()
	if err != nil {
		t.Fatal(err)
	}
	start := when(t, "2026-01-01T00:00:00Z")
	m := newModel(e, start, picture.KittyMediumDirect, chart.Software)
	defer m.chart.Close()
	// A tick while paused does nothing.
	m.Update(tickMsg{m.generation})
	if !m.at.Equal(start) {
		t.Fatal("a tick moved a paused clock")
	}
	press(m, " ")
	if !m.running {
		t.Fatal("space did not start the clock")
	}
	running := m.generation
	m.Update(tickMsg{running})
	m.Update(tickMsg{running})
	if !m.at.Equal(start.Add(2 * runStep)) {
		t.Errorf("two ticks: %v", m.at)
	}
	press(m, " ")
	press(m, " ")
	// A tick from before the pause must not double the clock's speed.
	m.Update(tickMsg{running})
	if !m.at.Equal(start.Add(2 * runStep)) {
		t.Errorf("a stale tick moved the clock: %v", m.at)
	}
	m.Update(tickMsg{m.generation})
	if !m.at.Equal(start.Add(3 * runStep)) {
		t.Errorf("the restarted clock: %v", m.at)
	}
}

func TestGlobePutsNorthAtTheTopOfThePicture(t *testing.T) {
	opaque := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for i := 3; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i] = 255
	}
	texture, err := chart.NewTexture(opaque)
	if err != nil {
		t.Fatal(err)
	}
	g := newGlobe(texture).geometry
	if g.Material == nil || g.Material.Texture != texture || !g.Material.Unlit {
		t.Fatal("the globe must show its picture unlit")
	}
	if len(g.UV) != len(g.Vertices) || len(g.Indices)%3 != 0 {
		t.Fatal("malformed mesh")
	}
	for i, v := range g.Vertices {
		p := v.Position
		if r := math.Sqrt(float64(p.X*p.X + p.Y*p.Y + p.Z*p.Z)); math.Abs(r-1) > 1e-5 {
			t.Fatalf("vertex %d is %v from the center", i, r)
		}
		// Latitude runs down the picture from the north pole.
		wantV := (1 - math.Asin(float64(p.Z))/(math.Pi/2)) / 2
		if math.Abs(float64(g.UV[i].V)-wantV) > 1e-5 {
			t.Fatalf("vertex %d at z %v has v %v, want %v", i, p.Z, g.UV[i].V, wantV)
		}
		// Longitude runs across it from 180 W; skip the poles and the seam.
		if math.Abs(float64(p.Z)) < 0.99 && g.UV[i].U > 0.01 && g.UV[i].U < 0.99 {
			lon := math.Atan2(float64(p.Y), float64(p.X)) * 180 / math.Pi
			if wantU := (lon + 180) / 360; math.Abs(float64(g.UV[i].U)-wantU) > 1e-5 {
				t.Fatalf("vertex %d at longitude %v has u %v, want %v", i, lon, g.UV[i].U, wantU)
			}
		}
	}
	if p := onSphere(0, 90); math.Abs(float64(p.Y)-1) > 1e-6 {
		t.Errorf("90 E on the equator: %v", p)
	}
}

// pngOf encodes a plain picture of a size, for pictures handed in from disk.
func pngOf(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestOpenEarthFromFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mine := write("mine.overview.png", pngOf(t, 64, 32, color.NRGBA{200, 10, 10, 255}))
	other := write("other.png", pngOf(t, 64, 32, color.NRGBA{10, 10, 200, 255}))
	lights := write("lights.png", pngOf(t, 64, 32, color.NRGBA{}))

	e, err := openEarth(mine+","+other, lights)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.surface) != 2 || e.names[0] != "mine" || e.names[1] != "other" {
		t.Fatalf("surfaces %v", e.names)
	}
	if c := e.surface[0].NRGBAAt(3, 3); c.R != 200 {
		t.Errorf("the first surface is %v, want the picture given", c)
	}
	// The palette key walks the pictures given, however many there are.
	m := newModel(e, time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC), picture.KittyMediumDirect, chart.Software)
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	press(m, "e")
	if m.palette != 1 || !strings.Contains(m.status(), "other palette") {
		t.Errorf("palette %d, status %q", m.palette, m.status())
	}
	press(m, "e")
	if m.palette != 0 {
		t.Errorf("palette %d after going round", m.palette)
	}

	// Lights alone replace the bundled lights, and must then match the bundled surfaces.
	if _, err := openEarth("", lights); err == nil || !strings.Contains(err.Error(), "line up") {
		t.Errorf("small lights under the bundled surfaces: %v", err)
	}
	// A surface of another size than the bundled lights says what to do.
	if _, err := openEarth(mine, ""); err == nil || !strings.Contains(err.Error(), "line up") {
		t.Errorf("a surface without its lights: %v", err)
	}
	for name, data := range map[string][]byte{"empty.png": nil, "text.png": []byte("not a picture"), "cut.png": pngOf(t, 64, 32, color.NRGBA{})[:40]} {
		if _, err := openEarth(write(name, data), lights); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := openEarth(filepath.Join(dir, "missing.png"), lights); err == nil {
		t.Error("a missing file: no error")
	}
	// A picture claiming to be enormous is refused before it is decoded.
	huge := pngOf(t, 64, 32, color.NRGBA{})
	binary.BigEndian.PutUint32(huge[16:], 60000)
	binary.BigEndian.PutUint32(huge[20:], 60000)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	if _, err := openEarth(write("huge.png", huge), lights); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("an enormous picture: %v", err)
	}
}
