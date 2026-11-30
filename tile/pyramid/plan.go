// Package pyramid bakes an offline tile pyramid: it selects the tiles a
// Plan describes, fetches them from any tile.DataSource, and writes a
// PMTiles archive with a provenance file that a later check verifies
// without a network.
//
// A Plan can keep a small block of tiles around one focus point at every
// zoom, which is all a camera falling toward that point ever sees, and it
// can keep plain boxes at zoom ranges.
//
// The caller is responsible for the terms of the source it points this at.
// Many public tile servers forbid bulk downloads; the defaults here are
// gentle, but gentle is not the same as permitted.
package pyramid

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"nimbleterminal.dev/ntmaps/tile"
)

const (
	// MaxZoom is the deepest zoom a Plan may name.
	MaxZoom = 24

	// DefaultSpan is the side, in tiles, of a focus block.
	DefaultSpan = 4

	// DefaultMaxTiles bounds a Plan whose MaxTiles is zero. The archive
	// writer holds every tile in memory, so the bound is also a memory
	// bound: at 20 kB a tile it is about 2 GB.
	DefaultMaxTiles = 100_000

	// HardMaxTiles is the most a Plan's MaxTiles may be. It stays inside
	// what this module's own PMTiles reader will open.
	HardMaxTiles = 250_000
)

// ErrPlan is wrapped by every error that a Plan itself is wrong.
var ErrPlan = errors.New("pyramid: invalid plan")

// Focus keeps a Span by Span block of tiles around a point at every zoom
// from MinZoom to MaxZoom. Each level's block covers half the width of the
// one above, so the pyramid narrows onto the point. Where a level has
// fewer than Span tiles across, it keeps the whole level.
type Focus struct {
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	MinZoom int     `json:"min_zoom"`
	MaxZoom int     `json:"max_zoom"`
	// Span is the block's side in tiles. Zero means DefaultSpan.
	Span int `json:"span,omitempty"`
}

// Box keeps every tile touching a latitude and longitude box at every zoom
// from MinZoom to MaxZoom. West greater than East crosses the date line.
type Box struct {
	South   float64 `json:"south"`
	West    float64 `json:"west"`
	North   float64 `json:"north"`
	East    float64 `json:"east"`
	MinZoom int     `json:"min_zoom"`
	MaxZoom int     `json:"max_zoom"`
}

// Plan says which tiles to keep: a focus pyramid, boxes, or both. Tiles
// named more than once are kept once.
type Plan struct {
	Name  string `json:"name,omitempty"`
	Focus *Focus `json:"focus,omitempty"`
	Boxes []Box  `json:"boxes,omitempty"`
	// MaxTiles refuses a larger plan. Zero means DefaultMaxTiles.
	MaxTiles int `json:"max_tiles,omitempty"`
}

// ZoomCount is how many tiles a plan keeps at one zoom.
type ZoomCount struct {
	Zoom  int `json:"zoom"`
	Tiles int `json:"tiles"`
}

// Summary is what a plan will fetch, known before anything is fetched.
type Summary struct {
	Tiles   int         `json:"tiles"`
	PerZoom []ZoomCount `json:"per_zoom"`
}

// EstimateBytes is a size for the archive at an assumed average tile size.
// It is an estimate: imagery over open water compresses to almost nothing
// and identical tiles are stored once.
func (s Summary) EstimateBytes(bytesPerTile int64) int64 {
	return int64(s.Tiles) * max(bytesPerTile, 0)
}

// rect is a block of tiles at one zoom. Columns run w tiles east from x0,
// wrapping around the world; rows run h tiles south from y0.
type rect struct{ z, x0, y0, w, h int }

func finite(v ...float64) bool {
	for _, f := range v {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
	}
	return true
}

func checkZooms(what string, lo, hi int) error {
	if lo < 0 || hi > MaxZoom || lo > hi {
		return fmt.Errorf("%w: %s zooms %d..%d (want 0 <= min <= max <= %d)", ErrPlan, what, lo, hi, MaxZoom)
	}
	return nil
}

// Validate reports the first thing wrong with the plan.
func (p Plan) Validate() error {
	if p.Focus == nil && len(p.Boxes) == 0 {
		return fmt.Errorf("%w: neither a focus nor a box", ErrPlan)
	}
	if p.MaxTiles < 0 || p.MaxTiles > HardMaxTiles {
		return fmt.Errorf("%w: max_tiles %d (want 0..%d)", ErrPlan, p.MaxTiles, HardMaxTiles)
	}
	if f := p.Focus; f != nil {
		if !finite(f.Lat, f.Lon) || f.Lat < -90 || f.Lat > 90 || f.Lon < -180 || f.Lon > 180 {
			return fmt.Errorf("%w: focus %v, %v", ErrPlan, f.Lat, f.Lon)
		}
		if err := checkZooms("focus", f.MinZoom, f.MaxZoom); err != nil {
			return err
		}
		if f.Span < 0 || f.Span > 1024 {
			return fmt.Errorf("%w: focus span %d (want 1..1024)", ErrPlan, f.Span)
		}
	}
	for i, b := range p.Boxes {
		what := fmt.Sprintf("box %d", i)
		if !finite(b.South, b.West, b.North, b.East) ||
			b.South < -90 || b.North > 90 || b.South >= b.North ||
			b.West < -180 || b.West > 180 || b.East < -180 || b.East > 180 || b.West == b.East {
			return fmt.Errorf("%w: %s bounds south %v west %v north %v east %v", ErrPlan, what, b.South, b.West, b.North, b.East)
		}
		if err := checkZooms(what, b.MinZoom, b.MaxZoom); err != nil {
			return err
		}
	}
	return nil
}

