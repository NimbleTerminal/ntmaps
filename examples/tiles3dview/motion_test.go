package main

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/nt3d"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
	nt3dwidget "nimbleterminal.dev/nt3d/widget"
	"nimbleterminal.dev/ntmaps/examples/internal/tiles3d"
	picture "nimbleterminal.dev/ntpicture"
)

func orbitCamera(azimuth, elevation, distance float64) nt3d.Camera {
	c := viewCamera()
	c.Azimuth, c.Elevation, c.Distance = azimuth, elevation, distance
	return c.Valid()
}

func TestEaseCamera(t *testing.T) {
	const tau = 100 * time.Millisecond
	from := orbitCamera(-58, 36, 400)
	to := orbitCamera(20, 60, 9000)
	to.Origin = [3]float64{500, -300, 40}
	to.Projection = nt3d.Orthographic

	// It converges on the target itself, and stays there.
	c, steps := from, 0
	for ; c != to && steps < 200; steps++ {
		next := easeCamera(c, to, 16*time.Millisecond, tau)
		before, _, _ := cameraLag(c, to)
		after, _, _ := cameraLag(next, to)
		if after > before {
			t.Fatalf("step %d went away from the target: %g to %g degrees", steps, before, after)
		}
		c = next
	}
	if c != to || steps < 10 {
		t.Fatalf("after %d steps the camera is %+v, want the target after a glide", steps, c)
	}
	if again := easeCamera(c, to, 16*time.Millisecond, tau); again != to {
		t.Fatal("a camera at rest moved")
	}
	// What is not eased is the target's from the first step.
	if first := easeCamera(from, to, 16*time.Millisecond, tau); first.Projection != nt3d.Orthographic || first == to {
		t.Fatalf("the first step: %+v", first)
	}

	// The azimuth goes the short way round, across ±180.
	half := time.Duration(math.Round(float64(tau) * math.Ln2)) // half the way
	if got := easeCamera(orbitCamera(170, 36, 400), orbitCamera(-170, 36, 400), half, tau).Azimuth; math.Abs(got-180) > 1e-5 {
		t.Errorf("170 to -170 is at %g halfway, want 180", got)
	}
	if got := easeCamera(orbitCamera(-170, 36, 400), orbitCamera(170, 36, 400), half, tau).Azimuth; math.Abs(got+180) > 1e-5 {
		t.Errorf("-170 to 170 is at %g halfway, want -180", got)
	}
	if got := easeCamera(orbitCamera(350, 36, 400), orbitCamera(-350, 36, 400), half, tau).Azimuth; math.Abs(got-360) > 1e-5 {
		t.Errorf("350 to -350 (10) is at %g halfway, want 360", got)
	}

	// The distance goes by its logarithm: halfway from 100 to 10,000 is 1,000.
	if got := easeCamera(orbitCamera(0, 36, 100), orbitCamera(0, 36, 10_000), half, tau).Distance; math.Abs(got-1000) > 1e-4 {
		t.Errorf("100 to 10000 is at %g halfway, want 1000", got)
	}
	// The origin goes in a straight line.
	if got := easeCamera(from, to, half, tau).Origin; math.Abs(got[0]-250) > 1e-5 || math.Abs(got[1]+150) > 1e-5 || math.Abs(got[2]-20) > 1e-5 {
		t.Errorf("the origin is at %v halfway", got)
	}

	// A camera near enough is set on the target.
	near := to
	near.Azimuth += 0.04
	near.Distance *= 1.0005
	near.Origin[0] += 0.0004 * to.Distance
	if got := easeCamera(near, to, time.Millisecond, tau); got != to {
		t.Errorf("a camera within the snap is left at %+v", got)
	}
	far := to
	far.Azimuth += 0.2
	if got := easeCamera(far, to, time.Millisecond, tau); got == to {
		t.Error("a camera a fifth of a degree away was set on the target")
	}

	// Steps add up: one of 100 ms is two of 50.
	one := easeCamera(from, to, 100*time.Millisecond, tau)
	two := easeCamera(easeCamera(from, to, 50*time.Millisecond, tau), to, 50*time.Millisecond, tau)
	for name, pair := range map[string][2]float64{
		"azimuth": {one.Azimuth, two.Azimuth}, "elevation": {one.Elevation, two.Elevation}, "distance": {one.Distance, two.Distance},
		"x": {one.Origin[0], two.Origin[0]}, "y": {one.Origin[1], two.Origin[1]}, "z": {one.Origin[2], two.Origin[2]},
	} {
		if math.Abs(pair[0]-pair[1]) > 1e-9*math.Max(1, math.Abs(pair[0])) {
			t.Errorf("%s: one step of 100 ms gives %g, two of 50 ms %g", name, pair[0], pair[1])
		}
	}
	// No time, or a camera that is not an orbit, has nothing to ease.
	if got := easeCamera(from, to, 0, tau); got.Azimuth != from.Azimuth || got.Distance != from.Distance {
		t.Errorf("a step of no time moved the camera: %+v", got)
	}
	if got := easeCamera(from, to, time.Millisecond, 0); got != to {
		t.Error("no time constant does not jump to the target")
	}
}

