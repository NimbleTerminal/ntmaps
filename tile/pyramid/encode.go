package pyramid

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"runtime"
	"sort"
	"strings"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// Encode re-encodes tiles into one format. Without it tiles are stored as
// the source sent them, which then must all be one format.
type Encode struct {
	// Format is "jpeg" or "png", or "webp" in a program that imports
	// nimbleterminal.dev/ntmaps/tile/pyramid/webp.
	Format string `json:"format"`
	// Quality is the JPEG or WebP quality, 1 to 100. Zero means 85 for
	// JPEG and 80 for WebP.
	Quality int `json:"quality,omitempty"`
	// Always re-encodes a tile that already is in Format. Without it such
	// a tile is kept byte for byte, which avoids a second lossy pass.
	Always bool `json:"always,omitempty"`
}

type format struct {
	name   string
	kind   uint8 // a pmtiles tile type
	ext    string
	encode func(img image.Image, fill image.Image, quality int) ([]byte, error)
	// encoder names what encode is, for the provenance file.
	encoder string
}

var formats = map[string]format{
	"jpeg": {name: "jpeg", kind: pmtiles.TypeJPEG, ext: "jpg", encode: encodeJPEG, encoder: "Go image/jpeg, " + runtime.Version()},
	"png":  {name: "png", kind: pmtiles.TypePNG, ext: "png", encode: encodePNG, encoder: "Go image/png, " + runtime.Version()},
	// WebP tiles pass through. Writing them needs an encoder, which
	// importing nimbleterminal.dev/ntmaps/tile/pyramid/webp registers.
	"webp": {name: "webp", kind: pmtiles.TypeWebP, ext: "webp"},
}

// Encoder writes an image as one tile. quality is 1 to 100, or 0 for the
// encoder's default.
type Encoder func(img image.Image, quality int) ([]byte, error)

// RegisterEncoder supplies the encoder for "webp", the one format this
// package stores but cannot write itself. description names the encoder
// and its version for the provenance file, since the bytes depend on it.
// Call it from an init function: it is not safe to call during a bake.
func RegisterEncoder(name, description string, enc Encoder) error {
	f, ok := formats[name]
	if !ok || enc == nil {
		return fmt.Errorf("pyramid: no tile format %q to register an encoder for", name)
	}
	if f.encode != nil {
		return fmt.Errorf("pyramid: format %q already has an encoder", name)
	}
	f.encode = func(img image.Image, _ image.Image, quality int) ([]byte, error) { return enc(img, quality) }
	f.encoder = description
	formats[name] = f
	return nil
}

func formatNames() string {
	var names []string
	for name, f := range formats {
		if f.encode != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func (e *Encode) validate() error {
	if e == nil {
		return nil
	}
	f, ok := formats[e.Format]
	if !ok || f.encode == nil {
		return fmt.Errorf("%w: encode format %q (want one of %s)", ErrPlan, e.Format, formatNames())
	}
	if e.Quality < 0 || e.Quality > 100 {
		return fmt.Errorf("%w: encode quality %d (want 1..100)", ErrPlan, e.Quality)
	}
	return nil
}

// sniff names an encoded tile's format from its first bytes.
func sniff(data []byte) (format, bool) {
	switch {
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return formats["jpeg"], true
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return formats["png"], true
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return formats["webp"], true
	}
	return format{}, false
}

func encodeJPEG(img image.Image, fill image.Image, quality int) ([]byte, error) {
	if quality == 0 {
		quality = 85
	}
	// JPEG has no transparency: lay the tile over the source's fill.
	if _, opaque := img.(*image.YCbCr); !opaque {
		flat := image.NewRGBA(img.Bounds())
		draw.Draw(flat, flat.Bounds(), fill, image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), img, img.Bounds().Min, draw.Over)
		img = flat
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func encodePNG(img image.Image, _ image.Image, _ int) ([]byte, error) {
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// apply returns the bytes to store for one fetched tile.
func (e *Encode) apply(data []byte, fill image.Image) ([]byte, error) {
	got, ok := sniff(data)
	if e == nil {
		if !ok {
			return nil, fmt.Errorf("not a JPEG, PNG or WebP tile")
		}
		return data, nil
	}
	want := formats[e.Format]
	if ok && got.name == want.name && !e.Always {
		return data, nil
	}
	img, err := tile.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return want.encode(img, fill, e.Quality)
}
