package vectordraw

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io/fs"
	"math"
	"sync"

	"nimbleterminal.dev/ntmaps/geodata"
	"nimbleterminal.dev/ntmaps/tile"
)

// Options describes a Source.
type Options struct {
	// Name keys ntmaps' caches. Empty means "vectordraw".
	Name        string
	Attribution string

	// TileSize is the edge of the tiles drawn. Zero means 256.
	TileSize int

	// MaxZoom is the deepest zoom Info reports. Zero means 12. Deeper
	// tiles are still drawn; shapes have no resolution to run out of.
	MaxZoom int

	// Limits bound each file read. Zero fields take geodata's defaults:
	// 64 MB, a million positions, 100,000 features.
	Limits geodata.Limits
}

// tolerance is how far, in pixels, simplifying may move a shape's edge.
const tolerance = 0.25

// keptZooms bounds how many zooms' simplified shapes are held at once.
const keptZooms = 12

type lonLat struct{ lon, lat float64 }

type dot struct {
	at     lonLat
	radius float64
	c      color.RGBA // premultiplied
}

// layer is one style layer with its file read and its filter applied.
type layer struct {
	fill, stroke       color.RGBA // premultiplied
	hasFill, hasStroke bool
	width              float64
	minZoom, maxZoom   int
	polys              [][][]lonLat // polygons, each an outer ring then holes
	lines              [][]lonLat
	dots               []dot
}

// Source draws tiles from styled GeoJSON. It is safe for concurrent use.
type Source struct {
	info       tile.Info
	background color.RGBA
	layers     []layer

	mu    sync.Mutex
	zooms map[int]*prepared
}

func premultiply(c color.NRGBA, opacity float64) color.RGBA {
	a := float64(c.A) / 255 * max(0, min(1, opacity))
	return color.RGBA{
		R: uint8(float64(c.R)*a + 0.5),
		G: uint8(float64(c.G)*a + 0.5),
		B: uint8(float64(c.B)*a + 0.5),
		A: uint8(a*255 + 0.5),
	}
}

// Open reads every file the style names from files and returns a Source.
// Files are GeoJSON, paths relative to the root of files.
func Open(style Style, files fs.FS, o Options) (*Source, error) {
	if err := style.Validate(); err != nil {
		return nil, err
	}
	if o.TileSize == 0 {
		o.TileSize = 256
	}
	if o.TileSize < 16 || o.TileSize > tile.MaxTileEdge {
		return nil, fmt.Errorf("vectordraw: tile size %d (want 16..%d)", o.TileSize, tile.MaxTileEdge)
	}
	if o.MaxZoom < 0 || o.MaxZoom > maxZoom {
		return nil, fmt.Errorf("vectordraw: max zoom %d (want 0..%d)", o.MaxZoom, maxZoom)
	}
	if o.MaxZoom == 0 {
		o.MaxZoom = 12
	}
	if o.Name == "" {
		o.Name = "vectordraw"
	}
	s := &Source{zooms: map[int]*prepared{}}
	s.info = tile.Info{Name: o.Name, Attribution: o.Attribution, TileSize: o.TileSize, MaxZoom: o.MaxZoom}
	if style.Background != "" {
		c, _ := ParseColor(style.Background)
		s.background = premultiply(c, 1)
		s.info.Placeholder = c
	}
	limits := o.Limits
	limits.Attributes = true
	read := map[string]geodata.Data{}
	for i, sl := range style.Layers {
		data, ok := read[sl.File]
		if !ok {
			f, err := files.Open(sl.File)
			if err != nil {
				return nil, fmt.Errorf("vectordraw: layer %d: %w", i, err)
			}
			data, err = geodata.ReadGeoJSON(f, limits)
			f.Close()
			if err != nil {
				return nil, fmt.Errorf("vectordraw: layer %d: %s: %w", i, sl.File, err)
			}
			read[sl.File] = data
		}
		l := layer{width: sl.Width, minZoom: 0, maxZoom: maxZoom}
		if sl.MinZoom != nil {
			l.minZoom = *sl.MinZoom
		}
		if sl.MaxZoom != nil {
			l.maxZoom = *sl.MaxZoom
		}
		if sl.Fill != "" {
			c, _ := ParseColor(sl.Fill)
			l.fill, l.hasFill = premultiply(c, 1), true
		}
		if sl.Stroke != "" {
			c, _ := ParseColor(sl.Stroke)
			l.stroke, l.hasStroke = premultiply(c, 1), true
			if l.width == 0 {
				l.width = 1
			}
		}
		for _, f := range data.Features {
			if !sl.Filter.pass(f.Attributes) {
				continue
			}
			if l.hasFill || l.hasStroke {
				for _, area := range f.Areas {
					rings := make([][]lonLat, 0, len(area))
					for _, ring := range area {
						r := make([]lonLat, len(ring))
						for k, p := range ring {
							r[k] = lonLat{p.Lng, p.Lat}
						}
						rings = append(rings, r)
					}
					l.polys = append(l.polys, rings)
				}
			}
			if l.hasStroke {
				for _, line := range f.Lines {
					r := make([]lonLat, len(line))
					for k, p := range line {
						r[k] = lonLat{p.Lng, p.Lat}
					}
					l.lines = append(l.lines, r)
				}
			}
			if p := sl.Point; p != nil {
				c, _ := ParseColor(p.Color)
				radius, bright := p.Radius, 1.0
				if sc := p.Scale; sc != nil {
					t := sc.at(f.Attributes)
					if sc.Radius != nil {
						radius = sc.Radius[0] + t*(sc.Radius[1]-sc.Radius[0])
					}
					if sc.Brightness != nil {
						bright = sc.Brightness[0] + t*(sc.Brightness[1]-sc.Brightness[0])
					}
				}
				if radius <= 0 || bright <= 0 {
					continue
				}
				pc := premultiply(c, bright)
				for _, at := range f.Places {
					l.dots = append(l.dots, dot{lonLat{at.Lng, at.Lat}, radius, pc})
				}
			}
		}
		s.layers = append(s.layers, l)
	}
	return s, nil
}

