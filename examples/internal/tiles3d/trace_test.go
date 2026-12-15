package tiles3d

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nimbleterminal.dev/nt3d"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
)

// A URI's path says what it fetches and, for an implicit tree's tile, at
// which level, whatever stands before the path.
func TestTraceKind(t *testing.T) {
	for _, c := range []struct {
		uri   string
		what  string
		level int
	}{
		{"content/15/5747/22300.glb", "content", 15},
		{"v/3b40b632fa30/content/8/75/185.glb", "content", 8},
		{"subtrees/8/75/185.subtree", "subtree", 8},
		{"tileset.json", "tileset", -1},
		{"http://127.0.0.1:18095/v1/geo/3dtiles/buildings/tileset.json", "tileset", -1},
		{"https://geo.example:8443/v1/geo/3dtiles/buildings/v/3b40b632fa30/content/8/75/185.glb?key=secret#frag", "content", 8},
		{"https://geo.example/v1/geo/3dtiles/buildings/content/15/5747/22300.glb", "content", 15},
		{"https://geo.example/v1/geo/3dtiles/buildings/subtrees/8/75/185.subtree", "subtree", 8},
		{"https://geo.example/octree/content/3/1/2/3.glb", "content", 3},
		{"coarse.glb", "content", -1},
		{"https://geo.example", "content", -1},
	} {
		if what, level := TraceKind(c.uri); what != c.what || level != c.level {
			t.Errorf("TraceKind(%q) = %s, %d; want %s, %d", c.uri, what, level, c.what, c.level)
		}
	}
	if got := tracePath("https://geo.example/a/b.glb?key=secret"); got != "/a/b.glb" {
		t.Errorf("tracePath kept more than the path: %q", got)
	}
}

// The wrapped fetcher hands back what the fetcher gave and records each
// fetch: how long it took, its bytes, how many others were under way when it
// began, and how it ended.
func TestTraceFetcher(t *testing.T) {
	if f := nt3dtiles3d.FS(SampleFS()); (*Trace)(nil).Fetcher(f) == nil {
		t.Fatal("a nil trace must hand the fetcher back")
	}
	started, release := make(chan string, 4), make(chan struct{})
	inner := nt3dtiles3d.FetcherFunc(func(ctx context.Context, uri string) ([]byte, error) {
		started <- uri
		switch {
		case strings.HasSuffix(uri, "slow.glb"):
			<-release
			time.Sleep(20 * time.Millisecond)
			return make([]byte, 1000), nil
		case strings.HasSuffix(uri, "missing.glb"):
			return nil, errors.New("no such tile")
		case strings.HasSuffix(uri, "stopped.glb"):
			return nil, context.Canceled
		}
		return make([]byte, 10), nil
	})
	tr := NewTrace(nil)
	fetch := tr.Fetcher(inner)
	ctx := context.Background()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if data, err := fetch.Fetch(ctx, "https://h/content/8/75/slow.glb"); err != nil || len(data) != 1000 {
			t.Errorf("slow fetch: %d bytes, %v", len(data), err)
		}
	}()
	<-started
	// One fetch is under way for each of these.
	if data, err := fetch.Fetch(ctx, "https://h/content/8/75/185.glb?key=secret"); err != nil || len(data) != 10 {
		t.Fatalf("fetch: %d bytes, %v", len(data), err)
	}
	if _, err := fetch.Fetch(ctx, "https://h/content/9/1/missing.glb"); err == nil {
		t.Fatal("the fetcher's error was lost")
	}
	close(release)
	<-done
	if _, err := fetch.Fetch(ctx, "stopped.glb"); !errors.Is(err, context.Canceled) {
		t.Fatalf("the fetcher's error was changed: %v", err)
	}

	if len(tr.fetches) != 4 {
		t.Fatalf("%d fetches recorded, want 4", len(tr.fetches))
	}
	by := map[string]TraceFetch{}
	for _, f := range tr.fetches {
		if f.Kind != "fetch" || f.T < 0 {
			t.Errorf("fetch event %+v", f)
		}
		by[filepath.Base(f.Path)] = f
	}
	if f := by["slow.glb"]; f.Ms < 20 || f.Bytes != 1000 || f.InFlight != 0 || f.Err != "" || f.Canceled {
		t.Errorf("slow: %+v", f)
	}
	if f := by["185.glb"]; f.Bytes != 10 || f.InFlight != 1 || f.What != "content" || f.Level != 8 || f.Path != "/content/8/75/185.glb" || f.Ms >= by["slow.glb"].Ms {
		t.Errorf("185: %+v", f)
	}
	if f := by["missing.glb"]; f.Err != "no such tile" || f.InFlight != 1 || f.Bytes != 0 || f.Canceled {
		t.Errorf("missing: %+v", f)
	}
	if f := by["stopped.glb"]; !f.Canceled || f.Err != "" || f.InFlight != 0 {
		t.Errorf("stopped: %+v", f)
	}
	// The slow fetch began first and ended last.
	if slow, quick := by["slow.glb"], by["185.glb"]; !(slow.T <= quick.T && slow.T+slow.Ms >= quick.T+quick.Ms) {
		t.Errorf("times: slow %+v, quick %+v", slow, quick)
	}
	summary := tr.summarize(1000)
	if !strings.Contains(summary, "fetches: 4 (1 failed, 1 stopped by the viewer)") || !strings.Contains(summary, "most at once 2") {
		t.Errorf("summary:\n%s", summary)
	}
}

