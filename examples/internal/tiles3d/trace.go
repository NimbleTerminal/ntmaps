package tiles3d

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
)

// Trace records where a viewer's time goes while a tileset streams: every
// fetch, every tile that enters or leaves the scene, and every cycle of the
// viewer's update loop. Events are kept in memory, in slices made ahead, and
// written only by Close: newline-delimited JSON, one object an event, each
// with "t", milliseconds since the trace began, and "kind".
//
// A nil *Trace is a viewer that is not tracing: Fetcher returns the fetcher
// it was given, and nothing else should be called.
type Trace struct {
	start    time.Time
	inFlight atomic.Int32

	mu       sync.Mutex
	closed   bool
	meta     map[string]any
	fetches  []TraceFetch
	tiles    []TraceTile
	frames   []TraceFrame
	fetchEnd map[string]float64 // a content URI to when its last fetch ended

	// What the last frame left, for the next one's differences.
	prev                           nt3dtiles3dscene.Stats
	prevPose                       pose
	lastT, lastMove, lastRender    float64
	hasFrame, everMoved, hasRender bool
}

// pose is where a camera stood.
type pose struct {
	azimuth, elevation, distance float64
	origin                       [3]float64
}

// TraceFetch is one call of the tileset's fetcher. T is when it began.
type TraceFetch struct {
	T    float64 `json:"t"`
	Kind string  `json:"kind"` // "fetch"
	// What is "tileset", "subtree" or "content", and Level the tile's level
	// where the path says it, -1 where it does not.
	What  string `json:"what"`
	Level int    `json:"level"`
	// Path is the URI without its scheme, host, query and fragment.
	Path  string  `json:"path"`
	Ms    float64 `json:"ms"`
	Bytes int     `json:"bytes"`
	// InFlight is how many other fetches were under way when this one began.
	InFlight int `json:"in_flight"`
	// Canceled says the viewer stopped the fetch, which is no failure: the
	// view moved on. Err is any other error.
	Canceled bool   `json:"canceled,omitempty"`
	Err      string `json:"err,omitempty"`
}

// TraceTile is a tile entering ("loaded") or leaving ("unloaded") the scene,
// on the goroutine that updates the tileset.
type TraceTile struct {
	T      float64 `json:"t"`
	Kind   string  `json:"kind"` // "tile"
	Op     string  `json:"op"`
	Level  int     `json:"level"`
	Path   string  `json:"path"`
	Bytes  int64   `json:"bytes"`
	Splats int     `json:"splats"`
	// WaitMs is how long the tile took from the end of its last content's
	// fetch to being in the scene: its decoding, on a worker, and then the
	// wait for the next update to take it. -1 when the fetch was not seen.
	WaitMs float64 `json:"wait_ms"`
}