// rig drives a viewer as Bubble Tea would, in a test's own time: it runs
// the commands a cycle returns and sends their messages back, but for a
// finished render, which it holds until finish, as a render that is still
// being drawn.
type rig struct {
	t       *testing.T
	m       *model
	at      time.Time
	held    []tea.Msg
	follows int
	picks   int
}

func newRig(t *testing.T, mode nt3d.RenderMode, start bool) *rig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	scene := nt3d.NewScene()
	tiles, err := nt3dtiles3dscene.Open(ctx, scene, nt3dtiles3d.FS(tiles3d.SampleFS()), "tileset.json", nt3dtiles3dscene.Options{Frame: tiles3d.SampleFrame()})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, at: time.Unix(1_800_000_000, 0)}
	r.m = newModel(ctx, cancel, scene, tiles, "stamford", mode, picture.KittyMediumDirect, 0)
	r.m.now = func() time.Time { return r.at }
	// With a trace the viewer notes whether a cycle updated the tileset.
	r.m.trace = tiles3d.NewTrace(nil)
	t.Cleanup(func() { r.m.Close() })
	r.send(tea.WindowSizeMsg{Width: 100, Height: 34})
	if start {
		r.run(r.m.widget.Init())
	}
	return r
}

// send is one cycle, and the cycles its commands lead to.
func (r *rig) send(msg tea.Msg) {
	_, cmd := r.m.Update(msg)
	if r.m.followed {
		r.follows++
	}
	r.run(cmd)
}

func (r *rig) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	// A command that waits, as a tick does, is left behind.
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-done:
	case <-time.After(30 * time.Millisecond):
		return
	}
	if msg == nil {
		return
	}
	if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeOf(tea.Cmd(nil)) {
		for i := range v.Len() {
			r.run(v.Index(i).Interface().(tea.Cmd))
		}
		return
	}
	if _, ok := msg.(nt3dwidget.PickMsg); ok {
		r.picks++
	}
	if strings.HasSuffix(reflect.TypeOf(msg).String(), "widget.rendered") {
		r.held = append(r.held, msg)
		return
	}
	r.send(msg)
}

// finish ends the render under way: the widget shows it and comes idle.
func (r *rig) finish() {
	r.t.Helper()
	if len(r.held) == 0 {
		r.t.Fatal("no render is under way")
	}
	held := r.held
	r.held = nil
	for _, msg := range held {
		r.send(msg)
	}
}

func keyPress(code rune, text string) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code, Text: text} }

