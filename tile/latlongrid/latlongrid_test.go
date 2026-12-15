package latlongrid

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"sync"
	"testing"
	"time"

	"nimbleterminal.dev/ntmaps/tile"
)

// want is the test world's color at a coordinate: red waves eastward and
// joins up at the date line, green rises northward.
func want(lat, lon float64) color.RGBA {
	return color.RGBA{R: uint8(127.5 + 120*math.Sin(lon*math.Pi/180)), G: uint8((lat + 90) / 180 * 255), B: 60, A: 255}
}

// grid is a latitude and longitude tile grid drawn from want.
type grid struct {
	span    float64
	size    int
	missing func(tile.ID) bool
	fail    error

	mu    sync.Mutex
	calls map[tile.ID]int
}

func (g *grid) Info() tile.Info {
	return tile.Info{Name: "grid", Attribution: "test grid", TileSize: g.size}
}

func (g *grid) Tile(ctx context.Context, id tile.ID) (image.Image, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = map[tile.ID]int{}
	}
	g.calls[id]++
	g.mu.Unlock()
	if g.fail != nil {
		return nil, g.fail
	}
	if g.missing != nil && g.missing(id) {
		return nil, tile.ErrNotFound
	}
	span := g.span / math.Exp2(float64(id.Z))
	img := image.NewRGBA(image.Rect(0, 0, g.size, g.size))
	for y := range g.size {
		for x := range g.size {
			lon := -180 + (float64(id.X)+(float64(x)+0.5)/float64(g.size))*span
			lat := 90 - (float64(id.Y)+(float64(y)+0.5)/float64(g.size))*span
			if lon > 180 || lat < -90 {
				continue // the grid overhangs the world; nothing there
			}
			img.SetRGBA(x, y, want(lat, lon))
		}
	}
	return img, nil
}

func (g *grid) TileData(ctx context.Context, id tile.ID) ([]byte, error) {
	img, err := g.Tile(ctx, id)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = png.Encode(&b, img)
	return b.Bytes(), err
}

func diff(a, b color.RGBA) int {
	d := 0
	for _, p := range [][2]uint8{{a.R, b.R}, {a.G, b.G}, {a.B, b.B}, {a.A, b.A}} {
		d = max(d, int(p[0])-int(p[1]), int(p[1])-int(p[0]))
	}
	return d
}

func TestMercatorTilesFromTheGrid(t *testing.T) {
	for _, span := range []float64{180, 288} {
		g := &grid{span: span, size: 64}
		s, err := New(g, Options{Span: span, MaxLevel: 5, GridTileSize: 64, TileSize: 64})
		if err != nil {
			t.Fatal(err)
		}
		if info := s.Info(); info.Name != fmt.Sprintf("grid+mercator-%g-0-5-64-64", span) || info.Attribution != "test grid" || info.TileSize != 64 || info.MaxZoom < 5 || info.MaxZoom > 7 {
			t.Errorf("span %v: info %+v", span, info)
		}
		// From shrinking the grid's top level to enlarging its deepest.
		for _, id := range []tile.ID{{Z: 0}, {Z: 1, X: 1, Y: 0}, {Z: 3, X: 2, Y: 5}, {Z: 5, X: 9, Y: 12}, {Z: 6, X: 0, Y: 30}, {Z: 6, X: 63, Y: 30}, {Z: 9, X: 150, Y: 190}} {
			img, err := s.Tile(context.Background(), id)
			if err != nil {
				t.Fatalf("span %v tile %v: %v", span, id, err)
			}
			for _, p := range [][2]int{{0, 0}, {63, 63}, {31, 17}, {5, 60}, {63, 2}} {
				lat, lon := tile.Unproject(float64(id.X*64+p[0])+0.5, float64(id.Y*64+p[1])+0.5, id.Z, 64)
				if got := img.(*image.RGBA).RGBAAt(p[0], p[1]); diff(got, want(lat, lon)) > 6 {
					t.Errorf("span %v tile %v pixel %v (%.2f, %.2f): %v, want about %v", span, id, p, lat, lon, got, want(lat, lon))
				}
			}
		}
		data, err := s.TileData(context.Background(), tile.ID{Z: 2, X: 1, Y: 1})
		if err != nil {
			t.Fatal(err)
		}
		if img, err := tile.Decode(data); err != nil || img.Bounds().Dx() != 64 {
			t.Errorf("tile data: %v", err)
		}
	}
}

