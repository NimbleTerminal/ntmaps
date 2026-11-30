package pyramid

import (
	"context"
	"fmt"
	"image"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/resample"
)

// Missing says what a bake does about a tile that every declared source
// reports it does not have: a zoom deeper than the service publishes, or
// a place outside its coverage. It never covers a source that failed to
// answer; that is always an error.
type Missing string

const (
	// MissingError fails the bake. It is the default.
	MissingError Missing = "error"
	// MissingOverzoom makes the tile by enlarging the nearest shallower
	// tile that a declared source does have, up to MaxOverzoom levels
	// above. The pixels are the same source's, only larger; the
	// provenance file lists each such tile and what it was made from.
	MissingOverzoom Missing = "overzoom"
	// MissingSkip leaves the tile out of the archive and lists it in the
	// provenance file.
	MissingSkip Missing = "skip"
)

// MaxOverzoom is how many levels up MissingOverzoom looks for a tile to
// enlarge. Six levels turns one source pixel into 64 by 64.
const MaxOverzoom = 6

func (m Missing) validate() error {
	switch m {
	case "", MissingError, MissingOverzoom, MissingSkip:
		return nil
	}
	return fmt.Errorf("%w: missing %q (want error, overzoom or skip)", ErrPlan, string(m))
}

// Overzoomed records a tile that was enlarged from a shallower one.
type Overzoomed struct {
	Tile   string `json:"tile"`   // z/x/y
	From   string `json:"from"`   // z/x/y of the tile it was enlarged from
	Source string `json:"source"` // the source that supplied that tile
}

func zxy(id tile.ID) string { return fmt.Sprintf("%d/%d/%d", id.Z, id.X, id.Y) }

// enlarge cuts the part of an ancestor tile that covers id and scales it
// up to a whole tile. It samples the whole ancestor, so neighboring tiles
// enlarged from one ancestor interpolate across their shared edge and
// join without a seam.
func enlarge(ancestor image.Image, from, id tile.ID) *image.RGBA {
	b := ancestor.Bounds()
	size := b.Dx()
	out := image.NewRGBA(image.Rect(0, 0, size, size))
	levels := id.Z - from.Z
	n := float64(int(1) << uint(levels))
	ox := float64(id.X-from.X<<uint(levels)) * float64(size) / n
	oy := float64(id.Y-from.Y<<uint(levels)) * float64(size) / n
	m := resample.New(ancestor, false)
	for y := range size {
		for x := range size {
			out.SetRGBA(x, y, m.At(ox+(float64(x)+0.5)/n, oy+(float64(y)+0.5)/n, 1/n, 1/n))
		}
	}
	return out
}

// overzoom makes id from the nearest ancestor a declared source has.
func (f *fetcher) overzoom(ctx context.Context, id tile.ID, enc *Encode, fill image.Image, cause error) (fetched, error) {
	for up := 1; up <= MaxOverzoom && id.Z-up >= 0; up++ {
		from := tile.ID{Z: id.Z - up, X: id.X >> uint(up), Y: id.Y >> uint(up)}
		data, src, err := f.get(ctx, from)
		if err != nil {
			if _, gone := err.(errMissing); gone {
				continue
			}
			return fetched{}, err
		}
		img, err := tile.Decode(data)
		if err != nil {
			return fetched{}, fmt.Errorf("pyramid: tile %s: decode: %w", zxy(from), err)
		}
		if b := img.Bounds(); b.Dx() != b.Dy() || b.Dx() == 0 {
			return fetched{}, fmt.Errorf("pyramid: tile %s is %d by %d, not square", zxy(from), b.Dx(), b.Dy())
		}
		// Stored in the bake's format, or else the ancestor's own.
		kind, _ := sniff(data)
		quality := 0
		if enc != nil {
			kind, quality = formats[enc.Format], enc.Quality
		}
		if kind.encode == nil {
			return fetched{}, fmt.Errorf("pyramid: tile %s: cannot write an overzoomed %s tile; set an encode format", zxy(id), kind.name)
		}
		out, err := kind.encode(enlarge(img, from, id), fill, quality)
		if err != nil {
			return fetched{}, fmt.Errorf("pyramid: tile %s: %w", zxy(id), err)
		}
		return fetched{data: out, source: src, from: &from}, nil
	}
	return fetched{}, fmt.Errorf("no tile within %d levels above to enlarge: %w", MaxOverzoom, cause)
}
