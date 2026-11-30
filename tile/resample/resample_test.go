package resample

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func near(a, b uint8, tol int) bool { return int(a)-int(b) <= tol && int(b)-int(a) <= tol }

func checker(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			v := uint8(0)
			if (x+y)%2 == 0 {
				v = 255
			}
			img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return img
}

func TestShrinkAverages(t *testing.T) {
	m := New(checker(64, 64), false)
	for _, f := range []float64{2, 4, 7.3, 16, 64} {
		c := m.At(32, 32, f, f)
		if !near(c.R, 128, 2) || c.A != 255 {
			t.Errorf("footprint %v: %v, want mid gray", f, c)
		}
	}
	// A wide, short footprint, as near the poles of a reprojected map.
	if c := m.At(32, 32, 40, 2); !near(c.R, 128, 2) {
		t.Errorf("anisotropic: %v", c)
	}
}

func TestEnlargeInterpolates(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.SetRGBA(0, 0, color.RGBA{0, 0, 0, 255})
	img.SetRGBA(1, 0, color.RGBA{200, 100, 50, 255})
	m := New(img, false)
	if c := m.At(0.5, 0.5, 0.01, 0.01); c != (color.RGBA{0, 0, 0, 255}) {
		t.Errorf("pixel center: %v", c)
	}
	if c := m.At(1, 0.5, 0.01, 0.01); !near(c.R, 100, 1) || !near(c.G, 50, 1) || !near(c.B, 25, 1) {
		t.Errorf("midway: %v", c)
	}
	if c := m.At(1.25, 0.5, 0.01, 0.01); !near(c.R, 150, 1) {
		t.Errorf("three quarters: %v", c)
	}
	// Past the edge the edge repeats.
	if c := m.At(-5, -5, 0.5, 0.5); c.R != 0 {
		t.Errorf("left of the picture: %v", c)
	}
	if c := m.At(9, 9, 0.5, 0.5); c.R != 200 {
		t.Errorf("right of the picture: %v", c)
	}
}

func TestWrapAtDateLine(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 2))
	for y := range 2 {
		for x := range 8 {
			img.SetRGBA(x, y, color.RGBA{A: 255})
		}
		img.SetRGBA(7, y, color.RGBA{255, 255, 255, 255})
	}
	wrapped, plain := New(img, true), New(img, false)
	// The seam is at x = 0 and x = 8: between the white east column and
	// the black west one.
	for _, x := range []float64{0, 8, -8, 16} {
		if c := wrapped.At(x, 1, 0.1, 0.1); !near(c.R, 128, 1) {
			t.Errorf("wrapped at %v: %v, want the seam's mid gray", x, c)
		}
	}
	if c := plain.At(0, 1, 0.1, 0.1); c.R != 0 {
		t.Errorf("unwrapped at 0: %v, want black", c)
	}
	// A footprint straddling the seam averages across it.
	if c := wrapped.At(0, 1, 2, 2); !near(c.R, 128, 2) {
		t.Errorf("wrapped footprint: %v", c)
	}
}

func TestTypesAgree(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 9, 7))
	for y := range 7 {
		for x := range 9 {
			src.SetRGBA(x, y, color.RGBA{uint8(x * 28), uint8(y * 36), 90, 255})
		}
	}
	nrgba := image.NewNRGBA(src.Bounds())
	gray := image.NewGray(src.Bounds())
	ycc := image.NewYCbCr(src.Bounds(), image.YCbCrSubsampleRatio444)
	generic := image.NewRGBA64(src.Bounds())
	pal := image.NewPaletted(src.Bounds(), color.Palette{color.Black, color.White})
	for y := range 7 {
		for x := range 9 {
			c := src.RGBAAt(x, y)
			nrgba.Set(x, y, c)
			gray.Set(x, y, c)
			generic.Set(x, y, c)
			yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
			ycc.Y[ycc.YOffset(x, y)], ycc.Cb[ycc.COffset(x, y)], ycc.Cr[ycc.COffset(x, y)] = yy, cb, cr
			pal.SetColorIndex(x, y, uint8((x+y)%2))
		}
	}
	want := New(src, false)
	for name, img := range map[string]image.Image{"nrgba": nrgba, "ycbcr": ycc, "rgba64": generic} {
		got := New(img, false)
		for _, f := range []float64{0.5, 3} {
			a, b := want.At(4.2, 3.1, f, f), got.At(4.2, 3.1, f, f)
			if !near(a.R, b.R, 3) || !near(a.G, b.G, 3) || !near(a.B, b.B, 3) || a.A != b.A {
				t.Errorf("%s footprint %v: %v, want %v", name, f, b, a)
			}
		}
	}
	if c := New(gray, false).At(4.5, 3.5, 0.5, 0.5); c.R != c.G || c.G != c.B || c.A != 255 {
		t.Errorf("gray: %v", c)
	}
	if c := New(pal, false).At(4.5, 3.5, 4, 4); !near(c.R, 128, 12) {
		t.Errorf("paletted: %v", c)
	}
	// Transparent pixels must not darken their neighbors' average.
	half := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	half.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 255})
	half.SetNRGBA(1, 1, color.NRGBA{255, 0, 0, 255})
	if c := New(half, false).At(1, 1, 2, 2); !near(c.A, 128, 2) || !near(c.R, c.A, 1) {
		t.Errorf("half transparent: %v, want premultiplied half red", c)
	}
}

func TestCoarse(t *testing.T) {
	m := New(checker(64, 64), true)
	c := m.Coarse(3)
	if c.Finest() != 8 || m.Finest() != 1 {
		t.Fatalf("finest %d and %d", c.Finest(), m.Finest())
	}
	if w, h := c.Size(); w != 64 || h != 64 {
		t.Fatalf("size %d by %d", w, h)
	}
	if got, want := c.At(20, 20, 16, 16), m.At(20, 20, 16, 16); got != want {
		t.Errorf("coarse %v, whole %v", got, want)
	}
	// Asked for more detail than it holds, a coarse view answers from its
	// finest level rather than failing.
	if got := c.At(20, 20, 1, 1); !near(got.R, 128, 2) {
		t.Errorf("coarse at full detail: %v", got)
	}
	if deep := m.Coarse(99); deep.At(1, 1, 1, 1).A != 255 {
		t.Error("Coarse past the chain lost the last level")
	}
}

func TestDegenerate(t *testing.T) {
	empty := New(image.NewRGBA(image.Rectangle{}), true)
	if c := empty.At(1, 1, 1, 1); c != (color.RGBA{}) {
		t.Errorf("empty: %v", c)
	}
	if empty.Coarse(2) != empty {
		t.Error("Coarse of an empty image")
	}
	m := New(checker(3, 5), true)
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if c := m.At(v, 1, 1, 1); c != (color.RGBA{}) {
			t.Errorf("At(%v): %v", v, c)
		}
		if c := m.At(1, 1, v, 1); c != (color.RGBA{}) {
			t.Errorf("footprint %v: %v", v, c)
		}
	}
	for _, v := range []float64{-1e300, 1e300, -1e9, 1e9} {
		_ = m.At(v, v, 1e300, 0)
		_ = New(checker(3, 5), false).At(v, -v, 0, 1e300)
	}
	// An offset sub-image samples its own pixels.
	big := checker(8, 8)
	sub := big.SubImage(image.Rect(2, 2, 4, 4)).(*image.RGBA)
	if c := New(sub, false).At(0.5, 0.5, 0.1, 0.1); c.R != 255 {
		t.Errorf("sub-image: %v", c)
	}
}
