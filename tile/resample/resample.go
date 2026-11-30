// Package resample reads colors out of a large image at any position and
// scale: it averages the pixels under a sample when the image is being
// shrunk and interpolates between them when it is being enlarged. It is
// the shared core of reprojecting one map image into another.
//
// An Image keeps its picture as decoded, plus a chain of half-size copies
// (a mip chain) that costs one third more than an RGBA copy of the picture
// would. Averaging over a large footprint reads a small one from the right
// level of the chain instead of every pixel beneath it.
package resample

import (
	"image"
	"image/color"
	"math"
	"runtime"
	"sync"
)

// maxTaps bounds the samples averaged along one axis of a footprint.
const maxTaps = 16

// level is one picture in the chain, in premultiplied RGBA.
type level struct {
	w, h int
	pix  []uint8                           // 4 bytes a pixel; nil for a level read through at
	at   func(x, y int) (r, g, b, a uint8) // the picture as decoded
}

func (l *level) get(x, y int) (r, g, b, a uint8) {
	if l.pix == nil {
		return l.at(x, y)
	}
	i := (y*l.w + x) * 4
	p := l.pix[i : i+4 : i+4]
	return p[0], p[1], p[2], p[3]
}

// Image is a picture that can be sampled at any position and scale. It is
// safe for concurrent use.
type Image struct {
	w, h   int // the picture's own size, which positions are measured in
	wrapX  bool
	levels []*level // levels[i] is 2^(first+i) times smaller than the picture
	first  int
}

// accessor returns a fast pixel reader for the common decoded types.
func accessor(img image.Image) func(x, y int) (r, g, b, a uint8) {
	b := img.Bounds()
	switch m := img.(type) {
	case *image.RGBA:
		return func(x, y int) (uint8, uint8, uint8, uint8) {
			i := m.PixOffset(b.Min.X+x, b.Min.Y+y)
			p := m.Pix[i : i+4 : i+4]
			return p[0], p[1], p[2], p[3]
		}
	case *image.NRGBA:
		return func(x, y int) (uint8, uint8, uint8, uint8) {
			i := m.PixOffset(b.Min.X+x, b.Min.Y+y)
			p := m.Pix[i : i+4 : i+4]
			a := uint32(p[3])
			if a == 0xff {
				return p[0], p[1], p[2], 0xff
			}
			return uint8(uint32(p[0]) * a / 0xff), uint8(uint32(p[1]) * a / 0xff), uint8(uint32(p[2]) * a / 0xff), p[3]
		}
	case *image.YCbCr:
		return func(x, y int) (uint8, uint8, uint8, uint8) {
			yi := m.YOffset(b.Min.X+x, b.Min.Y+y)
			ci := m.COffset(b.Min.X+x, b.Min.Y+y)
			r, g, bl := color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
			return r, g, bl, 0xff
		}
	case *image.Gray:
		return func(x, y int) (uint8, uint8, uint8, uint8) {
			v := m.Pix[m.PixOffset(b.Min.X+x, b.Min.Y+y)]
			return v, v, v, 0xff
		}
	case *image.Paletted:
		pal := make([][4]uint8, len(m.Palette))
		for i, c := range m.Palette {
			r, g, bl, a := c.RGBA()
			pal[i] = [4]uint8{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8), uint8(a >> 8)}
		}
		return func(x, y int) (uint8, uint8, uint8, uint8) {
			i := int(m.Pix[m.PixOffset(b.Min.X+x, b.Min.Y+y)])
			if i >= len(pal) {
				return 0, 0, 0, 0
			}
			p := pal[i]
			return p[0], p[1], p[2], p[3]
		}
	}
	return func(x, y int) (uint8, uint8, uint8, uint8) {
		r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
		return uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8), uint8(a >> 8)
	}
}

// halve builds the next level: each pixel is the average of the two by two
// block above it. An odd edge repeats its last row or column.
func halve(src *level) *level {
	dst := &level{w: (src.w + 1) / 2, h: (src.h + 1) / 2}
	dst.pix = make([]uint8, dst.w*dst.h*4)
	rows := func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			sy0 := 2 * y
			sy1 := min(sy0+1, src.h-1)
			o := y * dst.w * 4
			for x := range dst.w {
				sx0 := 2 * x
				sx1 := min(sx0+1, src.w-1)
				r0, g0, b0, a0 := src.get(sx0, sy0)
				r1, g1, b1, a1 := src.get(sx1, sy0)
				r2, g2, b2, a2 := src.get(sx0, sy1)
				r3, g3, b3, a3 := src.get(sx1, sy1)
				dst.pix[o] = uint8((uint32(r0) + uint32(r1) + uint32(r2) + uint32(r3) + 2) / 4)
				dst.pix[o+1] = uint8((uint32(g0) + uint32(g1) + uint32(g2) + uint32(g3) + 2) / 4)
				dst.pix[o+2] = uint8((uint32(b0) + uint32(b1) + uint32(b2) + uint32(b3) + 2) / 4)
				dst.pix[o+3] = uint8((uint32(a0) + uint32(a1) + uint32(a2) + uint32(a3) + 2) / 4)
				o += 4
			}
		}
	}
	workers := runtime.GOMAXPROCS(0)
	if dst.w*dst.h < 1<<16 || workers < 2 {
		rows(0, dst.h)
		return dst
	}
	var wg sync.WaitGroup
	step := (dst.h + workers - 1) / workers
	for y := 0; y < dst.h; y += step {
		wg.Add(1)
		go func(y0, y1 int) {
			defer wg.Done()
			rows(y0, y1)
		}(y, min(y+step, dst.h))
	}
	wg.Wait()
	return dst
}

