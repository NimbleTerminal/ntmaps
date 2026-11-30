package rasterfile

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"nimbleterminal.dev/ntmaps/tile"
)

// world is a smooth picture of the whole Earth, w by w/2: red rises
// eastward in a wave that joins up at the date line, green rises
// northward.
func world(w int) *image.RGBA {
	h := w / 2
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			lon := (float64(x)+0.5)/float64(w)*360 - 180
			lat := 90 - (float64(y)+0.5)/float64(h)*180
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(127.5 + 120*math.Sin(lon*math.Pi/180)),
				G: uint8((lat + 90) / 180 * 255),
				B: 60,
				A: 255,
			})
		}
	}
	return img
}

func write(t testing.TB, dir, name string, img image.Image) string {
	t.Helper()
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if filepath.Ext(name) == ".jpg" {
		err = jpeg.Encode(f, img, &jpeg.Options{Quality: 95})
	} else {
		err = png.Encode(f, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// split cuts img into cols by rows files that tile the Earth.
func split(t testing.TB, img *image.RGBA, cols, rows int) []Picture {
	t.Helper()
	dir := t.TempDir()
	b := img.Bounds()
	var out []Picture
	for r := range rows {
		for c := range cols {
			rect := image.Rect(b.Dx()*c/cols, b.Dy()*r/rows, b.Dx()*(c+1)/cols, b.Dy()*(r+1)/rows)
			name := string(rune('A'+c)) + string(rune('1'+r)) + ".png"
			out = append(out, Picture{
				Path:  write(t, dir, name, img.SubImage(rect)),
				West:  -180 + 360*float64(c)/float64(cols),
				East:  -180 + 360*float64(c+1)/float64(cols),
				North: 90 - 180*float64(r)/float64(rows),
				South: 90 - 180*float64(r+1)/float64(rows),
			})
		}
	}
	return out
}

func open(t testing.TB, pics []Picture, o Options) *Source {
	t.Helper()
	if o.TileSize == 0 {
		o.TileSize = 64
	}
	s, err := Open(pics, o)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func rgba(t testing.TB, s *Source, id tile.ID) *image.RGBA {
	t.Helper()
	img, err := s.Tile(context.Background(), id)
	if err != nil {
		t.Fatalf("tile %v: %v", id, err)
	}
	return img.(*image.RGBA)
}

func diff(a, b color.RGBA) int {
	d := 0
	for _, p := range [][2]uint8{{a.R, b.R}, {a.G, b.G}, {a.B, b.B}, {a.A, b.A}} {
		d = max(d, int(p[0])-int(p[1]), int(p[1])-int(p[0]))
	}
	return d
}

// want is the test world's color at a coordinate.
func want(lat, lon float64) color.RGBA {
	return color.RGBA{R: uint8(127.5 + 120*math.Sin(lon*math.Pi/180)), G: uint8((lat + 90) / 180 * 255), B: 60, A: 255}
}

func TestTilesMatchThePicture(t *testing.T) {
	dir := t.TempDir()
	s := open(t, []Picture{{Path: write(t, dir, "world.png", world(512))}}, Options{Attribution: "test"})
	if info := s.Info(); info.Name != "world.png" || info.Attribution != "test" || info.TileSize != 64 || info.MaxZoom != 3 {
		t.Errorf("info %+v", info)
	}
	// Shrinking (zoom 0 and 1), about native (3), enlarging (5 and 7).
	for _, id := range []tile.ID{{Z: 0}, {Z: 1, X: 1, Y: 0}, {Z: 3, X: 2, Y: 5}, {Z: 5, X: 9, Y: 12}, {Z: 7, X: 37, Y: 48}} {
		img := rgba(t, s, id)
		for _, p := range [][2]int{{0, 0}, {63, 63}, {31, 17}, {5, 60}} {
			lat, lon := tile.Unproject(float64(id.X*64+p[0])+0.5, float64(id.Y*64+p[1])+0.5, id.Z, 64)
			if got, w := img.RGBAAt(p[0], p[1]), want(lat, lon); diff(got, w) > 6 {
				t.Errorf("tile %v pixel %v (%.2f, %.2f): %v, want about %v", id, p, lat, lon, got, w)
			}
		}
	}
	if _, err := s.Tile(context.Background(), tile.ID{Z: 2, X: 4, Y: 0}); !errors.Is(err, tile.ErrNotFound) {
		t.Errorf("tile outside the world: %v", err)
	}
	if _, err := s.Tile(context.Background(), tile.ID{Z: 99}); !errors.Is(err, tile.ErrNotFound) {
		t.Errorf("zoom 99: %v", err)
	}
	data, err := s.TileData(context.Background(), tile.ID{Z: 1})
	if err != nil {
		t.Fatal(err)
	}
	if img, err := tile.Decode(data); err != nil || img.Bounds().Dx() != 64 {
		t.Errorf("tile data: %v", err)
	}
	again, _ := s.TileData(context.Background(), tile.ID{Z: 1})
	if string(data) != string(again) {
		t.Error("the same tile encoded differently twice")
	}
	if s.DiskCacheable() {
		t.Error("a local source asked to be disk cached")
	}
}

// The tiles either side of the date line must meet without a step, both
// when shrinking and when enlarging.
func TestDateLineIsSeamless(t *testing.T) {
	img := world(256)
	// Make the picture's two edge columns differ sharply, so a sampler
	// that clamped instead of wrapping would show a step.
	for y := range 128 {
		img.SetRGBA(0, y, color.RGBA{0, 0, 0, 255})
		img.SetRGBA(255, y, color.RGBA{200, 200, 200, 255})
	}
	dir := t.TempDir()
	s := open(t, []Picture{{Path: write(t, dir, "w.png", img)}}, Options{})
	for _, z := range []int{1, 4} {
		n := 1 << uint(z)
		west := rgba(t, s, tile.ID{Z: z, X: 0, Y: n / 2})
		east := rgba(t, s, tile.ID{Z: z, X: n - 1, Y: n / 2})
		a, b := east.RGBAAt(63, 10), west.RGBAAt(0, 10)
		if z == 4 {
			// Enlarged four times: neighbors across the seam are one
			// step, a quarter of the way, down a ramp from 200 to 0.
			if d := int(a.R) - int(b.R); d < 40 || d > 60 {
				t.Errorf("zoom %d: %v then %v across the date line, want a smooth ramp", z, a, b)
			}
			if a.R > 130 || a.R < 70 {
				t.Errorf("zoom %d: east edge %v, want about midway between the two columns", z, a)
			}
		}
	}
}

func TestSeveralPicturesMatchOne(t *testing.T) {
	img := world(512)
	dir := t.TempDir()
	one := open(t, []Picture{{Path: write(t, dir, "world.png", img)}}, Options{})
	many := open(t, split(t, img, 4, 2), Options{})
	if many.Info().MaxZoom != one.Info().MaxZoom {
		t.Errorf("max zoom %d and %d", many.Info().MaxZoom, one.Info().MaxZoom)
	}
	// Tiles that hold seams (zoom 0 holds all of them), and tiles that
	// touch a seam with one edge.
	for _, id := range []tile.ID{{Z: 0}, {Z: 1, X: 0, Y: 0}, {Z: 2, X: 1, Y: 1}, {Z: 2, X: 2, Y: 2}, {Z: 4, X: 8, Y: 8}, {Z: 5, X: 15, Y: 15}} {
		a, b := rgba(t, one, id), rgba(t, many, id)
		worst := 0
		for i := range a.Pix {
			worst = max(worst, int(a.Pix[i])-int(b.Pix[i]), int(b.Pix[i])-int(a.Pix[i]))
		}
		if worst > 8 {
			t.Errorf("tile %v: several pictures differ from one by %d", id, worst)
		}
	}
	a, err := one.Equirect(context.Background(), 128, 64)
	if err != nil {
		t.Fatal(err)
	}
	b, err := many.Equirect(context.Background(), 128, 64)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]int{{0, 0}, {127, 63}, {64, 32}, {63, 31}, {31, 1}, {96, 62}} {
		ca, cb := a.(*image.RGBA).RGBAAt(p[0], p[1]), b.(*image.RGBA).RGBAAt(p[0], p[1])
		lat, lon := 90-(float64(p[1])+0.5)/64*180, (float64(p[0])+0.5)/128*360-180
		if diff(ca, cb) > 8 || diff(ca, want(lat, lon)) > 8 {
			t.Errorf("equirect %v: %v and %v, want about %v", p, ca, cb, want(lat, lon))
		}
	}
	// The caps are there: the top row is the picture's top, not a
	// stretched 85th parallel.
	if c := a.(*image.RGBA).RGBAAt(5, 0); c.G < 245 {
		t.Errorf("north cap %v", c)
	}
	if _, err := one.Equirect(context.Background(), 0, 5); err == nil {
		t.Error("equirect of no width")
	}
}

func TestBoundedPictureAndJPEG(t *testing.T) {
	dir := t.TempDir()
	patch := image.NewRGBA(image.Rect(0, 0, 100, 100))
	for i := range patch.Pix {
		patch.Pix[i] = []uint8{250, 10, 10, 255}[i%4]
	}
	// Ten degrees square in the northern, eastern quarter.
	s := open(t, []Picture{{Path: write(t, dir, "patch.jpg", patch), South: 10, West: 20, North: 20, East: 30}}, Options{Name: "patch"})
	if s.Info().Name != "patch" {
		t.Errorf("name %q", s.Info().Name)
	}
	img := rgba(t, s, tile.ID{Z: 3, X: 4, Y: 3})
	inside, outside := 0, 0
	for y := range 64 {
		for x := range 64 {
			lat, lon := tile.Unproject(float64(4*64+x)+0.5, float64(3*64+y)+0.5, 3, 64)
			c := img.RGBAAt(x, y)
			in := lat > 10.5 && lat < 19.5 && lon > 20.5 && lon < 29.5
			out := lat < 9.5 || lat > 20.5 || lon < 19.5 || lon > 30.5
			switch {
			case in:
				inside++
				if c.A != 255 || c.R < 230 || c.G > 40 {
					t.Fatalf("inside at %d,%d: %v", x, y, c)
				}
			case out:
				outside++
				if c.A != 0 {
					t.Fatalf("outside at %d,%d: %v", x, y, c)
				}
			}
		}
	}
	if inside < 20 || outside < 1000 {
		t.Errorf("%d inside, %d outside", inside, outside)
	}
	// A tile nowhere near the picture is transparent, not an error.
	if far := rgba(t, s, tile.ID{Z: 3, X: 0, Y: 6}); far.RGBAAt(30, 30).A != 0 {
		t.Error("far tile is not transparent")
	}
	if s.Loads() != 1 {
		t.Errorf("%d loads, want 1: a tile outside the picture must not read it", s.Loads())
	}

	// A picture across the date line.
	cross := open(t, []Picture{{Path: write(t, dir, "fiji.png", patch), South: -20, West: 170, North: -10, East: 190}}, Options{})
	for _, x := range []int{0, 7} {
		img := rgba(t, cross, tile.ID{Z: 3, X: x, Y: 4})
		col := 5
		if x == 7 {
			col = 58
		}
		if c := img.RGBAAt(col, 20); c.A != 255 || c.R < 230 {
			t.Errorf("date line picture, column %d: %v", x, c)
		}
	}
}

// Only Keep pictures are held at full resolution, and tiles that shrink a
// picture enough never read it again.
func TestKeepAndReducedCopies(t *testing.T) {
	img := world(2048)
	s := open(t, split(t, img, 2, 1), Options{})
	ctx := context.Background()
	if _, err := s.Tile(ctx, tile.ID{Z: 4, X: 3, Y: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Tile(ctx, tile.ID{Z: 4, X: 12, Y: 5}); err != nil {
		t.Fatal(err)
	}
	if got := len(s.full); s.Loads() != 2 || got != 1 {
		t.Fatalf("%d loads, %d held; want 2 and 1", s.Loads(), got)
	}
	// Both pictures now have reduced copies: zoom 0 shrinks 16 times and
	// reads neither again.
	if _, err := s.Tile(ctx, tile.ID{Z: 0}); err != nil {
		t.Fatal(err)
	}
	if s.Loads() != 2 {
		t.Errorf("a zoom 0 tile re-read a picture: %d loads", s.Loads())
	}
	// Going back to the first needs it again.
	if _, err := s.Tile(ctx, tile.ID{Z: 4, X: 3, Y: 5}); err != nil {
		t.Fatal(err)
	}
	if s.Loads() != 3 {
		t.Errorf("%d loads, want 3", s.Loads())
	}
	two := open(t, split(t, img, 2, 1), Options{Keep: 2})
	for range 3 {
		for _, x := range []int{3, 12} {
			if _, err := two.Tile(ctx, tile.ID{Z: 4, X: x, Y: 5}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if two.Loads() != 2 {
		t.Errorf("Keep 2: %d loads, want 2", two.Loads())
	}
}

func TestConcurrentTiles(t *testing.T) {
	s := open(t, split(t, world(256), 2, 2), Options{})
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Tile(context.Background(), tile.ID{Z: i % 4, X: i % 2, Y: i % 2}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Tile(ctx, tile.ID{}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
}

func TestOpenErrors(t *testing.T) {
	dir := t.TempDir()
	good := write(t, dir, "w.png", world(64))
	notImage := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notImage, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		pics []Picture
		o    Options
	}{
		"none":          {},
		"missing":       {pics: []Picture{{Path: filepath.Join(dir, "nope.png")}}},
		"not an image":  {pics: []Picture{{Path: notImage}}},
		"upside down":   {pics: []Picture{{Path: good, South: 10, North: 5, West: 0, East: 5}}},
		"backwards":     {pics: []Picture{{Path: good, South: 0, North: 5, West: 10, East: 5}}},
		"too wide":      {pics: []Picture{{Path: good, South: 0, North: 5, West: 0, East: 400}}},
		"past the pole": {pics: []Picture{{Path: good, South: 0, North: 95, West: 0, East: 5}}},
		"nan":           {pics: []Picture{{Path: good, South: math.NaN(), North: 5, West: 0, East: 5}}},
		"overlap":       {pics: []Picture{{Path: good, South: 0, North: 10, West: 0, East: 10}, {Path: good, South: 5, North: 15, West: 5, East: 15}}},
		"overlap wrap":  {pics: []Picture{{Path: good, South: 0, North: 10, West: 170, East: 190}, {Path: good, South: 0, North: 10, West: -180, East: -175}}},
		"too big":       {pics: []Picture{{Path: good}}, o: Options{MaxPixels: 100}},
		"tile size":     {pics: []Picture{{Path: good}}, o: Options{TileSize: 3}},
		"max zoom":      {pics: []Picture{{Path: good}}, o: Options{MaxZoom: 40}},
	}
	for name, c := range cases {
		if _, err := Open(c.pics, c.o); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	// Touching is not overlapping.
	if _, err := Open([]Picture{{Path: good, South: 0, North: 10, West: 0, East: 10}, {Path: good, South: 0, North: 10, West: 10, East: 20}}, Options{}); err != nil {
		t.Errorf("touching pictures: %v", err)
	}

	// A picture that changes or vanishes after Open is an error at the
	// tile, not a panic.
	moving := write(t, dir, "moving.png", world(64))
	s := open(t, []Picture{{Path: moving}}, Options{})
	write(t, dir, "moving.png", world(128))
	if _, err := s.Tile(context.Background(), tile.ID{Z: 3}); err == nil {
		t.Error("drew from a picture that changed size")
	}
	os.Remove(moving)
	if _, err := s.Tile(context.Background(), tile.ID{Z: 3}); err == nil {
		t.Error("drew from a picture that is gone")
	}
}