// While the widget draws a frame the input moves the target alone: the
// widget is given one camera when it comes idle, carrying all of it, and the
// frame that was under way is shown, not thrown away.
func TestInputWhileRenderingIsOnePush(t *testing.T) {
	r := newRig(t, nt3d.Wireframe, true)
	// The first frame, of the opening camera.
	if !r.m.widget.Busy() || len(r.held) != 1 {
		t.Fatalf("no first render under way: busy %v, %d held", r.m.widget.Busy(), len(r.held))
	}
	r.finish()
	if r.m.widget.Busy() || r.m.pushes != 0 {
		t.Fatalf("at rest the widget is busy (%v) or was given %d cameras", r.m.widget.Busy(), r.m.pushes)
	}
	start := r.m.widget.Camera()

	// The first key finds the widget idle: a camera goes to it at once and
	// a render begins.
	r.send(keyPress(tea.KeyRight, ""))
	if r.m.pushes != 1 || !r.m.widget.Busy() || len(r.held) != 1 {
		t.Fatalf("after one key: %d pushes, busy %v, %d renders held", r.m.pushes, r.m.widget.Busy(), len(r.held))
	}
	drawn := r.m.widget.Camera()
	if want := settled(easeCamera(start, start.Orbit(5, 0), easeFirst, easeTime)); drawn != want {
		t.Fatalf("the first frame's camera is %+v, want %+v", drawn, want)
	}

	// Twelve more steps arrive while it is drawn.
	want := start.Orbit(5, 0)
	for range 6 {
		r.at = r.at.Add(8 * time.Millisecond)
		r.send(keyPress(tea.KeyRight, ""))
		r.send(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelDown})
		want = want.Orbit(5, 0).Zoom(1 / .9)
	}
	if r.m.pushes != 1 || r.m.widget.Camera() != drawn || len(r.held) != 1 {
		t.Fatalf("input under a render reached the widget: %d pushes, %d renders held", r.m.pushes, len(r.held))
	}
	if r.m.target != want {
		t.Fatalf("the target is %+v, want %+v", r.m.target, want)
	}

	// The render ends 80 ms after it began: it is shown, and one camera is
	// handed over, 80 ms nearer a target that holds every step.
	r.at = r.at.Add(32 * time.Millisecond)
	shownBefore := r.m.widget.FrameRate()
	r.finish()
	if r.m.pushes != 2 {
		t.Fatalf("%d cameras were handed over in all, want 2", r.m.pushes)
	}
	if got, wantCam := r.m.widget.Camera(), settled(easeCamera(drawn, want, 80*time.Millisecond, easeTime)); got != wantCam {
		t.Fatalf("the camera handed over is %+v, want %+v", got, wantCam)
	}
	if r.m.widget.FrameRate() <= shownBefore {
		t.Fatal("the frame that was under way was not shown")
	}
	if !r.m.widget.Busy() || len(r.held) != 1 {
		t.Fatal("no render began with the new camera")
	}

	// With no more input the picture glides to the target and rests there.
	for i := 0; len(r.held) > 0; i++ {
		if i > 100 {
			t.Fatal("the camera did not come to rest")
		}
		r.at = r.at.Add(40 * time.Millisecond)
		r.finish()
	}
	if r.m.widget.Camera() != want || r.m.target != want || r.m.widget.Busy() {
		t.Fatalf("at rest the camera is %+v, want %+v", r.m.widget.Camera(), want)
	}
}

// The tileset is updated, which is what brings loaded tiles into the scene,
// only between frames; a frame that takes too long does not hold it up for
// good.
func TestTilesApplyBetweenFrames(t *testing.T) {
	r := newRig(t, nt3d.Wireframe, true)
	r.finish()
	for i := 0; len(r.held) > 0 && i < 100; i++ { // the sample's tiles arrive
		time.Sleep(5 * time.Millisecond)
		r.finish()
	}
	// Idle, every tick updates it.
	before := r.follows
	r.send(streamMsg{})
	if r.follows != before+1 {
		t.Fatalf("an idle tick updated the tileset %d times", r.follows-before)
	}

	// Closer, so that more tiles are wanted, with a render under way.
	for range 12 {
		r.send(keyPress('+', "+"))
	}
	if !r.m.widget.Busy() || len(r.held) != 1 {
		t.Fatal("no render under way")
	}
	time.Sleep(100 * time.Millisecond) // loads finish, and wait to be taken
	before, revision, resident := r.follows, r.m.scene.Revision(), r.m.tiles.Stats().Resident
	for range 4 {
		r.at = r.at.Add(50 * time.Millisecond)
		r.send(streamMsg{})
	}
	if r.follows != before || r.m.scene.Revision() != revision || r.m.tiles.Stats().Resident != resident || !r.m.followDue {
		t.Fatalf("the tileset was updated under a render: %d times, scene revision %d to %d", r.follows-before, revision, r.m.scene.Revision())
	}
	// The frame is shown, and then the tileset follows.
	r.finish()
	if r.follows != before+1 || r.m.followDue {
		t.Fatalf("after the frame the tileset was updated %d times", r.follows-before)
	}

	// A render that goes on past the deadline no longer holds it up.
	if !r.m.widget.Busy() {
		r.send(keyPress(tea.KeyLeft, ""))
	}
	if !r.m.widget.Busy() {
		t.Fatal("no render under way")
	}
	before = r.follows
	r.at = r.at.Add(followOverdue - time.Millisecond)
	r.send(streamMsg{})
	if r.follows != before {
		t.Fatal("the tileset was updated under a render before the deadline")
	}
	r.at = r.at.Add(time.Millisecond)
	r.send(streamMsg{})
	if r.follows != before+1 {
		t.Fatal("the tileset was not updated once the deadline passed")
	}
}