// Info implements tile.Source.
func (s *Source) Info() tile.Info { return s.info }

// DiskCacheable tells a tile.Loader not to store drawn tiles on disk.
func (s *Source) DiskCacheable() bool { return false }

type pt struct{ x, y float64 }

type box struct{ x0, y0, x1, y1 float64 }

func boxOf(ps []pt) box {
	b := box{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for _, p := range ps {
		b.x0, b.y0 = min(b.x0, p.x), min(b.y0, p.y)
		b.x1, b.y1 = max(b.x1, p.x), max(b.y1, p.y)
	}
	return b
}

func (b box) touches(o box, dx float64) bool {
	return b.x0+dx <= o.x1 && b.x1+dx >= o.x0 && b.y0 <= o.y1 && b.y1 >= o.y0
}

type path struct {
	pts []pt
	box box
}

type prepLayer struct {
	rings [][]path // per polygon; outer rings turn one way and holes the other
	polyB []box
	lines []path
	dots  []prepDot
}

type prepDot struct {
	x, y, r float64
	c       color.RGBA
}

// prepared is every layer projected into one picture's pixels and
// simplified for it. world is the picture's width, for wrapping.
type prepared struct {
	world  float64
	layers []prepLayer
}

// simplify is Douglas-Peucker: it keeps the points that stand more than
// tol from the line through their kept neighbors.
func simplify(ps []pt, tol float64) []pt {
	if len(ps) < 3 {
		return ps
	}
	keep := make([]bool, len(ps))
	keep[0], keep[len(ps)-1] = true, true
	stack := [][2]int{{0, len(ps) - 1}}
	for len(stack) > 0 {
		a, b := stack[len(stack)-1][0], stack[len(stack)-1][1]
		stack = stack[:len(stack)-1]
		if b-a < 2 {
			continue
		}
		pa, pb := ps[a], ps[b]
		dx, dy := pb.x-pa.x, pb.y-pa.y
		l2 := dx*dx + dy*dy
		worst, at := -1.0, -1
		for i := a + 1; i < b; i++ {
			var d float64
			if l2 == 0 {
				ex, ey := ps[i].x-pa.x, ps[i].y-pa.y
				d = ex*ex + ey*ey
			} else {
				c := (ps[i].x-pa.x)*dy - (ps[i].y-pa.y)*dx
				d = c * c / l2
			}
			if d > worst {
				worst, at = d, i
			}
		}
		if worst > tol*tol {
			keep[at] = true
			stack = append(stack, [2]int{a, at}, [2]int{at, b})
		}
	}
	out := make([]pt, 0, 8)
	for i, k := range keep {
		if k {
			out = append(out, ps[i])
		}
	}
	return out
}

func area2(ps []pt) float64 {
	var a float64
	for i := 0; i+1 < len(ps); i++ {
		a += ps[i].x*ps[i+1].y - ps[i+1].x*ps[i].y
	}
	return a
}

func reverse(ps []pt) {
	for i, j := 0, len(ps)-1; i < j; i, j = i+1, j-1 {
		ps[i], ps[j] = ps[j], ps[i]
	}
}

// prepare projects and simplifies every layer drawn at zoom.
func (s *Source) prepare(zoom int, world float64, project func(lonLat) pt) *prepared {
	p := &prepared{world: world, layers: make([]prepLayer, len(s.layers))}
	proj := func(ring []lonLat) []pt {
		out := make([]pt, len(ring))
		for i, ll := range ring {
			out[i] = project(ll)
		}
		return out
	}
	for li, l := range s.layers {
		if zoom < l.minZoom || zoom > l.maxZoom {
			continue
		}
		pl := &p.layers[li]
		for _, poly := range l.polys {
			var rings []path
			for ri, ring := range poly {
				ps := proj(ring)
				b := boxOf(ps)
				// A ring smaller than the tolerance draws nothing.
				if b.x1-b.x0 < tolerance && b.y1-b.y0 < tolerance {
					if ri == 0 {
						break
					}
					continue
				}
				ps = simplify(ps, tolerance)
				if len(ps) < 4 {
					if ri == 0 {
						break
					}
					continue
				}
				// Winding decides inside from outside, and files do not
				// agree on it: turn every outer ring one way and every
				// hole the other.
				if a := area2(ps); (a < 0) == (ri == 0) {
					reverse(ps)
				}
				rings = append(rings, path{ps, b})
			}
			if len(rings) == 0 {
				continue
			}
			if l.hasFill {
				pl.rings = append(pl.rings, rings)
				pl.polyB = append(pl.polyB, rings[0].box)
			}
			if l.hasStroke {
				pl.lines = append(pl.lines, rings...)
			}
		}
		for _, line := range l.lines {
			ps := simplify(proj(line), tolerance)
			pl.lines = append(pl.lines, path{ps, boxOf(ps)})
		}
		for _, d := range l.dots {
			at := project(d.at)
			pl.dots = append(pl.dots, prepDot{at.x, at.y, d.radius, d.c})
		}
	}
	return p
}

func mercator(world float64) func(lonLat) pt {
	return func(ll lonLat) pt {
		lat := max(-tile.MaxLatitude, min(tile.MaxLatitude, ll.lat))
		y := (1 - math.Asinh(math.Tan(lat*math.Pi/180))/math.Pi) / 2
		return pt{(ll.lon + 180) / 360 * world, y * world}
	}
}

func (s *Source) zoom(z int) *prepared {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.zooms[z]; ok {
		return p
	}
	if len(s.zooms) >= keptZooms {
		for k := range s.zooms {
			delete(s.zooms, k)
			break
		}
	}
	world := float64(s.info.Size()) * math.Exp2(float64(z))
	p := s.prepare(z, world, mercator(world))
	s.zooms[z] = p
	return p
}

// clipper cuts closed rings to a box (Sutherland-Hodgman), reusing its two
// buffers from one ring to the next.
type clipper struct{ a, b []pt }

// ring returns ps, moved dx along x, cut to bx. The cut edges run along
// the box, which callers keep outside the picture. The result is valid
// until the next call.
func (c *clipper) ring(ps []pt, dx float64, bx box) []pt {
	in := c.a[:0]
	for _, p := range ps[:len(ps)-1] {
		in = append(in, pt{p.x + dx, p.y})
	}
	next := c.b[:0]
	for e := range 4 {
		next = next[:0]
		for i, cur := range in {
			prev := in[(i+len(in)-1)%len(in)]
			var ci, pi bool
			switch e {
			case 0:
				ci, pi = cur.x >= bx.x0, prev.x >= bx.x0
			case 1:
				ci, pi = cur.x <= bx.x1, prev.x <= bx.x1
			case 2:
				ci, pi = cur.y >= bx.y0, prev.y >= bx.y0
			default:
				ci, pi = cur.y <= bx.y1, prev.y <= bx.y1
			}
			if ci != pi {
				switch e {
				case 0:
					next = append(next, pt{bx.x0, prev.y + (cur.y-prev.y)*(bx.x0-prev.x)/(cur.x-prev.x)})
				case 1:
					next = append(next, pt{bx.x1, prev.y + (cur.y-prev.y)*(bx.x1-prev.x)/(cur.x-prev.x)})
				case 2:
					next = append(next, pt{prev.x + (cur.x-prev.x)*(bx.y0-prev.y)/(cur.y-prev.y), bx.y0})
				default:
					next = append(next, pt{prev.x + (cur.x-prev.x)*(bx.y1-prev.y)/(cur.y-prev.y), bx.y1})
				}
			}
			if ci {
				next = append(next, cur)
			}
		}
		in, next = next, in
		if len(in) < 3 {
			in = in[:0]
			break
		}
	}
	c.a, c.b = in, next
	return in
}

// clipSegment cuts a segment to a box (Liang-Barsky).
func clipSegment(a, c pt, b box) (pt, pt, bool) {
	t0, t1 := 0.0, 1.0
	dx, dy := c.x-a.x, c.y-a.y
	for _, e := range [4][2]float64{{-dx, a.x - b.x0}, {dx, b.x1 - a.x}, {-dy, a.y - b.y0}, {dy, b.y1 - a.y}} {
		p, q := e[0], e[1]
		if p == 0 {
			if q < 0 {
				return a, c, false
			}
			continue
		}
		r := q / p
		if p < 0 {
			if r > t1 {
				return a, c, false
			}
			t0 = max(t0, r)
		} else {
			if r < t0 {
				return a, c, false
			}
			t1 = min(t1, r)
		}
	}
	return pt{a.x + t0*dx, a.y + t0*dy}, pt{a.x + t1*dx, a.y + t1*dy}, true
}

// render draws the w by h picture whose top-left corner is at (ox, oy) in
// p's pixels.
func (s *Source) render(ctx context.Context, p *prepared, ox, oy float64, w, h int) (*image.RGBA, error) {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	if s.background.A != 0 {
		draw.Draw(dst, dst.Bounds(), image.NewUniform(s.background), image.Point{}, draw.Src)
	}
	// Shapes are drawn three times, a world apart, so that one reaching
	// across the date line shows on both sides of it.
	shifts := [3]float64{0, -p.world, p.world}
	var clip clipper
	for li := range p.layers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pl, l := &p.layers[li], &s.layers[li]
		if len(pl.rings) > 0 {
			// Every polygon of the layer goes into one coverage buffer:
			// where two share an edge their partial coverages add up to
			// whole instead of leaving a hairline.
			const margin = 2
			bounds := box{ox - margin, oy - margin, ox + float64(w) + margin, oy + float64(h) + margin}
			z := newRaster(w, h)
			for _, dx := range shifts {
				for pi, rings := range pl.rings {
					if !pl.polyB[pi].touches(bounds, dx) {
						continue
					}
					for _, ring := range rings {
						if !ring.box.touches(bounds, dx) {
							continue
						}
						out := clip.ring(ring.pts, dx, bounds)
						if len(out) < 3 {
							continue
						}
						z.polygon(out, ox, oy)
					}
				}
			}
			z.blend(dst, l.fill)
		}
		if len(pl.lines) > 0 {
			half := l.width / 2
			reach := half + 1
			edge := box{ox - reach, oy - reach, ox + float64(w) + reach, oy + float64(h) + reach}
			z := newRaster(w, h)
			sides := 8
			if l.width > 4 {
				sides = 16
			}
			ring := make([]pt, sides)
			disc := func(c pt) {
				for k := range ring {
					a := 2 * math.Pi * float64(k) / float64(sides)
					ring[k] = pt{c.x + half*math.Cos(a), c.y + half*math.Sin(a)}
				}
				z.polygon(ring, ox, oy)
			}
			var quad [4]pt
			for _, dx := range shifts {
				for _, line := range pl.lines {
					if !line.box.touches(edge, dx) {
						continue
					}
					for i, q := range line.pts {
						q.x += dx
						// A disc at every point rounds the joins and
						// the ends.
						if q.x >= edge.x0 && q.x <= edge.x1 && q.y >= edge.y0 && q.y <= edge.y1 {
							disc(q)
						}
						if i == 0 {
							continue
						}
						prev := line.pts[i-1]
						prev.x += dx
						a, c, ok := clipSegment(prev, q, edge)
						if !ok {
							continue
						}
						ex, ey := c.x-a.x, c.y-a.y
						length := math.Hypot(ex, ey)
						if length == 0 {
							continue
						}
						nx, ny := -ey/length*half, ex/length*half
						// Wound the same way as the discs, so that
						// overlapping pieces add up rather than cancel.
						quad = [4]pt{{a.x - nx, a.y - ny}, {c.x - nx, c.y - ny}, {c.x + nx, c.y + ny}, {a.x + nx, a.y + ny}}
						z.polygon(quad[:], ox, oy)
					}
				}
			}
			z.blend(dst, l.stroke)
		}
		for _, dx := range shifts {
			for _, d := range pl.dots {
				drawDot(dst, d.x+dx-ox, d.y-oy, d.r, d.c)
			}
		}
	}
	return dst, nil
}

