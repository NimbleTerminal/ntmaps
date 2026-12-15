// Package latlongrid serves a tile grid published in plain latitude and
// longitude (EPSG:4326, CRS:84) as Web Mercator tiles. Some government
// services publish only such a grid, which tile.WMTS and tile.OGCTiles
// refuse with tile.ErrUnsupportedCRS; this fetches the grid tiles under
// each Mercator tile and resamples them.
//
// The grid is described, not discovered: level 0 has tiles Span degrees on
// a side with the first at longitude -180, latitude 90, and each level
// halves the span. Span 180 is the OGC WorldCRS84Quad grid (two tiles side
// by side at level 0); NASA GIBS uses 288. The tiles themselves come from
// any tile.DataSource asked for ID{Z: level, X: column, Y: row}: a
// tile.Provider with a {z}/{y}/{x} URL, or a tile.WMTS with its URL
// template, TileMatrixSet and MatrixIDs filled in by hand.
package latlongrid

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"sync"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/resample"
)

// Options describes the grid and the tiles to make from it.
type Options struct {
	// Name keys ntmaps' caches. Empty means the grid's name with
	// "+mercator" and the span, levels and tile sizes, so that the same
	// grid read another way does not share cached tiles. A Name given
	// here must change with them too.
	Name string
	// Attribution is the credit. Empty means the grid's.
	Attribution string

	// Span is the side of a level 0 tile in degrees. Zero means 180.
	Span float64
	// MinLevel and MaxLevel are the grid's shallowest and deepest levels.
	MinLevel, MaxLevel int
	// GridTileSize is the edge of the grid's tiles in pixels. Zero means
	// 256. A tile of another size is an error.
	GridTileSize int

	// TileSize is the edge of the Mercator tiles served. Zero means 256.
	TileSize int

	// Loader fetches grid tiles through its disk cache. Nil asks the grid
	// directly. Either way the most recent grid tiles are kept decoded in
	// memory, since neighboring Mercator tiles share them.
	Loader *tile.Loader
	// Keep is how many decoded grid tiles are held. Zero means 64.
	Keep int
}

// Source serves Mercator tiles from a latitude and longitude grid. It is
// safe for concurrent use.
//
// One Mercator tile needs the grid tiles under it: usually two to six, up
// to about twelve near the poles. A bulk download's rate limit counts
// Mercator tiles, so set it with that in mind.
type Source struct {
	grid tile.DataSource
	o    Options
	info tile.Info

	mu    sync.Mutex
	held  map[tile.ID]*list.Element
	order *list.List
}

type heldTile struct {
	id  tile.ID
	img image.Image // nil for a tile the grid does not have
}

// New returns a Source over grid.
func New(grid tile.DataSource, o Options) (*Source, error) {
	if grid == nil || !tile.Fetchable(grid) {
		return nil, tile.ErrNoSource
	}
	if o.Span == 0 {
		o.Span = 180
	}
	if math.IsNaN(o.Span) || o.Span < 1 || o.Span > 360 {
		return nil, fmt.Errorf("latlongrid: span %v degrees (want 1..360)", o.Span)
	}
	if o.MinLevel < 0 || o.MaxLevel < o.MinLevel || o.MaxLevel > 24 {
		return nil, fmt.Errorf("latlongrid: levels %d..%d (want 0 <= min <= max <= 24)", o.MinLevel, o.MaxLevel)
	}
	if o.GridTileSize == 0 {
		o.GridTileSize = 256
	}
	if o.TileSize == 0 {
		o.TileSize = 256
	}
	for _, size := range []int{o.GridTileSize, o.TileSize} {
		if size < 16 || size > tile.MaxTileEdge {
			return nil, fmt.Errorf("latlongrid: tile size %d (want 16..%d)", size, tile.MaxTileEdge)
		}
	}
	if o.Keep <= 0 {
		o.Keep = 64
	}
	gi := grid.Info()
	if o.Name == "" {
		// The name keys caches, so it carries everything that decides a
		// tile's picture: the same grid read another way is other tiles.
		o.Name = fmt.Sprintf("%s+mercator-%g-%d-%d-%d-%d", gi.Name, o.Span, o.MinLevel, o.MaxLevel, o.GridTileSize, o.TileSize)
	}
	if o.Attribution == "" {
		o.Attribution = gi.Attribution
	}
	s := &Source{grid: grid, o: o, held: map[tile.ID]*list.Element{}, order: list.New()}
	// The zoom whose pixels are about the size of the deepest level's.
	z := math.Round(math.Log2(360 / (float64(o.TileSize) * s.resolution(o.MaxLevel))))
	s.info = tile.Info{Name: o.Name, Attribution: o.Attribution, TileSize: o.TileSize, MaxZoom: int(max(1, min(24, z))), Placeholder: gi.Placeholder}
	return s, nil
}

// Info implements tile.Source.
func (s *Source) Info() tile.Info { return s.info }

// resolution is degrees per pixel at a level.
func (s *Source) resolution(level int) float64 {
	return s.o.Span / math.Exp2(float64(level)) / float64(s.o.GridTileSize)
}

// size is the grid's columns and rows at a level.
func (s *Source) size(level int) (cols, rows int) {
	span := s.o.Span / math.Exp2(float64(level))
	return int(math.Ceil(360/span - 1e-9)), int(math.Ceil(180/span - 1e-9))
}

