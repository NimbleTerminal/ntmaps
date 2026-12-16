package tile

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
	"strings"
	"sync/atomic"
	"testing"
)

func pngBytes(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	img.Set(0, 0, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestWMTSTemplateAndKVPURLs(t *testing.T) {
	rest := WMTS{
		Name:       "stamford-ortho",
		URL:        "https://geo.example/wmts/{Layer}/{Style}/{Time}/{TileMatrixSet}/{TileMatrix}/{TileRow}/{TileCol}.webp",
		Layer:      "cteco_2023",
		Dimensions: map[string]string{"Time": "2023-04"},
		MatrixIDs:  map[int]string{14: "EPSG:3857:14"},
		MaxZoom:    20,
	}
	if !rest.Valid() || !Fetchable(rest) || !Fetchable(&rest) {
		t.Fatal("RESTful WMTS should be valid and fetchable")
	}
	got := rest.TileURL(14, 4845, 6155)
	want := "https://geo.example/wmts/cteco_2023/default/2023-04/GoogleMapsCompatible/EPSG:3857:14/6155/4845.webp"
	if got != want {
		t.Fatalf("REST TileURL = %q, want %q", got, want)
	}

	kvp := WMTS{
		Name:       "stamford-kvp",
		URL:        "https://geo.example/wmts?service=wmts",
		Layer:      "cteco_2023",
		Format:     "image/jpeg",
		Dimensions: map[string]string{"TIME": "2023"},
	}
	if !kvp.Valid() {
		t.Fatal("KVP WMTS with Layer should be valid")
	}
	kvpURL := kvp.TileURL(12, 1211, 1538)
	for _, part := range []string{
		"SERVICE=WMTS", "REQUEST=GetTile", "VERSION=1.0.0",
		"LAYER=cteco_2023", "STYLE=default", "FORMAT=image%2Fjpeg",
		"TILEMATRIXSET=GoogleMapsCompatible", "TILEMATRIX=12",
		"TILEROW=1538", "TILECOL=1211", "TIME=2023",
	} {
		if !strings.Contains(kvpURL, part) {
			t.Fatalf("KVP TileURL %q missing %s", kvpURL, part)
		}
	}

	var empty WMTS
	var nilWMTS *WMTS
	if empty.Valid() || Fetchable(empty) || Fetchable(nilWMTS) || (WMTS{URL: "https://geo.example/wmts"}).Valid() {
		t.Fatal("incomplete WMTS should not be valid or fetchable")
	}
}

const sampleWMTSCapabilities = `<?xml version="1.0" encoding="UTF-8"?>
<Capabilities xmlns="http://www.opengis.net/wmts/1.0"
              xmlns:ows="http://www.opengis.net/ows/1.1"
              xmlns:xlink="http://www.w3.org/1999/xlink"
              version="1.0.0">
  <ows:ServiceIdentification>
    <ows:Title>Stamford Geo Service</ows:Title>
    <ows:AccessConstraints>CT ECO 2023 Orthoimagery (Public Domain)&#x9b;31m
</ows:AccessConstraints>
  </ows:ServiceIdentification>
  <ows:ServiceProvider>
    <ows:ProviderName>NTGeo</ows:ProviderName>
  </ows:ServiceProvider>
  <ows:OperationsMetadata>
    <ows:Operation name="GetTile">
      <ows:DCP>
        <ows:HTTP>
          <ows:Get xlink:href="/v1/geo/wmts/kvp"/>
        </ows:HTTP>
      </ows:DCP>
    </ows:Operation>
  </ows:OperationsMetadata>
  <Contents>
    <Layer>
      <ows:Title>CT 2023 Ortho</ows:Title>
      <ows:Identifier>stamford_ortho</ows:Identifier>
      <Style isDefault="true"><ows:Identifier>default</ows:Identifier></Style>
      <Format>image/tiff</Format>
      <Format>image/webp</Format>
      <Format>image/png</Format>
      <Dimension>
        <ows:Identifier>Time</ows:Identifier>
        <Default>2023</Default>
        <Value>2023</Value>
      </Dimension>
      <TileMatrixSetLink>
        <TileMatrixSet>GoogleMapsCompatible</TileMatrixSet>
        <TileMatrixSetLimits>
          <TileMatrixLimits>
            <TileMatrix>14</TileMatrix>
            <MinTileRow>6150</MinTileRow>
            <MaxTileRow>6160</MaxTileRow>
            <MinTileCol>4840</MinTileCol>
            <MaxTileCol>4850</MaxTileCol>
          </TileMatrixLimits>
        </TileMatrixSetLimits>
      </TileMatrixSetLink>
      <ResourceURL format="image/png" resourceType="tile"
        template="/v1/geo/wmts/tiles/{Style}/{Time}/{TileMatrixSet}/{TileMatrix}/{TileRow}/{TileCol}.png"/>
    </Layer>
    <Layer>
      <ows:Identifier>kvp_only</ows:Identifier>
      <Style><ows:Identifier>gray</ows:Identifier></Style>
      <Format>image/jpeg</Format>
      <TileMatrixSetLink><TileMatrixSet>EPSG:3857</TileMatrixSet></TileMatrixSetLink>
    </Layer>
    <Layer>
      <ows:Identifier>wgs84_only</ows:Identifier>
      <Format>image/png</Format>
      <TileMatrixSetLink><TileMatrixSet>CRS84</TileMatrixSet></TileMatrixSetLink>
    </Layer>
    <TileMatrixSet>
      <ows:Identifier>GoogleMapsCompatible</ows:Identifier>
      <ows:SupportedCRS>urn:ogc:def:crs:EPSG::3857</ows:SupportedCRS>
      <ows:WellKnownScaleSet>urn:ogc:def:wkss:OGC:1.0:GoogleMapsCompatible</ows:WellKnownScaleSet>
      <TileMatrix>
        <ows:Identifier>14</ows:Identifier>
        <TileWidth>256</TileWidth><TileHeight>256</TileHeight>
        <MatrixWidth>16384</MatrixWidth><MatrixHeight>16384</MatrixHeight>
      </TileMatrix>
    </TileMatrixSet>
    <TileMatrixSet>
      <ows:Identifier>EPSG:3857</ows:Identifier>
      <ows:SupportedCRS>http://www.opengis.net/def/crs/EPSG/0/3857</ows:SupportedCRS>
      <TileMatrix>
        <ows:Identifier>EPSG:3857:2</ows:Identifier>
        <TileWidth>512</TileWidth><TileHeight>512</TileHeight>
        <MatrixWidth>4</MatrixWidth><MatrixHeight>4</MatrixHeight>
      </TileMatrix>
    </TileMatrixSet>
    <TileMatrixSet>
      <ows:Identifier>CRS84</ows:Identifier>
      <ows:SupportedCRS>urn:ogc:def:crs:OGC:1.3:CRS84</ows:SupportedCRS>
      <TileMatrix>
        <ows:Identifier>0</ows:Identifier>
        <TileWidth>256</TileWidth><TileHeight>256</TileHeight>
        <MatrixWidth>2</MatrixWidth><MatrixHeight>1</MatrixHeight>
      </TileMatrix>
    </TileMatrixSet>
  </Contents>
</Capabilities>`

func TestOpenWMTSLimitsCachingAndFirstOfFallback(t *testing.T) {
	tileBytes := pngBytes(t, color.RGBA{10, 20, 30, 255})
	fallbackBytes := pngBytes(t, color.RGBA{200, 210, 220, 255})
	var wmtsTileHits atomic.Int32

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ntcloud-secret" {
			t.Errorf("missing or wrong Authorization header on %s: %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/geo/wmts/1.0.0/WMTSCapabilities.xml":
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, sampleWMTSCapabilities)
		case "/v1/geo/wmts/tiles/default/2023/GoogleMapsCompatible/14/6155/4845.png":
			wmtsTileHits.Add(1)
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Cache-Control", "max-age=0")
			_, _ = w.Write(tileBytes)
		case "/v1/geo/wmts/tiles/default/2023/GoogleMapsCompatible/14/6156/4845.png":
			wmtsTileHits.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `<ExceptionReport><Exception exceptionCode="TileOutOfRange"/></ExceptionReport>`)
		default:
			t.Errorf("unexpected WMTS path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(fallbackBytes)
	}))
	defer fallbackSrv.Close()

	ctx := context.Background()
	wmtsSrc, err := OpenWMTS(ctx, srv.URL+"/v1/geo/wmts/1.0.0/WMTSCapabilities.xml", WMTSOptions{
		Token:  "ntcloud-secret",
		Client: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(wmtsSrc.Info().Attribution, '\u009b') || strings.Contains(wmtsSrc.Info().Attribution, "\n") || !strings.Contains(wmtsSrc.Info().Attribution, "NTGeo") {
		t.Fatalf("attribution not sanitized: %q", wmtsSrc.Info().Attribution)
	}
	if wmtsSrc.Info().Size() != 256 || wmtsSrc.Info().Max() != 14 || wmtsSrc.MinZoom != 14 {
		t.Fatalf("unexpected info/zooms: %+v min=%d", wmtsSrc.Info(), wmtsSrc.MinZoom)
	}

	// Out-of-limits tile (Manhattan, col 4824) must return ErrNotFound locally with 0 WMTS requests,
	// letting FirstOf serve the fallback basemap immediately.
	combined := FirstOf(wmtsSrc, Provider{Name: "fallback", URL: fallbackSrv.URL + "/{z}/{x}/{y}.png", Client: fallbackSrv.Client()})
	loader := NewLoader(Options{Dir: t.TempDir(), DefaultTTL: -1})
	img, err := loader.Fetch(ctx, combined, ID{Z: 14, X: 4824, Y: 6160})
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ := img.At(0, 0).RGBA()
	if r>>8 != 200 || wmtsTileHits.Load() != 0 {
		t.Fatalf("expected local limit miss to use fallback with 0 WMTS hits, got r=%d hits=%d", r>>8, wmtsTileHits.Load())
	}

	// In-limits Stamford tile hits WMTS once, then revalidates via ETag (304 NotModified).
	img, err = loader.Fetch(ctx, wmtsSrc, ID{Z: 14, X: 4845, Y: 6155})
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ = img.At(0, 0).RGBA()
	if r>>8 != 10 || wmtsTileHits.Load() != 1 {
		t.Fatalf("expected Stamford ortho pixel r=10 hits=1, got r=%d hits=%d", r>>8, wmtsTileHits.Load())
	}
	if _, err := loader.Fetch(ctx, wmtsSrc, ID{Z: 14, X: 4845, Y: 6155}); err != nil || wmtsTileHits.Load() != 2 {
		t.Fatalf("expected conditional 304 revalidation, err=%v hits=%d", err, wmtsTileHits.Load())
	}

	// Server-returned WMTS TileOutOfRange maps to ErrNotFound.
	if _, err := wmtsSrc.Tile(ctx, ID{Z: 14, X: 4845, Y: 6156}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for TileOutOfRange, got %v", err)
	}
}

func TestWMTSCapabilitiesKVPSelectionAndValidation(t *testing.T) {
	caps, err := ParseWMTSCapabilities(strings.NewReader(sampleWMTSCapabilities))
	if err != nil {
		t.Fatal(err)
	}
	kvp, err := caps.NewSource(WMTSOptions{
		Layer:   "kvp_only",
		BaseURL: "https://geo.example/v1/geo/wmts/capabilities.xml",
	})
	if err != nil {
		t.Fatal(err)
	}
	if kvp.Info().Size() != 512 || kvp.MaxZoom != 2 {
		t.Fatalf("unexpected KVP matrix setup: size=%d max=%d", kvp.Info().Size(), kvp.MaxZoom)
	}
	u := kvp.TileURL(2, 1, 3)
	if !strings.Contains(u, "TILEMATRIX=EPSG%3A3857%3A2") || !strings.Contains(u, "STYLE=gray") {
		t.Fatalf("unexpected KVP URL: %s", u)
	}

	if _, err := caps.NewSource(WMTSOptions{Layer: "wgs84_only", BaseURL: "https://geo.example/"}); !errors.Is(err, ErrUnsupportedCRS) {
		t.Fatalf("expected ErrUnsupportedCRS for CRS84 layer, got %v", err)
	}
	if _, err := caps.NewSource(WMTSOptions{Layer: "stamford_ortho", Format: "image/tiff", BaseURL: "https://geo.example/"}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected ErrUnsupportedFormat for GeoTIFF, got %v", err)
	}

	// Token must refuse HTTP and cross-origin ResourceURL templates.
	crossOriginXML := strings.ReplaceAll(sampleWMTSCapabilities,
		`/v1/geo/wmts/tiles/`, `https://evil.example/tiles/`)
	crossCaps, err := ParseWMTSCapabilities(strings.NewReader(crossOriginXML))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crossCaps.NewSource(WMTSOptions{
		BaseURL: "https://geo.example/wmts.xml",
		Token:   "secret",
	}); err == nil {
		t.Fatal("accepted cross-origin ResourceURL with bearer token")
	}
	if _, err := caps.NewSource(WMTSOptions{
		BaseURL: "http://geo.example/wmts.xml",
		Token:   "secret",
	}); err == nil {
		t.Fatal("accepted plain HTTP with bearer token")
	}

	// ArcGIS ImageServer WMTS lists custom EPSG:3857 "default028mm" before
	// "GoogleMapsCompatible", advertises ONLY "image/jpgpng", and gives
	// WGS84BoundingBox without TileMatrixSetLimits.
	arcgisXML := `<Capabilities xmlns:ows="http://www.opengis.net/ows/1.1">
	  <Contents>
	    <Layer>
	      <Identifier>Ortho_2023_tiled</Identifier>
	      <ows:WGS84BoundingBox crs="urn:ogc:def:crs:OGC:2:84">
	        <ows:LowerCorner>-73.738863 40.973763</ows:LowerCorner>
	        <ows:UpperCorner>-71.778356 42.059769</ows:UpperCorner>
	      </ows:WGS84BoundingBox>
	      <Format>image/jpgpng</Format>
	      <TileMatrixSetLink><TileMatrixSet>default028mm</TileMatrixSet></TileMatrixSetLink>
	      <TileMatrixSetLink><TileMatrixSet>GoogleMapsCompatible</TileMatrixSet></TileMatrixSetLink>
	      <ResourceURL format="image/jpgpng" resourceType="tile" template="https://cteco.example/WMTS/tile/1.0.0/Ortho_2023_tiled/{Style}/{TileMatrixSet}/{TileMatrix}/{TileRow}/{TileCol}"/>
	    </Layer>
	    <TileMatrixSet>
	      <Identifier>default028mm</Identifier>
	      <SupportedCRS>urn:ogc:def:crs:EPSG::3857</SupportedCRS>
	      <TileMatrix><Identifier>0</Identifier><TileWidth>256</TileWidth><TileHeight>256</TileHeight><MatrixWidth>3</MatrixWidth><MatrixHeight>3</MatrixHeight></TileMatrix>
	    </TileMatrixSet>
	    <TileMatrixSet>
	      <Identifier>GoogleMapsCompatible</Identifier>
	      <SupportedCRS>urn:ogc:def:crs:EPSG::3857</SupportedCRS>
	      <WellKnownScaleSet>urn:ogc:def:wkss:OGC:1.0:GoogleMapsCompatible</WellKnownScaleSet>
	      <TileMatrix><Identifier>14</Identifier><TileWidth>256</TileWidth><TileHeight>256</TileHeight><MatrixWidth>16384</MatrixWidth><MatrixHeight>16384</MatrixHeight></TileMatrix>
	    </TileMatrixSet>
	  </Contents>
	</Capabilities>`
	arcCaps, err := ParseWMTSCapabilities(strings.NewReader(arcgisXML))
	if err != nil {
		t.Fatal(err)
	}
	arcSrc, err := arcCaps.NewSource(WMTSOptions{})
	if err != nil || arcSrc.TileMatrixSet != "GoogleMapsCompatible" || arcSrc.Format != "image/jpgpng" {
		t.Fatalf("expected GoogleMapsCompatible + image/jpgpng, got %+v err=%v", arcSrc, err)
	}
	if !arcSrc.inRange(ID{Z: 14, X: 4845, Y: 6139}) || arcSrc.inRange(ID{Z: 14, X: 4824, Y: 6160}) {
		t.Fatalf("expected WGS84BoundingBox limits to include Stamford and exclude Manhattan: %+v", arcSrc.Limits)
	}
}

func TestOGCTilesDiscoveryAndFetching(t *testing.T) {
	tileBytes := pngBytes(t, color.RGBA{40, 80, 120, 255})
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ogc-token" {
			t.Errorf("missing token on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/v1/geo/collections/stamford/map/tiles":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{
				"tilesets": [
					{"dataType": "vector", "tileMatrixSetId": "WebMercatorQuad", "links": [{"rel": "self", "href": "/unused"}]},
					{"dataType": "map", "tileMatrixSetURI": "http://www.opengis.net/def/tilematrixset/OGC/1.0/WebMercatorQuad",
					 "links": [{"rel": "http://www.opengis.net/def/rel/ogc/1.0/tileset", "type": "application/json", "href": "/v1/geo/collections/stamford/map/tiles/WebMercatorQuad"}]}
				]
			}`)
		case "/v1/geo/collections/stamford/map/tiles/WebMercatorQuad":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{
				"title": "Stamford Ortho",
				"attribution": "CT ECO 2023",
				"dataType": "map",
				"crs": {"uri": "http://www.opengis.net/def/crs/EPSG/0/3857"},
				"tileMatrixSetLimits": [
					{"tileMatrix": "15", "minTileRow": 12300, "maxTileRow": 12320, "minTileCol": 9680, "maxTileCol": 9700}
				],
				"links": [
					{"rel": "self", "href": "%s/v1/geo/collections/stamford/map/tiles/WebMercatorQuad", "type": "application/json"},
					{"rel": "item", "href": "/v1/geo/collections/stamford/map/tiles/WebMercatorQuad/{tileMatrix}/{tileRow}/{tileCol}.png", "type": "image/png", "templated": true}
				]
			}`, srv.URL)
		case "/v1/geo/collections/stamford/map/tiles/WebMercatorQuad/15/12310/9690.png":
			_, _ = w.Write(tileBytes)
		default:
			t.Errorf("unexpected OGC path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	src, err := OpenOGCTiles(ctx, srv.URL+"/v1/geo/collections/stamford/map/tiles", OGCTilesOptions{
		Token:  "ogc-token",
		Client: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !Fetchable(src) || !Fetchable(&src) || Fetchable(OGCTiles{}) {
		t.Fatal("Fetchable mismatch for OGCTiles")
	}
	if src.MinZoom != 15 || src.MaxZoom != 15 || src.Info().Attribution != "CT ECO 2023" {
		t.Fatalf("unexpected OGCTiles metadata: %+v", src)
	}
	if _, err := src.Tile(ctx, ID{Z: 15, X: 100, Y: 100}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected out-of-limits tile to return ErrNotFound, got %v", err)
	}
	img, err := src.Tile(ctx, ID{Z: 15, X: 9690, Y: 12310})
	if err != nil {
		t.Fatal(err)
	}
	r, _, _, _ := img.At(0, 0).RGBA()
	if r>>8 != 40 {
		t.Fatalf("unexpected pixel r=%d", r>>8)
	}

	// Reject vector tileset directly.
	_, err = ParseOGCTileSet(strings.NewReader(`{
		"dataType":"vector",
		"crs":"http://www.opengis.net/def/crs/EPSG/0/3857",
		"links":[{"rel":"item","href":"https://geo.example/{tileMatrix}/{tileRow}/{tileCol}.pbf","type":"image/png","templated":true}]
	}`), OGCTilesOptions{})
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("expected vector tileset rejection, got %v", err)
	}

	// Collection with top-level links (such as rel="self") must still inspect inline tilesets entries.
	colSrc, err := ParseOGCTileSet(strings.NewReader(`{
		"links": [
			{"rel": "self", "href": "https://geo.example/collections/ortho/tiles", "type": "application/json"}
		],
		"tilesets": [
			{
				"title": "Inline Ortho",
				"dataType": "map",
				"crs": "http://www.opengis.net/def/crs/EPSG/0/3857",
				"links": [
					{"rel": "item", "href": "https://geo.example/tiles/{tileMatrix}/{tileRow}/{tileCol}.png", "type": "image/png", "templated": true}
				]
			}
		]
	}`), OGCTilesOptions{})
	if err != nil || !colSrc.Valid() {
		t.Fatalf("ParseOGCTileSet skipped tilesets when collection had top-level links: src=%+v err=%v", colSrc, err)
	}
}

func TestWMTSAndOGCTilesCacheIdentityDistinguishesEndpointsAndParameters(t *testing.T) {
	redBytes := pngBytes(t, color.RGBA{R: 210, G: 20, B: 20, A: 255})
	greenBytes := pngBytes(t, color.RGBA{R: 20, G: 220, B: 20, A: 255})
	var hitsA, hitsB atomic.Int32

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		_, _ = w.Write(redBytes)
	}))
	defer srvA.Close()

	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		_, _ = w.Write(greenBytes)
	}))
	defer srvB.Close()

	ctx := context.Background()
	loader := NewLoader(Options{Dir: t.TempDir(), MemoryCap: 64})
	id := ID{Z: 2, X: 1, Y: 1}

	wmtsA := WMTS{URL: srvA.URL + "/wmts/{Style}/{Time}/{TileMatrix}/{TileRow}/{TileCol}.png", Layer: "ortho", Style: "default", Dimensions: map[string]string{"Time": "2023"}}
	wmtsB := WMTS{URL: srvB.URL + "/wmts/{Style}/{Time}/{TileMatrix}/{TileRow}/{TileCol}.png", Layer: "ortho", Style: "default", Dimensions: map[string]string{"Time": "2023"}}

	imgA, err := loader.Fetch(ctx, wmtsA, id)
	if err != nil {
		t.Fatal(err)
	}
	imgB, err := loader.Fetch(ctx, wmtsB, id)
	if err != nil {
		t.Fatal(err)
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("distinct WMTS endpoints shared cache: hitsA=%d hitsB=%d", hitsA.Load(), hitsB.Load())
	}
	rA, _, _, _ := imgA.At(0, 0).RGBA()
	_, gB, _, _ := imgB.At(0, 0).RGBA()
	if rA>>8 != 210 || gB>>8 != 220 {
		t.Fatalf("unexpected cached pixels: rA=%d gB=%d", rA>>8, gB>>8)
	}

	// Changing Layer, Style, or Dimensions on the same endpoint must also produce distinct cache keys.
	wmtsLayer2 := wmtsA
	wmtsLayer2.Layer = "hillshade"
	wmtsStyle2 := wmtsA
	wmtsStyle2.Style = "night"
	wmtsDim2 := wmtsA
	wmtsDim2.Dimensions = map[string]string{"Time": "2024"}
	for _, variant := range []WMTS{wmtsLayer2, wmtsStyle2, wmtsDim2} {
		if variant.Info().Name == wmtsA.Info().Name {
			t.Fatalf("variant %+v collided with base cache key %q", variant, wmtsA.Info().Name)
		}
		if _, err := loader.Fetch(ctx, variant, id); err != nil {
			t.Fatal(err)
		}
	}
	if hitsA.Load() != 4 {
		t.Fatalf("expected 4 distinct fetches on srvA across layer/style/dim variants, got %d", hitsA.Load())
	}

	// Distinct OGC API - Tiles endpoints must also have distinct cache keys.
	ogcA := OGCTiles{URL: srvA.URL + "/ogc/{tileMatrix}/{tileRow}/{tileCol}.png"}
	ogcB := OGCTiles{URL: srvB.URL + "/ogc/{tileMatrix}/{tileRow}/{tileCol}.png"}
	if _, err := loader.Fetch(ctx, ogcA, id); err != nil {
		t.Fatal(err)
	}
	ogcImgB, err := loader.Fetch(ctx, ogcB, id)
	if err != nil {
		t.Fatal(err)
	}
	_, ogcGB, _, _ := ogcImgB.At(0, 0).RGBA()
	if hitsA.Load() != 5 || hitsB.Load() != 2 || ogcGB>>8 != 220 {
		t.Fatalf("distinct OGC endpoints shared cache: hitsA=%d hitsB=%d gB=%d", hitsA.Load(), hitsB.Load(), ogcGB>>8)
	}
}

