package vectordraw

import (
	"image"
	"image/color"
	"math"
)

// raster accumulates the exact area each pixel has inside a set of closed
// shapes (the signed-area accumulation method of font rasterizers), in
// 64-bit floats. Shapes wound the same way add up and saturate at full
// coverage; a shape wound the other way cuts a hole. Because coverage is
// exact area, two pictures that share a shape agree on every pixel they
// share, however the shape was clipped for each.
//
// golang.org/x/image/vector does the same job but switches to fixed-point
// math for pictures of 512 pixels or less, where a long edge drifts by a
// few percent of a pixel: enough to show as a step where two tiles meet.
type raster struct {
	w, h int
	acc  []float64 // w+1 a row; the extra column takes what falls off the right
	used bool
}

func newRaster(w, h int) *raster {
	return &raster{w: w, h: h, acc: make([]float64, (w+1)*h)}
}

func (r *raster) add(row, x int, v float64) {
	// Left of the picture counts toward its first column, as coverage
	// arriving from the left; right of it affects nothing in view.
	r.acc[row*(r.w+1)+max(0, min(r.w, x))] += v
}

// edge adds one side of a shape.
func (r *raster) edge(x0, y0, x1, y1 float64) {
	if y0 == y1 {
		return
	}
	dir := 1.0
	if y0 > y1 {
		x0, y0, x1, y1 = x1, y1, x0, y0
		dir = -1
	}
	if y1 <= 0 || y0 >= float64(r.h) {
		return
	}
	dxdy := (x1 - x0) / (y1 - y0)
	x := x0
	if y0 < 0 {
		x -= y0 * dxdy
		y0 = 0
	}
	y1 = min(y1, float64(r.h))
	for row := int(y0); row < r.h && float64(row) < y1; row++ {
		top, bottom := max(float64(row), y0), min(float64(row+1), y1)
		dy := bottom - top
		xnext := x + dxdy*dy
		d := dy * dir
		xa, xb := x, xnext
		if xa > xb {
			xa, xb = xb, xa
		}
		// Far outside, only which side matters, and the integer
		// conversions in span must stay in range. An edge that crosses
		// from far outside into view is cut there, so the part in view
		// keeps its true slope.
		lo, hi := -1.0, float64(r.w)+1
		if xa >= lo && xb <= hi {
			r.span(row, xa, xb, d)
		} else if xb <= lo || xa >= hi || xa == xb {
			xc := max(lo, min(hi, xa))
			r.span(row, xc, xc, d)
		} else {
			per := d / (xb - xa)
			if xa < lo {
				r.span(row, lo, lo, per*(lo-xa))
			}
			ua, ub := max(xa, lo), min(xb, hi)
			r.span(row, ua, ub, per*(ub-ua))
			if xb > hi {
				r.span(row, hi, hi, per*(xb-hi))
			}
		}
		x = xnext
	}
	r.used = true
}

// span adds the part of an edge that crosses one row between columns xa
// and xb, xa <= xb, both within a pixel of the picture; d is the height it
// covers, signed by its direction.
func (r *raster) span(row int, xa, xb, d float64) {
	fa, cb := math.Floor(xa), math.Ceil(xb)
	ia, ib := int(fa), int(cb)
	if ib <= ia+1 {
		// Within one pixel column.
		mid := (xa+xb)/2 - fa
		r.add(row, ia, d-d*mid)
		r.add(row, ia+1, d*mid)
		return
	}
	s := 1 / (xb - xa)
	fx := xa - fa
	a0 := s * (1 - fx) * (1 - fx) / 2
	lx := xb - cb + 1
	am := s * lx * lx / 2
	r.add(row, ia, d*a0)
	if ib == ia+2 {
		r.add(row, ia+1, d*(1-a0-am))
	} else {
		a1 := s * (1.5 - fx)
		r.add(row, ia+1, d*(a1-a0))
		for xi := ia + 2; xi < ib-1; xi++ {
			r.add(row, xi, d*s)
		}
		a2 := a1 + s*float64(ib-ia-3)
		r.add(row, ib-1, d*(1-a2-am))
	}
	r.add(row, ib, d*am)
}

// polygon adds a closed shape; its last point joins its first.
func (r *raster) polygon(ps []pt, ox, oy float64) {
	for i, p := range ps {
		q := ps[(i+1)%len(ps)]
		r.edge(p.x-ox, p.y-oy, q.x-ox, q.y-oy)
	}
}

// blend lays color c, alpha-premultiplied, over dst wherever the shapes
// cover it.
func (r *raster) blend(dst *image.RGBA, c color.RGBA) {
	if !r.used {
		return
	}
	for y := range r.h {
		row := r.acc[y*(r.w+1) : y*(r.w+1)+r.w]
		sum := 0.0
		o := dst.PixOffset(0, y)
		for x, v := range row {
			sum += v
			cov := min(1, math.Abs(sum))
			if cov < 1.0/1024 {
				continue
			}
			px := dst.Pix[o+x*4 : o+x*4+4 : o+x*4+4]
			keep := 1 - float64(c.A)/255*cov
			px[0] = uint8(min(255, float64(c.R)*cov+float64(px[0])*keep+0.5))
			px[1] = uint8(min(255, float64(c.G)*cov+float64(px[1])*keep+0.5))
			px[2] = uint8(min(255, float64(c.B)*cov+float64(px[2])*keep+0.5))
			px[3] = uint8(min(255, float64(c.A)*cov+float64(px[3])*keep+0.5))
		}
	}
}