// TraceFrame is one cycle of the viewer: one message through its update, or
// one step of a headless run. T is when the cycle ended.
type TraceFrame struct {
	T    float64 `json:"t"`
	Kind string  `json:"kind"` // "frame"
	// Cause is what the cycle was for: "tick", "key", "mouse", "wake",
	// "rendered", "presented", "resize", "ground", "settle", "snapshot" or
	// "other"; Detail the key, the mouse event, or the message's type.
	Cause  string `json:"cause"`
	Detail string `json:"detail,omitempty"`
	// DtMs is the time since the cycle before, and CycleMs how long this one
	// held the viewer's goroutine in its update; ViewMs the view built after.
	DtMs    float64 `json:"dt_ms"`
	CycleMs float64 `json:"cycle_ms"`
	ViewMs  float64 `json:"view_ms"`
	// Followed says the tileset was updated in this cycle, UpdateMs for how
	// long: loads applied, tiles chosen, loads begun.
	Followed bool    `json:"followed"`
	UpdateMs float64 `json:"update_ms"`
	// RenderMs is the widget's time for the last frame it rendered, new when
	// Cause is "rendered". Shown says a frame reached the terminal in this
	// cycle, and PresentMs how long after it was rendered.
	RenderMs  float64 `json:"render_ms"`
	Shown     bool    `json:"shown"`
	PresentMs float64 `json:"present_ms,omitempty"`
	// The camera recorded is the one the input aims at. Moved says it
	// changed in this cycle, Moving that it, or the camera the picture is
	// drawn from, had within the last quarter second.
	Moved    bool    `json:"moved"`
	Moving   bool    `json:"moving"`
	Distance float64 `json:"distance"`
	// Pushed says the renderer was given a camera in this cycle: a viewer
	// that eases its picture toward the camera aimed at hands one over
	// between frames. The lags are how far the camera drawn from is behind
	// the one aimed at as the cycle ends: degrees of turn and tilt, percent
	// of the distance, and meters of the point looked at.
	Pushed      bool    `json:"pushed,omitempty"`
	LagDegrees  float64 `json:"lag_degrees,omitempty"`
	LagZoomPct  float64 `json:"lag_zoom_pct,omitempty"`
	LagPosition float64 `json:"lag_position,omitempty"`
	// How far the camera went in this cycle, when it Moved: degrees turned,
	// the distance's ratio to the one before, and meters its origin flew.
	Azimuth       float64 `json:"azimuth"`
	Elevation     float64 `json:"elevation"`
	DAzimuth      float64 `json:"d_azimuth,omitempty"`
	DElevation    float64 `json:"d_elevation,omitempty"`
	DistanceRatio float64 `json:"distance_ratio,omitempty"`
	DOrigin       float64 `json:"d_origin,omitempty"`

	Selected       int     `json:"selected"`
	Loading        int     `json:"loading"`
	Resident       int     `json:"resident"`
	ResidentBytes  int64   `json:"resident_bytes"`
	SplatsSelected int     `json:"splats_selected"`
	SplatsResident int     `json:"splats_resident"`
	Evictions      int     `json:"evictions"`
	Failed         int     `json:"failed"`
	SSE            float64 `json:"sse"`     // the threshold the selection used
	SSEMax         float64 `json:"sse_max"` // the threshold asked for
	// What became resident, and what was shown, since the cycle before.
	DResident       int `json:"d_resident"`
	DSplatsResident int `json:"d_splats_resident"`
	DSelected       int `json:"d_selected"`
}

// FrameSample is what a viewer knows of one cycle.
type FrameSample struct {
	Cause, Detail string
	Cycle, Update time.Duration
	Followed      bool
	Render        time.Duration
	Shown, Moved  bool
	// Distance, Azimuth, Elevation and Origin are the camera the input aims
	// at. A viewer whose picture follows it by steps of its own says with
	// Pushed that the renderer was given a camera, and with the lags how far
	// that camera is behind: degrees, the absolute logarithm of the
	// distances' ratio, and the distance between the points looked at.
	Pushed                           bool
	LagDegrees, LagZoom, LagPosition float64
	Distance                         float64
	Azimuth                          float64
	Elevation                        float64
	Origin                           [3]float64
	MaxSSE                           float64
	Stats                            nt3dtiles3dscene.Stats
}

// movingFor is how long after a change the camera counts as moving.
const movingFor = 250.0

// NewTrace begins a trace now. meta is written as the first event, of kind
// "start": what was run.
func NewTrace(meta map[string]any) *Trace {
	return &Trace{
		start:    time.Now(),
		meta:     meta,
		fetches:  make([]TraceFetch, 0, 1<<13),
		tiles:    make([]TraceTile, 0, 1<<13),
		frames:   make([]TraceFrame, 0, 1<<16),
		fetchEnd: make(map[string]float64, 1<<13),
	}
}

func sq(v float64) float64 { return v * v }

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

func millis(d time.Duration) float64 { return round3(float64(d) / float64(time.Millisecond)) }

func (tr *Trace) since(at time.Time) float64 { return millis(at.Sub(tr.start)) }

// TraceKind reads what a URI fetches from its path: a "tileset" (.json), a
// "subtree" (.subtree) or "content" (anything else), and the tile's level
// where the path ends level/x/y or level/x/y/z, as an implicit tree's
// templates have it; -1 otherwise.
func TraceKind(uri string) (what string, level int) {
	segs := strings.Split(strings.Trim(tracePath(uri), "/"), "/")
	last := segs[len(segs)-1]
	ext := path.Ext(last)
	what = "content"
	switch strings.ToLower(ext) {
	case ".json":
		what = "tileset"
	case ".subtree":
		what = "subtree"
	}
	segs[len(segs)-1] = strings.TrimSuffix(last, ext)
	run := 0
	for run < len(segs) && isNumber(segs[len(segs)-1-run]) {
		run++
	}
	level = -1
	if run == 3 || run == 4 {
		level, _ = strconv.Atoi(segs[len(segs)-run])
	}
	return what, level
}

