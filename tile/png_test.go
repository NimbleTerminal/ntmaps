package tile

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestEncodePNGIndexesFlatPictures(t *testing.T) {
	// Three colors, one of them partly transparent.
	flat := image.NewRGBA(image.Rect(0, 0, 64, 64))
	colors := []color.NRGBA{{10, 20, 30, 255}, {200, 100, 0, 255}, {255, 255, 0, 128}}
	for y := range 64 {
		for x := range 64 {
			flat.Set(x, y, colors[(x/9+y/7)%3])
		}
	}
	data, err := EncodePNG(flat, png.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if data[25] != 3 {
		t.Errorf("color type %d, want 3 (indexed)", data[25])
	}
	back, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for y := range 64 {
		for x := range 64 {
			want := colors[(x/9+y/7)%3]
			if got := color.NRGBAModel.Convert(back.At(x, y)); got != want {
				t.Fatalf("pixel %d,%d: %v, want %v", x, y, got, want)
			}
		}
	}
	var plain bytes.Buffer
	if err := png.Encode(&plain, flat); err != nil {
		t.Fatal(err)
	}
	if len(data) >= plain.Len() {
		t.Errorf("indexed is %d bytes, full color %d", len(data), plain.Len())
	}
	again, _ := EncodePNG(flat, png.DefaultCompression)
	if !bytes.Equal(data, again) {
		t.Error("the same picture gave different bytes")
	}

	// Over 256 colors stays in full color, exactly.
	many := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			many.SetRGBA(x, y, color.RGBA{uint8(8 * x), uint8(8 * y), 7, 255})
		}
	}
	data, err = EncodePNG(many, png.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if data[25] == 3 {
		t.Error("1,024 colors were indexed")
	}
	back, _ = png.Decode(bytes.NewReader(data))
	if c := color.RGBAModel.Convert(back.At(31, 5)); c != (color.RGBA{248, 40, 7, 255}) {
		t.Errorf("full color pixel: %v", c)
	}
	// Exactly 256 colors fit; an empty picture is an error, not a panic.
	edge := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for i := range 256 {
		edge.SetRGBA(i%16, i/16, color.RGBA{uint8(i), 0, 0, 255})
	}
	if data, _ = EncodePNG(edge, png.DefaultCompression); data[25] != 3 {
		t.Error("256 colors were not indexed")
	}
	if _, err := EncodePNG(image.NewRGBA(image.Rectangle{}), png.DefaultCompression); err == nil {
		t.Error("an empty picture encoded")
	}
}
