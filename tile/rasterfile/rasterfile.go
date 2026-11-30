// Package rasterfile serves large georeferenced pictures on disk as map
// tiles: one picture of the whole Earth, a picture with stated bounds, or
// several that tile together. Pictures are in plain latitude and longitude
// (equirectangular, also called plate carrée); tiles come out in Web
// Mercator, averaged where the picture is being shrunk and interpolated
// where it is being enlarged.
//
// # Memory
//
// Go's image decoders hold a whole decoded picture in memory, so that is
// the unit of cost. While a picture is in use it costs its decoded size
// (4 bytes a pixel for most PNG and TIFF files, about 1.5 for a typical
// JPEG) plus 0.42 bytes a pixel for its two finest reduced copies. A
// 21,600 by 10,800 JPEG is about 0.5 GB, a 21,600 by 21,600 PNG about
// 2 GB. At most Options.Keep pictures are held this way at once, one by
// default, however many the source has. Each picture that has been read
// also keeps reduced copies from one eighth size down, 0.08 bytes a pixel
// (39 MB for 21,600 by 21,600), for as long as the source is open; tiles
// that shrink a picture sixteen times or more are drawn from those alone.
// Such tiles are slightly soft north to south above about 70 degrees,
// where a Mercator pixel is far wider than it is tall.
//
// Reading a picture is the slow part: a tile that needs one not currently
// held decodes the whole file. Ask for tiles in an order that stays with
// one picture, or raise Keep.
//
// Options.MaxPixels refuses a larger picture before it is decoded.
package rasterfile

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // decoders for the pictures a source reads
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync"

	_ "golang.org/x/image/tiff"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/resample"
)

const (
	// DefaultMaxPixels admits a 21,600 by 21,600 picture with room to
	// spare and refuses one that would decode to more than about 4 GB.
	DefaultMaxPixels = 1 << 30

	// coarseSkip is how many of a picture's finest levels are dropped from
	// the copy kept for the life of the source.
	coarseSkip = 3

	maxZoom = 24
)

// Picture is one file and the box it covers. A zero box means the whole
// Earth: latitude 90 to -90 top to bottom, longitude -180 to 180 left to
// right. East may run past 180, up to West + 360, for a picture that
// crosses the date line.
type Picture struct {
	Path                     string
	South, West, North, East float64
}

// Options describes a Source.
type Options struct {
	// Name keys ntmaps' caches. Empty means the first file's base name.
	Name        string
	Attribution string

	// TileSize is the edge of the tiles served. Zero means 256.
	TileSize int

	// MaxZoom is the deepest zoom Info reports. Zero means the zoom at
	// which a tile pixel is no larger than the finest picture's pixel.
	// Deeper tiles are still drawn, by interpolation.
	MaxZoom int

	// MaxPixels refuses a picture with more pixels. Zero means
	// DefaultMaxPixels.
	MaxPixels int64

	// Keep is how many pictures are held at full resolution at once. Zero
	// means 1. Raising it trades memory for not re-reading pictures when
	// tiles alternate between them.
	Keep int

	// Placeholder is Info's fill for tiles outside every picture. Nil
	// means tile.DefaultPlaceholder.
	Placeholder color.Color
}

type picture struct {
	Picture
	w, h   int
	coarse *resample.Image // nil until the picture is first read
}

// Source serves tiles from pictures on disk. It is safe for concurrent
// use; tiles that need a picture at full resolution are drawn one at a
// time.
type Source struct {
	info tile.Info
	opts Options
	pics []*picture

	mu    sync.RWMutex
	full  map[int]*list.Element // of *loaded, by picture index
	order *list.List            // front is most recently used
	loads int                   // pictures decoded, for tests and reports
}

type loaded struct {
	index int
	img   *resample.Image
}

