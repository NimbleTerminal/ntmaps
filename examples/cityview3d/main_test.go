package main

import (
	"nimbleterminal.dev/ntmaps/city"
	"testing"
)

func TestBundledLoad(t *testing.T) {
	d, err := load("", false, false, city.Bounds{}, false, city.Client{})
	if err != nil || len(d.Buildings) == 0 {
		t.Fatalf("bundled Flatiron load: %v", err)
	}
	s, err := load("", false, true, city.Bounds{}, false, city.Client{})
	if err != nil || len(s.Buildings) == 0 {
		t.Fatalf("bundled Stamford load: %v", err)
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