func isNumber(s string) bool {
	if s == "" || len(s) > 9 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// tracePath is a URI's path: no scheme, host, query or fragment, where keys
// travel.
func tracePath(uri string) string {
	if i := strings.IndexAny(uri, "?#"); i >= 0 {
		uri = uri[:i]
	}
	if i := strings.Index(uri, "://"); i >= 0 {
		uri = uri[i+3:]
		if j := strings.IndexByte(uri, '/'); j >= 0 {
			uri = uri[j:]
		} else {
			uri = ""
		}
	}
	return uri
}

// Fetcher returns f with every fetch recorded; f itself when tr is nil.
func (tr *Trace) Fetcher(f nt3dtiles3d.Fetcher) nt3dtiles3d.Fetcher {
	if tr == nil || f == nil {
		return f
	}
	return nt3dtiles3d.FetcherFunc(func(ctx context.Context, uri string) ([]byte, error) {
		others := int(tr.inFlight.Add(1)) - 1
		began := time.Now()
		data, err := f.Fetch(ctx, uri)
		took := time.Since(began)
		tr.inFlight.Add(-1)

		what, level := TraceKind(uri)
		e := TraceFetch{T: tr.since(began), Kind: "fetch", What: what, Level: level, Path: tracePath(uri), Ms: millis(took), Bytes: len(data), InFlight: others}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				e.Canceled = true
			} else if e.Err = err.Error(); len(e.Err) > 200 {
				e.Err = e.Err[:200]
			}
		}
		tr.mu.Lock()
		if !tr.closed {
			tr.fetches = append(tr.fetches, e)
			if err == nil {
				tr.fetchEnd[uri] = e.T + e.Ms
			}
		}
		tr.mu.Unlock()
		return data, err
	})
}

// TileLoaded and TileUnloaded are a tileset's Options.OnTileLoaded and
// OnTileUnloaded.
func (tr *Trace) TileLoaded(t *nt3dtiles3dscene.Tile) { tr.tile("loaded", t) }

func (tr *Trace) TileUnloaded(t *nt3dtiles3dscene.Tile) { tr.tile("unloaded", t) }

func (tr *Trace) tile(op string, t *nt3dtiles3dscene.Tile) {
	if t == nil {
		return
	}
	e := TraceTile{T: tr.since(time.Now()), Kind: "tile", Op: op, Level: t.Level, Bytes: t.Bytes, Splats: t.Splats, WaitMs: -1}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.closed {
		return
	}
	if len(t.URIs) > 0 {
		e.Path = tracePath(t.URIs[0])
	}
	if op == "loaded" {
		ended, seen := 0.0, false
		for _, uri := range t.URIs {
			if at, ok := tr.fetchEnd[uri]; ok {
				ended, seen = max(ended, at), true
			}
		}
		if seen {
			e.WaitMs = round3(max(0, e.T-ended))
		}
	}
	tr.tiles = append(tr.tiles, e)
}