// tileXY is a coordinate in tile units at zoom z.
func tileXY(lat, lon float64, z int) (x, y float64) {
	x, y, _ = tile.Project(lat, lon, z, 1)
	return x, y
}

func (f Focus) rect(z int) rect {
	n := 1 << uint(z)
	span := f.Span
	if span == 0 {
		span = DefaultSpan
	}
	if span >= n {
		return rect{z: z, w: n, h: n}
	}
	fx, fy := tileXY(f.Lat, f.Lon, z)
	// The block whose middle is nearest the point: for an even span the
	// point's nearest tile corner is the block's center, for an odd span
	// the point's own tile is the middle tile.
	half := float64(span)/2 - 0.5
	x0 := int(math.Floor(fx - half))
	y0 := int(math.Floor(fy - half))
	x0 = ((x0 % n) + n) % n
	y0 = max(0, min(n-span, y0))
	return rect{z: z, x0: x0, y0: y0, w: span, h: span}
}

func (b Box) rect(z int) rect {
	n := 1 << uint(z)
	xw, yn := tileXY(b.North, b.West, z)
	xe, ys := tileXY(b.South, b.East, z)
	x0 := min(n-1, int(math.Floor(xw)))
	x1 := max(0, int(math.Ceil(xe))-1)
	y0 := min(n-1, int(math.Floor(yn)))
	y1 := max(y0, min(n-1, int(math.Ceil(ys))-1))
	w := x1 - x0 + 1
	if b.West > b.East {
		w = n - x0 + x1 + 1
	}
	w = max(1, min(n, w))
	return rect{z: z, x0: x0, y0: y0, w: w, h: y1 - y0 + 1}
}

func (p Plan) rects() []rect {
	var out []rect
	if f := p.Focus; f != nil {
		for z := f.MinZoom; z <= f.MaxZoom; z++ {
			out = append(out, f.rect(z))
		}
	}
	for _, b := range p.Boxes {
		for z := b.MinZoom; z <= b.MaxZoom; z++ {
			out = append(out, b.rect(z))
		}
	}
	return out
}

// upper is the plan's tile count before tiles named twice are merged.
func (p Plan) upper() int64 {
	var n int64
	for _, r := range p.rects() {
		n += int64(r.w) * int64(r.h)
	}
	return n
}

// Tiles lists the plan's tiles once each, ordered by zoom, then column,
// then row. It fails rather than build a list over the plan's MaxTiles;
// the limit is applied before tiles named twice are merged.
func (p Plan) Tiles() ([]tile.ID, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	limit := p.MaxTiles
	if limit == 0 {
		limit = DefaultMaxTiles
	}
	// Counting before listing keeps a careless box at zoom 24 from
	// allocating anything.
	if n := p.upper(); n > int64(limit) {
		return nil, fmt.Errorf("%w: %d tiles is over the limit of %d", ErrPlan, n, limit)
	}
	seen := make(map[tile.ID]struct{})
	for _, r := range p.rects() {
		n := 1 << uint(r.z)
		for i := range r.w {
			x := (r.x0 + i) % n
			for j := range r.h {
				seen[tile.ID{Z: r.z, X: x, Y: r.y0 + j}] = struct{}{}
			}
		}
	}
	ids := make([]tile.ID, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ids[i], ids[j]
		if a.Z != b.Z {
			return a.Z < b.Z
		}
		if a.X != b.X {
			return a.X < b.X
		}
		return a.Y < b.Y
	})
	return ids, nil
}

// Summary counts the plan's tiles per zoom.
func (p Plan) Summary() (Summary, error) {
	ids, err := p.Tiles()
	if err != nil {
		return Summary{}, err
	}
	return summarize(ids), nil
}

func summarize(ids []tile.ID) Summary {
	s := Summary{Tiles: len(ids)}
	for _, id := range ids {
		if n := len(s.PerZoom); n == 0 || s.PerZoom[n-1].Zoom != id.Z {
			s.PerZoom = append(s.PerZoom, ZoomCount{Zoom: id.Z})
		}
		s.PerZoom[len(s.PerZoom)-1].Tiles++
	}
	return s
}
