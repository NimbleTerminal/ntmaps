package pyramid

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	"math"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/resample"
)

// Overview is a picture of the whole Earth in plain latitude and longitude
// (equirectangular): longitude -180 to 180 left to right, latitude 90 to
// -90 top to bottom. A globe textures from it directly.
type Overview struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

const maxOverviewEdge = 8192

// Equirecter is a source that can draw the whole Earth itself. Web
// Mercator tiles stop near 85 degrees; a source that holds the polar caps
// implements this so the overview shows them. Without it the overview is
// resampled from tiles and the last row of each cap is stretched to the
// pole.
type Equirecter interface {
	Equirect(ctx context.Context, width, height int) (image.Image, error)
}

func (o *Overview) validate() error {
	if o == nil {
		return nil
	}
	if o.Width < 2 || o.Height < 1 || o.Width > maxOverviewEdge || o.Height > maxOverviewEdge {
		return fmt.Errorf("%w: overview %d by %d (want 2..%d by 1..%d)", ErrPlan, o.Width, o.Height, maxOverviewEdge, maxOverviewEdge)
	}
	return nil
}

// render draws the overview from the primary source only and encodes it.
func (o *Overview) render(ctx context.Context, f *fetcher, enc *Encode, fill image.Image) ([]byte, error) {
	src := f.sources[0]
	var img image.Image
	if eq, ok := src.Tiles.(Equirecter); ok {
		var err error
		if img, err = eq.Equirect(ctx, o.Width, o.Height); err != nil {
			return nil, fmt.Errorf("pyramid: overview: %w", err)
		}
		if b := img.Bounds(); b.Dx() != o.Width || b.Dy() != o.Height {
			return nil, fmt.Errorf("pyramid: overview: source drew %d by %d, want %d by %d", b.Dx(), b.Dy(), o.Width, o.Height)
		}
	} else {
		mosaic, err := o.mosaic(ctx, f, fill)
		if err != nil {
			return nil, err
		}
		img = EquirectFromMercator(mosaic, o.Width, o.Height)
	}
	if enc != nil {
		return formats[enc.Format].encode(img, fill, enc.Quality)
	}
	return encodePNG(img, nil, 0)
}

// mosaic fetches one whole zoom level, the shallowest at least as wide as
// the overview, and joins it into one square Web Mercator picture.
func (o *Overview) mosaic(ctx context.Context, f *fetcher, fill image.Image) (*image.RGBA, error) {
	info := f.sources[0].Tiles.Info()
	ts := info.Size()
	z := 0
	for ts<<uint(z) < o.Width && z < info.Max() && ts<<uint(z+1) <= maxOverviewEdge {
		z++
	}
	n := 1 << uint(z)
	ids := make([]tile.ID, 0, n*n)
	for x := range n {
		for y := range n {
			ids = append(ids, tile.ID{Z: z, X: x, Y: y})
		}
	}
	primary := *f
	primary.sources = f.sources[:1]
	got, err := primary.all(ctx, ids, nil, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("pyramid: overview: %w", err)
	}
	out := image.NewRGBA(image.Rect(0, 0, n*ts, n*ts))
	draw.Draw(out, out.Bounds(), fill, image.Point{}, draw.Src)
	for _, id := range ids {
		img, err := tile.Decode(got[id].data)
		if err != nil {
			return nil, fmt.Errorf("pyramid: overview: tile %d/%d/%d: %w", id.Z, id.X, id.Y, err)
		}
		if b := img.Bounds(); b.Dx() != ts || b.Dy() != ts {
			return nil, fmt.Errorf("pyramid: overview: tile %d/%d/%d is %d by %d, want %d", id.Z, id.X, id.Y, b.Dx(), b.Dy(), ts)
		}
		at := image.Rect(id.X*ts, id.Y*ts, (id.X+1)*ts, (id.Y+1)*ts)
		draw.Draw(out, at, img, img.Bounds().Min, draw.Over)
	}
	return out, nil
}

// EquirectFromMercator redraws a square picture of the whole Web Mercator
// world as a width by height latitude and longitude picture. Rows beyond
// the Mercator limit, about 85 degrees, repeat the limit's row.
func EquirectFromMercator(mercator image.Image, width, height int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, max(width, 0), max(height, 0)))
	m := resample.New(mercator, true)
	mw, mh := m.Size()
	if mw == 0 || mh == 0 {
		return out
	}
	fw := float64(mw) / float64(width)
	for j := range height {
		lat := 90 - (float64(j)+0.5)/float64(height)*180
		lat = max(-tile.MaxLatitude, min(tile.MaxLatitude, lat))
		phi := lat * math.Pi / 180
		y := (1 - math.Asinh(math.Tan(phi))/math.Pi) / 2 * float64(mh)
		// One output row spans 180/height degrees; Mercator stretches
		// that by the secant of the latitude.
		fh := float64(mh) / (2 * float64(height)) / math.Cos(phi)
		for i := range width {
			x := (float64(i) + 0.5) / float64(width) * float64(mw)
			out.SetRGBA(i, j, m.At(x, y, fw, fh))
		}
	}
	return out
}
