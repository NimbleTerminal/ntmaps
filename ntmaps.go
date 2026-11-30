package ntmaps

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"reflect"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	picture "nimbleterminal.dev/ntpicture"

	"nimbleterminal.dev/ntmaps/geocode"
	"nimbleterminal.dev/ntmaps/tile"
)

// RenderMode is an alias for picture.PictureMode so callers can keep using
// ntmaps.RenderGlyph / ntmaps.RenderKitty.
type RenderMode = picture.PictureMode

const (
	RenderGlyph = picture.PictureGlyph
	RenderKitty = picture.PictureKitty
)

// KittyMedium selects the transport used for Kitty images.
type KittyMedium = picture.KittyMedium

const (
	KittyMediumDirect       = picture.KittyMediumDirect
	KittyMediumSharedMemory = picture.KittyMediumSharedMemory
)

// FitMode is an alias for picture.FitMode so callers can use
// ntmaps.FitContain / ntmaps.FitFill / ntmaps.FitCover without importing
// the picture package. the widget's renderer pre-sizes the composed image to
// the cell-rect's pixel AR via composeLetterbox, so the fit setting is
// usually a no-op visually — it becomes meaningful when the terminal
// reports a cell-pixel ratio that diverges from picture's 1:2 default
// (and in Kitty mode where picture's pre-scale runs at that real ratio).
type FitMode = picture.FitMode

const (
	FitContain = picture.FitContain
	FitFill    = picture.FitFill
	FitCover   = picture.FitCover
)

// MapCoordinates recenters the map. SetLocation produces it from the
// Geocoder, and a parent can send its own. Setting Err makes ntmaps show
// it in place of the map.
type MapCoordinates struct {
	Lat float64
	Lng float64
	Err error
}

// mapImageMsg carries the image.Image produced by an async tile render.
// Update hands the image to the embedded picture.Picture and, once the render
// is complete, stores the image in the render cache keyed by the state
// that produced it. The gen field is a monotonic counter set when the
// render Cmd is dispatched; messages whose gen no longer matches the
// Model's renderGen are stale and dropped, so an older render finishing
// late can't overwrite a newer one.
//
// A render whose tiles are still arriving delivers a series of these:
// partial is true and next is the Cmd that waits for the following
// repaint. The final message has partial false and no next.
type mapImageMsg struct {
	gen     uint64
	key     renderKey
	img     image.Image
	err     error
	partial bool
	next    tea.Cmd
}

// debouncedFetchMsg is delivered by a tea.Tick after Config.RenderDebounce
// has elapsed since a cache-miss renderMapCmd. Update only runs the captured
// fetch when msg.gen still matches the latest renderGen — rapid pan/zoom
// sequences bump renderGen, so older ticks no-op and a single fetch wins.
// This collapses N rapid renders down to 1, which matters most under WASM
// where each render's tile fetches contend for the browser's per-host
// connection cap (~6) and serialize completion order.
type debouncedFetchMsg struct {
	gen   uint64
	fetch tea.Cmd
}

// IsMapOwnMsg reports whether msg is one of the widget's own internal messages
// (MapCoordinates input, async tile-render results, debounce ticks). These
// belong to a single ntmaps instance — route them only to the Model that
// produced or expects them.
//
// Use this when you have multiple picture-using components in the same
// program and need to disambiguate "this message is mine" from "this is a
// shared picture runtime message everyone should see". For the broader
// "should the widget's Update see this?" predicate, use [IsMapUpdate].
func IsMapOwnMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case MapCoordinates, mapImageMsg, debouncedFetchMsg, panAnimationMsg:
		return true
	}
	return false
}

// IsMapUpdate reports whether msg is a message the widget's Update needs to see.
// Parents containing other focusable widgets must forward matching messages
// regardless of focus, otherwise async render results are lost.
//
// Broadcast picture runtime messages to every picture owner, even when unfocused.
// Picture internally rejects messages owned by another picture or session.
func IsMapUpdate(msg tea.Msg) bool {
	if IsMapOwnMsg(msg) {
		return true
	}
	switch msg.(type) {
	case uv.CellSizeEvent, uv.KittyGraphicsEvent:
		return true
	}
	// ntpicture's asynchronous preparation and session tick types are private.
	// Include its entire message namespace so those completions reach Update.
	t := reflect.TypeOf(msg)
	return t != nil && t.PkgPath() == "nimbleterminal.dev/ntpicture"
}

type KeyMap struct {
	Up      key.Binding
	Right   key.Binding
	Down    key.Binding
	Left    key.Binding
	ZoomIn  key.Binding
	ZoomOut key.Binding
}

func DefaultKeyMap() KeyMap {
	return KeyMap{
		Up:      key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		Right:   key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("→/l", "right")),
		Down:    key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		Left:    key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/h", "left")),
		ZoomIn:  key.NewBinding(key.WithKeys("+", "="), key.WithHelp("+", "zoom in")),
		ZoomOut: key.NewBinding(key.WithKeys("-", "_"), key.WithHelp("-", "zoom out")),
	}
}

// Marker is a point to draw on the map. Color and Size fall back to (red, 16).
type Marker struct {
	Lat, Lng float64
	Color    color.Color
	Size     float64
}

// Model renders a tile map using picture.Picture and handles navigation,
// tile fetching, and geocoding. Tiles come from a tile.Loader shared by
// every render; a render paints the tiles it has, fetches the rest, and
// repaints as they land. Buffered rendering runs one fetch at a time and
// reuses nearby pixels.
type Model struct {
	KeyMap KeyMap
	Style  lipgloss.Style

	cols, rows int

	initialized bool

	source    tile.Source
	overlays  []tile.Source
	loader    *tile.Loader
	userAgent string
	geocoder  geocode.Geocoder
	lat       float64
	lng       float64
	zoom      int
	markers   []Marker
	paths     []Path

	// job is the render currently allowed to deliver partial images. A
	// newer render cancels it so abandoned tile fetches stop. Pointer for
	// the value-receiver reason described under renderGen.
	job *jobSlot

	// renderGen is bumped every time renderMapCmd dispatches a goroutine.
	// Each in-flight goroutine carries a copy in its mapImageMsg; Update
	// drops messages whose gen no longer matches, so an older render
	// finishing late cannot clobber a newer one.
	//
	// lastAccepted records the gen of the most recently applied
	// mapImageMsg. (renderGen != lastAccepted) means a render is in flight,
	// which the View uses to overlay a "Loading…" badge on the previous
	// image instead of letting the surrounding box collapse.
	//
	// Both are pointers so the counters survive Bubble Tea's value-receiver
	// idiom: methods like Init() return Cmds via a copy of Model, but the
	// shared *uint64 keeps every copy in sync with the live counter.
	renderGen    *uint64
	lastAccepted *uint64

	// cache is an LRU of (state → composited image) so revisiting a known
	// state (e.g. selecting a place that was viewed earlier) applies the
	// previous image synchronously, avoiding the in-flight Loading overlay.
	// Pointer for the same value-receiver-survival reason as the gen
	// counters above. nil when caching is disabled (Config.RenderCacheCap < 0).
	cache    *renderCache
	cacheCap int // 0 means default; <0 disables; >0 sets the LRU size

	// oversample is the linear pixel-density multiplier (always a power
	// of 2 ≥ 1 after normalization in NewWithConfig).
	oversample int

	// maxAspectRatio clamps the cell-rect AR the map content is allowed
	// to span. 0 = unconstrained (no letterbox); >0 = letterbox at the
	// boundary AR. letterboxColor fills the bands.
	maxAspectRatio float64
	letterboxColor color.Color

	// opticalZoom magnifies the cached source image at display time.
	// 0 = no zoom. N > 0 means crop center 1/2^N of each axis and let
	// picture.Picture scale it back up to the cell rectangle.
	opticalZoom int

	// renderDebounce delays the actual tile-fetch goroutine in cache-miss
	// renders so rapid pan/zoom collapses to a single fetch. 0 means the
	// default (defaultRenderDebounce); negative disables debouncing (every
	// cache miss dispatches its fetch immediately, prior behavior).
	renderDebounce time.Duration

	// picInitDone (heap-allocated for value-receiver Init) records whether
	// pic.Init() has been dispatched. The pic.Init terminal queries
	// (RequestCellSize / QueryKittySupport) only need to happen once per
	// session; consumers that re-invoke ntmaps.Init() as a "re-render
	// trigger" (e.g. on selection change) shouldn't keep re-issuing them.
	picInitDone *bool

	// sourceImage caches the most recent un-cropped image returned by a
	// successful render or cache hit. SetOpticalZoom re-crops this on
	// the fly so changing the zoom factor doesn't require a fresh
	// network/tile fetch.
	sourceImage image.Image

	// Use a pointer to preserve the glyph cache across View calls.
	pic    *picture.Picture
	errMsg string

	smoothPan bool
	prefetch  int
	panState  *panState
	drag      dragState

	// preferKitty mirrors Config.PreferKitty. renderModeChosen is set once
	// the mode has been picked, by the auto-switch or by SetRenderMode, so
	// the auto-switch never fires again.
	preferKitty      bool
	renderModeChosen bool
}