// New wraps img for sampling. The picture is read in place, not copied, so
// it must not change afterwards. wrapX joins the left and right edges, as
// for a picture of the whole Earth; otherwise edges repeat outward. A
// picture with no pixels gives an Image that is transparent everywhere.
func New(img image.Image, wrapX bool) *Image {
	b := img.Bounds()
	m := &Image{w: b.Dx(), h: b.Dy(), wrapX: wrapX}
	if m.w <= 0 || m.h <= 0 {
		m.w, m.h = 0, 0
		return m
	}
	l := &level{w: m.w, h: m.h, at: accessor(img)}
	m.levels = append(m.levels, l)
	for l.w > 1 || l.h > 1 {
		l = halve(l)
		m.levels = append(m.levels, l)
	}
	return m
}

// Size is the picture's size in its own pixels.
func (m *Image) Size() (w, h int) { return m.w, m.h }

// Coarse returns a view of m without its n finest levels, sharing the
// rest. Sampling it never reads the picture itself once n is 1 or more, so
// the picture can be released while the view answers, at full quality,
// any footprint of 2^(n+1) pixels or more. The coarsest level is always
// kept.
func (m *Image) Coarse(n int) *Image {
	if n <= 0 || len(m.levels) == 0 {
		return m
	}
	n = min(n, len(m.levels)-1)
	c := *m
	c.levels = m.levels[n:]
	c.first = m.first + n
	return &c
}

// Finest is how many times smaller than the picture the finest level this
// Image holds is: 1 for a whole Image, 2^n for Coarse(n).
func (m *Image) Finest() int { return 1 << uint(m.first) }

func (m *Image) pixel(l *level, x, y int) (r, g, b, a uint8) {
	if m.wrapX {
		x %= l.w
		if x < 0 {
			x += l.w
		}
	} else {
		x = max(0, min(l.w-1, x))
	}
	return l.get(x, max(0, min(l.h-1, y)))
}

// bilinear reads level l at a position in that level's pixels, where a
// pixel's center is at its index plus one half.
func (m *Image) bilinear(l *level, x, y float64) (r, g, b, a float64) {
	x -= 0.5
	y -= 0.5
	x0, y0 := math.Floor(x), math.Floor(y)
	fx, fy := x-x0, y-y0
	ix, iy := int(x0), int(y0)
	r0, g0, b0, a0 := m.pixel(l, ix, iy)
	r1, g1, b1, a1 := m.pixel(l, ix+1, iy)
	r2, g2, b2, a2 := m.pixel(l, ix, iy+1)
	r3, g3, b3, a3 := m.pixel(l, ix+1, iy+1)
	w0, w1, w2, w3 := (1-fx)*(1-fy), fx*(1-fy), (1-fx)*fy, fx*fy
	return float64(r0)*w0 + float64(r1)*w1 + float64(r2)*w2 + float64(r3)*w3,
		float64(g0)*w0 + float64(g1)*w1 + float64(g2)*w2 + float64(g3)*w3,
		float64(b0)*w0 + float64(b1)*w1 + float64(b2)*w2 + float64(b3)*w3,
		float64(a0)*w0 + float64(a1)*w1 + float64(a2)*w2 + float64(a3)*w3
}

// At returns the color of the fw by fh footprint centered on (x, y), all
// in the picture's own pixels with (0, 0) its top-left corner. A footprint
// of one pixel or less interpolates between the four nearest pixels; a
// larger one is averaged. The color is alpha-premultiplied. Positions
// that are not finite are transparent.
func (m *Image) At(x, y, fw, fh float64) color.RGBA {
	if len(m.levels) == 0 || math.IsNaN(x+y+fw+fh) || math.IsInf(x+y+fw+fh, 0) {
		return color.RGBA{}
	}
	fw, fh = math.Abs(fw), math.Abs(fh)
	// Positions far outside the picture clamp or wrap to the same pixels
	// as nearer ones; bringing them in range keeps the integer math sound.
	if m.wrapX {
		x = math.Mod(x, float64(m.w))
	} else {
		x = max(-float64(m.w), min(2*float64(m.w), x))
	}
	y = max(-float64(m.h), min(2*float64(m.h), y))
	fw = min(fw, float64(m.w))
	fh = min(fh, float64(m.h))

	// The level where the narrow side of the footprint is two to four
	// pixels, raised until the wide side needs no more than maxTaps. One
	// level coarser would be cheaper, but its pixels are already averages
	// over blocks that do not line up with the footprint, which smears.
	want := 0
	if s := min(fw, fh); s >= 4 {
		want = int(math.Floor(math.Log2(s))) - 1
	}
	if s := max(fw, fh) / maxTaps; s > 1 {
		want = max(want, int(math.Ceil(math.Log2(s))))
	}
	li := max(0, min(len(m.levels)-1, want-m.first))
	l := m.levels[li]
	sx, sy := float64(l.w)/float64(m.w), float64(l.h)/float64(m.h)
	x, y, fw, fh = x*sx, y*sy, fw*sx, fh*sy

	nx := max(1, min(maxTaps, int(math.Ceil(fw-1e-9))))
	ny := max(1, min(maxTaps, int(math.Ceil(fh-1e-9))))
	var r, g, b, a float64
	for j := range ny {
		ty := y - fh/2 + (float64(j)+0.5)*fh/float64(ny)
		for i := range nx {
			tx := x - fw/2 + (float64(i)+0.5)*fw/float64(nx)
			tr, tg, tb, ta := m.bilinear(l, tx, ty)
			r, g, b, a = r+tr, g+tg, b+tb, a+ta
		}
	}
	n := float64(nx * ny)
	return color.RGBA{R: round8(r / n), G: round8(g / n), B: round8(b / n), A: round8(a / n)}
}

func round8(v float64) uint8 {
	return uint8(max(0, min(255, math.Round(v))))
}
