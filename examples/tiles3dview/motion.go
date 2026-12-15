package main

import (
	"math"
	"time"

	tea "charm.land/bubbletea/v2"
	"nimbleterminal.dev/nt3d"
)

// The viewer keeps two cameras. Input moves the target at once, whatever the
// widget is doing. The shown camera is the one the widget draws with, and it
// is handed over only between frames: the widget throws a finished render
// away when its camera or its scene changed while it was drawn, so a camera
// set on every key or wheel step leaves the picture standing still for as
// long as the input goes on. Each time a frame can start, the shown camera
// goes part of the way to the target, by the time since the last one.
const (
	// easeTime is the time constant of the shown camera's approach: after
	// this long it has covered 63% of the way to a target that stands still.
	easeTime = 100 * time.Millisecond
	// easeFirst is the time the first frame of a motion counts for, when
	// there is no frame before it to measure from.
	easeFirst = time.Second / 30
	// easeLongest is the most time one frame counts for.
	easeLongest = 250 * time.Millisecond
	// followOverdue is how long the tileset may wait for the widget to come
	// idle before it is updated anyway: loading is not starved by a frame
	// that never ends, at the cost of that frame.
	followOverdue = 250 * time.Millisecond
)

// A shown camera this near its target is set on it: within these degrees,
// this much of the distance as a ratio's logarithm, and this fraction of the
// distance in position. About a pixel of a picture 1280 wide.
const (
	nearDegrees  = 0.05
	nearZoom     = 0.001
	nearPosition = 0.0005
)

// settled is c as the widget keeps a camera it is given: as it is used, with
// its angles and distance held to their limits.
func settled(c nt3d.Camera) nt3d.Camera {
	if c.Validate() != nil {
		return c
	}
	return c.Valid()
}

// shortWay is the turn from one azimuth to another, in degrees, the short
// way round: within ±180.
func shortWay(from, to float64) float64 { return math.Remainder(to-from, 360) }

// cameraLag is how far shown is from target: degrees of turn and tilt
// together, the distance's ratio as the absolute value of its logarithm,
// and how far the point looked at is, in world units.
func cameraLag(shown, target nt3d.Camera) (degrees, zoom, position float64) {
	degrees = math.Hypot(shortWay(shown.Azimuth, target.Azimuth), target.Elevation-shown.Elevation)
	if shown.Distance > 0 && target.Distance > 0 {
		zoom = math.Abs(math.Log(target.Distance / shown.Distance))
	}
	var sum float64
	for i := range 3 {
		d := target.Origin[i] - shown.Origin[i]
		sum += d * d
	}
	t := target.Target.Sub(shown.Target)
	sum += float64(t.X)*float64(t.X) + float64(t.Y)*float64(t.Y) + float64(t.Z)*float64(t.Z)
	return degrees, zoom, math.Sqrt(sum)
}

// cameraNear reports whether a picture from shown could not be told from
// one from target.
func cameraNear(shown, target nt3d.Camera) bool {
	degrees, zoom, position := cameraLag(shown, target)
	return degrees < nearDegrees && zoom < nearZoom && position <= nearPosition*target.Distance
}

// easeCamera is shown moved toward target for a frame that comes step after
// the last, with time constant tau: the azimuth the short way round, the
// distance by its logarithm, so a zoom is as even going in as coming out,
// and the rest in a straight line. Everything a camera has besides is
// target's. Steps add up: one of 100 ms goes as far as two of 50. The
// result is target itself once it is near enough, so a motion comes to rest.
func easeCamera(shown, target nt3d.Camera, step, tau time.Duration) nt3d.Camera {
	var none nt3d.Camera
	if tau <= 0 || shown.Pose != none.Pose || target.Pose != none.Pose || !(shown.Distance > 0) || !(target.Distance > 0) || cameraNear(shown, target) {
		return target
	}
	k := 1 - math.Exp(-float64(step)/float64(tau))
	if !(k > 0) {
		k = 0
	}
	c := target
	c.Azimuth = shown.Azimuth + k*shortWay(shown.Azimuth, target.Azimuth)
	c.Elevation = shown.Elevation + k*(target.Elevation-shown.Elevation)
	c.Distance = shown.Distance * math.Pow(target.Distance/shown.Distance, k)
	for i := range 3 {
		c.Origin[i] = shown.Origin[i] + k*(target.Origin[i]-shown.Origin[i])
	}
	c.Target = shown.Target.Add(target.Target.Sub(shown.Target).Scale(float32(k)))
	if cameraNear(c, target) {
		return target
	}
	return c
}

// aim points the target camera at c. A camera that cannot mean anything is
// refused: the step that made it is dropped.
// The camera stays between minDistance and maxDistance of what it looks at:
// closer than a doorway shows nothing but a wall, and beyond a few thousand
// kilometres a world tileset of buildings has no level coarse enough to draw.
const (
	minDistance = 20.0
	maxDistance = 4_000_000.0
)