// drawDot blends a disc over dst. Coverage is a function of where the
// pixel is in the world, so two tiles sharing a disc agree along their
// edge.
func drawDot(dst *image.RGBA, cx, cy, r float64, c color.RGBA) {
	b := dst.Bounds()
	reach := r + 1
	if cx+reach < 0 || cy+reach < 0 || cx-reach > float64(b.Dx()) || cy-reach > float64(b.Dy()) {
		return
	}
	x0, x1 := max(0, int(math.Floor(cx-reach))), min(b.Dx()-1, int(math.Ceil(cx+reach)))
	y0, y1 := max(0, int(math.Floor(cy-reach))), min(b.Dy()-1, int(math.Ceil(cy+reach)))
	// A disc narrower than a pixel cannot cover one; scale by its area.
	small := min(1, 4*r*r)
	for y := y0; y <= y1; y++ {
		for x := x0; x <= x1; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			cov := max(0, min(1, r+0.5-d)) * small
			if cov <= 0 {
				continue
			}
			i := dst.PixOffset(x, y)
			px := dst.Pix[i : i+4 : i+4]
			keep := 1 - float64(c.A)/255*cov
			px[0] = uint8(min(255, float64(c.R)*cov+float64(px[0])*keep+0.5))
			px[1] = uint8(min(255, float64(c.G)*cov+float64(px[1])*keep+0.5))
			px[2] = uint8(min(255, float64(c.B)*cov+float64(px[2])*keep+0.5))
			px[3] = uint8(min(255, float64(c.A)*cov+float64(px[3])*keep+0.5))
		}
	}
}

