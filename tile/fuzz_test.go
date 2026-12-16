package tile

import (
	"bytes"
	"image"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode"

	"nimbleterminal.dev/ntmaps/internal/geohttp"
)

// FuzzFreshness feeds arbitrary cache headers to the freshness rule. A
// tile must never expire before the moment it was received, whatever the
// server said, and no header may make the arithmetic panic.
func FuzzFreshness(f *testing.F) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	stamp := now.Add(-time.Minute).Format(http.TimeFormat)
	f.Add("max-age=60", "", stamp, "")
	f.Add("no-store", "", "", "")
	f.Add("no-cache, max-age=600", "", stamp, "30")
	f.Add("", now.Add(time.Hour).Format(http.TimeFormat), stamp, "")
	f.Add(`private, max-age="9223372036854775807"`, "", "", "9999999999999999999")
	f.Add("max-age=-5, max-age", "Thu, 01 Jan 1970 00:00:00 GMT", "garbage", "-1")
	f.Fuzz(func(t *testing.T, cacheControl, expires, date, age string) {
		h := http.Header{}
		for key, value := range map[string]string{"Cache-Control": cacheControl, "Expires": expires, "Date": date, "Age": age} {
			if value != "" {
				h.Set(key, value)
			}
		}
		for _, fallback := range []time.Duration{7 * 24 * time.Hour, 0, -time.Hour} {
			exp, _ := freshness(h, now, fallback)
			if exp.Before(now) {
				t.Fatalf("headers %v with fallback %v expire at %v, before %v", h, fallback, exp, now)
			}
		}
	})
}

// FuzzCover covers a view with tiles for arbitrary centers and sizes. Every
// column must wrap into the world, InWorld must match the row, and any
// view with a finite center must be tiled with no gap or overlap.
func FuzzCover(f *testing.F) {
	f.Add(1234.5, 678.9, 80, 24, 12, 256)
	f.Add(-0.5, 1e9, 1, 1, 0, 16)
	f.Add(math.Inf(1), math.NaN(), 300, 200, 30, 512)
	f.Add(1e300, -1e300, 64, 64, 31, 1024)
	f.Add(0.0, 0.0, 8, 8, 40, 256)
	f.Fuzz(func(t *testing.T, cx, cy float64, w, h, zoom, tileSize int) {
		// Bound the output: views up to 1024 pixels of tiles at least 16
		// pixels wide make at most 66×66 placements.
		w, h = min(w, 1024), min(h, 1024)
		zoom, tileSize = min(zoom, MaxCoverZoom+8), min(tileSize, 1024)
		if tileSize > 0 {
			tileSize = max(tileSize, 16)
		}
		out := Cover(cx, cy, w, h, zoom, tileSize)
		if w <= 0 || h <= 0 || tileSize <= 0 || zoom < 0 || zoom > MaxCoverZoom ||
			math.IsNaN(cx) || math.IsNaN(cy) || math.IsInf(cx, 0) || math.IsInf(cy, 0) {
			if out != nil {
				t.Fatalf("placements for a view that covers nothing: %v", out)
			}
			return
		}
		n := 1 << uint(zoom)
		for _, p := range out {
			if p.ID.Z != zoom || p.ID.X < 0 || p.ID.X >= n {
				t.Fatalf("placement %+v outside zoom %d's %d columns", p, zoom, n)
			}
			if p.InWorld != (p.ID.Y >= 0 && p.ID.Y < n) {
				t.Fatalf("placement %+v misreports InWorld", p)
			}
		}
		if len(out) == 0 {
			t.Fatal("no placements for a view")
		}
		first, last := out[0].Offset, out[len(out)-1].Offset
		if first.X > 0 || first.X <= -tileSize || first.Y > 0 || first.Y <= -tileSize {
			t.Fatalf("first placement at %v leaves the top-left corner bare", first)
		}
		if last.X+tileSize < w || last.Y+tileSize < h || last.X >= w || last.Y >= h {
			t.Fatalf("last placement at %v misses the bottom-right corner of %d×%d", last, w, h)
		}
		cols := (last.X-first.X)/tileSize + 1
		rows := (last.Y-first.Y)/tileSize + 1
		if cols*rows != len(out) {
			t.Fatalf("%d placements for %d×%d tiles", len(out), cols, rows)
		}
		for i, p := range out {
			want := first.Add(image.Pt((i%cols)*tileSize, (i/cols)*tileSize))
			if p.Offset != want {
				t.Fatalf("placement %d at %v, want %v", i, p.Offset, want)
			}
		}
	})
}

// FuzzWMTSCapabilities feeds arbitrary XML to ParseWMTSCapabilities and
// NewSource, checking that malformed input never panics and accepted sources
// sanitize terminal strings and keep HTTPS/same-origin guarantees.
func FuzzWMTSCapabilities(f *testing.F) {
	f.Add([]byte(sampleWMTSCapabilities))
	f.Add([]byte(`<Capabilities><Contents><Layer><Identifier>a</Identifier><Format>image/png</Format><TileMatrixSetLink><TileMatrixSet>GoogleMapsCompatible</TileMatrixSet></TileMatrixSetLink><ResourceURL format="image/png" resourceType="tile" template="https://geo.example/{TileMatrix}/{TileRow}/{TileCol}.png"/></Layer><TileMatrixSet><Identifier>GoogleMapsCompatible</Identifier><SupportedCRS>EPSG:3857</SupportedCRS><TileMatrix><Identifier>0</Identifier><TileWidth>256</TileWidth><TileHeight>256</TileHeight><MatrixWidth>1</MatrixWidth><MatrixHeight>1</MatrixHeight></TileMatrix></TileMatrixSet></Contents></Capabilities>`))
	f.Add([]byte(`<!DOCTYPE lolz [<!ENTITY lol "lol">]><Capabilities>&lol;</Capabilities>`))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		caps, err := ParseWMTSCapabilities(bytes.NewReader(data))
		if err != nil {
			return
		}
		checkPrintableLine(t, caps.Attribution)
		src, err := caps.NewSource(WMTSOptions{
			BaseURL: "https://geo.example/v1/geo/wmts.xml",
			Token:   "secret",
		})
		if err != nil {
			return
		}
		if !src.Valid() {
			t.Fatalf("NewSource returned invalid WMTS: %+v", src)
		}
		checkPrintableLine(t, src.Info().Attribution)
		u := src.TileURL(src.MinZoom, 0, 0)
		checkTileOrigin(t, u)
		if sentURL(u) == sentURL(src.TileURL(src.MinZoom, 1, 0)) {
			t.Fatalf("two WMTS tiles are the same request: %q", u)
		}
	})
}