// Frame records one cycle of the viewer, ending now.
func (tr *Trace) Frame(s FrameSample) {
	now := tr.since(time.Now())
	st := s.Stats
	f := TraceFrame{
		T: now, Kind: "frame", Cause: s.Cause, Detail: s.Detail,
		CycleMs: millis(s.Cycle), Followed: s.Followed, UpdateMs: millis(s.Update), RenderMs: millis(s.Render),
		Shown: s.Shown, Moved: s.Moved, Distance: round3(s.Distance), Azimuth: round3(s.Azimuth), Elevation: round3(s.Elevation),
		Selected: st.Selected, Loading: st.Loading, Resident: st.Resident, ResidentBytes: st.ResidentBytes,
		SplatsSelected: st.SplatsSelected, SplatsResident: st.SplatsResident, Evictions: st.Evictions, Failed: st.Failed,
		SSE: st.ScreenSpaceError, SSEMax: s.MaxSSE,
		Pushed: s.Pushed, LagDegrees: round3(s.LagDegrees), LagZoomPct: round3(100 * math.Expm1(s.LagZoom)), LagPosition: round3(s.LagPosition),
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.closed {
		return
	}
	if tr.hasFrame {
		f.DtMs = round3(now - tr.lastT)
	} else {
		// The first cycle has no camera before it to have moved from.
		s.Moved, f.Moved = false, false
	}
	f.DResident = st.Resident - tr.prev.Resident
	f.DSplatsResident = st.SplatsResident - tr.prev.SplatsResident
	f.DSelected = st.Selected - tr.prev.Selected
	at := pose{s.Azimuth, s.Elevation, s.Distance, s.Origin}
	if s.Moved || s.Pushed {
		tr.lastMove, tr.everMoved = now, true
	}
	if s.Moved {
		if was := tr.prevPose; tr.hasFrame {
			f.DAzimuth = round3(math.Remainder(at.azimuth-was.azimuth, 360))
			f.DElevation = round3(at.elevation - was.elevation)
			if was.distance > 0 && at.distance != was.distance {
				f.DistanceRatio = round3(at.distance / was.distance)
			}
			f.DOrigin = round3(math.Sqrt(sq(at.origin[0]-was.origin[0]) + sq(at.origin[1]-was.origin[1]) + sq(at.origin[2]-was.origin[2])))
		}
	}
	tr.prevPose = at
	f.Moving = tr.everMoved && now-tr.lastMove <= movingFor
	if s.Cause == "rendered" || s.Cause == "snapshot" {
		tr.lastRender, tr.hasRender = now, true
	}
	if s.Shown && tr.hasRender {
		f.PresentMs = round3(now - tr.lastRender)
	}
	tr.prev, tr.lastT, tr.hasFrame = st, now, true
	tr.frames = append(tr.frames, f)
}

// View adds the time the viewer took to build its view to the cycle it
// followed.
func (tr *Trace) View(took time.Duration) {
	tr.mu.Lock()
	if n := len(tr.frames); n > 0 && !tr.closed {
		tr.frames[n-1].ViewMs = round3(tr.frames[n-1].ViewMs + millis(took))
	}
	tr.mu.Unlock()
}

// Close ends the trace: it writes the events to file, and what they come to
// to file+".summary.txt" and to summary (the viewer's stderr, once its
// screen is gone). Nothing is recorded after it.
func (tr *Trace) Close(file string, summary io.Writer) error {
	tr.mu.Lock()
	if tr.closed {
		tr.mu.Unlock()
		return nil
	}
	tr.closed = true
	length := tr.since(time.Now())
	tr.mu.Unlock()

	text := "tiles3dview trace: " + file + "\n" + tr.summarize(length)
	first := tr.write(file)
	if err := os.WriteFile(file+".summary.txt", []byte(text), 0o644); err != nil && first == nil {
		first = err
	}
	if summary != nil {
		if _, err := io.WriteString(summary, text); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// write writes every event, in order of time, as one JSON object a line.
func (tr *Trace) write(file string) error {
	type line struct {
		t    float64
		data []byte
	}
	lines := make([]line, 0, 1+len(tr.fetches)+len(tr.tiles)+len(tr.frames))
	add := func(t float64, v any) error {
		data, err := json.Marshal(v)
		if err == nil {
			lines = append(lines, line{t, data})
		}
		return err
	}
	head := map[string]any{"t": 0.0, "kind": "start"}
	for k, v := range tr.meta {
		if k != "t" && k != "kind" {
			head[k] = v
		}
	}
	if err := add(-1, head); err != nil {
		return err
	}
	for i := range tr.fetches {
		if err := add(tr.fetches[i].T, &tr.fetches[i]); err != nil {
			return err
		}
	}
	for i := range tr.tiles {
		if err := add(tr.tiles[i].T, &tr.tiles[i]); err != nil {
			return err
		}
	}
	for i := range tr.frames {
		if err := add(tr.frames[i].T, &tr.frames[i]); err != nil {
			return err
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].t < lines[j].t })
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	w := bufio.NewWriterSize(f, 1<<20)
	for _, l := range lines {
		w.Write(l.data)
		w.WriteByte('\n')
	}
	err = w.Flush()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// dist is how a set of durations is spread.
type dist struct {
	N                       int
	Median, P95, P99, Worst float64
	Sum                     float64
}

// percentile is the p-th percentile of sorted, which is in ascending order,
// by nearest rank: the smallest value with at least p percent of the values
// at or below it. 0 for no values.
func percentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(n)))
	return sorted[max(1, min(n, rank))-1]
}

// distribution sorts values and measures them.
func distribution(values []float64) dist {
	sort.Float64s(values)
	d := dist{N: len(values), Median: percentile(values, 50), P95: percentile(values, 95), P99: percentile(values, 99)}
	for _, v := range values {
		d.Sum += v
	}
	if d.N > 0 {
		d.Worst = values[d.N-1]
	}
	return d
}

func (d dist) String() string {
	return fmt.Sprintf("n %6d  median %8.1f  p95 %8.1f  p99 %8.1f  worst %8.1f", d.N, d.Median, d.P95, d.P99, d.Worst)
}