// Tile implements tile.Source. Every tile inside the world is drawn, even
// one no shape reaches; a tile outside the world is tile.ErrNotFound.
func (s *Source) Tile(ctx context.Context, id tile.ID) (image.Image, error) {
	if id.Z < 0 || id.Z > maxZoom {
		return nil, tile.ErrNotFound
	}
	n := 1 << uint(id.Z)
	if id.X < 0 || id.Y < 0 || id.X >= n || id.Y >= n {
		return nil, tile.ErrNotFound
	}
	ts := s.info.Size()
	return s.render(ctx, s.zoom(id.Z), float64(id.X)*float64(ts), float64(id.Y)*float64(ts), ts, ts)
}

// TileData implements tile.DataSource: the tile as a PNG.
func (s *Source) TileData(ctx context.Context, id tile.ID) ([]byte, error) {
	img, err := s.Tile(ctx, id)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Equirect draws the whole Earth in plain latitude and longitude, width by
// height pixels, straight from the shapes, so the polar caps are drawn and
// not stretched from the edge of a Mercator tile. Layers are those of
// zoom 0.
func (s *Source) Equirect(ctx context.Context, width, height int) (image.Image, error) {
	if width < 1 || height < 1 || width > 1<<15 || height > 1<<15 {
		return nil, fmt.Errorf("vectordraw: equirect %d by %d", width, height)
	}
	w, h := float64(width), float64(height)
	p := s.prepare(0, w, func(ll lonLat) pt {
		return pt{(ll.lon + 180) / 360 * w, (90 - ll.lat) / 180 * h}
	})
	return s.render(ctx, p, 0, 0, width, height)
}
