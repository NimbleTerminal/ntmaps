package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/examples/internal/cityview"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

func TestBundledLoad(t *testing.T) {
	d, err := load("", false, false, false, city.Bounds{}, false, city.Client{})
	if err != nil || len(d.Buildings) == 0 {
		t.Fatalf("bundled Flatiron load: %v", err)
	}
	s, err := load("", false, true, false, city.Bounds{}, false, city.Client{})
	if err != nil || len(s.Buildings) == 0 {
		t.Fatalf("bundled Stamford load: %v", err)
	}
	h, err := load("", false, false, true, city.Bounds{}, false, city.Client{})
	if err != nil || len(h.Buildings) < 300 {
		t.Fatalf("bundled Heidelberg load: buildings=%d err=%v", len(h.Buildings), err)
	}
}

func TestOpenGroundSourceSelectionAndValidation(t *testing.T) {
	src, label, cleanup, err := openGroundSource("", "", "", "", "")
	if err != nil || src != nil || label != "" {
		t.Fatalf("default ground must stay offline/nil, got src=%v label=%q err=%v", src, label, err)
	}
	cleanup()

	t.Setenv("CARTO_API_KEY", "")
	for _, style := range []string{"light", "dark"} {
		_, _, cleanup, err := openGroundSource(style, "", "", "", "")
		cleanup()
		if !errors.Is(err, tile.ErrKeyRequired) || !strings.Contains(err.Error(), "CARTO_API_KEY") {
			t.Fatalf("-ground %s without a key: %v, want ErrKeyRequired naming CARTO_API_KEY", style, err)
		}
	}
	t.Setenv("CARTO_API_KEY", "k")
	for _, style := range []string{"osm", "light", "dark", "topo", "satellite", "usgs"} {
		src, label, cleanup, err := openGroundSource(style, "", "", "", "")
		if err != nil || src == nil || label == "" {
			t.Fatalf("style %q failed: src=%v label=%q err=%v", style, src, label, err)
		}
		cleanup()
	}

	if _, _, _, err := openGroundSource("satellite", "", "https://geo.example/wmts/{TileMatrix}/{TileRow}/{TileCol}", "", ""); err == nil {
		t.Fatal("accepted conflicting -ground and -wmts flags")
	}
	if _, _, _, err := openGroundSource("unknown", "", "", "", ""); err == nil {
		t.Fatal("accepted unknown -ground style")
	}
}

func TestOpenDEMSourceModesAndEncodings(t *testing.T) {
	src, _, cleanup, err := cityview.OpenDEMSource("", "", "")
	if err != nil || src != nil {
		t.Fatalf("empty DEM spec must stay nil/offline, got src=%v err=%v", src, err)
	}
	cleanup()

	for _, mode := range []string{"terrarium", "ntcloud", "auto"} {
		src, enc, cleanup, err := cityview.OpenDEMSource(mode, "", "")
		if err != nil || src == nil || enc != tile.DEMTerrarium {
			t.Fatalf("mode %q failed: src=%v enc=%v err=%v", mode, src, enc, err)
		}
		cleanup()
	}

	src, enc, cleanup, err := cityview.OpenDEMSource("https://api.example/v4/mapbox.terrain-rgb/{z}/{x}/{y}.png", "", "")
	if err != nil || src == nil || enc != tile.DEMMapbox {
		t.Fatalf("auto mapbox encoding failed: src=%v enc=%v err=%v", src, enc, err)
	}
	cleanup()

	if _, _, _, err := cityview.OpenDEMSource("terrarium", "bad-enc", ""); err == nil {
		t.Fatal("accepted invalid DEM encoding")
	}
}

