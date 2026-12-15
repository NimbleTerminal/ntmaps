package tile

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sort"
)

// EncodePNG writes img as a PNG, indexed when it has 256 colors or fewer
// and in full color otherwise. Flat-colored tiles (drawn maps, not
// photographs) are several times smaller indexed, and lose nothing. The
// palette is in a fixed order, so the same picture gives the same bytes.
func EncodePNG(img image.Image, level png.CompressionLevel) ([]byte, error) {
	if p := indexed(img); p != nil {
		img = p
	}
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: level}
	if err := enc.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// indexed returns img with a palette, or nil if it has over 256 colors.
func indexed(img image.Image) *image.Paletted {
	b := img.Bounds()
	if b.Empty() {
		return nil
	}
	var src *image.NRGBA
	switch v := img.(type) {
	case *image.Paletted:
		return nil // already indexed; the encoder writes it as it is
	case *image.NRGBA:
		src = v
	default:
		src = image.NewNRGBA(b)
		draw.Draw(src, b, img, b.Min, draw.Src)
	}
	seen := make(map[uint32]uint8, 256)
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
		for x := 0; x < w; x++ {
			c := uint32(row[4*x])<<24 | uint32(row[4*x+1])<<16 | uint32(row[4*x+2])<<8 | uint32(row[4*x+3])
			if _, ok := seen[c]; !ok {
				if len(seen) == 256 {
					return nil
				}
				seen[c] = 0
			}
		}
	}
	keys := make([]uint32, 0, len(seen))
	for c := range seen {
		keys = append(keys, c)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	pal := make(color.Palette, len(keys))
	for i, c := range keys {
		seen[c] = uint8(i)
		pal[i] = color.NRGBA{R: uint8(c >> 24), G: uint8(c >> 16), B: uint8(c >> 8), A: uint8(c)}
	}
	out := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	for y := 0; y < h; y++ {
		row := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
		dst := out.Pix[y*out.Stride:]
		for x := 0; x < w; x++ {
			dst[x] = seen[uint32(row[4*x])<<24|uint32(row[4*x+1])<<16|uint32(row[4*x+2])<<8|uint32(row[4*x+3])]
		}
	}
	return out
}
