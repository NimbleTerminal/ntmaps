package webp

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	xwebp "golang.org/x/image/webp"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
	"nimbleterminal.dev/ntmaps/tile/pyramid"
)

// gradient is a small local source of PNG tiles.
type gradient struct{}

func (gradient) Info() tile.Info {
	return tile.Info{Name: "gradient", TileSize: 64, Attribution: "test"}
}
func (gradient) DiskCacheable() bool { return false }
func (g gradient) Tile(ctx context.Context, id tile.ID) (image.Image, error) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetRGBA(x, y, color.RGBA{uint8(4 * x), uint8(4 * y), uint8(40 * id.Z), 255})
		}
	}
	return img, nil
}
func (g gradient) TileData(ctx context.Context, id tile.ID) ([]byte, error) {
	img, _ := g.Tile(ctx, id)
	var b bytes.Buffer
	err := png.Encode(&b, img)
	return b.Bytes(), err
}

func TestBakeWebP(t *testing.T) {
	job := pyramid.Job{
		Plan:     pyramid.Plan{Name: "w", Focus: &pyramid.Focus{Lat: 40.757, Lon: -73.9862, MinZoom: 0, MaxZoom: 3}},
		Source:   pyramid.Source{Tiles: gradient{}, Name: "gradient"},
		Encode:   &pyramid.Encode{Format: "webp", Quality: 70},
		Overview: &pyramid.Overview{Width: 64, Height: 32},
	}
	res, err := pyramid.Bake(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	a, err := pmtiles.New(bytes.NewReader(res.Archive), pmtiles.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Header().TileType != pmtiles.TypeWebP || res.Provenance.Outputs[0].Format != "webp" || res.Provenance.Outputs[1].Format != "webp" {
		t.Fatalf("tile type %d, outputs %+v", a.Header().TileType, res.Provenance.Outputs)
	}
	if !strings.Contains(res.Provenance.Encoder, "libwebp") || res.Provenance.Encoder != Description() {
		t.Errorf("encoder %q", res.Provenance.Encoder)
	}
	data, err := a.TileData(context.Background(), tile.ID{Z: 3, X: 2, Y: 3})
	if err != nil || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		t.Fatalf("tile is not WebP: %v", err)
	}
	// It decodes back to about the picture that went in.
	img, err := tile.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(32, 16).RGBA()
	if d := int(r>>8) - 128; d < -12 || d > 12 {
		t.Errorf("red %d, want about 128", r>>8)
	}
	if d := int(g>>8) - 64; d < -12 || d > 12 {
		t.Errorf("green %d, want about 64", g>>8)
	}
	if d := int(b>>8) - 120; d < -16 || d > 16 {
		t.Errorf("blue %d, want about 120", b>>8)
	}
	// The same bytes twice.
	again, err := pyramid.Bake(context.Background(), job)
	if err != nil || !bytes.Equal(res.Archive, again.Archive) || !bytes.Equal(res.Overview, again.Overview) {
		t.Errorf("two WebP bakes differ: %v", err)
	}

	if err := pyramid.RegisterEncoder("webp", "again", Encode); err == nil {
		t.Error("registered a second WebP encoder")
	}
	if err := pyramid.RegisterEncoder("gif", "x", Encode); err == nil {
		t.Error("registered an encoder for a format the archive cannot hold")
	}
	if out, err := Encode(image.NewRGBA(image.Rect(0, 0, 8, 8)), 0); err != nil || len(out) == 0 {
		t.Errorf("default quality: %v", err)
	}
}

func TestLosslessAtQuality100(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(8 * x), uint8(255 - 8*y), uint8(x ^ y), uint8(255 - 3*x)})
		}
	}
	data, err := Encode(img, 100)
	if err != nil {
		t.Fatal(err)
	}
	if string(data[12:16]) != "VP8L" {
		t.Fatalf("chunk %q, want the lossless VP8L", data[12:16])
	}
	// Read it back with a decoder that returns RGB as stored. The one
	// github.com/gen2brain/webp registers hands back YCbCr, which rounds.
	back, err := xwebp.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for y := range 32 {
		for x := range 32 {
			if got := color.NRGBAModel.Convert(back.At(x, y)); got != img.NRGBAAt(x, y) {
				t.Fatalf("pixel %d,%d: %v, want %v", x, y, got, img.NRGBAAt(x, y))
			}
		}
	}
	lossy, err := Encode(img, 60)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(lossy, data) {
		t.Error("quality 60 gave the lossless bytes")
	}
}