func (m *model) aim(c nt3d.Camera) {
	c.Distance = min(maxDistance, max(minDistance, c.Distance))
	if c.Validate() == nil {
		m.target = c.Valid()
	}
}

// setCameraNow puts the widget on c at once, with nothing to ease: where the
// viewer opens, and what a snapshot is taken from.
func (m *model) setCameraNow(c nt3d.Camera) tea.Cmd {
	cmd := m.widget.SetCamera(c)
	m.shown = m.widget.Camera()
	m.target, m.lastPush = m.shown, time.Time{}
	return cmd
}

// syncCamera takes up a camera the widget changed by itself, so that the
// viewer never puts back the one it had before.
func (m *model) syncCamera() {
	if c := m.widget.Camera(); c != m.shown {
		m.shown, m.target, m.lastPush = c, c, time.Time{}
	}
}

// advance is the end of every cycle. When the widget is idle, neither
// drawing a frame nor showing one, it hands over the next camera on the way
// to the target and lets the tileset follow it: tiles that finished loading
// enter the scene and new loads begin here, between frames, so that no
// frame under way is thrown away for them. While the widget is busy nothing
// is touched, unless the tileset has waited followOverdue.
func (m *model) advance() tea.Cmd {
	if m.quitting {
		return nil
	}
	m.syncCamera()
	now := m.now()
	busy := m.widget.Busy()
	var cmds []tea.Cmd
	if !busy && m.shown != m.target {
		step := easeFirst
		if !m.lastPush.IsZero() {
			step = min(now.Sub(m.lastPush), easeLongest)
		}
		next := easeCamera(m.shown, m.target, step, easeTime)
		cmds = append(cmds, m.widget.SetCamera(next))
		m.shown, m.lastPush = m.widget.Camera(), now
		if next == m.target {
			// At rest: the camera is the widget's, to the last bit.
			m.target, m.lastPush = m.shown, time.Time{}
		}
		m.followDue, m.pushed = true, true
		m.pushes++
	}
	if m.followDue && (!busy || now.Sub(m.lastFollow) >= followOverdue) {
		m.followDue, m.lastFollow = false, now
		if m.follow() {
			cmds = append(cmds, m.widget.Refresh())
		}
	}
	return tea.Batch(cmds...)
}

// inPicture reports whether a cell is in the widget, which is the top of
// the viewer's screen.
func (m *model) inPicture(x, y int) bool {
	return x >= 0 && y >= 0 && x < m.viewWidth && y < m.viewHeight
}

// mouse moves the target camera as the widget would move its own: the wheel
// zooms by a tenth, a drag orbits two degrees a cell, and a drag with shift
// held pans the scene with the pointer. The widget is given only what does
// not move its camera: the press, and the release that ends a click, which
// it answers with its PickMsg.
func (m *model) mouse(msg tea.MouseMsg) tea.Cmd {
	e := msg.Mouse()
	switch msg.(type) {
	case tea.MouseWheelMsg:
		if !m.inPicture(e.X, e.Y) {
			return nil
		}
		switch e.Button {
		case tea.MouseWheelUp:
			m.aim(m.target.Zoom(.9))
		case tea.MouseWheelDown:
			m.aim(m.target.Zoom(1 / .9))
		}
		return nil
	case tea.MouseClickMsg:
		if m.inPicture(e.X, e.Y) && e.Button == tea.MouseLeft {
			m.drag, m.dragged = true, false
			m.dragX, m.dragY = e.X, e.Y
		}
	case tea.MouseMotionMsg:
		if !m.drag {
			return nil
		}
		dx, dy := e.X-m.dragX, e.Y-m.dragY
		m.dragX, m.dragY = e.X, e.Y
		if dx == 0 && dy == 0 {
			return nil
		}
		m.dragged = true
		if e.Mod&tea.ModShift != 0 {
			// The picture's pixels, as the widget counts them by the cell.
			width, height := m.viewWidth*8, m.viewHeight*16
			if w, h := int(m.frameWidth.Load()), int(m.frameHeight.Load()); w > 0 && h > 0 {
				width, height = w, h
			}
			px := float64(dx) * float64(width) / float64(m.viewWidth)
			py := float64(dy) * float64(height) / float64(m.viewHeight)
			m.aim(m.target.Pan(float32(px), float32(py), width, height))
		} else {
			m.aim(m.target.Orbit(-float64(dx)*2, float64(dy)*2))
		}
		return nil
	case tea.MouseReleaseMsg:
		was := m.drag && m.dragged
		m.drag = false
		if was {
			// The end of a drag is no click: the widget, which saw none of
			// the motion, would take it for one and pick.
			return nil
		}
	}
	_, cmd := m.widget.Update(msg)
	return cmd
}
