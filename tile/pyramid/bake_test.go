package pyramid

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// tileBytes is a small tile whose color says which tile it is: the north
// half of the world is reddish, the south bluish.
func tileBytes(t testing.TB, z, x, y int, kind string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	c := color.RGBA{R: 200, G: uint8(40 + 10*x), B: uint8(z), A: 255}
	if y >= (1<<uint(z))/2 && z > 0 {
		c = color.RGBA{R: uint8(z), G: uint8(40 + 10*x), B: 200, A: 255}
	}
	for i := range img.Pix {
		img.Pix[i] = []uint8{c.R, c.G, c.B, c.A}[i%4]
	}
	var b bytes.Buffer
	var err error
	if kind == "jpeg" {
		err = jpeg.Encode(&b, img, nil)
	} else {
		err = png.Encode(&b, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// server is a local tile server that counts requests and can be told to
// fail.
type server struct {
	*httptest.Server
	calls atomic.Int32
	mu    sync.Mutex
	// handle returns a status to send instead of the tile, or 0.
	handle func(z, x, y, call int) int
	kind   func(z, x, y int) string
	perID  map[string]int
}

func newServer(t testing.TB) *server {
	s := &server{perID: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		var z, x, y int
		if _, err := fmt.Sscanf(r.URL.Path, "/%d/%d/%d", &z, &x, &y); err != nil {
			http.Error(w, "bad path", 400)
			return
		}
		s.mu.Lock()
		s.perID[r.URL.Path]++
		call := s.perID[r.URL.Path]
		handle, kind := s.handle, s.kind
		s.mu.Unlock()
		if handle != nil {
			if status := handle(z, x, y, call); status != 0 {
				http.Error(w, "no", status)
				return
			}
		}
		k := "png"
		if kind != nil {
			k = kind(z, x, y)
		}
		w.Header().Set("Cache-Control", "max-age=86400")
		_, _ = w.Write(tileBytes(t, z, x, y, k))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) source(name string) Source {
	return Source{
		Tiles:       tile.Provider{Name: name, URL: s.URL + "/{z}/{x}/{y}", Attribution: "© " + name, TileSize: 16, MaxZoom: 6},
		Name:        name,
		Address:     s.URL,
		Layer:       "imagery",
		Date:        "2026-01-01",
		Attribution: "© " + name,
		Terms:       "test fixture; any use",
	}
}

var quick = Fetch{Rate: -1, Backoff: time.Millisecond, Concurrency: 4}

func focusJob(src Source) Job {
	return Job{
		Plan:   Plan{Name: "test city", Focus: &Focus{Lat: 40.7570, Lon: -73.9862, MinZoom: 0, MaxZoom: 3}},
		Source: src,
		Fetch:  quick,
	}
}

func TestBakeCheckAndDeterminism(t *testing.T) {
	srv := newServer(t)
	cache := t.TempDir()
	var outs [2]*Result
	var dirs [2]string
	for run := range 2 {
		j := focusJob(srv.source("primary"))
		j.Overview = &Overview{Width: 64, Height: 32}
		j.Fetch.CacheDir = cache
		var last atomic.Int32
		j.Progress = func(done, total int) { last.Store(int32(done*1000 + total)) }
		res, err := Bake(context.Background(), j)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if last.Load() != 37*1000+37 {
			t.Errorf("run %d: last progress %d", run, last.Load())
		}
		dirs[run] = t.TempDir()
		prov, err := res.WriteFiles(dirs[run])
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(prov) != "test-city.provenance.json" {
			t.Errorf("provenance file %s", prov)
		}
		if _, err := Check(prov); err != nil {
			t.Fatalf("run %d: check: %v", run, err)
		}
		outs[run] = res
		if run == 0 {
			// 1 + 4 + 16 + 16 plan tiles, and 4 more for a zoom 2
			// overview mosaic that the plan already covers.
			if n := srv.calls.Load(); n != 37 {
				t.Errorf("first run made %d requests, want 37", n)
			}
		}
	}
	if n := srv.calls.Load(); n != 37 {
		t.Errorf("second run asked the server again: %d requests in all", n)
	}
	for _, name := range []string{"test-city.pmtiles", "test-city.overview.png", "test-city.provenance.json"} {
		a, err := os.ReadFile(filepath.Join(dirs[0], name))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(dirs[1], name))
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs between two runs", name)
		}
	}

	p := outs[0].Provenance
	if p.Tiles.Tiles != 37 || len(p.Sources) != 1 || p.Sources[0].Role != "primary" || p.Sources[0].Supplied.Tiles != 37 {
		t.Errorf("provenance counts: %+v", p)
	}
	if s := p.Sources[0]; s.Terms != "test fixture; any use" || s.Date != "2026-01-01" || s.Layer != "imagery" || s.Address != srv.URL {
		t.Errorf("source text not carried through: %+v", s)
	}
	if !strings.HasPrefix(p.Tool, "ntmaps/") || len(p.Outputs) != 2 {
		t.Errorf("tool %q, %d outputs", p.Tool, len(p.Outputs))
	}

	a, err := pmtiles.New(bytes.NewReader(outs[0].Archive), pmtiles.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Info().Attribution != "© primary" {
		t.Errorf("archive attribution %q", a.Info().Attribution)
	}
	if h := a.Header(); h.MinZoom != 0 || h.MaxZoom != 3 || h.TileType != pmtiles.TypePNG || h.CenterZoom != 3 {
		t.Errorf("header %+v", h)
	}
	var meta bytes.Buffer
	if m, err := a.Metadata(); err != nil || !bytes.Contains(m, []byte(`"name":"test city"`)) {
		t.Errorf("metadata %s %v %s", m, err, meta.String())
	}

	// The overview: north reddish, south bluish, right to the poles.
	img, err := png.Decode(bytes.NewReader(outs[0].Overview))
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range []int{0, 8} {
		if r, _, b, _ := img.At(20, y).RGBA(); r < b {
			t.Errorf("overview row %d is not northern", y)
		}
	}
	for _, y := range []int{23, 31} {
		if r, _, b, _ := img.At(20, y).RGBA(); r > b {
			t.Errorf("overview row %d is not southern", y)
		}
	}
}

func TestMissingTileIsAnErrorUnlessAFallbackIsDeclared(t *testing.T) {
	primary, backup := newServer(t), newServer(t)
	primary.handle = func(z, x, y, _ int) int {
		if z == 3 {
			return 404
		}
		return 0
	}
	j := focusJob(primary.source("primary"))
	_, err := Bake(context.Background(), j)
	if !errors.Is(err, tile.ErrNotFound) || !strings.Contains(err.Error(), "tile 3/") || !strings.Contains(err.Error(), "primary") {
		t.Fatalf("got %v, want a not-found error naming the tile and the source", err)
	}
	if n := backup.calls.Load(); n != 0 {
		t.Fatalf("an undeclared source was asked %d times", n)
	}

	j.Fallbacks = []Source{backup.source("backup")}
	res, err := Bake(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	p := res.Provenance
	if len(p.Sources) != 2 || p.Sources[0].Supplied.Tiles != 21 || p.Sources[1].Supplied.Tiles != 16 || p.Sources[1].Role != "fallback" {
		t.Fatalf("sources: %+v", p.Sources)
	}
	if len(p.Sources[0].TileIDs) != 0 || len(p.Sources[1].TileIDs) != 16 || !strings.HasPrefix(p.Sources[1].TileIDs[0], "3/") {
		t.Errorf("tile ids: %v", p.Sources[1].TileIDs)
	}
	if n := backup.calls.Load(); n != 16 {
		t.Errorf("fallback asked %d times, want only for the 16 missing tiles", n)
	}
	a, err := pmtiles.New(bytes.NewReader(res.Archive), pmtiles.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := a.Info().Attribution; got != "© primary · © backup" {
		t.Errorf("attribution %q", got)
	}
	dir := t.TempDir()
	prov, err := res.WriteFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(prov); err != nil {
		t.Fatal(err)
	}

	// A fallback that is declared but never needed is not credited.
	primary.handle = nil
	res, err = Bake(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	a, _ = pmtiles.New(bytes.NewReader(res.Archive), pmtiles.Options{})
	if got := a.Info().Attribution; got != "© primary" {
		t.Errorf("attribution with an unused fallback: %q", got)
	}
}

func TestRetries(t *testing.T) {
	srv := newServer(t)
	srv.handle = func(z, x, y, call int) int {
		if z == 1 && call <= 2 {
			return 503
		}
		return 0
	}
	j := focusJob(srv.source("flaky"))
	if _, err := Bake(context.Background(), j); err != nil {
		t.Fatalf("two failures then success should bake: %v", err)
	}

	srv2 := newServer(t)
	srv2.handle = func(z, x, y, _ int) int {
		if z == 0 {
			return 500
		}
		return 0
	}
	j = focusJob(srv2.source("down"))
	j.Plan.Focus.MaxZoom = 0
	j.Fetch.Retries = 2
	_, err := Bake(context.Background(), j)
	var he *tile.HTTPError
	if !errors.As(err, &he) || he.StatusCode != 500 {
		t.Fatalf("got %v, want the HTTP 500", err)
	}
	if n := srv2.calls.Load(); n != 3 {
		t.Errorf("%d requests, want 1 and 2 retries", n)
	}

	// A tile the source does not have, or refuses, is not asked for twice.
	for _, status := range []int{404, 403} {
		srv3 := newServer(t)
		srv3.handle = func(int, int, int, int) int { return status }
		j = focusJob(srv3.source("refuses"))
		j.Plan.Focus.MaxZoom = 0
		if _, err := Bake(context.Background(), j); err == nil {
			t.Fatalf("status %d baked", status)
		}
		if n := srv3.calls.Load(); n != 1 {
			t.Errorf("status %d: %d requests, want 1", status, n)
		}
	}
}

func TestEncode(t *testing.T) {
	srv := newServer(t)
	srv.kind = func(z, x, y int) string {
		if z == 2 {
			return "jpeg"
		}
		return "png"
	}
	j := focusJob(srv.source("mixed"))
	j.Plan.Focus.MaxZoom = 2
	if _, err := Bake(context.Background(), j); err == nil || !strings.Contains(err.Error(), "encode format") {
		t.Fatalf("mixed formats without an encode: %v", err)
	}
	j.Encode = &Encode{Format: "jpeg", Quality: 70}
	res, err := Bake(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	a, err := pmtiles.New(bytes.NewReader(res.Archive), pmtiles.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Header().TileType != pmtiles.TypeJPEG || res.Provenance.Outputs[0].Format != "jpeg" {
		t.Fatalf("tile type %d, format %s", a.Header().TileType, res.Provenance.Outputs[0].Format)
	}
	// A tile already in the format is kept byte for byte.
	kept, err := a.TileData(context.Background(), tile.ID{Z: 2, X: 1, Y: 1})
	if err != nil || !bytes.Equal(kept, tileBytes(t, 2, 1, 1, "jpeg")) {
		t.Errorf("a JPEG tile was re-encoded: %v", err)
	}
	conv, err := a.TileData(context.Background(), tile.ID{Z: 1, X: 0, Y: 0})
	if k, _ := sniff(conv); err != nil || k.name != "jpeg" {
		t.Errorf("a PNG tile was not converted: %v", err)
	}
	j.Encode.Always = true
	res2, err := Bake(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(res.Archive, res2.Archive) {
		t.Error("Always did not re-encode the JPEG tiles")
	}
	j.Encode = &Encode{Format: "png"}
	if res, err = Bake(context.Background(), j); err != nil || res.Provenance.Outputs[0].Format != "png" {
		t.Fatalf("png: %v", err)
	}

	for _, e := range []*Encode{{Format: "gif"}, {Format: "webp"}, {Format: "jpeg", Quality: 101}, {Format: "jpeg", Quality: -1}} {
		j.Encode = e
		if _, err := Bake(context.Background(), j); !errors.Is(err, ErrPlan) {
			t.Errorf("encode %+v: %v", e, err)
		}
	}
	if _, err := (*Encode)(nil).apply([]byte("not an image"), nil); err == nil {
		t.Error("stored bytes that are no image")
	}
	if _, err := (&Encode{Format: "png"}).apply([]byte("not an image"), nil); err == nil {
		t.Error("encoded bytes that are no image")
	}
}

func TestJobErrors(t *testing.T) {
	srv := newServer(t)
	ok := srv.source("a")
	cases := map[string]func(*Job){
		"no plan":        func(j *Job) { j.Plan = Plan{} },
		"output path":    func(j *Job) { j.Output = "../x.pmtiles" },
		"output dir":     func(j *Job) { j.Output = "a/b.pmtiles" },
		"no tiles":       func(j *Job) { j.Source.Tiles = nil },
		"invalid tiles":  func(j *Job) { j.Source.Tiles = tile.Provider{} },
		"no name":        func(j *Job) { j.Source.Name = "" },
		"same name":      func(j *Job) { j.Fallbacks = []Source{ok} },
		"overview small": func(j *Job) { j.Overview = &Overview{Width: 1, Height: 1} },
		"overview huge":  func(j *Job) { j.Overview = &Overview{Width: 1 << 20, Height: 4} },
	}
	for name, change := range cases {
		j := focusJob(ok)
		change(&j)
		if _, err := Bake(context.Background(), j); err == nil {
			t.Errorf("%s: baked", name)
		}
	}
	if n := srv.calls.Load(); n != 0 {
		t.Errorf("an invalid job made %d requests", n)
	}
	j := focusJob(ok)
	if s, err := j.Summary(); err != nil || s.Tiles != 37 {
		t.Errorf("summary %+v %v", s, err)
	}
	if n := srv.calls.Load(); n != 0 {
		t.Errorf("a summary made %d requests", n)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Bake(ctx, j); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	if got := (Job{Plan: Plan{Name: "../.."}}).outputName(); got != "tiles.pmtiles" {
		t.Errorf("output name %q", got)
	}
}

func TestRateLimit(t *testing.T) {
	l := &limiter{every: 10 * time.Millisecond}
	start := time.Now()
	for range 5 {
		if err := l.wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 35*time.Millisecond {
		t.Errorf("5 waits at 100 a second took %v", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := (&limiter{every: time.Hour, next: time.Now().Add(time.Hour)}).wait(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled wait: %v", err)
	}
	f, err := newFetcher([]Source{{Tiles: tile.Provider{Name: "x", URL: "http://127.0.0.1:1/{z}/{x}/{y}"}, Name: "x"}}, Fetch{})
	if err != nil {
		t.Fatal(err)
	}
	if f.conc != DefaultConcurrency || f.retries != DefaultRetries || f.backoff != DefaultBackoff || f.limit.every != 500*time.Millisecond {
		t.Errorf("defaults: %+v %v", f, f.limit.every)
	}
}

func TestCheckCatchesTampering(t *testing.T) {
	srv := newServer(t)
	j := focusJob(srv.source("primary"))
	j.Overview = &Overview{Width: 32, Height: 16}
	res, err := Bake(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	prov, err := res.Provenance.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	const pn, an, on = "test-city.provenance.json", "test-city.pmtiles", "test-city.overview.png"
	good := func() fstest.MapFS {
		return fstest.MapFS{
			pn: {Data: bytes.Clone(prov)},
			an: {Data: bytes.Clone(res.Archive)},
			on: {Data: bytes.Clone(res.Overview)},
		}
	}
	if _, err := CheckFS(good(), pn); err != nil {
		t.Fatal(err)
	}
	edit := func(old, new string) func(fstest.MapFS) {
		return func(m fstest.MapFS) {
			if !bytes.Contains(m[pn].Data, []byte(old)) {
				t.Fatalf("provenance has no %q", old)
			}
			m[pn].Data = bytes.Replace(m[pn].Data, []byte(old), []byte(new), 1)
		}
	}
	cases := map[string]func(fstest.MapFS){
		"flipped archive byte":  func(m fstest.MapFS) { m[an].Data[len(m[an].Data)-5] ^= 1 },
		"truncated archive":     func(m fstest.MapFS) { m[an].Data = m[an].Data[:100] },
		"grown archive":         func(m fstest.MapFS) { m[an].Data = append(m[an].Data, 0) },
		"missing archive":       func(m fstest.MapFS) { delete(m, an) },
		"flipped overview byte": func(m fstest.MapFS) { m[on].Data[40] ^= 1 },
		"missing provenance":    func(m fstest.MapFS) { delete(m, pn) },
		"plan changed":          edit(`"max_zoom": 3`, `"max_zoom": 2`),
		"version":               edit(`"version": 1`, `"version": 2`),
		"path escape":           edit(`"file": "`+an+`"`, `"file": "../`+an+`"`),
		"role":                  edit(`"role": "overview"`, `"role": "other"`),
		"no archive":            edit(`"role": "archive"`, `"role": "overview"`),
		"not json":              func(m fstest.MapFS) { m[pn].Data = []byte("{") },
	}
	for name, tamper := range cases {
		m := good()
		tamper(m)
		if _, err := CheckFS(m, pn); !errors.Is(err, ErrCheck) {
			t.Errorf("%s: got %v, want ErrCheck", name, err)
		}
	}

	// An archive that hashes correctly but lacks a planned tile: rebuild
	// the record around a smaller archive.
	small := focusJob(srv.source("primary"))
	small.Plan.Focus.MaxZoom = 2
	less, err := Bake(context.Background(), small)
	if err != nil {
		t.Fatal(err)
	}
	p := res.Provenance
	p.Outputs = append([]Output(nil), p.Outputs[:1]...)
	p.Outputs[0].Bytes, p.Outputs[0].SHA256 = int64(len(less.Archive)), sum(less.Archive)
	forged, _ := p.Marshal()
	if _, err := CheckFS(fstest.MapFS{pn: {Data: forged}, an: {Data: less.Archive}}, pn); !errors.Is(err, ErrCheck) {
		t.Errorf("archive missing a zoom: %v", err)
	}
	p.Outputs[0].MaxZoom = 2
	forged, _ = p.Marshal()
	if _, err := CheckFS(fstest.MapFS{pn: {Data: forged}, an: {Data: less.Archive}}, pn); !errors.Is(err, ErrCheck) {
		t.Errorf("archive with fewer tiles than the plan: %v", err)
	}
}

func TestEquirectFromMercator(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			c := color.RGBA{255, 0, 0, 255}
			if y >= 32 {
				c = color.RGBA{0, 0, 255, 255}
			}
			if x < 4 {
				c.G = 255 // a stripe just east of the date line
			}
			src.SetRGBA(x, y, c)
		}
	}
	out := EquirectFromMercator(src, 128, 64)
	if b := out.Bounds(); b.Dx() != 128 || b.Dy() != 64 {
		t.Fatalf("bounds %v", b)
	}
	for _, y := range []int{0, 1, 30} {
		if c := out.RGBAAt(64, y); c.R != 255 || c.B != 0 || c.A != 255 {
			t.Errorf("row %d: %v, want the north's red up to the pole", y, c)
		}
	}
	for _, y := range []int{34, 62, 63} {
		if c := out.RGBAAt(64, y); c.B != 255 || c.R != 0 {
			t.Errorf("row %d: %v, want the south's blue down to the pole", y, c)
		}
	}
	if c := out.RGBAAt(3, 10); c.G != 255 {
		t.Errorf("stripe: %v", c)
	}
	if c := out.RGBAAt(120, 10); c.G != 0 {
		t.Errorf("west of the date line: %v", c)
	}
	if b := EquirectFromMercator(image.NewRGBA(image.Rectangle{}), 4, 2).Bounds(); b.Dx() != 4 {
		t.Errorf("empty source: %v", b)
	}
	if b := EquirectFromMercator(src, -1, -1).Bounds(); !b.Empty() {
		t.Errorf("negative size: %v", b)
	}
}