// Open reads each picture's size, without decoding it, and returns a
// Source over them. Pictures must not overlap.
func Open(pictures []Picture, o Options) (*Source, error) {
	if len(pictures) == 0 {
		return nil, errors.New("rasterfile: no pictures")
	}
	if o.TileSize == 0 {
		o.TileSize = 256
	}
	if o.TileSize < 16 || o.TileSize > tile.MaxTileEdge {
		return nil, fmt.Errorf("rasterfile: tile size %d (want 16..%d)", o.TileSize, tile.MaxTileEdge)
	}
	if o.MaxPixels <= 0 {
		o.MaxPixels = DefaultMaxPixels
	}
	if o.Keep <= 0 {
		o.Keep = 1
	}
	if o.MaxZoom < 0 || o.MaxZoom > maxZoom {
		return nil, fmt.Errorf("rasterfile: max zoom %d (want 0..%d)", o.MaxZoom, maxZoom)
	}
	s := &Source{opts: o, full: map[int]*list.Element{}, order: list.New()}
	finest := math.Inf(1) // degrees a pixel
	for _, p := range pictures {
		if p.South == 0 && p.West == 0 && p.North == 0 && p.East == 0 {
			p.South, p.West, p.North, p.East = -90, -180, 90, 180
		}
		if math.IsNaN(p.South+p.West+p.North+p.East) || p.South < -90 || p.North > 90 || p.South >= p.North ||
			p.West < -180 || p.West >= 180 || p.East <= p.West || p.East > p.West+360 {
			return nil, fmt.Errorf("rasterfile: %s: bounds south %v west %v north %v east %v", p.Path, p.South, p.West, p.North, p.East)
		}
		f, err := os.Open(p.Path)
		if err != nil {
			return nil, fmt.Errorf("rasterfile: %w", err)
		}
		c, _, err := image.DecodeConfig(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("rasterfile: %s: %w", p.Path, err)
		}
		if c.Width <= 0 || c.Height <= 0 || int64(c.Width)*int64(c.Height) > o.MaxPixels {
			return nil, fmt.Errorf("rasterfile: %s: %d by %d pixels is over the limit of %d", p.Path, c.Width, c.Height, o.MaxPixels)
		}
		for _, q := range s.pics {
			if overlap(p, q.Picture) {
				return nil, fmt.Errorf("rasterfile: %s overlaps %s", p.Path, q.Path)
			}
		}
		s.pics = append(s.pics, &picture{Picture: p, w: c.Width, h: c.Height})
		finest = min(finest, (p.East-p.West)/float64(c.Width), (p.North-p.South)/float64(c.Height))
	}
	if o.Name == "" {
		o.Name = filepath.Base(pictures[0].Path)
	}
	if o.MaxZoom == 0 {
		z := math.Ceil(math.Log2(360 / (float64(o.TileSize) * finest)))
		o.MaxZoom = int(max(1, min(maxZoom, z)))
	}
	s.info = tile.Info{Name: o.Name, Attribution: o.Attribution, TileSize: o.TileSize, MaxZoom: o.MaxZoom, Placeholder: o.Placeholder}
	return s, nil
}

// overlap reports whether two boxes share area, allowing for a hair of
// rounding where they are meant to touch.
func overlap(a, b Picture) bool {
	const eps = 1e-9
	if a.South >= b.North-eps || b.South >= a.North-eps {
		return false
	}
	for _, shift := range []float64{-360, 0, 360} {
		if a.West+shift < b.East-eps && b.West < a.East+shift-eps {
			return true
		}
	}
	return false
}

// Info implements tile.Source.
func (s *Source) Info() tile.Info { return s.info }

// DiskCacheable tells a tile.Loader not to copy tiles drawn from local
// files into its disk cache.
func (s *Source) DiskCacheable() bool { return false }

// Loads is how many times a picture has been decoded so far.
func (s *Source) Loads() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loads
}