// The mouse moves the target as the widget would have moved its camera.
func TestMouseMovesTargetAsWidgetWould(t *testing.T) {
	const cols, rows, cellW, cellH = 100, 30, 9, 18 // the picture, of a 100 by 34 screen
	left := func(x, y int, mod tea.KeyMod) tea.Mouse {
		return tea.Mouse{X: x, Y: y, Button: tea.MouseLeft, Mod: mod}
	}
	press := tea.MouseClickMsg(left(40, 10, 0))
	for name, tc := range map[string]struct {
		msgs []tea.Msg
		want func(nt3d.Camera) nt3d.Camera
	}{
		"wheel up": {[]tea.Msg{tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelUp}}, func(c nt3d.Camera) nt3d.Camera { return c.Zoom(.9) }},
		"wheel down twice": {[]tea.Msg{tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelDown}, tea.MouseWheelMsg{X: 99, Y: 29, Button: tea.MouseWheelDown}},
			func(c nt3d.Camera) nt3d.Camera { return c.Zoom(1 / .9).Zoom(1 / .9) }},
		"wheel sideways":          {[]tea.Msg{tea.MouseWheelMsg{X: 5, Y: 5, Button: tea.MouseWheelLeft}}, func(c nt3d.Camera) nt3d.Camera { return c }},
		"wheel below the picture": {[]tea.Msg{tea.MouseWheelMsg{X: 5, Y: 30, Button: tea.MouseWheelUp}}, func(c nt3d.Camera) nt3d.Camera { return c }},
		"drag": {[]tea.Msg{press, tea.MouseMotionMsg(left(43, 8, 0)), tea.MouseMotionMsg(left(44, 8, 0)), tea.MouseReleaseMsg(left(44, 8, 0))},
			func(c nt3d.Camera) nt3d.Camera { return c.Orbit(-6, -4).Orbit(-2, 0) }},
		"drag that goes nowhere": {[]tea.Msg{press, tea.MouseMotionMsg(left(40, 10, 0))}, func(c nt3d.Camera) nt3d.Camera { return c }},
		"drag with shift": {[]tea.Msg{press, tea.MouseMotionMsg(left(47, 13, tea.ModShift))},
			func(c nt3d.Camera) nt3d.Camera {
				return c.Pan(float32(7*cellW), float32(3*cellH), cols*cellW, rows*cellH)
			}},
		"motion with no button down": {[]tea.Msg{tea.MouseMotionMsg(left(43, 8, 0))}, func(c nt3d.Camera) nt3d.Camera { return c }},
		"motion after the release": {[]tea.Msg{press, tea.MouseReleaseMsg(left(40, 10, 0)), tea.MouseMotionMsg(left(50, 10, 0))},
			func(c nt3d.Camera) nt3d.Camera { return c }},
		"press below the picture": {[]tea.Msg{tea.MouseClickMsg(left(40, 31, 0)), tea.MouseMotionMsg(left(45, 31, 0))}, func(c nt3d.Camera) nt3d.Camera { return c }},
		"press with another button": {[]tea.Msg{tea.MouseClickMsg(tea.Mouse{X: 40, Y: 10, Button: tea.MouseRight}), tea.MouseMotionMsg(left(45, 10, 0))},
			func(c nt3d.Camera) nt3d.Camera { return c }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nt3d.Wireframe, false)
			r.m.frameWidth.Store(cols * cellW)
			r.m.frameHeight.Store(rows * cellH)
			start := r.m.target
			for _, msg := range tc.msgs {
				r.send(msg)
			}
			if want := tc.want(start); r.m.target != want {
				t.Errorf("the target is\n%+v, want\n%+v", r.m.target, want)
			}
		})
	}
}