// Config configures a Model at construction.
type Config struct {
	// Source supplies base tiles. Nil draws the placeholder and fetches nothing.
	Source tile.Source

	// Session shares terminal discovery with the host. Nil creates an owned session.
	Session *picture.TerminalSession
	// NextImageID allocates Kitty image IDs. Nil uses picture.NextImageID.
	NextImageID func() (int, error)

	// SmoothPan animates arrow movement with a critically damped spring.
	// Frames compose from cached tiles; see Prefetch. Disabled by default.
	SmoothPan bool

	// Prefetch is how many tile widths beyond each edge of the view are
	// fetched in the background once a render completes. Zero or negative
	// disables prefetching; positive values opt in, capped at 4. OSMF tile
	// servers forbid prefetching; leave this off when using OpenStreetMap.
	Prefetch int

	// KittyMedium selects direct transmission (default) or shared memory.
	// Shared memory requires a compatible local terminal or browser bridge;
	// use direct transmission over SSH. Allocation or browser bridge failures
	// fall back to direct transmission as handled by picture.Picture.
	KittyMedium KittyMedium

	// PreferKitty switches from Glyph to Kitty rendering once the
	// terminal's Kitty-support probe resolves as supported. It never
	// overrides a mode chosen with SetRenderMode. Disabled by default.
	PreferKitty bool

	// Cols and Rows are the initial cell-rectangle dimensions. Equivalent
	// to calling New(cols, rows). Leaving them zero is fine — most
	// consumers learn the real size from the first tea.WindowSizeMsg and
	// hand it to SetSize anyway.
	Cols, Rows int

	// RenderCacheCap tunes the LRU of composited map images. Cache hits apply
	// the previous image synchronously, so revisiting a state doesn't
	// flash the Loading overlay. Each entry is roughly
	// (cols × cellPixelW × Oversample) × (rows × cellPixelH × Oversample)
	// RGBA pixels — about 940 KB at 80×24 with default 8×16 cell pixels.
	//
	// Zero means the default (defaultRenderCacheCap = 16). Negative
	// disables caching entirely — every render goes through the goroutine
	// path and every state change shows the Loading overlay.
	RenderCacheCap int

	// Oversample is an optical-zoom factor for the source-image canvas.
	// A value of N (1, 2, 4, …) multiplies the per-cell pixel resolution
	// by N AND bumps the OSM tile zoom level by log2(N), keeping the
	// geographic area unchanged while giving the Kitty terminal N×
	// more pixels per cell to sample from. Rough trade-off:
	//
	//	1 (default) → 8×16 px/cell, no extra tiles, current behavior
	//	2          → 16×32 px/cell, ~4× more tiles, noticeably sharper
	//	4          → 32×64 px/cell, ~16× more tiles, hi-DPI quality
	//
	// Non-power-of-2 values are floored to the nearest power of 2.
	// At max zoom (19) the boost is reduced so the effective tile zoom
	// stays valid; the px scale is reduced to match. Glyph mode pays
	// the tile cost without visible benefit (ansimage downscales to
	// half-block resolution either way).
	Oversample int

	// MaxAspectRatio clamps how stretched (cell-rect AR) the rendered map
	// portion is allowed to be. Cell-rect AR is allowed in
	// [1/MaxAspectRatio, MaxAspectRatio]; outside that range the map
	// content is rendered at the boundary AR and centered, with the rest
	// of the cell rectangle filled by LetterboxColor.
	//
	//	0 (default) → no constraint (current behavior — map fills cell rect)
	//	1.0         → strict square map regardless of cell-rect shape
	//	2.0         → allow up to 2:1 in either direction
	//	4.0         → permissive cap; only extreme AR triggers letterbox
	//
	// Both render modes letterbox identically: ntmaps composes the
	// letterbox bands into the source image *before* picture renders, so
	// Glyph and Kitty toggle to the same shape.
	MaxAspectRatio float64

	// LetterboxColor fills the cell-rectangle area outside the map
	// portion when MaxAspectRatio causes letterboxing. nil falls back to
	// opaque black; pass color.Transparent for "show terminal background
	// through the bars."
	LetterboxColor color.Color

	// OpticalZoom magnifies the cached source image without fetching
	// new tiles — the renderer crops the center 1/2^N of each axis and
	// nearest-neighbor upscales it back to the source's original
	// dimensions before handing it to picture.Picture. The same-dim
	// upscale matters: integer division of the crop rectangle would
	// otherwise drift the aspect ratio away from the cell rectangle at
	// high N, and ansimage's fit-mode would letterbox the result —
	// visibly shrinking the rendered map box. Output is pixelated
	// (digital zoom) but the cell rectangle stays the same shape.
	// Switching OpticalZoom is purely a CPU operation on the
	// already-rendered source.
	//
	//	0 (default) → no magnification
	//	1          → 2× (center half each way, ¼ of the source area)
	//	2          → 4× (center quarter each way, 1/16 of the area)
	//	3          → 8× …
	//
	// Combine with Oversample for "optical zoom over a higher-resolution
	// source": e.g. Oversample=2 + OpticalZoom=1 gives a 2× zoomed view
	// that's still as sharp as the un-zoomed default.
	OpticalZoom int

	// RenderDebounce delays cache-miss tile renders by this much so a
	// burst of pan/zoom keypresses coalesces into a single fetch. Without
	// this, holding an arrow key in WASM piles up many concurrent tile
	// fetches — they contend for the browser's per-host connection cap
	// (~6) and the latest render's result is often the last to complete,
	// leaving the loading badge visible the whole time.
	//
	// Cache hits are NEVER debounced — revisiting a cached state still
	// applies instantly with no badge.
	//
	//	0 (default) → defaultRenderDebounce (80ms)
	//	N > 0       → wait N before dispatching the fetch
	//	N < 0       → disable debouncing (prior behavior)
	RenderDebounce time.Duration

	// Loader supplies tiles. nil builds one from the fields below. Pass
	// the same Loader to several models to share their tile caches.
	Loader *tile.Loader

	// TileCacheCap is the number of decoded tiles kept in memory by the
	// built Loader. Zero means 256; negative disables the memory cache,
	// which also disables synchronous repaints from cached tiles.
	TileCacheCap int

	// TileCacheDir is where the built Loader stores raw tiles on disk.
	// Empty means the per-user cache directory (tile.DefaultDir), which
	// is none in the browser.
	TileCacheDir string

	// TileCacheDiskCap bounds disk bytes. Zero means 500 MiB; negative is unlimited.
	TileCacheDiskCap int64

	// TileCacheDefaultTTL is freshness without server headers. Zero means seven days.
	// Negative means revalidate on every use.
	TileCacheDefaultTTL time.Duration

	// DisableDiskCache keeps the built Loader from touching the disk.
	DisableDiskCache bool

	// UserAgent identifies tile requests. Empty uses tile.DefaultUserAgent.
	// It applies to Providers without their own identity. OSMF servers require
	// an app-specific name. Configure the Geocoder's UserAgent separately.
	UserAgent string

	// Geocoder resolves SetLocation queries. Nil disables geocoding:
	// SetLocation returns a command delivering an error.
	Geocoder geocode.Geocoder
}