func TestGridTilesAreSharedAndMissingOnesAreVisible(t *testing.T) {
	g := &grid{span: 180, size: 64}
	s, err := New(g, Options{MaxLevel: 4, GridTileSize: 64, TileSize: 64})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, x := range []int{4, 5} {
		if _, err := s.Tile(ctx, tile.ID{Z: 4, X: x, Y: 6}); err != nil {
			t.Fatal(err)
		}
	}
	for id, n := range g.calls {
		if n != 1 {
			t.Errorf("grid tile %v fetched %d times", id, n)
		}
	}

	// A hole in the grid is transparent; nothing at all is not found.
	g = &grid{span: 180, size: 32, missing: func(id tile.ID) bool { return id.X%2 == 0 }}
	s, _ = New(g, Options{MaxLevel: 4, GridTileSize: 32, TileSize: 64})
	img, err := s.Tile(ctx, tile.ID{Z: 2, X: 1, Y: 1})
	if err != nil {
		t.Fatal(err)
	}
	clear, solid := 0, 0
	for i := 3; i < len(img.(*image.RGBA).Pix); i += 4 {
		if img.(*image.RGBA).Pix[i] == 0 {
			clear++
		} else {
			solid++
		}
	}
	if clear == 0 || solid == 0 {
		t.Errorf("%d clear and %d solid pixels, want some of each", clear, solid)
	}
	g.missing = func(tile.ID) bool { return true }
	s, _ = New(g, Options{MaxLevel: 4, GridTileSize: 64, TileSize: 64})
	if _, err := s.Tile(ctx, tile.ID{Z: 2, X: 1, Y: 1}); !errors.Is(err, tile.ErrNotFound) {
		t.Errorf("an empty grid: %v", err)
	}

	boom := errors.New("boom")
	s, _ = New(&grid{span: 180, size: 64, fail: boom}, Options{MaxLevel: 4, GridTileSize: 64, TileSize: 64})
	if _, err := s.Tile(ctx, tile.ID{Z: 2, X: 1, Y: 1}); !errors.Is(err, boom) {
		t.Errorf("a failing grid: %v", err)
	}
	// A grid tile of the wrong size is an error, not a skewed picture.
	s, _ = New(&grid{span: 180, size: 32}, Options{MaxLevel: 4, GridTileSize: 64, TileSize: 64})
	if _, err := s.Tile(ctx, tile.ID{Z: 2, X: 1, Y: 1}); err == nil {
		t.Error("a 32-pixel grid tile passed for 64")
	}
	for _, id := range []tile.ID{{Z: -1}, {Z: 30}, {Z: 1, X: 5}, {Z: 1, Y: -2}} {
		if _, err := s.Tile(ctx, id); !errors.Is(err, tile.ErrNotFound) {
			t.Errorf("tile %v: %v", id, err)
		}
	}
}

func TestNewErrors(t *testing.T) {
	g := &grid{span: 180, size: 64}
	if _, err := New(nil, Options{}); !errors.Is(err, tile.ErrNoSource) {
		t.Errorf("nil grid: %v", err)
	}
	if _, err := New(tile.Provider{}, Options{}); !errors.Is(err, tile.ErrNoSource) {
		t.Errorf("empty provider: %v", err)
	}
	for name, o := range map[string]Options{
		"span":      {Span: 0.5},
		"span nan":  {Span: math.NaN()},
		"levels":    {MinLevel: 3, MaxLevel: 2},
		"deep":      {MaxLevel: 40},
		"negative":  {MinLevel: -1},
		"tile size": {TileSize: 4},
		"grid size": {GridTileSize: 1 << 20},
	} {
		if _, err := New(g, o); err == nil {
			t.Errorf("%s: made a source", name)
		}
	}
}

// A map shares one Loader between its sources, so a Source is fetched by
// the Loader it fetches its grid through. With more tiles wanted than the
// Loader has slots, every slot was held by a tile waiting for a slot.
func TestSharingTheLoaderThatFetchesTheSource(t *testing.T) {
	loader := tile.NewLoader(tile.Options{Concurrency: 2, MemoryCap: -1})
	src, err := New(&grid{span: 180, size: 64}, Options{MaxLevel: 2, GridTileSize: 64, TileSize: 64, Loader: loader})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ids := []tile.ID{{Z: 2, X: 0, Y: 1}, {Z: 2, X: 1, Y: 1}, {Z: 2, X: 2, Y: 1}, {Z: 2, X: 3, Y: 1}, {Z: 2, X: 0, Y: 2}, {Z: 2, X: 1, Y: 2}}
	errs := make(chan error, len(ids))
	for _, id := range ids {
		go func() {
			_, err := loader.Fetch(ctx, src, id)
			errs <- err
		}()
	}
	for range ids {
		if err := <-errs; err != nil {
			t.Fatalf("a tile fetched through the shared Loader: %v", err)
		}
	}
}