// Percentiles are by nearest rank.
func TestTracePercentiles(t *testing.T) {
	if got := percentile(nil, 50); got != 0 {
		t.Errorf("no values: %g", got)
	}
	hundred := make([]float64, 100)
	for i := range hundred {
		hundred[i] = float64(100 - i) // 100 down to 1: distribution sorts.
	}
	d := distribution(hundred)
	if d.N != 100 || d.Median != 50 || d.P95 != 95 || d.P99 != 99 || d.Worst != 100 || d.Sum != 5050 {
		t.Errorf("1..100: %+v", d)
	}
	for _, c := range []struct {
		values []float64
		p      float64
		want   float64
	}{
		{[]float64{7}, 50, 7},
		{[]float64{7}, 99, 7},
		{[]float64{1, 2}, 50, 1},
		{[]float64{1, 2}, 95, 2},
		{[]float64{1, 2, 3, 4, 5}, 50, 3},
		{[]float64{1, 2, 3, 4, 5}, 95, 5},
		{[]float64{1, 2, 3, 4, 5}, 0, 1},
		{[]float64{1, 2, 3, 4, 5}, 100, 5},
		{[]float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}, 95, 19},
	} {
		if got := percentile(c.values, c.p); got != c.want {
			t.Errorf("percentile(%v, %g) = %g, want %g", c.values, c.p, got, c.want)
		}
	}
}

// The motion summary tells steps that outrun the frames shown from steps
// that are each shown.
func TestTraceMotionVerdict(t *testing.T) {
	var outrun, kept []TraceFrame
	for i := 0; i < 60; i++ {
		at := float64(i) * 30
		step := TraceFrame{T: at, DtMs: 30, Cause: "key", Detail: "right", Moved: true, Moving: true, DAzimuth: 5, Distance: 1000}
		outrun = append(outrun, step)
		step.Shown = i%3 == 0
		outrun[i].Shown = step.Shown
		step.Shown = true
		kept = append(kept, step)
	}
	if s := motion(outrun, 60, 30); !strings.Contains(s, "limited by the frame pipeline") || !strings.Contains(s, "3.00 steps a frame shown") || !strings.Contains(s, "median     5.00") {
		t.Errorf("steps that outrun frames:\n%s", s)
	}
	if s := motion(kept, 5, 5); !strings.Contains(s, "limited by the input") || !strings.Contains(s, "33.3 a second") {
		t.Errorf("steps each shown:\n%s", s)
	}
	// Renders that end after the next step are thrown away by the widget.
	var stale []TraceFrame
	for i := 0; i < 60; i++ {
		at := float64(i) * 30
		stale = append(stale,
			TraceFrame{T: at, DtMs: 15, Cause: "key", Moved: true, Moving: true, DAzimuth: 5},
			TraceFrame{T: at + 15, DtMs: 15, Cause: "rendered", Moving: true},
			TraceFrame{T: at + 16, Cause: "presented", Moving: true, Shown: i%10 == 0})
	}
	if s := motion(stale, 40, 5); !strings.Contains(s, "limited by dropped frames") || !strings.Contains(s, "renders finished while moving: 60, shown 6, dropped as stale 54") {
		t.Errorf("stale renders:\n%s", s)
	}
	// A viewer that hands the camera over between frames has every render
	// shown, and says how far behind the picture ran.
	var eased []TraceFrame
	for i := 0; i < 60; i++ {
		at := float64(i) * 90
		eased = append(eased,
			TraceFrame{T: at, DtMs: 30, Cause: "mouse", Moved: true, Moving: true, DistanceRatio: 1.111},
			TraceFrame{T: at + 30, DtMs: 30, Cause: "mouse", Moved: true, Moving: true, DistanceRatio: 1.111},
			TraceFrame{T: at + 60, DtMs: 30, Cause: "rendered", Moving: true},
			TraceFrame{T: at + 61, Cause: "presented", Moving: true, Shown: true, Pushed: true, LagZoomPct: float64(i%10) + 1})
	}
	if s := motion(eased, 40, 5); !strings.Contains(s, "nothing thrown away. 60 of 60 renders were shown") ||
		!strings.Contains(s, "60 cameras handed to the renderer") || !strings.Contains(s, "lag: zoom") || !strings.Contains(s, "worst    10.00") {
		t.Errorf("eased frames:\n%s", s)
	}
	for i := range eased {
		if i%8 == 3 {
			eased[i].Shown = false
		}
	}
	if s := motion(eased, 40, 5); !strings.Contains(s, "30 of 60 renders were thrown away although") {
		t.Errorf("eased frames, half dropped:\n%s", s)
	}
	if s := motion(nil, 0, 0); !strings.Contains(s, "did not move") {
		t.Errorf("no motion:\n%s", s)
	}
}