// New returns a Model sized to cols × rows terminal cells with default
// configuration. Use NewWithConfig to tune cache capacity and other knobs.
func New(cols, rows int) Model {
	return NewWithConfig(Config{Cols: cols, Rows: rows})
}

// NewWithConfig returns a Model with the supplied Config. Zero fields are
// filled with defaults; negative RenderCacheCap disables caching. Oversample is
// floored to the nearest power of 2 ≥ 1; OpticalZoom is clamped to ≥ 0;
// MaxAspectRatio is clamped to ≥ 0 (0 = no AR constraint); LetterboxColor
// defaults to opaque black.
func NewWithConfig(cfg Config) Model {
	oz := cfg.OpticalZoom
	if oz < 0 {
		oz = 0
	}
	mar := cfg.MaxAspectRatio
	if mar < 0 {
		mar = 0
	}
	lbc := cfg.LetterboxColor
	if lbc == nil {
		lbc = color.RGBA{R: 0, G: 0, B: 0, A: 0xff}
	}
	m := Model{
		cols:           cfg.Cols,
		rows:           cfg.Rows,
		cacheCap:       cfg.RenderCacheCap,
		oversample:     floorPow2(cfg.Oversample),
		opticalZoom:    oz,
		maxAspectRatio: mar,
		letterboxColor: lbc,
		renderDebounce: cfg.RenderDebounce,
		prefetch:       prefetchRings(cfg.Prefetch),
		smoothPan:      cfg.SmoothPan,
		preferKitty:    cfg.PreferKitty,
		loader:         cfg.Loader,
		userAgent:      cfg.UserAgent,
		geocoder:       cfg.Geocoder,
	}
	if m.loader == nil {
		dir := cfg.TileCacheDir
		if dir == "" && !cfg.DisableDiskCache {
			dir = tile.DefaultDir()
		}
		if cfg.DisableDiskCache {
			dir = ""
		}
		m.loader = tile.NewLoader(tile.Options{
			MemoryCap:  cfg.TileCacheCap,
			Dir:        dir,
			DiskCap:    cfg.TileCacheDiskCap,
			DefaultTTL: cfg.TileCacheDefaultTTL,
		})
	}
	m.pic = picture.New(picture.Options{Session: cfg.Session, NextID: cfg.NextImageID, Render: picture.Config{KittyMedium: cfg.KittyMedium}})
	m.setInitialValues()
	m.setSource(cfg.Source)
	return m
}

// floorPow2 returns the largest power of 2 ≤ n, with a floor of 1. So
// floorPow2(0) == floorPow2(1) == 1; floorPow2(3) == 2; floorPow2(7) == 4.
func floorPow2(n int) int {
	if n <= 1 {
		return 1
	}
	p := 1
	for p<<1 <= n {
		p <<= 1
	}
	return p
}

// log2 returns ⌊log₂(n)⌋ for n ≥ 1. Caller must ensure n is a power of 2
// for an exact result; otherwise it returns the floor.
func log2(n int) int {
	if n <= 1 {
		return 0
	}
	r := 0
	for n > 1 {
		n >>= 1
		r++
	}
	return r
}

func (m *Model) setInitialValues() {
	m.KeyMap = DefaultKeyMap()
	if m.loader == nil {
		m.loader = tile.NewLoader(tile.Options{Dir: tile.DefaultDir()})
	}
	if m.job == nil {
		m.job = &jobSlot{}
	}
	m.zoom = 15
	m.lat = 25.0782266
	m.lng = -77.3383438
	if m.pic == nil {
		m.pic = picture.New(picture.Options{})
	}
	if m.panState == nil {
		m.panState = &panState{}
	}
	m.pic.SetSize(m.cols, m.picRows())
	if m.renderGen == nil {
		var g uint64
		m.renderGen = &g
	}
	if m.lastAccepted == nil {
		var a uint64
		m.lastAccepted = &a
	}
	if m.cacheCap == 0 {
		m.cacheCap = defaultRenderCacheCap
	}
	if m.cache == nil && m.cacheCap > 0 {
		m.cache = newRenderCache(m.cacheCap)
	}
	if m.oversample < 1 {
		m.oversample = 1
	}
	if m.letterboxColor == nil {
		m.letterboxColor = color.RGBA{R: 0, G: 0, B: 0, A: 0xff}
	}
	if m.renderDebounce == 0 {
		m.renderDebounce = defaultRenderDebounce
	}
	if m.picInitDone == nil {
		var done bool
		m.picInitDone = &done
	}
	m.initialized = true
}

// OpticalZoom returns the current optical-zoom level. 0 means no
// magnification; N > 0 means a 2^N center crop of the source image.
func (m Model) OpticalZoom() int { return m.opticalZoom }

// SetOpticalZoom adjusts the digital magnification of the cached source
// image. n is clamped to >= 0. If a source image is already on hand, the
// crop is computed synchronously and queued for presentation (no tile fetch);
// otherwise the next renderMapCmd will pick up the new value.
func (m *Model) SetOpticalZoom(n int) tea.Cmd {
	if n < 0 {
		n = 0
	}
	if n == m.opticalZoom {
		return nil
	}
	m.opticalZoom = n
	if m.panState != nil && m.panState.canvas != nil && m.pic.Mode() == RenderKitty {
		c := m.panState.canvas
		return m.presentCrop(c.image, opticalCropRect(c.viewport, opticalCropFactor(n)))
	}
	source := m.Image()
	if source == nil {
		return m.renderMapCmd()
	}
	return m.presentImage(opticalCrop(source, opticalCropFactor(n)))
}

