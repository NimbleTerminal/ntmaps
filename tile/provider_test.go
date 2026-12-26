package tile

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTileURLSubstitutesAndShards(t *testing.T) {
	p := Provider{URL: "https://{s}.example/{z}/{x}/{y}.png", Shards: []string{"a", "b", "c"}}
	if got, want := p.TileURL(3, 4, 5), "https://a.example/3/4/5.png"; got != want {
		t.Fatalf("TileURL = %q, want %q", got, want)
	}
	if got, want := p.TileURL(3, 5, 5), "https://b.example/3/5/5.png"; got != want {
		t.Fatalf("TileURL shard = %q, want %q", got, want)
	}
}

func TestTileURLWithoutShards(t *testing.T) {
	p := Wikimedia()
	if got, want := p.TileURL(1, 0, 1), "https://maps.wikimedia.org/osm-intl/1/0/1.png"; got != want {
		t.Fatalf("TileURL = %q, want %q", got, want)
	}
}

func TestArcGISOrdersYBeforeX(t *testing.T) {
	got := ArcGISWorldImagery().TileURL(14, 4823, 6160)
	want := "https://server.arcgisonline.com/arcgis/rest/services/World_Imagery/MapServer/tile/14/6160/4823"
	if got != want {
		t.Fatalf("TileURL = %q, want %q", got, want)
	}
}

func TestEmptyProviderIsInvalid(t *testing.T) {
	var p Provider
	if p.Valid() {
		t.Fatal("empty provider should be invalid")
	}
	if p.TileURL(0, 0, 0) != "" {
		t.Fatal("empty provider should produce no URL")
	}
	if p.Info().Size() != 256 || p.Info().Max() != 19 {
		t.Fatalf("defaults = %d/%d, want 256/19", p.Info().Size(), p.Info().Max())
	}
	if p.Info().Fill() != DefaultPlaceholder {
		t.Fatal("empty provider should use the default placeholder")
	}
}

func TestBuiltinsAreValidAndHTTPS(t *testing.T) {
	for _, p := range []Provider{OpenStreetMap(), Wikimedia(), OpenTopoMap(), CartoLight("key"), CartoDark("key"), ArcGISWorldImagery()} {
		if !p.Valid() || p.Name == "" || p.Attribution == "" {
			t.Fatalf("%q: incomplete provider %+v", p.Name, p)
		}
		if u := p.TileURL(1, 1, 1); len(u) < 8 || u[:8] != "https://" {
			t.Fatalf("%q: URL %q is not https", p.Name, u)
		}
	}
	if CartoDark("key").Info().Fill() == DefaultPlaceholder {
		t.Fatal("dark style should not use the light placeholder")
	}
	if _, _, _, a := CartoDark("key").Info().Fill().RGBA(); a != 0xffff {
		t.Fatal("placeholder must be opaque")
	}
}

func TestDecodeRefusesOversizedTiles(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, MaxTileEdge+1, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(buf.Bytes()); err == nil {
		t.Fatal("a tile wider than MaxTileEdge decoded")
	}
	buf.Reset()
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 256, 256))); err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
}

func TestProviderAnonymousCrossOriginRedirectAllowedWhileBearerRefused(t *testing.T) {
	tilePNG := pngBytes(t, color.RGBA{R: 50, G: 100, B: 150, A: 255})
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); auth != "" {
			t.Errorf("unexpected Authorization header on CDN: %q", auth)
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(tilePNG)
	}))
	defer cdn.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, cdn.URL+r.URL.Path, http.StatusFound)
	}))
	defer origin.Close()

	anon := Provider{
		Name:   "anon-redirect",
		URL:    origin.URL + "/{z}/{x}/{y}.png",
		Client: origin.Client(),
	}
	img, err := anon.Tile(context.Background(), ID{Z: 1, X: 0, Y: 0})
	if err != nil {
		t.Fatalf("anonymous cross-origin CDN redirect failed: %v", err)
	}
	r, _, _, _ := img.At(0, 0).RGBA()
	if r>>8 != 50 {
		t.Fatalf("unexpected redirected pixel r=%d", r>>8)
	}

	tlsCDN := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(tilePNG)
	}))
	defer tlsCDN.Close()

	tlsOrigin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, tlsCDN.URL+r.URL.Path, http.StatusFound)
	}))
	defer tlsOrigin.Close()

	authed := Provider{
		Name:   "authed-redirect",
		URL:    tlsOrigin.URL + "/{z}/{x}/{y}.png",
		Token:  "secret-token",
		Client: tlsOrigin.Client(),
	}
	if _, err := authed.Tile(context.Background(), ID{Z: 1, X: 0, Y: 0}); err == nil {
		t.Fatal("authenticated cross-origin redirect should be refused")
	}
}

func TestTileURLBBox(t *testing.T) {
	p := Provider{Name: "wms", URL: "https://a.example/wms?REQUEST=GetMap&CRS=EPSG:3857&BBOX={bbox}&WIDTH=256&HEIGHT=256"}
	if got, want := p.TileURL(0, 0, 0), "https://a.example/wms?REQUEST=GetMap&CRS=EPSG:3857&BBOX=-20037508.342789,-20037508.342789,20037508.342789,20037508.342789&WIDTH=256&HEIGHT=256"; got != want {
		t.Fatalf("zoom 0:\n%s\nwant\n%s", got, want)
	}
	// The northwest quarter: y runs south, the box's y runs north.
	if got := (Provider{URL: "{bbox}"}).TileURL(1, 0, 0); got != "-20037508.342789,0.000000,0.000000,20037508.342789" {
		t.Fatalf("zoom 1: %s", got)
	}
	// A tile's box matches its corners' coordinates.
	const z, x, y = 17, 38596, 49257
	var minx, miny, maxx, maxy float64
	if _, err := fmt.Sscanf((Provider{URL: "{bbox}"}).TileURL(z, x, y), "%f,%f,%f,%f", &minx, &miny, &maxx, &maxy); err != nil {
		t.Fatal(err)
	}
	lat, lon := Unproject(float64(x*256), float64(y*256), z, 256)
	wantX := lon * math.Pi / 180 * 6378137
	wantY := math.Log(math.Tan(math.Pi/4+lat*math.Pi/360)) * 6378137
	if math.Abs(minx-wantX) > 1e-3 || math.Abs(maxy-wantY) > 1e-3 || math.Abs((maxx-minx)-(maxy-miny)) > 1e-5 || maxx <= minx {
		t.Errorf("box %v %v %v %v, want the northwest corner at %v, %v", minx, miny, maxx, maxy, wantX, wantY)
	}
}
