// Package webp lets tile/pyramid write WebP tiles. Import it for its
// effect:
//
//	import _ "nimbleterminal.dev/ntmaps/tile/pyramid/webp"
//
// after which a pyramid.Encode may name the format "webp".
//
// The encoder is libwebp through github.com/gen2brain/webp, with no cgo.
// That package carries its own build of libwebp but prefers a libwebp
// shared library when the machine has one, and different libwebp versions
// write different bytes. For output that is the same on every machine,
// build with the tag nodynamic, which always uses the bundled build:
//
//	go build -tags nodynamic ./cmd/ntmaps-pyramid
//
// The provenance file records which of the two wrote the tiles.
package webp

import (
	"bytes"
	"image"

	gwebp "github.com/gen2brain/webp"

	"nimbleterminal.dev/ntmaps/tile/pyramid"
)

// DefaultQuality is used when a bake gives no quality.
const DefaultQuality = 80

// Bundled reports whether tiles are written by the libwebp built into the
// program, and so identically everywhere, not by the machine's own.
func Bundled() bool { return gwebp.Dynamic() != nil }

// Description names the encoder in use, for the provenance file.
func Description() string {
	if Bundled() {
		return "libwebp bundled with github.com/gen2brain/webp"
	}
	return "libwebp shared library of the machine that ran the bake (build with -tags nodynamic for the bundled one)"
}

// Encode writes img as lossy WebP at quality 1 to 99, or losslessly at
// 100; 0 means DefaultQuality. Transparency is kept, and a lossless tile
// keeps the color under fully transparent pixels too.
func Encode(img image.Image, quality int) ([]byte, error) {
	if quality <= 0 {
		quality = DefaultQuality
	}
	var b bytes.Buffer
	o := gwebp.Options{Quality: quality, Method: 4}
	if quality >= 100 {
		o = gwebp.Options{Lossless: true, Exact: true, Quality: 100, Method: 4}
	}
	if err := gwebp.Encode(&b, img, o); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func init() {
	if err := pyramid.RegisterEncoder("webp", Description(), Encode); err != nil {
		panic(err)
	}
}