// opticalCropFactor returns the linear divisor for a given OpticalZoom
// level. Level 0 → 1 (no crop), 1 → 2 (center half), 2 → 4 (center
// quarter), etc.
func opticalCropFactor(opticalZoom int) int {
	if opticalZoom <= 0 {
		return 1
	}
	return 1 << opticalZoom
}

// opticalCrop takes the center 1/factor portion of img on each axis, then
// nearest-neighbor upscales it back to img's original dimensions. Two
// invariants matter for the rendered map to look right:
//
//  1. Output dims == source dims. picture.Picture's fit-mode would
//     otherwise letterbox the result, visibly shrinking the cell
//     rectangle as the zoom climbs.
//  2. (w - cw) and (h - ch) are even. The crop is centered around
//     (b.Min + (w-cw)/2, …); when that margin is odd the crop sits half
//     a source pixel off-center. After upscaling by `factor`, that
//     half-pixel becomes `factor/2` source pixels of shift — at
//     factor=16 (OpticalZoom=4) on a 368-px-tall source, that's a full
//     cell of vertical drift. Snapping cw and ch down by 1 when needed
//     keeps the center exact at every zoom level.
func opticalCrop(img image.Image, factor int) image.Image {
	if img == nil || factor <= 1 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	cw, ch := w/factor, h/factor
	// Ensure (w - cw) and (h - ch) are even so the crop is exactly
	// centered on (w/2, h/2).
	cw -= (w - cw) & 1
	ch -= (h - ch) & 1
	if cw < 1 || ch < 1 {
		return img
	}
	x0 := b.Min.X + (w-cw)/2
	y0 := b.Min.Y + (h-ch)/2

	// Nearest-neighbor upscale of the cropped rect back to (w × h).
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := y0 + y*ch/h
		for x := 0; x < w; x++ {
			sx := x0 + x*cw/w
			out.Set(x, y, img.At(sx, sy))
		}
	}
	return out
}

// targetMapDims returns the pixel dimensions for the actual map portion
// inside a cellRectW × cellRectH cell rectangle, given a maxAspectRatio
// cap (0 = no cap, map fills the cell rect). When the cell rect's AR
// exceeds [1/maxAR, maxAR], the map portion is shrunk to the boundary
// AR; the surrounding area is intended for letterbox fill.
func targetMapDims(cellRectW, cellRectH int, maxAR float64) (mapW, mapH int) {
	if maxAR <= 0 || cellRectW <= 0 || cellRectH <= 0 {
		return cellRectW, cellRectH
	}
	cellRectAR := float64(cellRectW) / float64(cellRectH)
	switch {
	case cellRectAR > maxAR:
		// Cell rect is wider than allowed → constrain map width.
		mapH = cellRectH
		mapW = int(float64(cellRectH)*maxAR + 0.5)
		if mapW > cellRectW {
			mapW = cellRectW
		}
	case cellRectAR < 1.0/maxAR:
		// Cell rect is taller than allowed → constrain map height.
		mapW = cellRectW
		mapH = int(float64(cellRectW)*maxAR + 0.5)
		if mapH > cellRectH {
			mapH = cellRectH
		}
	default:
		// Cell rect AR within allowed range → fill.
		mapW, mapH = cellRectW, cellRectH
	}
	if mapW < 1 {
		mapW = 1
	}
	if mapH < 1 {
		mapH = 1
	}
	return mapW, mapH
}

// composeLetterbox returns a cellRectW × cellRectH RGBA image with mapImg
// drawn at the center and the surrounding area filled with bg. If mapImg
// already fills the cell rect (mapImg dims equal cell rect dims), it's
// returned unchanged so we don't allocate or copy unnecessarily.
func composeLetterbox(mapImg image.Image, cellRectW, cellRectH int, bg color.Color) image.Image {
	if mapImg == nil || cellRectW <= 0 || cellRectH <= 0 {
		return mapImg
	}
	b := mapImg.Bounds()
	if b.Dx() == cellRectW && b.Dy() == cellRectH {
		return mapImg
	}
	canvas := image.NewRGBA(image.Rect(0, 0, cellRectW, cellRectH))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: bg}, image.Point{}, draw.Src)
	offX := (cellRectW - b.Dx()) / 2
	offY := (cellRectH - b.Dy()) / 2
	dst := image.Rect(offX, offY, offX+b.Dx(), offY+b.Dy())
	draw.Draw(canvas, dst, mapImg, b.Min, draw.Src)
	return canvas
}

// rgba8 packs a color.Color into a comparable 4-tuple for use in
// renderKey. Color comparisons use 8-bit-per-channel quantization, which
// is plenty for picking out background-color differences.
type rgba8 struct{ R, G, B, A uint8 }

func toRGBA8(c color.Color) rgba8 {
	if c == nil {
		return rgba8{}
	}
	r, g, b, a := c.RGBA()
	return rgba8{
		R: uint8(r >> 8),
		G: uint8(g >> 8),
		B: uint8(b >> 8),
		A: uint8(a >> 8),
	}
}

// effectiveOversample returns the (oversample factor, tile zoom boost)
// actually used for the next render. Both are derived from m.oversample,
// then capped so the resulting tile zoom (m.zoom + boost) doesn't exceed
// the provider's maximum. At the cap a request like "zoom 18, oversample
// 4" silently degrades to "tile zoom 19, oversample 2" — same area, less
// sharp than requested but never a request the server cannot answer.
func (m Model) effectiveOversample() (factor, boost int) {
	factor = m.oversample
	if factor < 1 {
		factor = 1
	}
	boost = log2(factor)
	for m.zoom+boost > m.info().Max() && factor > 1 {
		factor >>= 1
		boost--
	}
	return factor, boost
}

// inFlight reports whether at least one render has been dispatched whose
// result hasn't been applied yet — i.e. the displayed picture is older than
// the latest geo state.
func (m Model) inFlight() bool {
	if m.renderGen == nil || m.lastAccepted == nil {
		return false
	}
	return *m.renderGen != *m.lastAccepted
}

// Center returns the current map center.
func (m Model) Center() (lat, lng float64) { return m.lat, m.lng }

// Zoom returns the current zoom level.
func (m Model) Zoom() int { return m.zoom }

// Image returns the full-resolution composited map bitmap from the most
// recent successful render or cache hit, or nil when nothing has been
// rendered yet. It is the un-cropped source — optical zoom is applied
// downstream — so hosts can use it for a screenshot or export.
func (m Model) Image() image.Image {
	return m.sourceImage
}

// Source-image pixel size per terminal cell. The 1:2 ratio matches ansimage's
// half-block convention: each cell renders as one half-block character that
// represents two source-pixel rows. Keeping the source at this AR makes
// Glyph mode's fit-mode a no-op — the rendered output exactly fills the
// cell rectangle.
//
// In Kitty mode, picture pre-scales the source to (cols*cellPixelW ×
// rows*cellPixelH) — when the terminal's actual cell aspect isn't 1:2 the
// pre-scale becomes a slight non-uniform stretch (CatmullRom handles it
// smoothly, typically ~10% on common monospace fonts). Both modes fill the
// cell rectangle; only the per-cell content density differs.
const (
	osmPxPerCellW = 8
	osmPxPerCellH = 16
)

// minZoom is the lowest zoom the arrow keys reach. The keys cap at the
// source's MaxZoom; SetLatLng accepts any zoom.
const minZoom = 1