// gridTile returns a decoded grid tile, or nil when the grid does not have
// it.
func (s *Source) gridTile(ctx context.Context, id tile.ID) (image.Image, error) {
	s.mu.Lock()
	if e, ok := s.held[id]; ok {
		s.order.MoveToFront(e)
		img := e.Value.(*heldTile).img
		s.mu.Unlock()
		return img, nil
	}
	s.mu.Unlock()
	var data []byte
	var err error
	if s.o.Loader != nil {
		data, err = s.o.Loader.FetchData(ctx, s.grid, id)
	} else {
		data, err = s.grid.TileData(ctx, id)
	}
	var img image.Image
	switch {
	case errors.Is(err, tile.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		if img, err = tile.Decode(data); err != nil {
			return nil, fmt.Errorf("latlongrid: grid tile %d/%d/%d: %w", id.Z, id.X, id.Y, err)
		}
		if b := img.Bounds(); b.Dx() != s.o.GridTileSize || b.Dy() != s.o.GridTileSize {
			return nil, fmt.Errorf("latlongrid: grid tile %d/%d/%d is %d by %d, want %d", id.Z, id.X, id.Y, b.Dx(), b.Dy(), s.o.GridTileSize)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.held[id]; !ok {
		s.held[id] = s.order.PushFront(&heldTile{id, img})
		for s.order.Len() > s.o.Keep {
			last := s.order.Back()
			delete(s.held, last.Value.(*heldTile).id)
			s.order.Remove(last)
		}
	}
	return img, nil
}

// Tile implements tile.Source. Where the grid has no tile the result is
// transparent; when it has none of the tiles under this one the result is
// tile.ErrNotFound.
func (s *Source) Tile(ctx context.Context, id tile.ID) (image.Image, error) {
	if id.Z < 0 || id.Z > 24 {
		return nil, tile.ErrNotFound
	}
	n := 1 << uint(id.Z)
	if id.X < 0 || id.Y < 0 || id.X >= n || id.Y >= n {
		return nil, tile.ErrNotFound
	}
	ts, gts := s.o.TileSize, s.o.GridTileSize
	world := float64(ts) * float64(n)
	dlon := 360 / world

	// The shallowest level at least as sharp as this tile's pixels, so
	// the grid is shrunk by less than two; deeper zooms than the grid
	// holds enlarge its deepest level.
	level := s.o.MinLevel
	for level < s.o.MaxLevel && s.resolution(level) > dlon {
		level++
	}
	res := s.resolution(level)
	cols, rows := s.size(level)
	wraps := math.Abs(float64(cols)*float64(gts)*res-360) < 1e-6

	north, west := tile.Unproject(float64(id.X*ts), float64(id.Y*ts), id.Z, ts)
	south, _ := tile.Unproject(float64(id.X*ts), float64((id.Y+1)*ts), id.Z, ts)
	east := west + dlon*float64(ts)
	// One grid pixel of margin all round feeds the interpolation.
	px := func(lon float64) float64 { return (lon + 180) / res }
	py := func(lat float64) float64 { return (90 - lat) / res }
	c0 := int(math.Floor((px(west) - 1) / float64(gts)))
	c1 := int(math.Floor((px(east) + 1) / float64(gts)))
	r0 := max(0, int(math.Floor((py(north)-1)/float64(gts))))
	r1 := min(rows-1, int(math.Floor((py(south)+1)/float64(gts))))
	if !wraps {
		c0, c1 = max(0, c0), min(cols-1, c1)
	}
	if c1 < c0 || r1 < r0 || (c1-c0+1)*(r1-r0+1) > 64 {
		return nil, tile.ErrNotFound
	}

	mosaic := image.NewRGBA(image.Rect(0, 0, (c1-c0+1)*gts, (r1-r0+1)*gts))
	found := false
	for r := r0; r <= r1; r++ {
		for c := c0; c <= c1; c++ {
			img, err := s.gridTile(ctx, tile.ID{Z: level, X: ((c % cols) + cols) % cols, Y: r})
			if err != nil {
				return nil, err
			}
			if img == nil {
				continue
			}
			found = true
			at := image.Rect((c-c0)*gts, (r-r0)*gts, (c-c0+1)*gts, (r-r0+1)*gts)
			draw.Draw(mosaic, at, img, img.Bounds().Min, draw.Src)
		}
	}
	if !found {
		return nil, tile.ErrNotFound
	}

	// A grid whose tiles do not divide the world evenly overhangs it to
	// the east and south with nothing. Cropping to the world makes samples
	// at its edge repeat the last real pixel instead of fading into that.
	ox, oy := float64(c0*gts), float64(r0*gts)
	inWorld := image.Rect(math.MinInt32, 0, math.MaxInt32, int(math.Round(180/res))-r0*gts)
	if !wraps {
		inWorld.Min.X, inWorld.Max.X = 0, int(math.Round(360/res))-c0*gts
	}
	crop := mosaic.SubImage(inWorld).(*image.RGBA)
	if crop.Bounds().Empty() {
		return nil, tile.ErrNotFound
	}
	ox += float64(crop.Bounds().Min.X)
	oy += float64(crop.Bounds().Min.Y)
	m := resample.New(crop, false)
	out := image.NewRGBA(image.Rect(0, 0, ts, ts))
	fw := dlon / res
	for j := range ts {
		y := float64(id.Y*ts) + float64(j) + 0.5
		phi := math.Atan(math.Sinh(math.Pi * (1 - 2*y/world)))
		gy := py(phi*180/math.Pi) - oy
		fh := fw * math.Cos(phi)
		for i := range ts {
			lon := west + (float64(i)+0.5)*dlon
			out.SetRGBA(i, j, m.At(px(lon)-ox, gy, fw, fh))
		}
	}
	return out, nil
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
