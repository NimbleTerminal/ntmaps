package rasterfile

import (
	"bytes"
	"context"
	"image/png"
	"testing"

	"nimbleterminal.dev/ntmaps/tile/pyramid"
)

// A focus pyramid and an overview baked straight from a picture on disk,
// checked offline, and the same bytes the second time.
func TestBakeFromPicture(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "world.png", world(512))
	bake := func() (*pyramid.Result, string) {
		s := open(t, []Picture{{Path: path}}, Options{Attribution: "test world"})
		res, err := pyramid.Bake(context.Background(), pyramid.Job{
			Plan:     pyramid.Plan{Name: "world", Focus: &pyramid.Focus{Lat: 40.7570, Lon: -73.9862, MinZoom: 0, MaxZoom: 5}},
			Source:   pyramid.Source{Tiles: s, Name: "world", Address: path, Attribution: "test world", Terms: "made by the test"},
			Encode:   &pyramid.Encode{Format: "jpeg", Quality: 80},
			Overview: &pyramid.Overview{Width: 128, Height: 64},
		})
		if err != nil {
			t.Fatal(err)
		}
		out := t.TempDir()
		prov, err := res.WriteFiles(out)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pyramid.Check(prov); err != nil {
			t.Fatal(err)
		}
		return res, prov
	}
	a, _ := bake()
	b, _ := bake()
	if !bytes.Equal(a.Archive, b.Archive) || !bytes.Equal(a.Overview, b.Overview) {
		t.Error("two bakes of one picture differ")
	}
	if a.Provenance.Tiles.Tiles != 1+4+16*4 || a.Provenance.Outputs[0].Format != "jpeg" {
		t.Errorf("provenance %+v", a.Provenance.Tiles)
	}
	// The overview came from the picture, caps included, not from tiles.
	if a.Provenance.Outputs[1].Format != "jpeg" {
		t.Fatalf("overview format %s", a.Provenance.Outputs[1].Format)
	}
	s := open(t, []Picture{{Path: path}}, Options{})
	res, err := pyramid.Bake(context.Background(), pyramid.Job{
		Plan:     pyramid.Plan{Focus: &pyramid.Focus{MinZoom: 0, MaxZoom: 0}},
		Source:   pyramid.Source{Tiles: s, Name: "world"},
		Overview: &pyramid.Overview{Width: 128, Height: 64},
	})
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(res.Overview))
	if err != nil {
		t.Fatal(err)
	}
	if _, g, _, _ := img.At(10, 0).RGBA(); g>>8 < 245 {
		t.Errorf("overview's north cap has green %d, want the picture's top row", g>>8)
	}
}