// attributionMinRows is the smallest cell-rectangle height that still leaves
// at least one row for the actual map after reserving the attribution row.
const attributionMinRows = 2

// defaultRenderCacheCap is the number of composited tile-images cached
// keyed on (lat, lng, zoom, cols, rows, style, markers). A cache hit lets
// SetLatLng / SetTileSource / etc. apply the prior image synchronously, skipping
// the goroutine roundtrip and the in-flight Loading overlay. Each entry is
// a (cols × cellPixelW) × (rows × cellPixelH) RGBA image — for an
// 80×24 cell viewport that's ~940 KB.
const defaultRenderCacheCap = 16

// defaultRenderDebounce is how long renderMapCmd waits before dispatching
// the actual tile fetch on a cache miss. 80ms collapses key-repeat bursts
// (typical autorepeat ~30-50ms apart) into a single fetch without making
// a single deliberate keypress feel laggy.
const defaultRenderDebounce = 80 * time.Millisecond

// renderKey identifies a fully-rendered tile image. All fields participate
// in the equality comparison, including the serialized marker list, so two
// states that produce visually identical output share a cache entry.
// oversample is the EFFECTIVE multiplier (after maxZoom capping).
// maxAspectRatio + ltrColor disambiguate cache entries before/after
// letterbox-config changes since the cached source includes any letterbox
// bands. Cell pixel dims don't appear here because the source dim is fixed
// at the 1:2 osmPxPerCellW/H ratio — picture's pre-scale (which does
// depend on cellPixelW/H) operates on the cached source at render time, so
// the cache stays valid across CellSizeMsg updates.
type renderKey struct {
	lat, lng       float64
	zoom           int
	cols, rows     int
	provider       string
	oversample     int
	maxAspectRatio float64
	ltrColor       rgba8
	markers        string
	paths          string
	overlays       string
}

func makeRenderKey(lat, lng float64, zoom, cols, rows int, provider string, oversample int, maxAR float64, ltrColor color.Color, markers []Marker) renderKey {
	var sb strings.Builder
	for _, mk := range markers {
		fmt.Fprintf(&sb, "%g,%g,%g,%v;", mk.Lat, mk.Lng, mk.Size, mk.Color)
	}
	return renderKey{
		lat:            lat,
		lng:            lng,
		zoom:           zoom,
		cols:           cols,
		rows:           rows,
		provider:       provider,
		oversample:     oversample,
		maxAspectRatio: maxAR,
		ltrColor:       toRGBA8(ltrColor),
		markers:        sb.String(),
	}
}

// renderCache is a small LRU of composited tile images. Access is single-
// goroutine (Update + the synchronous render-Cmd construction in
// renderMapCmd both run on Bubble Tea's main goroutine), so it doesn't
// need locking.
type renderCache struct {
	cap     int
	entries map[renderKey]image.Image
	order   []renderKey
}

func newRenderCache(cap int) *renderCache {
	return &renderCache{cap: cap, entries: make(map[renderKey]image.Image)}
}

func (c *renderCache) get(k renderKey) (image.Image, bool) {
	img, ok := c.entries[k]
	if ok {
		c.markUsed(k)
	}
	return img, ok
}

func (c *renderCache) put(k renderKey, img image.Image) {
	if _, ok := c.entries[k]; ok {
		c.markUsed(k)
		c.entries[k] = img
		return
	}
	c.entries[k] = img
	c.order = append(c.order, k)
	for len(c.order) > c.cap {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, evict)
	}
}

func (c *renderCache) markUsed(k renderKey) {
	for i, e := range c.order {
		if e == k {
			c.order = append(c.order[:i], c.order[i+1:]...)
			c.order = append(c.order, k)
			return
		}
	}
}

// picRows returns the rows available to the embedded picture.Picture after
// reserving space for the attribution strip.
func (m Model) picRows() int {
	if m.rows >= attributionMinRows {
		return m.rows - 1
	}
	return m.rows
}

// SetSize updates render dimensions in terminal cells. Returns a Cmd that
// re-syncs picture.Picture and re-renders the map. The tile canvas is sized
// per-render inside renderMapCmd to match the cell-rectangle aspect ratio,
// so the rendered image flows the entire enclosure rather than letterboxing.
// One row is reserved at the bottom for the source's attribution.
func (m *Model) SetSize(cols, rows int) tea.Cmd {
	if cols == m.cols && rows == m.rows {
		return nil
	}
	m.cols = cols
	m.rows = rows
	picCmd := m.pic.SetSize(cols, m.picRows())
	return tea.Batch(picCmd, m.renderMapCmd())
}

// SetMarkers replaces all currently-drawn markers.
func (m *Model) SetMarkers(markers []Marker) {
	m.markers = markers
}

// ClearMarkers removes all markers from the map.
func (m *Model) ClearMarkers() {
	m.markers = nil
}

func (m *Model) SetLatLng(lat, lng float64, zoom int) {
	m.lat = lat
	m.lng = lng
	m.zoom = zoom
}

// SetLocation resolves a place name through the Geocoder and returns the
// Cmd that delivers the MapCoordinates recentering the map at zoom.
func (m *Model) SetLocation(loc string, zoom int) tea.Cmd {
	m.zoom = zoom
	if loc == "" {
		return nil
	}
	return m.lookup(loc)
}

// RenderMode returns the embedded picture.Picture's mode.
func (m Model) RenderMode() RenderMode {
	if m.pic == nil {
		return RenderGlyph
	}
	return m.pic.Mode()
}

// Dispose stops presentation and returns terminal image cleanup. Run it before
// removing the map or quitting, then call Close to release map resources.
func (m *Model) Dispose() tea.Cmd {
	m.stopWork()
	if m.pic == nil {
		return nil
	}
	return m.pic.Close()
}

// Keep preserves the last frame on a main-screen exit. Include View in the
// host's main-screen view and execute this command before quitting, then Close.
func (m *Model) Keep() tea.Cmd {
	m.stopWork()
	if m.pic == nil {
		return nil
	}
	return m.pic.KeepOnMainScreen()
}

func (m *Model) stopWork() {
	m.job.cancel()
	if m.panState != nil {
		m.panState.pending = nil
		m.panState.canvas = nil
		m.panState.submitted = nil
		m.panState.closed = true
	}
	if m.renderGen != nil {
		*m.renderGen++
		if m.lastAccepted != nil {
			*m.lastAccepted = *m.renderGen
		}
	}
}

// Close releases resources idempotently. Use Dispose or Keep while the event
// loop is running so their returned terminal commands can execute.
func (m *Model) Close() {
	m.stopWork()
	if m.pic != nil {
		m.pic.Close()
	}
	m.sourceImage = nil
	m.cache = nil
}

// SetRenderMode changes the display mode, reusing the current image.
// It fetches the map if no image is available.
func (m *Model) SetRenderMode(mode RenderMode) tea.Cmd {
	m.renderModeChosen = true
	var cmds []tea.Cmd
	if m.pic.Mode() != mode {
		cmds = append(cmds, m.pic.SetMode(mode))
	}
	if m.Image() != nil {
		return tea.Batch(cmds...)
	}
	cmds = append(cmds, m.renderMapCmd())
	return tea.Batch(cmds...)
}

// Fit returns the embedded picture.Picture's current fit mode.
func (m Model) Fit() FitMode {
	if m.pic == nil {
		return FitContain
	}
	return m.pic.Fit()
}

