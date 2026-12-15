package vectordraw

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"testing/fstest"

	"nimbleterminal.dev/ntmaps/geodata"
	"nimbleterminal.dev/ntmaps/tile"
)

func files(m map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for name, body := range m {
		out[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return out
}

func collection(features ...string) string {
	return `{"type":"FeatureCollection","features":[` + strings.Join(features, ",") + `]}`
}

func polygon(props string, rings ...string) string {
	if props == "" {
		props = "{}"
	}
	return `{"type":"Feature","properties":` + props + `,"geometry":{"type":"Polygon","coordinates":[` + strings.Join(rings, ",") + `]}}`
}

func line(coords string) string {
	return `{"type":"Feature","properties":{},"geometry":{"type":"LineString","coordinates":` + coords + `}}`
}

func point(lon, lat float64, props string) string {
	if props == "" {
		props = "{}"
	}
	return fmt.Sprintf(`{"type":"Feature","properties":%s,"geometry":{"type":"Point","coordinates":[%v,%v]}}`, props, lon, lat)
}

// rect is a ring around a box, counterclockwise or clockwise.
func rect(w, s, e, n float64, ccw bool) string {
	if ccw {
		return fmt.Sprintf("[[%v,%v],[%v,%v],[%v,%v],[%v,%v],[%v,%v]]", w, s, e, s, e, n, w, n, w, s)
	}
	return fmt.Sprintf("[[%v,%v],[%v,%v],[%v,%v],[%v,%v],[%v,%v]]", w, s, w, n, e, n, e, s, w, s)
}

func mustOpen(t testing.TB, style string, fsys fstest.MapFS, o Options) *Source {
	t.Helper()
	st, err := ParseStyle([]byte(style))
	if err != nil {
		t.Fatal(err)
	}
	if o.TileSize == 0 {
		o.TileSize = 64
	}
	s, err := Open(st, fsys, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func drawTile(t testing.TB, s *Source, id tile.ID) *image.RGBA {
	t.Helper()
	img, err := s.Tile(context.Background(), id)
	if err != nil {
		t.Fatalf("tile %v: %v", id, err)
	}
	return img.(*image.RGBA)
}

// at is the pixel showing a coordinate in a tile.
func at(s *Source, img *image.RGBA, id tile.ID, lat, lon float64) color.RGBA {
	ts := s.Info().Size()
	x, y, _ := tile.Project(lat, lon, id.Z, ts)
	return img.RGBAAt(int(x)-id.X*ts, int(y)-id.Y*ts)
}

var (
	red   = color.RGBA{255, 0, 0, 255}
	navy  = color.RGBA{0, 0, 0x40, 255}
	white = color.RGBA{255, 255, 255, 255}
)

func TestFillWindingAndHoles(t *testing.T) {
	const style = `{"background":"#000040","layers":[{"file":"a.geojson","fill":"#f00"}]}`
	var first *image.RGBA
	// A square with a square hole, wound all four ways: the picture must
	// not depend on which way a file winds its rings.
	for _, outer := range []bool{true, false} {
		for _, hole := range []bool{true, false} {
			fsys := files(map[string]string{"a.geojson": collection(polygon("", rect(-60, -40, 60, 40, outer), rect(-20, -10, 20, 10, hole)))})
			s := mustOpen(t, style, fsys, Options{})
			id := tile.ID{Z: 0}
			img := drawTile(t, s, id)
			for _, c := range []struct {
				lat, lon float64
				want     color.RGBA
			}{{30, 0, red}, {-30, 40, red}, {0, -50, red}, {0, 0, navy}, {5, 10, navy}, {60, 0, navy}, {0, 100, navy}, {-70, -150, navy}} {
				if got := at(s, img, id, c.lat, c.lon); got != c.want {
					t.Errorf("outer ccw=%v hole ccw=%v at %v,%v: %v, want %v", outer, hole, c.lat, c.lon, got, c.want)
				}
			}
			if first == nil {
				first = img
			} else if string(first.Pix) != string(img.Pix) {
				t.Errorf("outer ccw=%v hole ccw=%v draws a different picture", outer, hole)
			}
		}
	}
	// The edge is antialiased: some pixel is neither color.
	mixed := false
	s := mustOpen(t, style, files(map[string]string{"a.geojson": collection(polygon("", rect(-61.3, -40, 60.2, 40, true)))}), Options{})
	img := drawTile(t, s, tile.ID{Z: 0})
	for x := range 64 {
		if c := img.RGBAAt(x, 32); c != red && c != navy {
			mixed = true
		}
	}
	if !mixed {
		t.Error("no partly covered pixel along the edge")
	}
}

// Polygons that share an edge must not leave a hairline of background
// between them, and a polygon far larger than the tile must fill it.
func TestSharedEdgesAndHugePolygons(t *testing.T) {
	fsys := files(map[string]string{"a.geojson": collection(
		polygon("", rect(-170, -80, 3.3, 80, true)),
		polygon("", rect(3.3, -80, 170, 80, false)),
	)})
	s := mustOpen(t, `{"background":"#000040","layers":[{"file":"a.geojson","fill":"#f00"}]}`, fsys, Options{})
	for _, id := range []tile.ID{{Z: 0}, {Z: 3, X: 4, Y: 3}, {Z: 9, X: 260, Y: 250}, {Z: 20, X: 1 << 19, Y: 1 << 19}} {
		img := drawTile(t, s, id)
		y0 := 0
		if id.Z == 0 {
			y0 = 20 // above 80 degrees is background
		}
		for y := y0; y < 64-y0; y++ {
			for x := 4; x < 60; x++ {
				if c := img.RGBAAt(x, y); c != red {
					t.Fatalf("tile %v pixel %d,%d: %v, want solid red", id, x, y, c)
				}
			}
		}
	}
}

// Four tiles at one zoom must be exactly the picture of the one tile
// above them drawn at twice the size: nothing changes at a tile's edge.
// The shapes cross tile edges and the date line.
func TestTilesJoinWithoutSeams(t *testing.T) {
	fsys := files(map[string]string{
		"land.geojson": collection(
			polygon("", rect(-100, -50, 80, 60, true), rect(-30, -20, 10, 15, false)),
			polygon("", "[[170,-30],[180,-30],[180,20],[170,20],[170,-30]]"),
			polygon("", "[[-180,-30],[-165,-30],[-165,20],[-180,20],[-180,-30]]"),
		),
		"lines.geojson": collection(
			line("[[-150,70],[-20,-60],[40,62],[120,-10],[179,5]]"),
			line("[[-179.5,-50],[-140,-45]]"),
		),
		"places.geojson": collection(
			point(0, 0, `{"pop":5000000}`), point(179.9, 40, `{"pop":9000000}`), point(-179.95, -10, `{"pop":100}`),
			point(-90, 0.01, `{"pop":2000000}`), point(0.01, 66.5, `{"pop":700000}`),
		),
	})
	const style = `{"background":"#102030","layers":[
		{"file":"land.geojson","fill":"#3a6","stroke":"#fff","width":1.5},
		{"file":"lines.geojson","stroke":"#f80c","width":3},
		{"file":"places.geojson","point":{"color":"#ff0","radius":2,"scale":{"attribute":"pop","type":"sqrt","domain":[0,10000000],"radius":[1,6]}}}]}`
	big := mustOpen(t, style, fsys, Options{TileSize: 128})
	small := mustOpen(t, style, fsys, Options{TileSize: 64})
	for _, parent := range []tile.ID{{Z: 0}, {Z: 1, X: 0, Y: 0}, {Z: 1, X: 1, Y: 1}, {Z: 2, X: 3, Y: 1}} {
		whole := drawTile(t, big, parent)
		worst, differing := 0, 0
		for qy := range 2 {
			for qx := range 2 {
				part := drawTile(t, small, tile.ID{Z: parent.Z + 1, X: parent.X*2 + qx, Y: parent.Y*2 + qy})
				for y := range 64 {
					for x := range 64 {
						a, b := whole.RGBAAt(qx*64+x, qy*64+y), part.RGBAAt(x, y)
						d := 0
						for _, p := range [][2]uint8{{a.R, b.R}, {a.G, b.G}, {a.B, b.B}, {a.A, b.A}} {
							d = max(d, int(p[0])-int(p[1]), int(p[1])-int(p[0]))
						}
						if d > 0 {
							differing++
						}
						worst = max(worst, d)
					}
				}
			}
		}
		// Coverage is computed from each tile's own corner, so the last
		// bit of a partly covered pixel may round differently.
		if worst > 1 {
			t.Errorf("tile %v: quarters differ from the whole by %d (%d pixels)", parent, worst, differing)
		}
	}
	// The date line itself: the dot at 179.9 E spills onto the west edge.
	w := drawTile(t, small, tile.ID{Z: 1, X: 0, Y: 0})
	e := drawTile(t, small, tile.ID{Z: 1, X: 1, Y: 0})
	_, py, _ := tile.Project(40, 179.9, 1, 64)
	if c := w.RGBAAt(0, int(py)); c.R < 200 || c.G < 200 || c.B > 80 {
		t.Errorf("west of the date line: %v, want the dot's yellow", c)
	}
	if c := e.RGBAAt(63, int(py)); c.R < 200 || c.G < 200 || c.B > 80 {
		t.Errorf("east of the date line: %v, want the dot's yellow", c)
	}
}

func TestStrokeWidthAndPoints(t *testing.T) {
	fsys := files(map[string]string{
		"l.geojson": collection(line("[[-170,0],[170,0]]")),
		"p.geojson": collection(
			point(-90, 45, `{"pop":100,"kind":"town","capital":false}`),
			point(0, 45, `{"pop":10000,"kind":"city","capital":true}`),
			point(90, 45, `{"pop":1000000,"kind":"city","capital":false}`),
			point(90, -45, `{"kind":"city"}`),
		),
	})
	s := mustOpen(t, `{"layers":[{"file":"l.geojson","stroke":"#fff","width":4}]}`, fsys, Options{})
	img := drawTile(t, s, tile.ID{Z: 0})
	// A 4-pixel line along the equator: rows 30 to 33 solid, 29 and 34 clear.
	for y, want := range map[int]uint8{28: 0, 29: 0, 30: 255, 31: 255, 32: 255, 33: 255, 34: 0, 35: 0} {
		if c := img.RGBAAt(32, y); c.A != want {
			t.Errorf("row %d: alpha %d, want %d", y, c.A, want)
		}
	}
	if c := img.RGBAAt(32, 5); c.A != 0 {
		t.Errorf("no background, yet %v away from the line", c)
	}

	// A bend: the join's disc and the two segments overlap there, and
	// must add up to solid, not cancel into a hole.
	bend := mustOpen(t, `{"layers":[{"file":"b.geojson","stroke":"#fff","width":6}]}`,
		files(map[string]string{"b.geojson": collection(line("[[-120,-60],[0,0],[120,-60]]"), line("[[120,60],[0,0.5],[-120,60]]"))}), Options{})
	bimg := drawTile(t, bend, tile.ID{Z: 0})
	for _, p := range [][2]int{{32, 32}, {31, 31}, {32, 30}, {33, 33}, {20, 40}, {44, 40}, {20, 23}, {44, 23}} {
		if c := bimg.RGBAAt(p[0], p[1]); c.A != 255 {
			t.Errorf("bend at %v: alpha %d, want solid", p, c.A)
		}
	}

	count := func(style string) (lit [4]int, peak [4]uint8) {
		s := mustOpen(t, style, fsys, Options{})
		img := drawTile(t, s, tile.ID{Z: 0})
		for i, c := range [][2]float64{{45, -90}, {45, 0}, {45, 90}, {-45, 90}} {
			cx, cy, _ := tile.Project(c[0], c[1], 0, 64)
			for y := int(cy) - 8; y <= int(cy)+8; y++ {
				for x := int(cx) - 8; x <= int(cx)+8; x++ {
					if a := img.RGBAAt(x, y).A; a > 0 {
						lit[i]++
						peak[i] = max(peak[i], a)
					}
				}
			}
		}
		return lit, peak
	}
	lit, _ := count(`{"layers":[{"file":"p.geojson","point":{"color":"#fff","scale":{"attribute":"pop","type":"log","domain":[100,1000000],"radius":[1,5]}}}]}`)
	if !(lit[0] < lit[1] && lit[1] < lit[2]) || lit[3] != lit[0] {
		t.Errorf("log radius: %v pixels lit, want rising and the unlabeled point at the low end", lit)
	}
	_, peak := count(`{"layers":[{"file":"p.geojson","point":{"color":"#fff","radius":3,"scale":{"attribute":"pop","type":"linear","domain":[0,1000000],"brightness":[0.2,1]}}}]}`)
	if !(peak[0] < 70 && peak[2] == 255 && peak[3] == peak[0]) {
		t.Errorf("brightness: peaks %v", peak)
	}
	for name, c := range map[string]struct {
		filter string
		want   [4]bool
	}{
		"string": {`{"attribute":"kind","equals":"city"}`, [4]bool{false, true, true, true}},
		"bool":   {`{"attribute":"capital","equals":true}`, [4]bool{false, true, false, false}},
		"number": {`{"attribute":"pop","equals":100}`, [4]bool{true, false, false, false}},
		"min":    {`{"attribute":"pop","min":10000}`, [4]bool{false, true, true, false}},
		"range":  {`{"attribute":"pop","min":50,"max":10000}`, [4]bool{true, true, false, false}},
		"absent": {`{"attribute":"nope","equals":"x"}`, [4]bool{}},
		"kind":   {`{"attribute":"kind","min":1}`, [4]bool{}},
	} {
		lit, _ := count(`{"layers":[{"file":"p.geojson","filter":` + c.filter + `,"point":{"color":"#fff","radius":3}}]}`)
		for i := range lit {
			if (lit[i] > 0) != c.want[i] {
				t.Errorf("filter %s: point %d lit %d pixels, want drawn=%v", name, i, lit[i], c.want[i])
			}
		}
	}
}

func TestZoomRangeSimplifyAndEquirect(t *testing.T) {
	fsys := files(map[string]string{
		"cap.geojson":  collection(polygon("", rect(-180, 60, 180, 90, true))),
		"tiny.geojson": collection(polygon("", rect(10, 10, 10.001, 10.001, true))),
	})
	s := mustOpen(t, `{"background":"#000040","layers":[
		{"file":"cap.geojson","fill":"#fff","min_zoom":0,"max_zoom":1},
		{"file":"tiny.geojson","fill":"#f00"}]}`, fsys, Options{})
	if c := drawTile(t, s, tile.ID{Z: 1, X: 0, Y: 0}).RGBAAt(30, 2); c != white {
		t.Errorf("zoom 1: %v, want the cap", c)
	}
	if c := drawTile(t, s, tile.ID{Z: 2, X: 1, Y: 0}).RGBAAt(30, 2); c != navy {
		t.Errorf("zoom 2: %v, want the cap gone", c)
	}
	// A shape far smaller than a pixel is dropped, and reappears deep.
	if p := s.zoom(0); len(p.layers[1].rings) != 0 {
		t.Error("a sub-pixel polygon was kept at zoom 0")
	}
	if p := s.zoom(20); len(p.layers[1].rings) != 1 {
		t.Error("the polygon is missing at zoom 20")
	}
	img, err := s.Equirect(context.Background(), 128, 64)
	if err != nil {
		t.Fatal(err)
	}
	eq := img.(*image.RGBA)
	// 60 N is row 10.67: rows 0 to 9 are cap right to the pole.
	for _, y := range []int{0, 5, 9} {
		for _, x := range []int{0, 64, 127} {
			if c := eq.RGBAAt(x, y); c != white {
				t.Errorf("equirect %d,%d: %v, want the cap", x, y, c)
			}
		}
	}
	if c := eq.RGBAAt(64, 12); c != navy {
		t.Errorf("equirect below the cap: %v", c)
	}
	if _, err := s.Equirect(context.Background(), 0, 1); err == nil {
		t.Error("equirect of no width")
	}

	ps := []pt{{0, 0}, {1, 0.01}, {2, 0}, {3, 5}, {4, 0}, {4, 0}}
	got := simplify(ps, 0.25)
	if len(got) != 4 || got[1] != (pt{2, 0}) || got[2] != (pt{3, 5}) {
		t.Errorf("simplify: %v", got)
	}
	if got := simplify(ps[:2], 1); len(got) != 2 {
		t.Errorf("simplify two points: %v", got)
	}
}

func TestSourceBasicsAndErrors(t *testing.T) {
	fsys := files(map[string]string{
		"a.geojson":   collection(polygon("", rect(-10, -10, 10, 10, true))),
		"bad.geojson": `{"type":"FeatureCollection","features":[{"type":"Feature","geometry":{"type":"Polygon","coordinates":[[[0,0],[1,1]]]}}]}`,
	})
	s := mustOpen(t, `{"layers":[{"file":"a.geojson","fill":"#fff"}]}`, fsys, Options{Name: "world", Attribution: "public domain", TileSize: 32, MaxZoom: 5})
	if info := s.Info(); info.Name != "world" || info.Attribution != "public domain" || info.TileSize != 32 || info.MaxZoom != 5 {
		t.Errorf("info %+v", info)
	}
	if s.DiskCacheable() {
		t.Error("drawn tiles asked to be disk cached")
	}
	a, err := s.TileData(context.Background(), tile.ID{Z: 2, X: 1, Y: 1})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.TileData(context.Background(), tile.ID{Z: 2, X: 1, Y: 1})
	if img, err := tile.Decode(a); err != nil || img.Bounds().Dx() != 32 || string(a) != string(b) {
		t.Errorf("tile data: %v", err)
	}
	for _, id := range []tile.ID{{Z: -1}, {Z: 25}, {Z: 1, X: 2}, {Z: 1, Y: -1}} {
		if _, err := s.Tile(context.Background(), id); !errors.Is(err, tile.ErrNotFound) {
			t.Errorf("tile %v: %v", id, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Tile(ctx, tile.ID{}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	// More zooms than are kept: the cache turns over without trouble.
	for z := range 20 {
		drawTile(t, s, tile.ID{Z: z})
	}
	if len(s.zooms) > keptZooms {
		t.Errorf("%d zooms kept", len(s.zooms))
	}

	one := func(file string) Style {
		return Style{Layers: []Layer{{File: file, Fill: "#fff"}}}
	}
	if _, err := Open(one("missing.geojson"), fsys, Options{}); err == nil {
		t.Error("opened a missing file")
	}
	if _, err := Open(one("bad.geojson"), fsys, Options{}); err == nil {
		t.Error("opened a malformed file")
	}
	if _, err := Open(one("a.geojson"), fsys, Options{Limits: geodata.Limits{Points: 2}}); !errors.Is(err, geodata.ErrLimit) {
		t.Errorf("over the limit: %v", err)
	}
	if _, err := Open(Style{}, fsys, Options{}); !errors.Is(err, ErrStyle) {
		t.Errorf("empty style: %v", err)
	}
	if _, err := Open(one("a.geojson"), fsys, Options{TileSize: 5}); err == nil {
		t.Error("tile size 5")
	}
	if _, err := Open(one("a.geojson"), fsys, Options{MaxZoom: 99}); err == nil {
		t.Error("max zoom 99")
	}
}

func TestParseStyle(t *testing.T) {
	good := []string{
		`{"layers":[{"file":"a.geojson","fill":"#abc"}]}`,
		`{"background":"#11223344","layers":[{"file":"dir/a.geojson","stroke":"#abcdef"}]}`,
		`{"layers":[{"file":"a","stroke":"#fff","width":2.5,"min_zoom":2,"max_zoom":9,"filter":{"attribute":"x","min":1,"max":2}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","radius":2,"scale":{"attribute":"p","type":"log","domain":[1,10],"radius":[1,2],"brightness":[0,1]}}}]}`,
	}
	for _, s := range good {
		if _, err := ParseStyle([]byte(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	bad := []string{
		``, `[]`, `{`, `{"layers":[]}`, `{"layers":[{"file":"a","fill":"#fff"}]} x`,
		`{"layers":[{"file":"a","fill":"#fff"}],"extra":1}`,
		`{"layers":[{"file":"a","colour":"#fff"}]}`,
		`{"background":"blue","layers":[{"file":"a","fill":"#fff"}]}`,
		`{"layers":[{"file":"a"}]}`,
		`{"layers":[{"file":"","fill":"#fff"}]}`,
		`{"layers":[{"file":"../a","fill":"#fff"}]}`,
		`{"layers":[{"file":"/etc/passwd","fill":"#fff"}]}`,
		`{"layers":[{"file":".","fill":"#fff"}]}`,
		`{"layers":[{"file":"a","fill":"#fffff"}]}`,
		`{"layers":[{"file":"a","fill":"#gggggg"}]}`,
		`{"layers":[{"file":"a","stroke":"fff"}]}`,
		`{"layers":[{"file":"a","fill":"#fff","width":2}]}`,
		`{"layers":[{"file":"a","stroke":"#fff","width":-1}]}`,
		`{"layers":[{"file":"a","stroke":"#fff","width":1e9}]}`,
		`{"layers":[{"file":"a","fill":"#fff","min_zoom":5,"max_zoom":2}]}`,
		`{"layers":[{"file":"a","fill":"#fff","max_zoom":99}]}`,
		`{"layers":[{"file":"a","fill":"#fff","min_zoom":-1}]}`,
		`{"layers":[{"file":"a","fill":"#fff","filter":{}}]}`,
		`{"layers":[{"file":"a","fill":"#fff","filter":{"attribute":"x"}}]}`,
		`{"layers":[{"file":"a","fill":"#fff","filter":{"attribute":"x","equals":[1]}}]}`,
		`{"layers":[{"file":"a","fill":"#fff","filter":{"attribute":"x","equals":1,"min":0}}]}`,
		`{"layers":[{"file":"a","fill":"#fff","filter":{"attribute":"x","min":3,"max":1}}]}`,
		`{"layers":[{"file":"a","point":{}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","radius":-2}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"attribute":"p","domain":[1,2]}}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"domain":[1,2],"radius":[1,2]}}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"attribute":"p","domain":[2,1],"radius":[1,2]}}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"attribute":"p","type":"cubic","domain":[1,2],"radius":[1,2]}}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"attribute":"p","type":"log","domain":[0,2],"radius":[1,2]}}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"attribute":"p","type":"sqrt","domain":[-1,2],"radius":[1,2]}}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"attribute":"p","domain":[1,2],"radius":[1,200]}}}]}`,
		`{"layers":[{"file":"a","point":{"color":"#fff","scale":{"attribute":"p","domain":[1,2],"brightness":[0,2]}}}]}`,
	}
	for _, s := range bad {
		if _, err := ParseStyle([]byte(s)); !errors.Is(err, ErrStyle) {
			t.Errorf("%s: got %v, want ErrStyle", s, err)
		}
	}
	many := `{"layers":[` + strings.Repeat(`{"file":"a","fill":"#fff"},`, maxLayers) + `{"file":"a","fill":"#fff"}]}`
	if _, err := ParseStyle([]byte(many)); !errors.Is(err, ErrStyle) {
		t.Errorf("%d layers: %v", maxLayers+1, err)
	}
	if _, err := ParseStyle(make([]byte, maxStyleBytes+1)); !errors.Is(err, ErrStyle) {
		t.Errorf("oversized: %v", err)
	}
	for in, want := range map[string]color.NRGBA{"#fff": {255, 255, 255, 255}, "#102030": {0x10, 0x20, 0x30, 255}, "#10203040": {0x10, 0x20, 0x30, 0x40}, "#f80c": {0xff, 0x88, 0, 0xcc}} {
		if got, err := ParseColor(in); err != nil || got != want {
			t.Errorf("color %s: %v %v", in, got, err)
		}
	}
}

// span is how many pixels of row y, and of column x, are mostly c.
func span(img *image.RGBA, x, y int, c color.RGBA) (wide, tall int) {
	b := img.Bounds()
	for i := b.Min.X; i < b.Max.X; i++ {
		if p := img.RGBAAt(i, y); p.R > 128 == (c.R > 128) && p.A > 128 {
			wide++
		}
	}
	for j := b.Min.Y; j < b.Max.Y; j++ {
		if p := img.RGBAAt(x, j); p.R > 128 == (c.R > 128) && p.A > 128 {
			tall++
		}
	}
	return wide, tall
}

func TestGlobeSizes(t *testing.T) {
	fsys := files(map[string]string{
		"dots.geojson": collection(point(0, 0, ""), point(0, 60, "")),
		"line.geojson": collection(line("[[-90,60],[-90,0]]")),
	})
	const layers = `"layers":[{"file":"dots.geojson","point":{"color":"#f00","radius":4}},
		{"file":"line.geojson","stroke":"#f00","width":4}]}`
	flat := mustOpen(t, `{`+layers, fsys, Options{TileSize: 256})
	globe := mustOpen(t, `{"sizes":"globe",`+layers, fsys, Options{TileSize: 256})

	// The whole-Earth picture: 512 by 256, so the equator is row 128 and
	// 60 N is row 42.67. One over the cosine of 60 degrees is 2.
	eq := func(s *Source) *image.RGBA {
		img, err := s.Equirect(context.Background(), 512, 256)
		if err != nil {
			t.Fatal(err)
		}
		return img.(*image.RGBA)
	}
	f, g := eq(flat), eq(globe)
	for _, c := range []struct {
		name       string
		img        *image.RGBA
		x, y       int
		wide, tall int
	}{
		{"pixels, equator", f, 256, 128, 8, 8},
		{"pixels, 60 N", f, 256, 43, 8, 8},
		{"globe, equator", g, 256, 128, 8, 8},
		{"globe, 60 N", g, 256, 43, 16, 8},
	} {
		wide, tall := span(c.img.SubImage(image.Rect(200, c.y-20, 312, c.y+20)).(*image.RGBA), c.x, c.y, red)
		if abs(wide-c.wide) > 1 || abs(tall-c.tall) > 1 {
			t.Errorf("overview dot, %s: %d wide and %d tall, want %d and %d", c.name, wide, tall, c.wide, c.tall)
		}
	}
	// The line runs north to south at 90 W, column 128: 4 pixels wide at
	// the equator end, 8 at 60 N on a globe.
	for _, c := range []struct {
		name string
		img  *image.RGBA
		y    int
		want int
	}{{"pixels, 55 N", f, 50, 4}, {"globe, near the equator", g, 124, 4}, {"globe, 59 N", g, 44, 8}} {
		wide, _ := span(c.img.SubImage(image.Rect(100, 0, 160, 256)).(*image.RGBA), 128, c.y, red)
		if abs(wide-c.want) > 1 {
			t.Errorf("overview stroke, %s: %d wide, want %d", c.name, wide, c.want)
		}
	}

	// A Web Mercator tile: the dot stays round and doubles at 60 N.
	inside := files(map[string]string{"dots.geojson": collection(point(135, 5, ""), point(45, 60, ""))})
	const dots = `"layers":[{"file":"dots.geojson","point":{"color":"#f00","radius":4}}]}`
	flat = mustOpen(t, `{`+dots, inside, Options{TileSize: 256})
	globe = mustOpen(t, `{"sizes":"globe",`+dots, inside, Options{TileSize: 256})
	for _, c := range []struct {
		name     string
		s        *Source
		lat, lon float64
		want     int
	}{{"pixels, 60 N", flat, 60, 45, 8}, {"globe, 5 N", globe, 5, 135, 8}, {"globe, 60 N", globe, 60, 45, 16}} {
		img := drawTile(t, c.s, tile.ID{Z: 1, X: 1, Y: 0})
		x, y, _ := tile.Project(c.lat, c.lon, 1, 256)
		px, py := int(x)-256, int(y)
		wide, tall := span(img.SubImage(image.Rect(px-20, py-20, px+20, py+20)).(*image.RGBA), px, py, red)
		if abs(wide-c.want) > 1 || abs(tall-c.want) > 1 {
			t.Errorf("tile dot, %s: %d wide and %d tall, want %d", c.name, wide, tall, c.want)
		}
	}

	// A dot at the pole wraps the picture once: it must not panic, and
	// fills its row.
	polar := mustOpen(t, `{"sizes":"globe","layers":[{"file":"p.geojson","point":{"color":"#f00","radius":2}}]}`,
		files(map[string]string{"p.geojson": collection(point(10, 90, ""), point(-170, -90, ""))}), Options{})
	img, err := polar.Equirect(context.Background(), 128, 64)
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range []int{0, 63} {
		for x := 0; x < 128; x += 9 {
			if c := img.(*image.RGBA).RGBAAt(x, y); c.R < 200 || c.A < 200 {
				t.Fatalf("polar row %d, column %d: %v, want the dot all the way round", y, x, c)
			}
		}
	}
	if _, err := ParseStyle([]byte(`{"sizes":"miles","layers":[{"file":"a","fill":"#fff"}]}`)); !errors.Is(err, ErrStyle) {
		t.Errorf("sizes miles: %v", err)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Shapes sized for a globe still agree where tiles meet.
func TestGlobeSizesJoinAcrossTiles(t *testing.T) {
	fsys := files(map[string]string{
		"l.geojson": collection(line("[[-170,70],[0,66.5],[170,-70]]"), line("[[0,80],[0,-80]]")),
		"d.geojson": collection(point(0, 66.51, ""), point(180, 40, ""), point(-0.01, 0, "")),
	})
	s := mustOpen(t, `{"sizes":"globe","layers":[{"file":"l.geojson","stroke":"#f80c","width":5},
		{"file":"d.geojson","point":{"color":"#08fc","radius":6}}]}`, fsys, Options{})
	const z, ts = 2, 64
	n := 1 << z
	whole := image.NewRGBA(image.Rect(0, 0, n*ts, n*ts))
	for y := range n {
		for x := range n {
			img := drawTile(t, s, tile.ID{Z: z, X: x, Y: y})
			for j := range ts {
				copy(whole.Pix[whole.PixOffset(x*ts, y*ts+j):], img.Pix[img.PixOffset(0, j):img.PixOffset(0, j)+4*ts])
			}
		}
	}
	// One tile as big as the world draws the same picture in one piece.
	big := mustOpen(t, `{"sizes":"globe","layers":[{"file":"l.geojson","stroke":"#f80c","width":5},
		{"file":"d.geojson","point":{"color":"#08fc","radius":6}}]}`, fsys, Options{TileSize: n * ts})
	one := drawTile(t, big, tile.ID{})
	worst := 0
	for i := range whole.Pix {
		worst = max(worst, abs(int(whole.Pix[i])-int(one.Pix[i])))
	}
	if worst > 2 {
		t.Errorf("tiles differ from the same picture drawn whole by %d", worst)
	}
}

func TestLayerOffAndOverviewZoom(t *testing.T) {
	fsys := files(map[string]string{
		"a.geojson": collection(polygon("", rect(-180, -90, 180, 90, true))),
	})
	// An off layer is not drawn and its file is not read: this one does
	// not exist.
	s := mustOpen(t, `{"background":"#000040","layers":[
		{"file":"missing.geojson","fill":"#f00","off":true},
		{"file":"a.geojson","fill":"#fff","min_zoom":2,"max_zoom":2}]}`, fsys, Options{})
	if c := drawTile(t, s, tile.ID{Z: 2, X: 1, Y: 1}).RGBAAt(5, 5); c != white {
		t.Errorf("zoom 2: %v", c)
	}
	// With 64-pixel tiles an overview counts as zoom 0 below 128 wide,
	// zoom 1 from 128, zoom 2 from 256 and zoom 3 from 512.
	for width, want := range map[int]color.RGBA{64: navy, 127: navy, 128: navy, 255: navy, 256: white, 511: white, 512: navy} {
		img, err := s.Equirect(context.Background(), width, 32)
		if err != nil {
			t.Fatal(err)
		}
		if c := img.(*image.RGBA).RGBAAt(3, 3); c != want {
			t.Errorf("overview %d wide: %v, want %v", width, c, want)
		}
	}
}