// load returns picture i at full resolution, decoding it and dropping the
// least recently used one when Keep are already held. s.mu must be held
// for writing.
func (s *Source) load(i int) (*resample.Image, error) {
	if e, ok := s.full[i]; ok {
		s.order.MoveToFront(e)
		return e.Value.(*loaded).img, nil
	}
	for s.order.Len() >= s.opts.Keep {
		last := s.order.Back()
		delete(s.full, last.Value.(*loaded).index)
		s.order.Remove(last)
	}
	p := s.pics[i]
	f, err := os.Open(p.Path)
	if err != nil {
		return nil, fmt.Errorf("rasterfile: %w", err)
	}
	defer f.Close()
	// The size is checked again: the file may have changed since Open.
	c, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, fmt.Errorf("rasterfile: %s: %w", p.Path, err)
	}
	if c.Width != p.w || c.Height != p.h {
		return nil, fmt.Errorf("rasterfile: %s changed size since it was opened", p.Path)
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, fmt.Errorf("rasterfile: %w", err)
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("rasterfile: %s: %w", p.Path, err)
	}
	if b := img.Bounds(); b.Dx() != p.w || b.Dy() != p.h {
		return nil, fmt.Errorf("rasterfile: %s decoded to %d by %d, not %d by %d", p.Path, b.Dx(), b.Dy(), p.w, p.h)
	}
	s.loads++
	m := resample.New(img, p.East-p.West == 360)
	if p.coarse == nil {
		p.coarse = m.Coarse(coarseSkip)
	}
	s.full[i] = s.order.PushFront(&loaded{index: i, img: m})
	return m, nil
}

// grid is the sample positions of one picture to draw: columns at lons,
// rows at lats, each sample covering dlon by dlats[row] degrees. Every sub
// by sub block of samples is one output pixel.
type grid struct {
	w, h, sub int
	lons      []float64
	lats      []float64
	dlon      float64
	dlats     []float64
}

// span is the run of a picture's samples along one axis.
type span struct {
	idx []int     // sample indices inside the picture
	pos []float64 // their positions in the picture's pixels
}

func (p *picture) columns(g *grid) span {
	var s span
	width := p.East - p.West
	for i, lon := range g.lons {
		for lon < p.West {
			lon += 360
		}
		for lon >= p.West+360 {
			lon -= 360
		}
		if lon < p.East {
			s.idx = append(s.idx, i)
			s.pos = append(s.pos, (lon-p.West)/width*float64(p.w))
		}
	}
	return s
}

func (p *picture) rows(g *grid) span {
	var s span
	height := p.North - p.South
	for j, lat := range g.lats {
		if lat >= p.South && (lat < p.North || (lat == p.North && p.North == 90)) {
			s.idx = append(s.idx, j)
			s.pos = append(s.pos, (p.North-lat)/height*float64(p.h))
		}
	}
	return s
}

// draw renders g. Pixels no picture covers stay transparent.
func (s *Source) draw(ctx context.Context, g *grid) (*image.RGBA, error) {
	acc := make([]float32, g.w*g.h*4)
	for i, p := range s.pics {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cols, rows := p.columns(g), p.rows(g)
		if len(cols.idx) == 0 || len(rows.idx) == 0 {
			continue
		}
		fw := g.dlon / (p.East - p.West) * float64(p.w)
		yscale := float64(p.h) / (p.North - p.South)
		pass := func(m *resample.Image) {
			for rj, j := range rows.idx {
				fh := g.dlats[j] * yscale
				o := (j / g.sub) * g.w * 4
				for ci, i := range cols.idx {
					c := m.At(cols.pos[ci], rows.pos[rj], fw, fh)
					q := o + (i/g.sub)*4
					acc[q] += float32(c.R)
					acc[q+1] += float32(c.G)
					acc[q+2] += float32(c.B)
					acc[q+3] += float32(c.A)
				}
			}
		}
		// The reduced copy serves any footprint at least twice as wide as
		// its finest pixel; anything finer needs the picture itself. The
		// width decides, though Mercator rows near the poles are much
		// shorter than they are wide: judging by height would send every
		// low-zoom tile back to every picture for its top few rows.
		s.mu.RLock()
		coarse := p.coarse
		s.mu.RUnlock()
		if coarse != nil && fw >= float64(2*coarse.Finest()) {
			pass(coarse)
			continue
		}
		s.mu.Lock()
		m, err := s.load(i)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if fw >= float64(2*p.coarse.Finest()) {
			m = p.coarse
		}
		// Held while drawing so the picture is not dropped mid-pass and
		// only one full-resolution pass runs at a time.
		pass(m)
		s.mu.Unlock()
	}
	out := image.NewRGBA(image.Rect(0, 0, g.w, g.h))
	n := float32(g.sub * g.sub)
	for i, v := range acc {
		out.Pix[i] = uint8(max(0, min(255, v/n+0.5)))
	}
	return out, nil
}