// SetFit forwards the fit mode to picture.Picture. No-op if unchanged.
// Execute the returned command and forward completion messages in both modes.
func (m *Model) SetFit(fit FitMode) tea.Cmd { return m.pic.SetFit(fit) }

// TileSource returns the source tiles are fetched from.
func (m Model) TileSource() tile.Source { return m.source }

// SetTileSource switches to any tile source, such as a keyed tile server
// or a local file, and re-renders. A nil source, or a tile.Provider with
// an empty URL, renders only the placeholder color and fetches nothing.
// The source's Name keys both caches, so give distinct sources distinct
// names. A Provider without a UserAgent gets Config.UserAgent.
func (m *Model) SetTileSource(src tile.Source) tea.Cmd {
	m.setSource(src)
	return m.renderMapCmd()
}

func applyUserAgent(src tile.Source, ua string) tile.Source {
	if ua == "" {
		return src
	}
	switch v := src.(type) {
	case tile.Provider:
		if v.UserAgent == "" {
			v.UserAgent = ua
			return v
		}
	case tile.WMTS:
		if v.UserAgent == "" {
			v.UserAgent = ua
			return v
		}
	case tile.OGCTiles:
		if v.UserAgent == "" {
			v.UserAgent = ua
			return v
		}
	}
	return src
}

func (m *Model) setSource(src tile.Source) {
	m.source = applyUserAgent(src, m.userAgent)
}

// info describes the current source; a nil source has zero Info.
func (m Model) info() tile.Info { return infoOf(m.source) }

// SetOverlays replaces the transparent layers drawn over the base, such
// as tile.OpenSeaMap() seamarks or tile.OpenRailwayMap(), in order from
// bottom to top, and re-renders. An overlay is skipped at zooms beyond
// its MaxZoom. Overlay credits join the attribution. Overlay tiles of a
// different size are scaled into the base grid.
func (m *Model) SetOverlays(overlays ...tile.Source) tea.Cmd {
	m.overlays = nil
	for _, o := range overlays {
		if o != nil {
			m.overlays = append(m.overlays, applyUserAgent(o, m.userAgent))
		}
	}
	return m.renderMapCmd()
}

// Overlays returns the layers drawn over the base, bottom to top.
func (m Model) Overlays() []tile.Source { return append([]tile.Source(nil), m.overlays...) }

// attribution joins the credits of the base and the overlays in use at
// the current zoom.
func (m Model) attribution() string {
	g := viewGeometry{source: m.source, overlays: m.overlays, zoom: m.zoom}
	return g.attribution()
}

// overlayKey summarizes the overlay names for the render cache key.
func overlayKey(overlays []tile.Source) string {
	var sb strings.Builder
	for _, o := range overlays {
		sb.WriteString(infoOf(o).Name)
		sb.WriteByte(';')
	}
	return sb.String()
}

// prefetchRings clamps Config.Prefetch: nonpositive means none,
// and at most four.
func prefetchRings(n int) int {
	switch {
	case n <= 0:
		return 0
	default:
		return min(4, n)
	}
}

// animating reports whether the smooth-pan spring is moving the view.
func (m Model) animating() bool {
	return m.panState != nil && m.panState.motion.active
}

// prefetchCmd fetches the ring of tiles beyond the edges of the view
// described by geom, for the base and every overlay, in the background
// so the next pan paints from memory. It returns nil when there is
// nothing to fetch. The fetch is canceled by the next render; tiles that
// render also needs keep downloading through the loader's waiter count.
func (m *Model) prefetchCmd(geom viewGeometry) tea.Cmd {
	if m.prefetch <= 0 || m.loader == nil || geom.w <= 0 || geom.h <= 0 {
		return nil
	}
	size := infoOf(geom.source).Size()
	pad := 2 * m.prefetch * size
	var requests []tileRequest
	for _, src := range geom.layers() {
		if !tile.Fetchable(src) {
			continue
		}
		for _, pl := range tile.Cover(geom.cx, geom.cy, geom.w+pad, geom.h+pad, geom.zoom, size) {
			if !pl.InWorld {
				continue
			}
			if _, ok := m.loader.Cached(src, pl.ID); !ok {
				requests = append(requests, tileRequest{src, pl.ID})
			}
		}
	}
	if len(requests) == 0 {
		return nil
	}
	if m.job == nil {
		m.job = &jobSlot{}
	}
	if m.job.prefetch != nil {
		m.job.prefetch()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.job.prefetch = cancel
	loader := m.loader
	return func() tea.Msg {
		_ = fetchAll(ctx, loader, requests, nil)
		return nil
	}
}

// tilesCached reports whether every in-world placement of every layer is
// already in the loader's memory, or there is nothing to fetch at all, so
// a render can complete synchronously.
func (m Model) tilesCached(geom viewGeometry, placements []tile.Placement) bool {
	if m.loader == nil {
		return true
	}
	for _, src := range geom.layers() {
		if !tile.Fetchable(src) {
			continue
		}
		for _, pl := range placements {
			if !pl.InWorld {
				continue
			}
			if _, ok := m.loader.Cached(src, pl.ID); !ok {
				return false
			}
		}
	}
	return true
}

// Init dispatches the first tile render plus, on the first invocation only,
// picture.Picture.Init's terminal queries (RequestCellSize / CSI 16 t plus
// the Kitty-support probe). The CellSizeEvent reply auto-applies via
// SetCellPixelSize, and subsequent Kitty placements fill the cell rectangle
// on terminals whose cell ratio isn't the assumed 1:2.
//
// Callers may invoke Init() repeatedly as a "re-render after state change"
// signal (e.g. after SetLatLng + SetMarkers from a list-selection handler);
// the picInitDone flag ensures the one-shot terminal queries don't re-fire
// on every such call.
func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.picInitDone == nil || !*m.picInitDone {
		cmds = append(cmds, m.pic.Init())
		if m.picInitDone != nil {
			*m.picInitDone = true
		}
	}
	cmds = append(cmds, m.renderMapCmd())
	return tea.Batch(cmds...)
}

func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	m, cmd := m.update(msg)
	return m, tea.Batch(cmd, m.applyPreferKitty())
}