func mib(bytes float64) float64 { return bytes / (1 << 20) }

// summarize says what the events come to, for a person to read.
func (tr *Trace) summarize(length float64) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	frames, fetches, tiles := tr.frames, tr.fetches, tr.tiles

	keys := make([]string, 0, len(tr.meta))
	for k := range tr.meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p("  %s: %v\n", k, tr.meta[k])
	}

	shown := 0
	for i := range frames {
		if frames[i].Shown {
			shown++
		}
	}
	p("session %.2f s · %d cycles of the viewer's loop · %d frames shown", length/1000, len(frames), shown)
	if shown > 0 && length > 0 {
		p(" (%.1f a second overall)", float64(shown)/(length/1000))
	}
	p("\n(all times in ms unless said otherwise)\n")

	// Cycles, by what they were for.
	p("\ncycles by cause: dt is the time since the cycle before, of any cause; period since the last of the same cause\n")
	type causeRows struct{ dt, period []float64 }
	byCause := map[string]*causeRows{}
	lastOf := map[string]float64{}
	var allDt []float64
	for i := range frames {
		f := &frames[i]
		rows := byCause[f.Cause]
		if rows == nil {
			rows = &causeRows{}
			byCause[f.Cause] = rows
		}
		if i > 0 {
			rows.dt = append(rows.dt, f.DtMs)
			allDt = append(allDt, f.DtMs)
		}
		if at, ok := lastOf[f.Cause]; ok {
			rows.period = append(rows.period, f.T-at)
		}
		lastOf[f.Cause] = f.T
	}
	causes := make([]string, 0, len(byCause))
	for c := range byCause {
		causes = append(causes, c)
	}
	sort.Strings(causes)
	for _, c := range causes {
		period := distribution(byCause[c].period)
		p("  %-10s dt %v | period median %8.1f  p95 %8.1f\n", c, distribution(byCause[c].dt), period.Median, period.P95)
	}
	p("  %-10s dt %v\n", "(all)", distribution(allDt))

	// Frames shown, and what each stage of a cycle cost.
	var gaps, movingGaps, present, render, update, updateArrived, updateIdle, cycle, view []float64
	type gap struct {
		ms float64
		i  int
	}
	var worstMoving []gap
	lastShown := -1.0
	for i := range frames {
		f := &frames[i]
		if f.Shown {
			if lastShown >= 0 {
				gaps = append(gaps, f.T-lastShown)
				if f.Moving {
					movingGaps = append(movingGaps, f.T-lastShown)
					worstMoving = append(worstMoving, gap{f.T - lastShown, i})
				}
			}
			lastShown = f.T
			if f.PresentMs > 0 {
				present = append(present, f.PresentMs)
			}
		}
		if f.Cause == "rendered" || f.Cause == "snapshot" {
			render = append(render, f.RenderMs)
		}
		if f.Followed {
			update = append(update, f.UpdateMs)
			if f.DResident > 0 {
				updateArrived = append(updateArrived, f.UpdateMs)
			} else {
				updateIdle = append(updateIdle, f.UpdateMs)
			}
		}
		cycle = append(cycle, f.CycleMs)
		view = append(view, f.ViewMs)
	}
	p("\nframes shown: the gap from one frame reaching the terminal to the next\n")
	p("  all the time        %v\n", distribution(gaps))
	p("  camera moving       %v\n", distribution(movingGaps))
	p("  render              %v   (the renderer, off the viewer's goroutine: uploads, sort, draw, read back)\n", distribution(render))
	p("  rendered to shown   %v   (encoding the picture and the terminal taking it)\n", distribution(present))
	p("\non the viewer's goroutine\n")
	p("  tileset update      %v\n", distribution(update))
	p("    tiles arrived     %v   (loads applied: nodes added to the scene)\n", distribution(updateArrived))
	p("    none arrived      %v   (selection alone)\n", distribution(updateIdle))
	p("  whole update cycle  %v   (with the widget's own work: the scene's frame is built here)\n", distribution(cycle))
	p("  view                %v\n", distribution(view))

	b.WriteString(motion(frames, distribution(render).Median, distribution(present).Median))

	// The worst cycles, and what was happening.
	ends := make([]float64, 0, len(fetches))
	type done struct {
		end   float64
		bytes int
	}
	finished := make([]done, 0, len(fetches))
	for i := range fetches {
		if fetches[i].Err == "" && !fetches[i].Canceled {
			finished = append(finished, done{fetches[i].T + fetches[i].Ms, fetches[i].Bytes})
		}
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].end < finished[j].end })
	for _, d := range finished {
		ends = append(ends, d.end)
	}
	row := func(f *TraceFrame, interval float64) {
		// Fetches that ended during the interval, or in the 100 ms before it.
		lo := sort.SearchFloat64s(ends, f.T-interval-100)
		hi := sort.SearchFloat64s(ends, f.T)
		bytes := 0
		for _, d := range finished[lo:hi] {
			bytes += d.bytes
		}
		detail := f.Cause
		if f.Detail != "" {
			detail += " " + f.Detail
		}
		p("  at %9.3f s  %8.1f  %-18s update %7.1f  cycle %7.1f  view %6.1f  render %7.1f  tiles %+4d  splats %+9d  loading %3d  fetched %3d (%.2f MiB)\n",
			f.T/1000, interval, detail, f.UpdateMs, f.CycleMs, f.ViewMs, f.RenderMs, f.DResident, f.DSplatsResident, f.Loading, hi-lo, mib(float64(bytes)))
	}
	order := make([]int, 0, len(frames))
	for i := 1; i < len(frames); i++ {
		order = append(order, i)
	}
	sort.SliceStable(order, func(i, j int) bool { return frames[order[i]].DtMs > frames[order[j]].DtMs })
	p("\nthe %d worst cycle intervals (the loop ran nothing for this long), with what the cycle that ended them did;\nfetched is fetches that ended in the interval or the 100 ms before\n", min(10, len(order)))
	for _, i := range order[:min(10, len(order))] {
		row(&frames[i], frames[i].DtMs)
	}
	sort.SliceStable(worstMoving, func(i, j int) bool { return worstMoving[i].ms > worstMoving[j].ms })
	if len(worstMoving) > 0 {
		p("\nthe %d worst gaps between frames shown while the camera was moving\n", min(10, len(worstMoving)))
		for _, g := range worstMoving[:min(10, len(worstMoving))] {
			row(&frames[g.i], g.ms)
		}
	}

	// Fetches.
	type group struct {
		what  string
		level int
	}
	byGroup := map[group][]float64{}
	bytesOf := map[group]int{}
	total, failed, canceled, peak := 0, 0, 0, 0
	type span struct{ from, to float64 }
	spans := make([]span, 0, len(fetches))
	var busy float64
	for i := range fetches {
		f := &fetches[i]
		peak = max(peak, f.InFlight+1)
		spans = append(spans, span{f.T, f.T + f.Ms})
		busy += f.Ms
		switch {
		case f.Canceled:
			canceled++
			continue
		case f.Err != "":
			failed++
			continue
		}
		g := group{f.What, f.Level}
		byGroup[g] = append(byGroup[g], f.Ms)
		bytesOf[g] += f.Bytes
		total += f.Bytes
	}
	// The time at least one fetch was under way.
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	var fetching, until float64
	for _, s := range spans {
		if s.to > until {
			fetching += s.to - max(s.from, until)
			until = s.to
		}
	}
	p("\nfetches: %d (%d failed, %d stopped by the viewer) · %.2f MiB · most at once %d\n", len(fetches), failed, canceled, mib(float64(total)), peak)
	if fetching > 0 {
		p("  a fetch was under way for %.2f s of the session's %.2f s, %.2f at once on average while one was\n", fetching/1000, length/1000, busy/fetching)
		p("  throughput: %.2f MiB/s and %.0f fetches/s while fetching; %.2f MiB/s and %.1f fetches/s over the session\n",
			mib(float64(total))/(fetching/1000), float64(len(fetches)-failed-canceled)/(fetching/1000),
			mib(float64(total))/(length/1000), float64(len(fetches)-failed-canceled)/(length/1000))
	}
	groups := make([]group, 0, len(byGroup))
	for g := range byGroup {
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].what != groups[j].what {
			return groups[i].what > groups[j].what // tileset, subtree, content
		}
		return groups[i].level < groups[j].level
	})
	for _, g := range groups {
		level := "    -"
		if g.level >= 0 {
			level = fmt.Sprintf("L%-4d", g.level)
		}
		p("  %-8s %s %v  %9.2f MiB\n", g.what, level, distribution(byGroup[g]), mib(float64(bytesOf[g])))
	}

	// Tiles.
	var waits []float64
	loaded, unloaded := 0, 0
	firstTile := -1.0
	for i := range tiles {
		if tiles[i].Op != "loaded" {
			unloaded++
			continue
		}
		loaded++
		if firstTile < 0 {
			firstTile = tiles[i].T
		}
		if tiles[i].WaitMs >= 0 {
			waits = append(waits, tiles[i].WaitMs)
		}
	}
	p("\ntiles: %d entered the scene, %d left it (evicted, or unloaded as the viewer closed)\n", loaded, unloaded)
	p("  fetched to in the scene  %v   (decoding on a worker, then waiting for the next tileset update)\n", distribution(waits))
	if firstTile >= 0 {
		p("  first content in the scene %.0f ms after the start", firstTile)
		for i := range frames {
			if frames[i].Selected > 0 {
				p(", first drawn by %.0f ms", frames[i].T)
				break
			}
		}
		p("\n")
	} else {
		p("  no content reached the scene\n")
	}

	// The selection.
	moving, movingLoading, maxSplats, raised, evictions, failedTiles := 0, 0, 0, 0, 0, 0
	maxLoading, maxResident := 0, 0
	var maxSSE float64
	for i := range frames {
		f := &frames[i]
		if f.Moving {
			moving++
			if f.Loading > 0 {
				movingLoading++
			}
		}
		maxSplats = max(maxSplats, f.SplatsSelected)
		maxLoading, maxResident = max(maxLoading, f.Loading), max(maxResident, f.Resident)
		if f.SSEMax > 0 && f.SSE > f.SSEMax*(1+1e-9) {
			raised++
			maxSSE = max(maxSSE, f.SSE)
		}
		evictions, failedTiles = f.Evictions, f.Failed
	}
	p("\nselection\n")
	if moving > 0 {
		p("  loading while the camera moved: %d of %d cycles (%.0f%%)\n", movingLoading, moving, 100*float64(movingLoading)/float64(moving))
	} else {
		p("  the camera did not move\n")
	}
	p("  most loading at once %d · most resident %d · evictions %d · failed %d\n", maxLoading, maxResident, evictions, failedTiles)
	p("  most splats selected %d\n", maxSplats)
	if raised > 0 {
		p("  the splat budget made the selection coarser in %d cycles, to an error of at most %.1f px\n", raised, maxSSE)
	} else {
		p("  the screen-space error was never raised above the one asked for (no splat budget at work)\n")
	}
	return b.String()
}

