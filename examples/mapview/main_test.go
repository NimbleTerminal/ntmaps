package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"nimbleterminal.dev/ntmaps/tile"
)

func TestOpenTileSourceWMTSAndOGCTilesSnapshot(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/wmts.xml":
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprintf(w, `<Capabilities xmlns="http://www.opengis.net/wmts/1.0" xmlns:ows="http://www.opengis.net/ows/1.1" version="1.0.0">
			  <ows:ServiceProvider><ows:ProviderName>Test WMTS</ows:ProviderName></ows:ServiceProvider>
			  <Contents>
			    <Layer>
			      <ows:Identifier>ortho</ows:Identifier>
			      <Style isDefault="true"><ows:Identifier>default</ows:Identifier></Style>
			      <Format>image/png</Format>
			      <TileMatrixSetLink><TileMatrixSet>GoogleMapsCompatible</TileMatrixSet></TileMatrixSetLink>
			      <ResourceURL format="image/png" resourceType="tile" template="%s/tiles/{TileMatrix}/{TileRow}/{TileCol}.png"/>
			    </Layer>
			    <TileMatrixSet>
			      <ows:Identifier>GoogleMapsCompatible</ows:Identifier>
			      <ows:SupportedCRS>urn:ogc:def:crs:EPSG::3857</ows:SupportedCRS>
			      <TileMatrix><ows:Identifier>2</ows:Identifier><TileWidth>256</TileWidth><TileHeight>256</TileHeight><MatrixWidth>4</MatrixWidth><MatrixHeight>4</MatrixHeight></TileMatrix>
			    </TileMatrixSet>
			  </Contents>
			</Capabilities>`, srv.URL)
		case "/ogc.json":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"title":"Test OGC","attribution":"OGC Credit","dataType":"map","crs":"http://www.opengis.net/def/crs/EPSG/0/3857","links":[{"rel":"item","href":"%s/tiles/{tileMatrix}/{tileRow}/{tileCol}.png","type":"image/png","templated":true}]}`, srv.URL)
		default:
			img := image.NewRGBA(image.Rect(0, 0, 256, 256))
			for y := range 256 {
				for x := range 256 {
					img.SetRGBA(x, y, color.RGBA{R: 32, G: 120, B: 180, A: 255})
				}
			}
			_ = png.Encode(w, img)
		}
	}))
	defer srv.Close()

	if _, _, err := openTileSource("a.pmtiles", srv.URL+"/wmts.xml", "", ""); err == nil {
		t.Fatal("expected mutual-exclusion error when two sources are passed")
	}

	for _, tc := range []struct {
		name string
		wmts string
		ogc  string
	}{
		{"wmts-capabilities", srv.URL + "/wmts.xml", ""},
		{"ogc-tileset", "", srv.URL + "/ogc.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, cleanup, err := openTileSource("", tc.wmts, "", tc.ogc)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			out := filepath.Join(t.TempDir(), tc.name+".png")
			if err := writeSnapshot(out, src, 41.0465, -73.5418, 2, 128, 96, nil); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(out)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			img, err := png.Decode(f)
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds().Dx() != 128 || img.Bounds().Dy() != 96 {
				t.Fatalf("unexpected snapshot bounds %v", img.Bounds())
			}
		})
	}
}

func TestOpenTileSourceDistinctTemplatesDoNotCollideInSharedLoader(t *testing.T) {
	makeSrv := func(red uint8, hits *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			img := image.NewRGBA(image.Rect(0, 0, 256, 256))
			img.SetRGBA(0, 0, color.RGBA{R: red, G: 40, B: 80, A: 255})
			_ = png.Encode(w, img)
		}))
	}
	var hitsA, hitsB atomic.Int32
	srvA := makeSrv(180, &hitsA)
	defer srvA.Close()
	srvB := makeSrv(45, &hitsB)
	defer srvB.Close()

	loader := tile.NewLoader(tile.Options{Dir: t.TempDir()})
	id := tile.ID{Z: 2, X: 1, Y: 1}

	wmts1, clean1, err := openTileSource("", srvA.URL+"/wmts/{TileMatrix}/{TileRow}/{TileCol}.png", "ortho", "")
	if err != nil {
		t.Fatal(err)
	}
	defer clean1()
	wmts2, clean2, err := openTileSource("", srvB.URL+"/wmts/{TileMatrix}/{TileRow}/{TileCol}.png", "ortho", "")
	if err != nil {
		t.Fatal(err)
	}
	defer clean2()

	if _, err := loader.Fetch(context.Background(), wmts1, id); err != nil {
		t.Fatal(err)
	}
	img2, err := loader.Fetch(context.Background(), wmts2, id)
	if err != nil {
		t.Fatal(err)
	}
	r2, _, _, _ := img2.At(0, 0).RGBA()
	if hitsA.Load() != 1 || hitsB.Load() != 1 || r2>>8 != 45 {
		t.Fatalf("mapview WMTS templates collided in cache: hitsA=%d hitsB=%d r2=%d", hitsA.Load(), hitsB.Load(), r2>>8)
	}

	ogc1, clean3, err := openTileSource("", "", "", srvA.URL+"/ogc/{tileMatrix}/{tileRow}/{tileCol}.png")
	if err != nil {
		t.Fatal(err)
	}
	defer clean3()
	ogc2, clean4, err := openTileSource("", "", "", srvB.URL+"/ogc/{tileMatrix}/{tileRow}/{tileCol}.png")
	if err != nil {
		t.Fatal(err)
	}
	defer clean4()

	if _, err := loader.Fetch(context.Background(), ogc1, id); err != nil {
		t.Fatal(err)
	}
	ogcImg2, err := loader.Fetch(context.Background(), ogc2, id)
	if err != nil {
		t.Fatal(err)
	}
	or2, _, _, _ := ogcImg2.At(0, 0).RGBA()
	if hitsA.Load() != 2 || hitsB.Load() != 2 || or2>>8 != 45 {
		t.Fatalf("mapview OGC templates collided in cache: hitsA=%d hitsB=%d r2=%d", hitsA.Load(), hitsB.Load(), or2>>8)
	}
}