// applyPreferKitty performs the one-time Glyph → Kitty switch for
// Config.PreferKitty. Session capability may resolve on any message (probe
// reply, timeout, or an earlier session capability update), so
// Update checks after every message. Unsupported is not final: a probe
// timeout can land before a late terminal reply flips it to Supported.
func (m *Model) applyPreferKitty() tea.Cmd {
	if !m.preferKitty || m.renderModeChosen || m.pic == nil {
		return nil
	}
	if m.pic.KittySupported() != picture.KittyCapabilitySupported {
		return nil
	}
	m.renderModeChosen = true
	if m.pic.Mode() == RenderKitty {
		return nil
	}
	return m.pic.SetMode(RenderKitty)
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
	if m.panState != nil && m.panState.closed {
		return m, m.pic.Update(msg)
	}
	if !m.initialized {
		m.setInitialValues()
	}

	switch msg := msg.(type) {
	case panAnimationMsg:
		return m.updatePanAnimation(msg)

	case tea.MouseMsg:
		return m.mouse(msg)

	case tea.KeyMsg:
		var hit bool

		switch {
		case key.Matches(msg, m.KeyMap.Up):
			return m.arrowPan(0, -osmPxPerCellH)
		case key.Matches(msg, m.KeyMap.Right):
			return m.arrowPan(2*osmPxPerCellW, 0)
		case key.Matches(msg, m.KeyMap.Down):
			return m.arrowPan(0, osmPxPerCellH)
		case key.Matches(msg, m.KeyMap.Left):
			return m.arrowPan(-2*osmPxPerCellW, 0)
		case key.Matches(msg, m.KeyMap.ZoomIn):
			m.zoom = m.clampZoom(m.zoom + 1)
			hit = true
		case key.Matches(msg, m.KeyMap.ZoomOut):
			m.zoom = m.clampZoom(m.zoom - 1)
			hit = true
		}
		if hit {
			return m, m.renderMapCmd()
		}
		return m, nil

	case debouncedFetchMsg:
		// Coalesce: only the most-recent renderMapCmd's tick actually
		// fires its fetch. Older ticks (a newer render request bumped
		// renderGen past their captured gen) no-op here. The latest tick
		// dispatches its captured fetch as a Cmd.
		if m.renderGen == nil || msg.gen != *m.renderGen {
			return m, nil
		}
		return m, msg.fetch

	case mapImageMsg:
		// Drop stale renders: only the most-recently-dispatched generation
		// is allowed to update picture.Picture. Without this guard, a slow
		// goroutine finishing after a faster newer one would replace the
		// fresh image with a stale one.
		if m.renderGen == nil || msg.gen != *m.renderGen {
			return m, nil
		}
		if msg.err != nil {
			*m.lastAccepted = msg.gen
			m.job.cancel()
			m.errMsg = msg.err.Error()
			m.sourceImage = nil
			m.panState.pending = nil
			m.panState.canvas = nil
			m.panState.submitted = nil
			return m, m.pic.SetImage(nil)
		}
		m.errMsg = ""
		// Remember the un-cropped source so a later SetOpticalZoom can
		// re-crop without going back to the network.
		m.sourceImage = msg.img
		cmd := m.presentImage(opticalCrop(msg.img, opticalCropFactor(m.opticalZoom)))
		if msg.partial {
			// More tiles are coming: show what we have, keep the
			// Loading badge up, and wait for the next repaint.
			return m, tea.Batch(cmd, msg.next)
		}
		*m.lastAccepted = msg.gen
		var geom viewGeometry
		if m.job != nil && m.job.current != nil {
			geom = m.job.current.geom
		}
		m.job.cancel()
		if m.cache != nil && msg.img != nil && !m.animating() {
			m.cache.put(msg.key, msg.img)
		}
		return m, tea.Batch(cmd, m.prefetchCmd(geom))

	case MapCoordinates:
		if msg.Err != nil {
			m.errMsg = msg.Err.Error()
			m.panState.pending = nil
			m.panState.canvas = nil
			m.panState.submitted = nil
			return m, m.pic.SetImage(nil)
		}
		m.errMsg = ""
		m.lat = msg.Lat
		m.lng = msg.Lng
		return m, m.renderMapCmd()

	}

	// Forward runtime messages so Picture can finish preparation and presentation.
	cmd := m.pic.Update(msg)
	return m, tea.Batch(cmd, m.presentPending())
}

// renderMapCmd produces a Cmd that delivers the composited tile image for
// the Model's current geo state. On a render-cache hit, or when every tile
// is already in the loader's memory, the image is composed synchronously
// and queued for presentation without an in-flight tile render.
// Otherwise it snapshots the state into a renderJob whose Cmd paints the
// tiles on hand, fetches the rest, and repaints as they land. Each
// mapImageMsg carries the generation counter used by Update to drop
// stale results, and the renderKey used to populate the cache once the
// final image is accepted.
func (m *Model) renderMapCmd() tea.Cmd {
	if m.panState != nil && m.panState.closed {
		return nil
	}
	if m.cols <= 0 {
		return nil
	}
	if m.job == nil {
		m.job = &jobSlot{}
	}
	picRows := m.picRows()
	if picRows <= 0 {
		return nil
	}

	if m.renderGen == nil {
		var g uint64
		m.renderGen = &g
	}
	if m.lastAccepted == nil {
		var a uint64
		m.lastAccepted = &a
	}

	// Optical-zoom math: oversample N (a power of 2) means N× per-cell
	// pixel density at zoom + log2(N), preserving geographic coverage.
	// effectiveOversample handles the provider's zoom cap.
	effectiveOversample, zoomBoost := m.effectiveOversample()

	markers := append([]Marker(nil), m.markers...)
	paths := append([]Path(nil), m.paths...)
	key := makeRenderKey(m.lat, m.lng, m.zoom, m.cols, picRows, m.info().Name, effectiveOversample, m.maxAspectRatio, m.letterboxColor, markers)
	key.paths = pathsKey(paths)
	key.overlays = overlayKey(m.overlays)

	// Whatever happens next supersedes a render still fetching tiles.
	m.job.cancel()

	*m.renderGen++
	gen := *m.renderGen

	tileZoom := m.zoom + zoomBoost
	cellRectW := m.cols * osmPxPerCellW * effectiveOversample
	cellRectH := picRows * osmPxPerCellH * effectiveOversample

	// Compute the actual map portion's pixel dims under MaxAspectRatio
	// clamping. When unconstrained, mapW/mapH equal the cell rect and
	// the letterbox step inside compose is a no-op. The composed image
	// has the cell rect's pixel AR by construction, so picture's
	// pre-scale (Kitty) and ansimage's fit (Glyph) are both no-ops and
	// the two render modes show identical layout.
	mapW, mapH := targetMapDims(cellRectW, cellRectH, m.maxAspectRatio)
	cx, cy, _ := tile.Project(m.lat, m.lng, tileZoom, m.info().Size())
	geom := viewGeometry{
		source: m.source, overlays: append([]tile.Source(nil), m.overlays...), zoom: tileZoom, w: mapW, h: mapH, cx: cx, cy: cy,
		markers: markers, paths: paths, cellRectW: cellRectW, cellRectH: cellRectH, letterbox: m.letterboxColor,
	}
	if cmd, ok := m.cachedPan(geom, key); ok {
		return cmd
	}
	if m.cache != nil {
		if cached, ok := m.cache.get(key); ok {
			// Synchronous hit: SetImage now, no goroutine. The generation
			// bump above ensures an older render's mapImageMsg is rejected as
			// stale when it lands; sync lastAccepted so inFlight stays
			// false and View doesn't flash a Loading badge over the
			// just-applied cached image. Cache holds the un-cropped
			// source so optical zoom can still be re-applied without
			// a re-fetch.
			*m.lastAccepted = *m.renderGen
			m.sourceImage = cached
			return m.presentImage(opticalCrop(cached, opticalCropFactor(m.opticalZoom)))
		}
	}

	job := newRenderJob(gen, key, m.loader, geom)

	// Every tile already in memory, or nothing to fetch: compose on this
	// goroutine exactly like a cache hit, so panning across tiles seen
	// before never waits for the debounce or shows the Loading badge.
	if m.tilesCached(geom, job.places) {
		img, _ := geom.compose(job.places, job.lookup)
		job.cancel()
		*m.lastAccepted = gen
		if m.cache != nil && !m.animating() {
			m.cache.put(key, img)
		}
		m.sourceImage = img
		return tea.Batch(m.presentImage(opticalCrop(img, opticalCropFactor(m.opticalZoom))), m.prefetchCmd(geom))
	}

	m.job.current = job
	fetch := tea.Cmd(job.start)

	// Debounce: wait renderDebounce before delivering the captured fetch
	// to Update. Each call returns its own tick — Update checks msg.gen
	// against the latest renderGen and only fires the fetch for the most
	// recent request, so a rapid burst spawns N ticks but only 1 fetch.
	// Negative renderDebounce disables debouncing (fires fetch immediately).
	// Animation frames skip it too: every frame cancels the previous job,
	// so a debounced job would never start while the spring is moving,
	// whereas an immediate one lets the next frame join its downloads.
	if m.renderDebounce <= 0 || m.animating() {
		return fetch
	}
	return tea.Tick(m.renderDebounce, func(time.Time) tea.Msg {
		return debouncedFetchMsg{gen: gen, fetch: fetch}
	})
}