// A traced headless run over the bundled sample writes every kind of event,
// one JSON object a line in order of time, and a summary beside them.
func TestTraceHeadlessRun(t *testing.T) {
	ctx := context.Background()
	tr := NewTrace(map[string]any{"tileset": "sample"})
	opts := nt3dtiles3dscene.Options{Frame: SampleFrame(), OnTileLoaded: tr.TileLoaded, OnTileUnloaded: tr.TileUnloaded}
	scene := nt3d.NewScene()
	ts, err := nt3dtiles3dscene.Open(ctx, scene, tr.Fetcher(nt3dtiles3d.FS(SampleFS())), "tileset.json", opts)
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()

	cam := nt3d.DefaultCamera()
	cam.Projection = nt3d.Perspective
	cam.Elevation, cam.Azimuth, cam.Distance = 40, -60, 2800
	step := func(cause string, moved bool) {
		began := time.Now()
		if err := ts.Settle(ctx, cam, 1280, 720); err != nil {
			t.Fatal(err)
		}
		took := time.Since(began)
		tr.Frame(FrameSample{Cause: cause, Cycle: took, Update: took, Followed: true, Moved: moved,
			Distance: cam.Distance, Azimuth: cam.Azimuth, Elevation: cam.Elevation, Origin: cam.Origin,
			MaxSSE: ts.MaxScreenSpaceError(), Stats: ts.Stats()})
		tr.View(time.Millisecond)
	}
	step("settle", false)
	cam.Distance, cam.Azimuth = 260, -55
	step("key", true)

	file := filepath.Join(t.TempDir(), "trace.ndjson")
	var stderr bytes.Buffer
	if err := tr.Close(file, &stderr); err != nil {
		t.Fatal(err)
	}
	tr.Frame(FrameSample{Cause: "late"}) // Nothing is recorded after Close.

	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	kinds := map[string]int{}
	last := -1.0
	var frames []map[string]any
	lines := bufio.NewScanner(f)
	for n := 1; lines.Scan(); n++ {
		var e map[string]any
		if err := json.Unmarshal(lines.Bytes(), &e); err != nil {
			t.Fatalf("line %d is not JSON: %v: %s", n, err, lines.Text())
		}
		at, ok := e["t"].(float64)
		kind, _ := e["kind"].(string)
		if !ok || kind == "" || at < last {
			t.Fatalf("line %d: t %v after %g, kind %q", n, e["t"], last, kind)
		}
		if n == 1 && kind != "start" {
			t.Fatalf("the first event is %q, want start", kind)
		}
		last = at
		kinds[kind]++
		if kind == "frame" {
			frames = append(frames, e)
		}
	}
	// The tileset and five tiles are fetched; all five enter the scene.
	if kinds["start"] != 1 || kinds["fetch"] != 6 || kinds["tile"] != 5 || kinds["frame"] != 2 {
		t.Fatalf("events by kind: %v", kinds)
	}
	if far := frames[0]; far["cause"] != "settle" || far["resident"] != 1.0 || far["d_resident"] != 1.0 || far["selected"] != 1.0 || far["view_ms"] != 1.0 {
		t.Errorf("the far frame: %v", far)
	}
	if near := frames[1]; near["cause"] != "key" || near["resident"] != 5.0 || near["d_resident"] != 4.0 || near["selected"] != 4.0 ||
		near["moved"] != true || near["d_azimuth"] != 5.0 || near["sse"] != 16.0 || near["sse_max"] != 16.0 {
		t.Errorf("the near frame: %v", near)
	}
	written, err := os.ReadFile(file + ".summary.txt")
	if err != nil || string(written) != stderr.String() {
		t.Fatalf("the summary file differs from what was printed: %v", err)
	}
	for _, want := range []string{"tileset: sample", "fetches: 6 (0 failed, 0 stopped", "tiles: 5 entered the scene", "first content in the scene", "never raised above", "camera motion", "worst cycle intervals"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, stderr.String())
		}
	}
}