// motion says how the camera moved: how often an input moved it and by how
// much, how many of those steps reached the screen, and which of the two
// set the pace. render and present are the medians of a frame's two stages.
// For a viewer that eases its picture toward the camera aimed at it also
// says how far behind the picture ran.
func motion(frames []TraceFrame, render, present float64) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	var movingMs float64
	var steps, shown, rendered, loading, pushes int
	var between, turn, tilt, zoom, fly, flyOfDistance, updates []float64
	var lagTurn, lagZoom, lagFly []float64
	byCause := map[string]int{}
	lastStep := -1.0
	for i := range frames {
		f := &frames[i]
		if !f.Moving {
			continue
		}
		movingMs += f.DtMs
		if f.Shown {
			shown++
		}
		if f.Cause == "rendered" {
			rendered++
		}
		if f.Followed {
			updates = append(updates, f.UpdateMs)
		}
		if f.Pushed {
			// What the frame now begun will be behind by.
			pushes++
			for _, lag := range []struct {
				to *[]float64
				by float64
			}{{&lagTurn, f.LagDegrees}, {&lagZoom, f.LagZoomPct}, {&lagFly, f.LagPosition}} {
				if lag.by > 0 {
					*lag.to = append(*lag.to, lag.by)
				}
			}
		}
		if !f.Moved {
			continue
		}
		steps++
		byCause[f.Cause]++
		if f.Loading > 0 {
			loading++
		}
		if lastStep >= 0 && f.T-lastStep <= movingFor {
			between = append(between, f.T-lastStep)
		}
		lastStep = f.T
		if f.DAzimuth != 0 {
			turn = append(turn, math.Abs(f.DAzimuth))
		}
		if f.DElevation != 0 {
			tilt = append(tilt, math.Abs(f.DElevation))
		}
		if f.DistanceRatio > 0 {
			zoom = append(zoom, 100*math.Abs(f.DistanceRatio-1))
		}
		if f.DOrigin > 0 {
			fly = append(fly, f.DOrigin)
			if f.Distance > 0 {
				flyOfDistance = append(flyOfDistance, 100*f.DOrigin/f.Distance)
			}
		}
	}
	p("\ncamera motion (a cycle counts as moving for %.0f ms after the camera changed)\n", movingFor)
	if (steps == 0 && pushes == 0) || movingMs <= 0 {
		p("  the camera did not move\n")
		return b.String()
	}
	seconds := movingMs / 1000
	stepRate, shownRate := float64(steps)/seconds, float64(shown)/seconds
	p("  moving for %.2f s: %d camera steps (%.1f a second) by", seconds, steps, stepRate)
	causes := make([]string, 0, len(byCause))
	for c := range byCause {
		causes = append(causes, c)
	}
	sort.Strings(causes)
	for _, c := range causes {
		p(" %s %d", c, byCause[c])
	}
	p(" · %d frames shown (%.1f a second) · %.2f steps a frame shown\n", shown, shownRate, float64(steps)/float64(max(1, shown)))
	p("  between steps       %v\n", distribution(between))
	// The widget shows a frame only if neither the camera nor the scene
	// changed while it was rendered: one that is stale by then is dropped
	// and rendered again.
	dropped := max(0, rendered-shown)
	p("  renders finished while moving: %d, shown %d, dropped as stale %d (the camera or the scene changed under them)\n", rendered, shown, dropped)
	size := func(name, unit string, values []float64) {
		if len(values) > 0 {
			d := distribution(values)
			p("  step: %-12s n %6d  median %8.2f  p95 %8.2f  worst %8.2f  %s\n", name, d.N, d.Median, d.P95, d.Worst, unit)
		}
	}
	size("turn", "degrees of azimuth", turn)
	size("tilt", "degrees of elevation", tilt)
	size("zoom", "% of the distance", zoom)
	size("fly", "meters", fly)
	size("fly", "% of the distance", flyOfDistance)
	if pushes > 0 {
		p("  the picture eases toward the camera aimed at: %d cameras handed to the renderer, between frames (%.1f a second)\n", pushes, float64(pushes)/seconds)
		lag := func(name, unit string, values []float64) {
			if d := distribution(values); d.N > 0 {
				p("  lag: %-13s n %6d  median %8.2f  p95 %8.2f  worst %8.2f  %s\n", name, d.N, d.Median, d.P95, d.Worst, unit)
			}
		}
		// Of the frames that begin behind in each way.
		lag("turn and tilt", "degrees behind as a frame begins", lagTurn)
		lag("zoom", "% of the distance", lagZoom)
		lag("position", "meters", lagFly)
	}
	p("  tileset update while moving %v; loading at %d of %d steps\n", distribution(updates), loading, steps)
	if frame := render + present; frame > 0 {
		p("  a frame costs %.1f to render and %.1f more to show, so at most %.1f a second can be shown\n", render, present, 1000/frame)
	}
	switch {
	case shown == 0 && rendered == 0:
		p("  verdict: no frame was rendered while the camera moved\n")
	case dropped > shown:
		p("  verdict: limited by dropped frames. More renders were thrown away than shown: a step or a scene change\n"+
			"  arrives before each render ends, so the picture holds still and then jumps %.1f steps at once.\n", float64(steps)/float64(max(1, shown)))
	case pushes > 0 && dropped*10 <= rendered:
		p("  verdict: limited by the frame pipeline, with nothing thrown away. %d of %d renders were shown, each\n"+
			"  carrying the motion so far, eased toward the camera aimed at: %.1f frames a second, as fast as the\n"+
			"  render and the terminal take them. A cheaper frame would show more.\n", shown, max(rendered, shown), shownRate)
	case pushes > 0:
		p("  verdict: limited by the frame pipeline, and %d of %d renders were thrown away although the camera is\n"+
			"  handed over between frames: the scene changed under them (the ground, the picture's size, or tiles\n"+
			"  taken in under a frame that took too long).\n", dropped, rendered)
	case float64(steps) > 1.25*float64(shown):
		p("  verdict: limited by the frame pipeline. Steps arrive faster than frames are shown, so each frame shown\n"+
			"  jumps by %.1f steps on average: the render and the terminal set the pace, not the input.\n", float64(steps)/float64(shown))
	default:
		p("  verdict: limited by the input. Nearly every step is shown, so the motion is as coarse as the steps\n"+
			"  and as slow as they arrive (%.1f a second): smaller steps, more often, would show smoother.\n", stepRate)
	}
	return b.String()
}