func (m *Model) lookup(address string) tea.Cmd {
	g := m.geocoder
	return func() tea.Msg {
		if g == nil {
			return MapCoordinates{Err: fmt.Errorf("ntmaps: no geocoder configured")}
		}
		res, err := g.Geocode(context.Background(), address)
		if err != nil {
			return MapCoordinates{Err: err}
		}
		return MapCoordinates{Lat: res.Lat, Lng: res.Lng}
	}
}

func (m Model) View() tea.View {
	if m.errMsg != "" {
		return tea.NewView(plainText(m.errMsg))
	}
	if m.cols <= 0 || m.rows <= 0 {
		return tea.NewView("")
	}

	picRows := m.picRows()
	pv := m.pic.View()

	// Body composition rules:
	// - Picture is empty AND we've never rendered → fill the cell rect
	//   with a centered "Loading…" so the enclosure keeps full breadth.
	// - Picture is empty BUT we have a sourceImage (the first presentation
	//   has not completed yet) → fill blank with just the small corner badge so
	//   the layout stays steady. In Kitty mode the terminal still shows the
	//   previous placement under our cells, so this avoids a full-screen
	//   "Loading…" flash on every resize step.
	// - Picture has content and a fresher render is in flight → overlay
	//   the small badge in the corner of the previous image, so the map
	//   stays readable while it refreshes.
	// - Otherwise → just the picture content.
	body := pv
	switch {
	case body == "" && m.sourceImage != nil:
		body = overlayLoadingBadge(blankCellRect(m.cols, picRows), m.cols, picRows)
	case body == "":
		body = lipgloss.Place(m.cols, picRows, lipgloss.Center, lipgloss.Center, "Loading…")
	case m.inFlight():
		// Pad first: the badge sits on the bottom rows, which a short
		// Glyph body (see below) doesn't have yet.
		body = overlayLoadingBadge(padLinesBottom(body, picRows), m.cols, picRows)
	}

	// picture's Glyph mode runs ansimage in ScaleModeFit. Right after a
	// resize that changes the cell rectangle's aspect ratio, the OLD
	// cached source image (still held by picture until the next
	// mapImageMsg lands) has the wrong AR for the new target — fit-mode
	// then saturates the smaller axis and emits fewer than picRows rows.
	// Pad to picRows so the surrounding box's height stays in sync with
	// its sibling columns. Once the new render lands, the body grows
	// back to the natural picRows count and the pad is a no-op.
	body = padLinesBottom(body, picRows)

	// When the height is too small to spare a row, or the source has no
	// credit to show, drop the attribution row rather than starving the map.
	if picRows == m.rows || m.attribution() == "" {
		return tea.NewView(padLinesBottom(body, m.rows))
	}

	attribution := lipgloss.NewStyle().
		Width(m.cols).
		Align(lipgloss.Center).
		Foreground(lipgloss.Color("242")).
		Render(truncateForWidth(m.attribution(), m.cols))

	return tea.NewView(lipgloss.JoinVertical(lipgloss.Left, body, attribution))
}

// blankCellRect returns a cols × rows string of spaces, used as the substrate
// for the loading badge when picture is transiently empty (e.g., re-encoding
// after SetSize / SetImage in Kitty mode).
func blankCellRect(cols, rows int) string {
	return lipgloss.Place(cols, rows, lipgloss.Center, lipgloss.Center, " ")
}

// loadingBadge returns a small bordered "Loading…" box used as the
// composited indicator when a fresher render is in flight.
func loadingBadge() string {
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("11")).
		Foreground(lipgloss.Color("11")).
		Padding(0, 1).
		Render("Loading…")
}

// overlayLoadingBadge composites the loading badge onto the bottom-right
// corner of content, keeping the middle of the map unobstructed.
func overlayLoadingBadge(content string, cols, rows int) string {
	return overlayBox(content, cols, rows, loadingBadge(), lipgloss.Right, lipgloss.Bottom)
}

// overlayBox composites overlay onto the cols × rows cell rectangle of
// content at the given horizontal and vertical position. Rows narrower
// than the overlay's column are padded with spaces. If overlay doesn't
// fit, content is returned unchanged.
func overlayBox(content string, cols, rows int, overlay string, hPos, vPos lipgloss.Position) string {
	overlayLines := strings.Split(overlay, "\n")
	overlayH := len(overlayLines)
	overlayW := 0
	for _, l := range overlayLines {
		if w := lipgloss.Width(l); w > overlayW {
			overlayW = w
		}
	}
	if overlayW <= 0 || overlayH <= 0 || overlayW > cols || overlayH > rows {
		return content
	}

	x := int(float64(cols-overlayW) * float64(hPos))
	y := int(float64(rows-overlayH) * float64(vPos))

	lines := strings.Split(content, "\n")
	for i, ol := range overlayLines {
		ly := y + i
		if ly < 0 || ly >= len(lines) {
			continue
		}
		left := ansi.Cut(lines[ly], 0, x)
		if pad := x - lipgloss.Width(left); pad > 0 {
			left += strings.Repeat(" ", pad)
		}
		right := ansi.Cut(lines[ly], x+overlayW, cols)
		lines[ly] = left + ol + right
	}
	return strings.Join(lines, "\n")
}

// padLinesBottom appends blank lines to s until it has at least n lines.
// Used to backfill the body when the underlying renderer returns fewer
// rows than the cell rectangle expects (typically right after a resize
// that changes the cell-rect aspect ratio while picture still holds an
// image rendered for the previous AR).
func padLinesBottom(s string, n int) string {
	if n <= 0 {
		return s
	}
	have := 1 + strings.Count(s, "\n")
	if have >= n {
		return s
	}
	return s + strings.Repeat("\n", n-have)
}

// truncateForWidth shrinks s with an ellipsis so it fits in width terminal
// cells. Returns "" if width is non-positive. Suitable for ASCII captions;
// rune-aware enough for the © symbol.
func truncateForWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	runes := []rune(s)
	if width == 1 {
		return string(runes[:1])
	}
	return string(runes[:width-1]) + "…"
}

// plainText keeps the printable runes and newlines of s: an error can carry
// what a tile server or geocoder sent, which must not reach the terminal as
// escape sequences.
func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || unicode.IsPrint(r) {
			return r
		}
		if r == '\t' {
			return ' '
		}
		return -1
	}, s)
}
