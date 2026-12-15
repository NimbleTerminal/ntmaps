package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func writeFile(t testing.TB, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func tilePNG(t testing.TB, c color.RGBA, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = []uint8{c.R, c.G, c.B, c.A}[i%4]
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// cli runs the command and returns its exit code and output.
func cli(t testing.TB, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestPlanBakeCheckFromATileServer(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("User-Agent") != "pyramid-test/1" {
			http.Error(w, "who are you", 403)
			return
		}
		var z, x, y int
		if _, err := fmt.Sscanf(r.URL.Path, "/t/%d/%d/%d.png", &z, &x, &y); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "max-age=86400")
		_, _ = w.Write(tilePNG(t, color.RGBA{uint8(z * 20), uint8(x), uint8(y), 255}, 32, 32))
	}))
	defer srv.Close()
	dir := t.TempDir()
	job := filepath.Join(dir, "job.json")
	writeFile(t, job, `{
		"plan": {"name": "midtown", "focus": {"lat": 40.7570, "lon": -73.9862, "min_zoom": 9, "max_zoom": 11}},
		"source": {"name": "ortho", "kind": "xyz", "url": "`+srv.URL+`/t/{z}/{x}/{y}.png", "tile_size": 32,
			"date": "2024", "attribution": "Test Survey, public domain", "terms": "none"},
		"overview": {"width": 64, "height": 32},
		"fetch": {"rate": -1, "concurrency": 4, "user_agent": "pyramid-test/1"}
	}`)

	code, out, errOut := cli(t, "plan", job)
	if code != 0 || !strings.Contains(out, "zoom  9") || !strings.Contains(out, "48 tiles") || !strings.Contains(out, "overview 64 by 32") {
		t.Fatalf("plan: code %d\n%s%s", code, out, errOut)
	}
	if calls.Load() != 0 {
		t.Fatalf("plan made %d requests", calls.Load())
	}

	outDir, cache := filepath.Join(dir, "out"), filepath.Join(dir, "cache")
	code, out, errOut = cli(t, "bake", "-o", outDir, "-cache", cache, job)
	if code != 0 {
		t.Fatalf("bake: code %d\n%s%s", code, out, errOut)
	}
	if !strings.Contains(out, "primary  ortho  48 tiles") || !strings.Contains(errOut, "48 / 48 tiles") {
		t.Errorf("bake output:\n%s%s", out, errOut)
	}
	first := calls.Load()
	prov := filepath.Join(outDir, "midtown.provenance.json")
	code, out, errOut = cli(t, "check", prov)
	if code != 0 || !strings.Contains(out, "ok  48 tiles planned, 0 skipped") {
		t.Fatalf("check: code %d\n%s%s", code, out, errOut)
	}
	record, _ := os.ReadFile(prov)
	for _, want := range []string{`"Test Survey, public domain"`, `"terms": "none"`, `"date": "2024"`, `"role": "primary"`, srv.URL} {
		if !bytes.Contains(record, []byte(want)) {
			t.Errorf("provenance lacks %s", want)
		}
	}

	// Again, into another directory: nothing is fetched and every byte
	// matches.
	again := filepath.Join(dir, "again")
	if code, out, errOut = cli(t, "bake", "-quiet", "-o", again, "-cache", cache, job); code != 0 {
		t.Fatalf("second bake: code %d\n%s%s", code, out, errOut)
	}
	if errOut != "" {
		t.Errorf("-quiet wrote %q", errOut)
	}
	if calls.Load() != first {
		t.Errorf("second bake made %d more requests", calls.Load()-first)
	}
	for _, name := range []string{"midtown.pmtiles", "midtown.overview.png", "midtown.provenance.json"} {
		a, err := os.ReadFile(filepath.Join(outDir, name))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(again, name))
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs between two bakes", name)
		}
	}

	// A changed archive fails the check with exit code 1.
	archive := filepath.Join(outDir, "midtown.pmtiles")
	data, _ := os.ReadFile(archive)
	data[len(data)-3] ^= 0x55
	writeFile(t, archive, string(data))
	if code, _, errOut = cli(t, "check", prov); code != 1 || !strings.Contains(errOut, "SHA-256") {
		t.Errorf("check of a changed archive: code %d, %s", code, errOut)
	}
}