// touching counts the pictures a box of samples reaches.
func (s *Source) touching(g *grid) int {
	n := 0
	for _, p := range s.pics {
		if len(p.columns(g).idx) > 0 && len(p.rows(g).idx) > 0 {
			n++
		}
	}
	return n
}

func (s *Source) tileGrid(id tile.ID, sub int) *grid {
	ts := s.info.Size()
	world := float64(ts) * math.Exp2(float64(id.Z))
	n := ts * sub
	g := &grid{w: ts, h: ts, sub: sub, lons: make([]float64, n), lats: make([]float64, n), dlats: make([]float64, n)}
	g.dlon = 360 / world / float64(sub)
	for i := range n {
		px := float64(id.X*ts) + (float64(i)+0.5)/float64(sub)
		py := float64(id.Y*ts) + (float64(i)+0.5)/float64(sub)
		g.lons[i] = px/world*360 - 180
		phi := math.Atan(math.Sinh(math.Pi * (1 - 2*py/world)))
		g.lats[i] = phi * 180 / math.Pi
		// Mercator rows shrink toward the poles by the cosine of the
		// latitude.
		g.dlats[i] = g.dlon * math.Cos(phi)
	}
	return g
}

// Tile implements tile.Source. A tile outside the world is
// tile.ErrNotFound; one inside the world but outside every picture is
// transparent.
func (s *Source) Tile(ctx context.Context, id tile.ID) (image.Image, error) {
	if id.Z < 0 || id.Z > maxZoom {
		return nil, tile.ErrNotFound
	}
	n := 1 << uint(id.Z)
	if id.X < 0 || id.Y < 0 || id.X >= n || id.Y >= n {
		return nil, tile.ErrNotFound
	}
	g := s.tileGrid(id, 1)
	// Where pictures meet inside a tile, each pixel is drawn as four
	// samples so that one straddling the seam takes from both sides.
	if s.touching(g) > 1 {
		g = s.tileGrid(id, 2)
	}
	return s.draw(ctx, g)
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
// height pixels, including the polar caps that tiles cannot show.
func (s *Source) Equirect(ctx context.Context, width, height int) (image.Image, error) {
	if width < 1 || height < 1 || width > 1<<15 || height > 1<<15 {
		return nil, fmt.Errorf("rasterfile: equirect %d by %d", width, height)
	}
	sub := 1
	if len(s.pics) > 1 {
		sub = 2
	}
	g := &grid{w: width, h: height, sub: sub, dlon: 360 / float64(width*sub)}
	g.lons = make([]float64, width*sub)
	for i := range g.lons {
		g.lons[i] = -180 + (float64(i)+0.5)*g.dlon
	}
	dlat := 180 / float64(height*sub)
	g.lats = make([]float64, height*sub)
	g.dlats = make([]float64, height*sub)
	for j := range g.lats {
		g.lats[j] = 90 - (float64(j)+0.5)*dlat
		g.dlats[j] = dlat
	}
	return s.draw(ctx, g)
}