// A click says what it hit in the line under the picture, in place of the
// keys, and a click on nothing gives the keys back.
func TestClickIsDescribed(t *testing.T) {
	r := newRig(t, nt3d.Wireframe, true)
	r.finish()
	keys := r.m.View().Content
	r.m.picked = "Café Tower"
	if got := r.m.View().Content; !strings.Contains(got, "▸ Café Tower") || strings.Contains(got, "WASD") {
		t.Errorf("the picked building is not shown in place of the keys:\n%s", got)
	}
	r.send(nt3dwidget.PickMsg{})
	if r.m.picked != "" || !strings.Contains(keys, "click a building") || !strings.Contains(r.m.View().Content, "click a building") {
		t.Errorf("a click on nothing leaves %q", r.m.picked)
	}
	if got := r.m.describe(&nt3d.Hit{}); got != "" {
		t.Errorf("the ground is described as %q", got)
	}
}

// The widget still sees a click, and answers it with its PickMsg; the end
// of a drag is no click.
func TestMouseClickStillPicks(t *testing.T) {
	r := newRig(t, nt3d.Wireframe, true)
	r.finish()
	at := tea.Mouse{X: 20, Y: 10, Button: tea.MouseLeft}
	clicked := false
	for i := 0; i < 50 && !clicked; i++ {
		r.m.View() // the widget learns where it is on the screen
		time.Sleep(5 * time.Millisecond)
		r.send(tea.MouseClickMsg(at))
		r.send(tea.MouseReleaseMsg(at))
		clicked = r.picks > 0
	}
	if !clicked {
		t.Fatal("a click in the picture brought no PickMsg from the widget")
	}
	picks, start := r.picks, r.m.target
	r.send(tea.MouseClickMsg(at))
	r.send(tea.MouseMotionMsg(tea.Mouse{X: 25, Y: 10, Button: tea.MouseLeft}))
	r.send(tea.MouseReleaseMsg(tea.Mouse{X: 25, Y: 10, Button: tea.MouseLeft}))
	if r.picks != picks {
		t.Error("the end of a drag was taken for a click")
	}
	if r.m.target != start.Orbit(-10, 0) {
		t.Errorf("the drag left the target at %+v", r.m.target)
	}
}