// A dimension is one dimension however its name is capitalized: a caller's
// "time" replaces the layer's default "Time", and every address a source
// builds is the same one.
func TestWMTSDimensionNamesIgnoreCase(t *testing.T) {
	caps, err := ParseWMTSCapabilities(strings.NewReader(sampleWMTSCapabilities))
	if err != nil {
		t.Fatal(err)
	}
	src, err := caps.NewSource(WMTSOptions{Layer: "stamford_ortho", BaseURL: "https://geo.example/", Dimensions: map[string]string{"time": "2024-06"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Dimensions) != 1 || src.Dimensions["Time"] != "2024-06" {
		t.Fatalf("dimensions %v, want the layer's Time with the caller's value", src.Dimensions)
	}
	for range 200 {
		if u := src.TileURL(14, 4845, 6155); !strings.Contains(u, "/2024-06/") || strings.Contains(u, "/2023/") {
			t.Fatalf("address %s, want the caller's time", u)
		}
	}

	// A source built by hand with both spellings keeps the one that sorts
	// later, in a template and in a query.
	both := map[string]string{"Time": "2020", "time": "2024"}
	rest := WMTS{URL: "https://geo.example/{Time}/{TileMatrix}/{TileRow}/{TileCol}.png", Layer: "l", Dimensions: both}
	kvp := WMTS{URL: "https://geo.example/wmts", Layer: "l", Dimensions: both}
	for range 200 {
		if u := rest.TileURL(3, 1, 2); u != "https://geo.example/2024/3/2/1.png" {
			t.Fatalf("template address %s", u)
		}
		if u := kvp.TileURL(3, 1, 2); !strings.Contains(u, "time=2024") || strings.Contains(u, "2020") {
			t.Fatalf("query address %s", u)
		}
	}
}

// A placeholder in a URL's fragment is never sent, so a template with its
// tile there is none: the link is passed over for one that works.
func TestTemplateInFragmentRejected(t *testing.T) {
	o := OGCTilesOptions{BaseURL: "https://geo.example/v1"}
	const bad = `{"rel":"item","type":"image/png","href":"/t/{tileMatrix}/{tileRow}#{tileCol}"}`
	if src, err := ParseOGCTileSet(strings.NewReader(`{"links":[`+bad+`]}`), o); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("OGC tiles: %q, err %v; want ErrUnsupportedFormat", src.URL, err)
	}
	src, err := ParseOGCTileSet(strings.NewReader(`{"links":[`+bad+`,{"rel":"item","type":"image/png","href":"/t/{tileMatrix}/{tileRow}/{tileCol}#x"}]}`), o)
	if err != nil || src.TileURL(3, 1, 2) != "https://geo.example/t/3/2/1#x" {
		t.Errorf("OGC tiles: %q, err %v; want the second link", src.URL, err)
	}
	if (OGCTiles{URL: "https://geo.example/#{tileMatrix}/{tileRow}/{tileCol}"}).Valid() {
		t.Error("OGCTiles with its tile in the fragment is valid")
	}
	if (WMTS{URL: "https://geo.example/#{TileMatrix}/{TileRow}/{TileCol}"}).Valid() {
		t.Error("WMTS with its tile in the fragment is valid")
	}
}