// FuzzOGCTileSet feeds arbitrary JSON to ParseOGCTileSet and checks origin,
// attribution, and URL template invariants.
func FuzzOGCTileSet(f *testing.F) {
	f.Add([]byte(`{"title":"ortho","attribution":"CT ECO","dataType":"map","crs":"http://www.opengis.net/def/crs/EPSG/0/3857","links":[{"rel":"item","href":"/tiles/{tileMatrix}/{tileRow}/{tileCol}.png","type":"image/png","templated":true}]}`))
	f.Add([]byte(`{"tilesets":[{"dataType":"coverage","tileMatrixSetId":"WebMercatorQuad","tileMatrixSetLimits":[{"tileMatrix":"2","minTileRow":0,"maxTileRow":3,"minTileCol":0,"maxTileCol":3}],"links":[{"rel":"item","href":"https://geo.example/{tileMatrix}/{tileRow}/{tileCol}.webp","type":"image/webp"}]}]}`))
	f.Add([]byte(`{"dataType":"vector"}`))
	f.Add([]byte(`{"links":[{"rel":"item","href":"//geo.eXAmple#{tileMatrix}{tileRow}{tileCol}.webp"}]}`))
	f.Add([]byte(`{"links":[{"rel":"item","href":"//geo.eXAmple/{tileMatrix}/{tileRow}/{tileCol}.webp"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		src, err := ParseOGCTileSet(bytes.NewReader(data), OGCTilesOptions{
			BaseURL: "https://geo.example/v1/geo/tiles/WebMercatorQuad",
			Token:   "secret",
		})
		if err != nil {
			return
		}
		if !src.Valid() {
			t.Fatalf("ParseOGCTileSet returned invalid OGCTiles: %+v", src)
		}
		checkPrintableLine(t, src.Info().Attribution)
		u := src.TileURL(src.MinZoom, 0, 0)
		checkTileOrigin(t, u)
		if sentURL(u) == sentURL(src.TileURL(src.MinZoom, 1, 0)) {
			t.Fatalf("two OGC tiles are the same request: %q", u)
		}
	})
}

// sentURL is a URL without its fragment, which is not sent.
func sentURL(u string) string {
	sent, _, _ := strings.Cut(u, "#")
	return sent
}

// checkTileOrigin fails unless a tile's URL, which is asked for with a
// token, is of the server whose metadata named it. Hosts and schemes are the
// same in any case.
func checkTileOrigin(t *testing.T, tileURL string) {
	t.Helper()
	want := &url.URL{Scheme: "https", Host: "geo.example"}
	u, err := url.Parse(tileURL)
	if err != nil {
		t.Fatalf("tile URL %q: %v", tileURL, err)
	}
	if !geohttp.SameOrigin(u, want) {
		t.Fatalf("authenticated tile source escaped origin: %q", tileURL)
	}
}

func checkPrintableLine(t *testing.T, s string) {
	t.Helper()
	for _, r := range s {
		if r == '\n' || r == '\r' || !unicode.IsPrint(r) {
			t.Fatalf("non-printable rune %U in %q", r, s)
		}
	}
}

// FuzzDEMDecodeAndSample feeds arbitrary pixel bytes and coordinates into
// DecodeDEMPixel and DEMGrid.Sample, ensuring valid samples are always finite
// and within terrestrial bounds.
func FuzzDEMDecodeAndSample(f *testing.F) {
	f.Add([]byte{128, 0, 0, 255, 1, 134, 160, 255, 0, 0, 0, 0, 255, 255, 255, 255}, 41.0465, -73.5418, uint8(0))
	f.Add([]byte{0, 0, 0, 255}, math.NaN(), math.Inf(1), uint8(1))
	f.Fuzz(func(t *testing.T, pix []byte, lat, lng float64, mode uint8) {
		enc := DEMTerrarium
		if mode%2 == 1 {
			enc = DEMMapbox
		}
		img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
		copy(img.Pix, pix)
		heights := make([]float32, 16)
		for i := range heights {
			heights[i] = float32(math.NaN())
		}
		decodeDEMTileInto(heights, 4, 0, 0, 4, img, enc)
		g := &DEMGrid{
			Zoom:     4,
			TileSize: 4,
			OriginX:  0,
			OriginY:  0,
			Width:    4,
			Height:   4,
			heights:  heights,
		}
		if m, ok := g.Sample(lat, lng); ok {
			if math.IsNaN(m) || math.IsInf(m, 0) || m < minPlausibleElevation || m > maxPlausibleElevation {
				t.Fatalf("invalid DEM sample %g for (%g, %g)", m, lat, lng)
			}
		}
	})
}
