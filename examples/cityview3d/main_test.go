package main

import (
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/examples/internal/cityview"
	"nimbleterminal.dev/ntmaps/tile"
	"testing"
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