func TestBundledStamfordGLBAnd3DTilesBake(t *testing.T) {
	d, err := load("", false, true, false, city.Bounds{}, false, city.Client{})
	if err != nil {
		t.Fatal(err)
	}
	scene, err := city.Build(d, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	glb, err := cityview.EncodeGLB(d, scene)
	if err != nil || len(glb) < 1024 {
		t.Fatalf("EncodeGLB Stamford: len=%d err=%v", len(glb), err)
	}
	dir := t.TempDir()
	if err := cityview.Write3DTiles(dir, d, scene, cityview.TilesetOptions{}); err != nil {
		t.Fatalf("Write3DTiles Stamford: %v", err)
	}
}

func TestLoadVectorPMTilesAutoCentersAndBuildsScene(t *testing.T) {
	// Regional Stamford tile (far from cityview3d's default Manhattan 40.7415, -73.989).
	tid := tile.ID{Z: 15, X: 9690, Y: 12302}
	mvtBytes, err := pmtiles.EncodeMVT(pmtiles.MVTTile{
		Layers: []pmtiles.MVTLayer{
			{
				Name:   "buildings",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{{
					ID:   42,
					Type: pmtiles.MVTGeomPolygon,
					Tags: map[string]pmtiles.MVTValue{
						"pmap:kind":  pmtiles.MVTStringVal("building"),
						"height":     pmtiles.MVTDoubleVal(28),
						"roof_shape": pmtiles.MVTStringVal("pyramidal"),
					},
					Polygons: []pmtiles.MVTPolygonFeature{{
						Outer: []pmtiles.MVTPoint{{X: 1800, Y: 1800}, {X: 2300, Y: 1800}, {X: 2300, Y: 2300}, {X: 1800, Y: 2300}, {X: 1800, Y: 1800}},
					}},
				}},
			},
			{
				Name:   "roads",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{{
					ID:   43,
					Type: pmtiles.MVTGeomLineString,
					Tags: map[string]pmtiles.MVTValue{
						"pmap:kind": pmtiles.MVTStringVal("minor_road"),
					},
					Lines: [][]pmtiles.MVTPoint{{{X: 1500, Y: 2400}, {X: 2600, Y: 2400}}},
				}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(t.TempDir(), "neighborhood-mvt.pmtiles")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	err = pmtiles.Write(f, map[tile.ID][]byte{tid: mvtBytes}, pmtiles.WriteOptions{
		Name:            "MVT Test Neighborhood",
		Attribution:     "© OpenStreetMap contributors",
		TileType:        pmtiles.TypeMVT,
		TileCompression: pmtiles.CompressionGzip,
	})
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}

	// Default Manhattan bounds + "-radius 300" alone (without -lat/-lon) must still
	// auto-center on the Stamford archive rather than querying Manhattan.
	explicitCenter, explicitBounds := resolveFlagOverrides("radius")
	if explicitCenter || !explicitBounds {
		t.Fatalf("resolveFlagOverrides(radius) = center:%v bounds:%v, want false/true", explicitCenter, explicitBounds)
	}
	manhattanDefault, _ := city.Around(city.Coordinate{Lat: 40.7415, Lon: -73.989}, 300)
	ds, err := loadVectorPMTiles(archivePath, manhattanDefault, explicitCenter, 300)
	if err != nil {
		t.Fatalf("loadVectorPMTiles(-radius 300): %v", err)
	}
	scene, err := city.Build(ds, city.DefaultHeightPolicy())
	if err != nil || len(scene.Buildings) != 1 || len(scene.Roads) == 0 {
		t.Fatalf("built MVT scene with -radius 300: buildings=%d roads=%d err=%v", len(scene.Buildings), len(scene.Roads), err)
	}
	if scene.Buildings[0].Height.RoofShape != city.RoofPyramidal {
		t.Fatalf("expected pyramidal roof from MVT, got %+v", scene.Buildings[0].Height)
	}

	// Explicit -lat/-lon at Manhattan must NOT auto-center on Stamford.
	explicitCenterBoth, _ := resolveFlagOverrides("lat", "lon", "radius")
	manhattanDS, err := loadVectorPMTiles(archivePath, manhattanDefault, explicitCenterBoth, 300)
	if err != nil || len(manhattanDS.Buildings) != 0 {
		t.Fatalf("explicit -lat/-lon should query Manhattan (0 buildings in Stamford fixture), got %d err=%v", len(manhattanDS.Buildings), err)
	}
}