// One press of a key glides to the camera the same press used to jump to.
func TestSingleKeyEndsOnOldStep(t *testing.T) {
	fly := func(c nt3d.Camera, forward, right, up float64) nt3d.Camera {
		step := max(2.0, c.Distance*0.08)
		az := c.Azimuth * math.Pi / 180
		c.Origin[0] += step * (forward*-math.Cos(az) + right*-math.Sin(az))
		c.Origin[1] += step * (forward*-math.Sin(az) + right*math.Cos(az))
		c.Origin[2] += step * 0.6 * up
		return c
	}
	for name, tc := range map[string]struct {
		key  tea.KeyPressMsg
		step func(nt3d.Camera) nt3d.Camera
	}{
		"left":  {keyPress(tea.KeyLeft, ""), func(c nt3d.Camera) nt3d.Camera { c.Azimuth -= 5; return c }},
		"right": {keyPress('l', "l"), func(c nt3d.Camera) nt3d.Camera { c.Azimuth += 5; return c }},
		"up":    {keyPress(tea.KeyUp, ""), func(c nt3d.Camera) nt3d.Camera { c.Elevation = min(maxElevation, c.Elevation+5); return c }},
		"down":  {keyPress('j', "j"), func(c nt3d.Camera) nt3d.Camera { c.Elevation = max(-maxElevation, c.Elevation-5); return c }},
		"in":    {keyPress('+', "+"), func(c nt3d.Camera) nt3d.Camera { c.Distance = max(2, c.Distance*0.85); return c }},
		"out":   {keyPress('-', "-"), func(c nt3d.Camera) nt3d.Camera { c.Distance = min(50_000, c.Distance/0.85); return c }},
		"w":     {keyPress('w', "w"), func(c nt3d.Camera) nt3d.Camera { return fly(c, 1, 0, 0) }},
		"s":     {keyPress('s', "s"), func(c nt3d.Camera) nt3d.Camera { return fly(c, -1, 0, 0) }},
		"d":     {keyPress('d', "d"), func(c nt3d.Camera) nt3d.Camera { return fly(c, 0, 1, 0) }},
		"a":     {keyPress('a', "a"), func(c nt3d.Camera) nt3d.Camera { return fly(c, 0, -1, 0) }},
		"e":     {keyPress('e', "e"), func(c nt3d.Camera) nt3d.Camera { return fly(c, 0, 0, 1) }},
		"f":     {keyPress('f', "f"), func(c nt3d.Camera) nt3d.Camera { return fly(c, 0, 0, -1) }},
		"o": {keyPress('o', "o"), func(c nt3d.Camera) nt3d.Camera {
			c.Projection = nt3d.Orthographic
			return c
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nt3d.Wireframe, true)
			r.finish()
			for i := 0; len(r.held) > 0 && i < 100; i++ {
				r.finish()
			}
			// What the viewer did before it eased: the widget's camera,
			// stepped, and set on the widget.
			want := settled(tc.step(r.m.widget.Camera()))
			pushes := r.m.pushes
			r.send(tc.key)
			for i := 0; len(r.held) > 0; i++ {
				if i > 100 {
					t.Fatal("the camera did not come to rest")
				}
				r.at = r.at.Add(60 * time.Millisecond)
				r.finish()
			}
			if got := r.m.widget.Camera(); got != want {
				t.Fatalf("the camera rests at\n%+v, want\n%+v", got, want)
			}
			if glide := r.m.pushes - pushes; name != "o" && glide < 3 {
				t.Errorf("the camera reached the step in %d frames, want a glide", glide)
			}
		})
	}
	// 0 goes home the same way.
	r := newRig(t, nt3d.Wireframe, false)
	home := r.m.widget.Camera()
	r.m.initialCam = home
	for range 5 {
		r.send(keyPress('w', "w"))
		r.send(keyPress(tea.KeyRight, ""))
	}
	r.send(keyPress('0', "0"))
	for i := 0; r.m.shown != r.m.target && i < 200; i++ {
		r.at = r.at.Add(50 * time.Millisecond)
		r.send(streamMsg{})
	}
	if r.m.widget.Camera() != home {
		t.Fatalf("0 left the camera at %+v", r.m.widget.Camera())
	}
}

// A snapshot is taken from the camera asked for, to the bit: the opening
// camera is set on the widget at once, and nothing eases without input.
func TestOpeningCameraIsNotEased(t *testing.T) {
	r := newRig(t, nt3d.Software, false)
	want := flagCamera(r.m.widget.Camera(), 2500, 135, 70)
	r.m.setCameraNow(want)
	if got := r.m.widget.Camera(); got != settled(want) || r.m.target != got || r.m.shown != got {
		t.Fatalf("the opening camera is %+v, want %+v", got, settled(want))
	}
	if err := snapshotSettle(r.m.ctx, r.m); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.m.widget.Snapshot(160, 90); err != nil {
		t.Fatal(err)
	}
	r.send(streamMsg{})
	if got := r.m.widget.Camera(); got != settled(want) || r.m.pushes != 0 {
		t.Fatalf("with no input the camera moved to %+v (%d pushes)", got, r.m.pushes)
	}
	// A camera the widget changes by itself is taken up, not put back.
	other := want.Orbit(30, 0)
	r.m.widget.SetCamera(other)
	r.send(streamMsg{})
	if got := r.m.widget.Camera(); got != other || r.m.target != other || r.m.pushes != 0 {
		t.Fatalf("the widget's own camera was not kept: %+v", got)
	}
}

// The camera cannot be aimed closer than minDistance or farther than
// maxDistance, however far a wheel or a key is taken.
func TestAimClampsDistance(t *testing.T) {
	var m model
	c := nt3d.DefaultCamera()
	for _, tc := range []struct{ in, want float64 }{
		{1e-9, minDistance}, {5, minDistance}, {minDistance, minDistance},
		{1500, 1500}, {maxDistance, maxDistance}, {1e12, maxDistance},
	} {
		c.Distance = tc.in
		m.aim(c)
		if m.target.Distance != tc.want {
			t.Errorf("aim at distance %g: target %g, want %g", tc.in, m.target.Distance, tc.want)
		}
	}
}
