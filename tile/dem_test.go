package tile

import (
	"context"
	"image"
	"image/color"
	"math"
	"sync/atomic"
	"testing"
)

type syntheticDEMSource struct {
	tileSize int
	maxZoom  int
	minAvail int
	enc      DEMEncoding
	fn       func(lat, lng float64) (float64, bool)
}

func (s syntheticDEMSource) Info() Info {
	return Info{Name: "synthetic-dem", Attribution: "Synthetic DEM", TileSize: s.tileSize, MaxZoom: s.maxZoom}
}

func (s syntheticDEMSource) Tile(_ context.Context, id ID) (image.Image, error) {
	if s.minAvail > 0 && id.Z > s.minAvail {
		return nil, ErrNotFound
	}
	sz := s.tileSize
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	ox := float64(id.X * sz)
	oy := float64(id.Y * sz)
	for py := 0; py < sz; py++ {
		for px := 0; px < sz; px++ {
			lat, lng := Unproject(ox+float64(px)+0.5, oy+float64(py)+0.5, id.Z, sz)
			elev, ok := s.fn(lat, lng)
			if !ok {
				continue // A=0 void
			}
			if s.enc == DEMMapbox {
				img.SetNRGBA(px, py, EncodeMapboxPixel(elev))
			} else {
				img.SetNRGBA(px, py, EncodeTerrariumPixel(elev))
			}
		}
	}
	return img, nil
}

func TestDEMPixelEncodingsAndVoidSentinels(t *testing.T) {
	for _, meters := range []float64{-413.25, 0, 12.5, 1609.344, 8848.86} {
		tp := EncodeTerrariumPixel(meters)
		gotT, ok := DecodeDEMPixel(tp, DEMTerrarium)
		if !ok || math.Abs(gotT-meters) > 0.005 {
			t.Fatalf("Terrarium(%g) -> %+v -> %g, %v", meters, tp, gotT, ok)
		}

		mp := EncodeMapboxPixel(meters)
		gotM, ok := DecodeDEMPixel(mp, DEMMapbox)
		if !ok || math.Abs(gotM-meters) > 0.06 {
			t.Fatalf("Mapbox(%g) -> %+v -> %g, %v", meters, mp, gotM, ok)
		}
	}

	// Transparent pixels and RGB(0,0,0) (-32768 m) Terrarium sentinels must be rejected as nodata.
	if _, ok := DecodeDEMPixel(color.NRGBA{R: 128, A: 0}, DEMTerrarium); ok {
		t.Fatal("accepted transparent Terrarium pixel")
	}
	if _, ok := DecodeDEMPixel(color.NRGBA{R: 0, G: 0, B: 0, A: 255}, DEMTerrarium); ok {
		t.Fatal("accepted Terrarium -32768 void sentinel")
	}
	if _, ok := DecodeDEMPixel(color.NRGBA{R: 1, G: 134, B: 160, A: 0}, DEMMapbox); ok {
		t.Fatal("accepted transparent Mapbox pixel")
	}

	if enc, err := ParseDEMEncoding("terrain-rgb"); err != nil || enc != DEMMapbox {
		t.Fatalf("ParseDEMEncoding(terrain-rgb) = %v, %v", enc, err)
	}
	if _, err := ParseDEMEncoding("unknown"); err == nil {
		t.Fatal("accepted unknown DEM encoding")
	}
}

func TestLoadDEMSeamlessBilinearAcrossTilesAndZoomFallback(t *testing.T) {
	// Linear ramp in lat/lon around Stamford that spans multiple zoom-14 tiles.
	field := func(lat, lng float64) (float64, bool) {
		return 25.0 + (lat-41.0465)*4000.0 + (lng+73.5418)*3000.0, true
	}
	for _, enc := range []DEMEncoding{DEMTerrarium, DEMMapbox} {
		src := syntheticDEMSource{
			tileSize: 64,
			maxZoom:  15,
			minAvail: 13, // forces automatic fallback from z15 -> z13
			enc:      enc,
			fn:       field,
		}
		loader := NewLoader(Options{MemoryCap: 32})
		grid, err := LoadDEM(context.Background(), 41.0445, -73.5444, 41.0485, -73.5392, DEMOptions{
			Source:   src,
			Loader:   loader,
			Encoding: enc,
		})
		if err != nil {
			t.Fatalf("LoadDEM(%s): %v", enc, err)
		}
		if grid.Zoom != 13 {
			t.Fatalf("expected fallback to zoom 13, got %d", grid.Zoom)
		}
		for i := 0; i <= 10; i++ {
			lat := 41.0445 + float64(i)*0.0004
			lng := -73.5444 + float64(i)*0.00052
			got, ok := grid.Sample(lat, lng)
			want, _ := field(lat, lng)
			if !ok || math.Abs(got-want) > 0.25 {
				t.Fatalf("%s Sample(%g, %g) = %g, %v; want %g", enc, lat, lng, got, ok, want)
			}
		}
		if _, ok := grid.Sample(0, 0); ok {
			t.Fatal("Sample outside DEMGrid bounds succeeded")
		}
	}
}

func TestProviderBearerTokenRequiresHTTPS(t *testing.T) {
	p := Provider{
		Name:  "insecure-dem",
		URL:   "http://geo.example/v1/geo/dem/{z}/{x}/{y}.png",
		Token: "secret-token",
	}
	if _, err := p.Tile(context.Background(), ID{Z: 1, X: 0, Y: 0}); err == nil {
		t.Fatal("expected HTTP provider with Bearer token to fail")
	}
}

type countingDEMSource struct {
	syntheticDEMSource
	fetches *atomic.Int32
}

func (c countingDEMSource) Tile(ctx context.Context, id ID) (image.Image, error) {
	c.fetches.Add(1)
	return c.syntheticDEMSource.Tile(ctx, id)
}

func TestLoadDEMHonorsMaxTilesBudgetIncludingZoomZero(t *testing.T) {
	var fetches atomic.Int32
	src := countingDEMSource{
		syntheticDEMSource: syntheticDEMSource{
			tileSize: 64,
			maxZoom:  15,
			enc:      DEMTerrarium,
			fn:       func(lat, lng float64) (float64, bool) { return 42.0, true },
		},
		fetches: &fetches,
	}

	// Region crossing equator & prime meridian spans 4 tiles at zoom 1, so
	// MaxTiles: 1 must step down to zoom 0 and fetch exactly 1 tile.
	grid, err := LoadDEM(context.Background(), -0.2, -0.2, 0.2, 0.2, DEMOptions{
		Source:   src,
		MaxTiles: 1,
	})
	if err != nil {
		t.Fatalf("LoadDEM(MaxTiles=1): %v", err)
	}
	if grid.Zoom != 0 || fetches.Load() != 1 {
		t.Fatalf("got zoom=%d fetches=%d, want zoom=0 fetches=1", grid.Zoom, fetches.Load())
	}

	// Explicit Zoom=2 with MaxTiles=1 requires 4 tiles and must fail before fetching.
	fetches.Store(0)
	if _, err := LoadDEM(context.Background(), -0.2, -0.2, 0.2, 0.2, DEMOptions{
		Source:   src,
		Zoom:     2,
		MaxTiles: 1,
	}); err == nil || fetches.Load() != 0 {
		t.Fatalf("expected budget error with 0 fetches, got err=%v fetches=%d", err, fetches.Load())
	}
}