func TestBakeFromPicturesAndVectors(t *testing.T) {
	dir := t.TempDir()
	world := image.NewRGBA(image.Rect(0, 0, 256, 128))
	for y := range 128 {
		for x := range 256 {
			world.SetRGBA(x, y, color.RGBA{uint8(x), uint8(2 * y), 90, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, world); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "data", "world.png"), b.String())
	writeFile(t, filepath.Join(dir, "data", "land.geojson"), `{"type":"Feature","properties":{},"geometry":{"type":"Polygon","coordinates":[[[-100,-50],[80,-50],[80,60],[-100,60],[-100,-50]]]}}`)
	writeFile(t, filepath.Join(dir, "data", "style.json"), `{"background":"#001","layers":[{"file":"land.geojson","fill":"#4a6"}]}`)

	for name, source := range map[string]string{
		"raster": `{"name":"world","kind":"raster","pictures":[{"path":"data/world.png"}],"tile_size":64,"terms":"made here"}`,
		"vector": `{"name":"shapes","kind":"vector","style_file":"data/style.json","tile_size":64}`,
	} {
		job := filepath.Join(dir, name+".json")
		writeFile(t, job, `{"plan":{"name":"`+name+`","focus":{"lat":40.757,"lon":-73.9862,"min_zoom":0,"max_zoom":4}},
			"source":`+source+`,"overview":{"width":64,"height":32},"encode":{"format":"`+map[string]string{"raster": "webp", "vector": "png"}[name]+`"}}`)
		out := filepath.Join(dir, "out-"+name)
		if code, o, e := cli(t, "bake", "-quiet", "-no-cache", "-o", out, job); code != 0 {
			t.Fatalf("%s: code %d\n%s%s", name, code, o, e)
		}
		if code, o, e := cli(t, "check", filepath.Join(out, name+".provenance.json")); code != 0 || !strings.Contains(o, "ok  53 tiles planned") {
			t.Fatalf("%s check: code %d\n%s%s", name, code, o, e)
		}
	}
}

func TestCommandErrors(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	writeFile(t, bad, `{"plan":{}}`)
	missingSource := filepath.Join(dir, "missing.json")
	writeFile(t, missingSource, `{"plan":{"focus":{"min_zoom":0,"max_zoom":0}},"source":{"name":"w","kind":"raster","pictures":[{"path":"nope.png"}]}}`)
	for name, c := range map[string]struct {
		args []string
		code int
	}{
		"no args":       {nil, 2},
		"unknown":       {[]string{"frobnicate"}, 2},
		"plan no file":  {[]string{"plan"}, 2},
		"bake no file":  {[]string{"bake"}, 2},
		"check no file": {[]string{"check"}, 2},
		"plan missing":  {[]string{"plan", filepath.Join(dir, "none.json")}, 1},
		"plan bad":      {[]string{"plan", bad}, 1},
		"bake bad":      {[]string{"bake", bad}, 1},
		"bake source":   {[]string{"bake", "-quiet", "-no-cache", "-o", dir, missingSource}, 1},
		"check missing": {[]string{"check", filepath.Join(dir, "none.provenance.json")}, 1},
		"help":          {[]string{"help"}, 0},
		"flag help":     {[]string{"bake", "-h"}, 0},
		"bad flag":      {[]string{"bake", "-nope"}, 1},
	} {
		if code, _, _ := cli(t, c.args...); code != c.code {
			t.Errorf("%s: exit code %d, want %d", name, code, c.code)
		}
	}
}

func TestParseJob(t *testing.T) {
	const plan = `"plan":{"focus":{"lat":1,"lon":2,"min_zoom":0,"max_zoom":3}}`
	good := []string{
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"https://example.test/{z}/{x}/{y}.png"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"wmts","url":"https://example.test/WMTSCapabilities.xml","layer":"ortho","dimensions":{"time":"2024"}}}`,
		`{` + plan + `,"source":{"name":"a","kind":"ogc-tiles","url":"https://example.test/tiles/WebMercatorQuad"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"pmtiles","url":"world.pmtiles"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"raster","pictures":[{"path":"a.png"},{"path":"b.png","south":0,"west":0,"north":10,"east":10}],"keep":2}}`,
		`{` + plan + `,"source":{"name":"a","kind":"vector","style_file":"style.json"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"vector","style_file":"style.json","limits":{"bytes":1000000,"positions":4000000,"features":10}}}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"https://example.test/wms?REQUEST=GetMap&BBOX={bbox}"},"missing":"overzoom"}`,
		`{` + plan + `,"source":{"name":"a","kind":"latlon","url":"https://example.test/{z}/{y}/{x}.jpg","grid":{"span":288,"max_level":8,"tile_size":512}}}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}/{y}"},"fallbacks":[{"name":"b","kind":"pmtiles","url":"b.pmtiles"}],
			"encode":{"format":"jpeg","quality":80},"overview":{"width":2048,"height":1024},"output":"x.pmtiles","fetch":{"concurrency":3,"rate":5,"retries":2}}`,
	}
	for _, s := range good {
		if _, err := parseJob([]byte(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	bad := []string{
		``, `{`, `[]`, `{}`,
		`{` + plan + `}`,
		`{` + plan + `,"source":{"kind":"xyz","url":"u/{z}/{x}/{y}"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"tms","url":"u"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"wmts"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"pmtiles","url":"a.pmtiles"},"missing":"guess"}`,
		`{` + plan + `,"source":{"name":"a","kind":"raster"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"raster","pictures":[{}]}}`,
		`{` + plan + `,"source":{"name":"a","kind":"vector"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"vector","style_file":"style.json","limits":{"positions":-1}}}`,
		`{` + plan + `,"source":{"name":"a","kind":"latlon","url":"u"}}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}/{y}","tile_size":-1}}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}/{y}"},"fallbacks":[{"name":"a","kind":"pmtiles","url":"b"}]}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}/{y}"},"fallback":[]}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}/{y}"},"fetch":{"concurrency":999}}`,
		`{` + plan + `,"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}/{y}"}} trailing`,
		`{"plan":{"focus":{"min_zoom":5,"max_zoom":1}},"source":{"name":"a","kind":"xyz","url":"u/{z}/{x}/{y}"}}`,
	}
	for _, s := range bad {
		if _, err := parseJob([]byte(s)); !errors.Is(err, errJob) {
			t.Errorf("%s: got %v, want an invalid job", s, err)
		}
	}
	if _, err := parseJob(make([]byte, maxJobBytes+1)); !errors.Is(err, errJob) {
		t.Errorf("oversized: %v", err)
	}

	// The cache key changes with anything that changes the tiles.
	a := sourceSpec{Name: "a", Kind: "wmts", URL: "u", Layer: "x", Dimensions: map[string]string{"time": "1", "b": "2"}}
	b := a
	b.Dimensions = map[string]string{"b": "2", "time": "1"}
	if a.cacheName() != b.cacheName() {
		t.Error("the cache key depends on map order")
	}
	for name, change := range map[string]func(*sourceSpec){
		"url":   func(s *sourceSpec) { s.URL = "v" },
		"layer": func(s *sourceSpec) { s.Layer = "y" },
		"dims":  func(s *sourceSpec) { s.Dimensions = map[string]string{"time": "2", "b": "2"} },
		"split": func(s *sourceSpec) { s.URL, s.Layer = "ux", "" },
	} {
		c := a
		change(&c)
		if c.cacheName() == a.cacheName() {
			t.Errorf("changing the %s kept the cache key", name)
		}
	}

	// A latlon source's tiles are made from its grid's, so how the grid
	// is read is part of their key; the grid's own tiles, fetched as they
	// are, keep theirs. A key that held before grids were in it is kept
	// for every other kind.
	if got := a.cacheName(); got != "a#"+hashParts([]string{"wmts", "u", "x", "", "", "", "b=2", "time=1"}) {
		t.Errorf("the cache key of a wmts source changed: %s", got)
	}
	g := sourceSpec{Name: "g", Kind: "latlon", URL: "u", TileSize: 256, Grid: &gridSpec{Span: 180, MaxLevel: 8, TileSize: 512}}
	for name, change := range map[string]func(*sourceSpec){
		"span":           func(s *sourceSpec) { s.Grid.Span = 288 },
		"min level":      func(s *sourceSpec) { s.Grid.MinLevel = 1 },
		"max level":      func(s *sourceSpec) { s.Grid.MaxLevel = 7 },
		"grid tile size": func(s *sourceSpec) { s.Grid.TileSize = 256 },
		"tile size":      func(s *sourceSpec) { s.TileSize = 512 },
	} {
		c := g
		grid := *g.Grid
		c.Grid = &grid
		change(&c)
		if c.cacheName() == g.cacheName() {
			t.Errorf("changing the grid's %s kept the cache key", name)
		}
		if c.fetchedName() != g.fetchedName() {
			t.Errorf("changing the grid's %s changed the key of the tiles fetched", name)
		}
	}
	if g.fetchedName() == g.cacheName() {
		t.Error("fetched and resampled tiles share a key")
	}
}

// FuzzParseJob feeds arbitrary bytes to the job reader: wrong input is an
// error, never a panic, and nothing a job names is opened.
func FuzzParseJob(f *testing.F) {
	f.Add([]byte(`{"plan":{"name":"n","focus":{"lat":40.757,"lon":-73.9862,"min_zoom":0,"max_zoom":8}},"source":{"name":"a","kind":"xyz","url":"https://example.test/{z}/{x}/{y}.png"},"overview":{"width":2048,"height":1024}}`))
	f.Add([]byte(`{"plan":{"boxes":[{"south":-1,"west":170,"north":1,"east":-170,"min_zoom":0,"max_zoom":2}]},"source":{"name":"a","kind":"raster","pictures":[{"path":"/etc/passwd"}]},"fallbacks":[{"name":"b","kind":"latlon","url":"u","grid":{"max_level":3}}]}`))
	f.Add([]byte(`{"plan":{},"source":{"name":"a","kind":"vector","style_file":"../style.json"},"fetch":{"rate":1e999}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		j, err := parseJob(data)
		if err != nil {
			return
		}
		if j.Source.Name == "" || j.Source.cacheName() == "" {
			t.Fatal("a parsed job has an unnamed source")
		}
	})
}
