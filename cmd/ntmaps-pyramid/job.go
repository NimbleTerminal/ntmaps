package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/geodata"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/latlongrid"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
	"nimbleterminal.dev/ntmaps/tile/pyramid"
	_ "nimbleterminal.dev/ntmaps/tile/pyramid/webp" // lets a job encode WebP
	"nimbleterminal.dev/ntmaps/tile/rasterfile"
	"nimbleterminal.dev/ntmaps/tile/vectordraw"
)

const maxJobBytes = 1 << 20

// jobFile is the JSON a bake is described in. Relative paths in it are
// relative to the file.
type jobFile struct {
	Plan      pyramid.Plan `json:"plan"`
	Source    sourceSpec   `json:"source"`
	Fallbacks []sourceSpec `json:"fallbacks,omitempty"`
	// Missing is what to do about a tile no source has: "error" (the
	// default), "overzoom" or "skip".
	Missing  pyramid.Missing   `json:"missing,omitempty"`
	Encode   *pyramid.Encode   `json:"encode,omitempty"`
	Overview *pyramid.Overview `json:"overview,omitempty"`
	Output   string            `json:"output,omitempty"`
	Fetch    fetchSpec         `json:"fetch,omitempty"`
}

type fetchSpec struct {
	Concurrency int     `json:"concurrency,omitempty"`
	Rate        float64 `json:"rate,omitempty"`
	Retries     int     `json:"retries,omitempty"`
	UserAgent   string  `json:"user_agent,omitempty"`
}

// sourceSpec says where tiles come from and carries the caller's words
// about it into the provenance file.
type sourceSpec struct {
	Name string `json:"name"`
	// Kind is "xyz", "wmts", "ogc-tiles", "pmtiles", "raster", "vector"
	// or "latlon".
	Kind string `json:"kind"`

	// URL is, by kind: an XYZ template with {z}, {x}, {y}, or with {bbox}
	// (the tile's Web Mercator box) for a WMS GetMap or ArcGIS export
	// address; a WMTS
	// capabilities address or a tile template with {TileMatrix},
	// {TileRow}, {TileCol}; an OGC API tileset address; a PMTiles file
	// path or address; for latlon, a template with {z} for the level,
	// {x} for the column and {y} for the row.
	URL string `json:"url,omitempty"`

	// For wmts.
	Layer         string            `json:"layer,omitempty"`
	Style         string            `json:"style,omitempty"`
	TileMatrixSet string            `json:"tile_matrix_set,omitempty"`
	Format        string            `json:"format,omitempty"`
	Dimensions    map[string]string `json:"dimensions,omitempty"`

	TileSize int `json:"tile_size,omitempty"`
	MaxZoom  int `json:"max_zoom,omitempty"`

	// For raster: pictures in plain latitude and longitude. A picture
	// with no bounds covers the whole Earth.
	Pictures []pictureSpec `json:"pictures,omitempty"`
	Keep     int           `json:"keep,omitempty"`

	// For vector: the style file; the files it names are beside it.
	StyleFile string `json:"style_file,omitempty"`
	// For vector: the most each file may hold, when the defaults (64 MB,
	// a million positions, 100,000 features) are too small for it.
	Limits *limitsSpec `json:"limits,omitempty"`

	// For latlon: the grid.
	Grid *gridSpec `json:"grid,omitempty"`

	// Carried into the provenance file as written.
	Address     string `json:"address,omitempty"`
	Date        string `json:"date,omitempty"`
	Attribution string `json:"attribution,omitempty"`
	Terms       string `json:"terms,omitempty"`
}

type pictureSpec struct {
	Path  string  `json:"path"`
	South float64 `json:"south,omitempty"`
	West  float64 `json:"west,omitempty"`
	North float64 `json:"north,omitempty"`
	East  float64 `json:"east,omitempty"`
}

type limitsSpec struct {
	Bytes     int64 `json:"bytes,omitempty"`
	Positions int   `json:"positions,omitempty"`
	Features  int   `json:"features,omitempty"`
}

type gridSpec struct {
	Span     float64 `json:"span,omitempty"`
	MinLevel int     `json:"min_level,omitempty"`
	MaxLevel int     `json:"max_level"`
	TileSize int     `json:"tile_size,omitempty"`
}

var errJob = errors.New("invalid job")

// parseJob decodes and checks a job file without opening anything it
// names. Unknown members are errors.
func parseJob(data []byte) (jobFile, error) {
	var j jobFile
	if len(data) > maxJobBytes {
		return j, fmt.Errorf("%w: over %d bytes", errJob, maxJobBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return jobFile{}, fmt.Errorf("%w: %v", errJob, err)
	}
	if dec.More() {
		return jobFile{}, fmt.Errorf("%w: text after the job", errJob)
	}
	if err := j.Plan.Validate(); err != nil {
		return jobFile{}, fmt.Errorf("%w: %v", errJob, err)
	}
	switch j.Missing {
	case "", pyramid.MissingError, pyramid.MissingOverzoom, pyramid.MissingSkip:
	default:
		return jobFile{}, fmt.Errorf("%w: missing %q (want error, overzoom or skip)", errJob, string(j.Missing))
	}
	names := map[string]bool{}
	for i, s := range append([]sourceSpec{j.Source}, j.Fallbacks...) {
		what := "source"
		if i > 0 {
			what = fmt.Sprintf("fallback %d", i-1)
		}
		if err := s.validate(); err != nil {
			return jobFile{}, fmt.Errorf("%w: %s: %v", errJob, what, err)
		}
		if names[s.Name] {
			return jobFile{}, fmt.Errorf("%w: %s: the name %q is used twice", errJob, what, s.Name)
		}
		names[s.Name] = true
	}
	if f := j.Fetch; f.Concurrency < 0 || f.Concurrency > 64 || f.Rate != f.Rate || f.Rate > 1000 {
		return jobFile{}, fmt.Errorf("%w: fetch: concurrency %d, rate %v", errJob, f.Concurrency, f.Rate)
	}
	return j, nil
}

func (s sourceSpec) validate() error {
	if s.Name == "" {
		return errors.New("no name")
	}
	need := func(what, v string) error {
		if v == "" {
			return fmt.Errorf("a %s source needs %s", s.Kind, what)
		}
		return nil
	}
	if s.TileSize < 0 || s.MaxZoom < 0 || s.Keep < 0 {
		return errors.New("tile_size, max_zoom and keep cannot be negative")
	}
	switch s.Kind {
	case "xyz":
		if err := need("a url", s.URL); err != nil {
			return err
		}
		if strings.Contains(s.URL, "{bbox}") {
			break // a WMS GetMap or export address, asked by box
		}
		for _, v := range []string{"{z}", "{x}", "{y}"} {
			if !strings.Contains(s.URL, v) {
				return fmt.Errorf("an xyz url needs %s, or {bbox}", v)
			}
		}
	case "wmts", "ogc-tiles", "pmtiles":
		return need("a url", s.URL)
	case "raster":
		if len(s.Pictures) == 0 {
			return errors.New("a raster source needs pictures")
		}
		for _, p := range s.Pictures {
			if p.Path == "" {
				return errors.New("a picture needs a path")
			}
		}
	case "vector":
		if l := s.Limits; l != nil && (l.Bytes < 0 || l.Positions < 0 || l.Features < 0) {
			return errors.New("limits cannot be negative")
		}
		return need("a style_file", s.StyleFile)
	case "latlon":
		if err := need("a url", s.URL); err != nil {
			return err
		}
		if s.Grid == nil {
			return errors.New("a latlon source needs a grid")
		}
	default:
		return fmt.Errorf("kind %q (want xyz, wmts, ogc-tiles, pmtiles, raster, vector or latlon)", s.Kind)
	}
	return nil
}

// cacheName keys the disk cache by everything that decides which bytes a
// tile has, so that two jobs reusing a name for different services never
// read each other's tiles. For a latlon source that includes the grid and
// the tile size: its tiles are made from the grid's, so the same address
// read as another grid gives other pictures.
func (s sourceSpec) cacheName() string {
	parts := s.fetchedParts()
	if s.Kind == "latlon" && s.Grid != nil {
		g := s.Grid
		parts = append(parts, "grid",
			strconv.FormatFloat(g.Span, 'g', -1, 64), strconv.Itoa(g.MinLevel), strconv.Itoa(g.MaxLevel),
			strconv.Itoa(g.TileSize), strconv.Itoa(s.TileSize))
	}
	return s.Name + "#" + hashParts(parts)
}

// fetchedName keys the tiles fetched as they are from a latlon source's
// grid. They depend on the address alone, so a change to how the grid is
// read reuses them.
func (s sourceSpec) fetchedName() string {
	return s.Name + "#" + hashParts(s.fetchedParts()) + "-grid"
}

// fetchedParts is what decides the bytes a service returns for a tile.
func (s sourceSpec) fetchedParts() []string {
	dims := make([]string, 0, len(s.Dimensions))
	for k, v := range s.Dimensions {
		dims = append(dims, k+"="+v)
	}
	sort.Strings(dims)
	return append([]string{s.Kind, s.URL, s.Layer, s.Style, s.TileMatrixSet, s.Format}, dims...)
}

func hashParts(parts []string) string {
	h := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(h, "%d:%s\n", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func isURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// env is what opening a source needs beyond its spec.
type env struct {
	dir       string // the job file's directory, for relative paths
	userAgent string
	cacheDir  string
}

func (e env) path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(e.dir, p)
}

// open builds the tile source a spec describes. Kinds that read a
// capabilities document ask the network for it here.
func (s sourceSpec) open(ctx context.Context, e env) (pyramid.Source, error) {
	out := pyramid.Source{
		Name:        s.Name,
		Address:     s.Address,
		Layer:       s.Layer,
		Date:        s.Date,
		Attribution: s.Attribution,
		Terms:       s.Terms,
	}
	if out.Address == "" {
		out.Address = s.URL
	}
	var err error
	switch s.Kind {
	case "xyz":
		out.Tiles = tile.Provider{Name: s.cacheName(), URL: s.URL, Attribution: s.Attribution, TileSize: s.TileSize, MaxZoom: s.MaxZoom, UserAgent: e.userAgent}
	case "wmts":
		lower := strings.ToLower(s.URL)
		if strings.Contains(lower, "{tilematrix}") {
			out.Tiles = tile.WMTS{
				Name: s.cacheName(), URL: s.URL, Layer: s.Layer, Style: s.Style, TileMatrixSet: s.TileMatrixSet,
				Format: s.Format, Dimensions: s.Dimensions, Attribution: s.Attribution,
				TileSize: s.TileSize, MaxZoom: s.MaxZoom, UserAgent: e.userAgent,
			}
			break
		}
		var w tile.WMTS
		w, err = tile.OpenWMTS(ctx, s.URL, tile.WMTSOptions{
			Name: s.cacheName(), Layer: s.Layer, Style: s.Style, TileMatrixSet: s.TileMatrixSet,
			Format: s.Format, Dimensions: s.Dimensions, Attribution: s.Attribution, UserAgent: e.userAgent,
		})
		if errors.Is(err, tile.ErrUnsupportedCRS) {
			err = fmt.Errorf("%w; a latitude and longitude grid can be read with a latlon source", err)
		}
		if s.MaxZoom > 0 {
			w.MaxZoom = s.MaxZoom
		}
		out.Tiles = w
		if out.Layer == "" {
			out.Layer = w.Layer
		}
	case "ogc-tiles":
		out.Tiles, err = tile.OpenOGCTiles(ctx, s.URL, tile.OGCTilesOptions{
			Name: s.cacheName(), Format: s.Format, TileSize: s.TileSize, Attribution: s.Attribution, UserAgent: e.userAgent,
		})
	case "pmtiles":
		o := pmtiles.Options{Name: s.cacheName(), TileSize: s.TileSize}
		if isURL(s.URL) {
			out.Tiles, err = pmtiles.OpenURL(s.URL, nil, e.userAgent, o)
		} else {
			out.Tiles, err = pmtiles.Open(e.path(s.URL), o)
		}
	case "raster":
		pics := make([]rasterfile.Picture, len(s.Pictures))
		for i, p := range s.Pictures {
			pics[i] = rasterfile.Picture{Path: e.path(p.Path), South: p.South, West: p.West, North: p.North, East: p.East}
		}
		if out.Address == "" {
			out.Address = s.Pictures[0].Path
		}
		out.Tiles, err = rasterfile.Open(pics, rasterfile.Options{
			Name: s.cacheName(), Attribution: s.Attribution, TileSize: s.TileSize, MaxZoom: s.MaxZoom, Keep: s.Keep,
		})
	case "vector":
		path := e.path(s.StyleFile)
		if out.Address == "" {
			out.Address = s.StyleFile
		}
		var raw []byte
		if raw, err = os.ReadFile(path); err != nil {
			break
		}
		var style vectordraw.Style
		if style, err = vectordraw.ParseStyle(raw); err != nil {
			break
		}
		var limits geodata.Limits
		if l := s.Limits; l != nil {
			limits = geodata.Limits{Bytes: l.Bytes, Points: l.Positions, Features: l.Features}
		}
		out.Tiles, err = vectordraw.Open(style, os.DirFS(filepath.Dir(path)), vectordraw.Options{
			Name: s.cacheName(), Attribution: s.Attribution, TileSize: s.TileSize, MaxZoom: s.MaxZoom, Limits: limits,
		})
	case "latlon":
		// The template reads {z}/{y}/{x} as level/row/column.
		grid := tile.Provider{Name: s.fetchedName(), URL: s.URL, Attribution: s.Attribution, TileSize: s.Grid.TileSize, UserAgent: e.userAgent}
		var loader *tile.Loader
		if e.cacheDir != "" {
			loader = tile.NewLoader(tile.Options{Dir: e.cacheDir, DiskCap: -1, MemoryCap: -1})
		}
		out.Tiles, err = latlongrid.New(grid, latlongrid.Options{
			Name: s.cacheName(), Attribution: s.Attribution, Span: s.Grid.Span,
			MinLevel: s.Grid.MinLevel, MaxLevel: s.Grid.MaxLevel, GridTileSize: s.Grid.TileSize,
			TileSize: s.TileSize, Loader: loader,
		})
	}
	if err != nil {
		return pyramid.Source{}, fmt.Errorf("source %q: %w", s.Name, err)
	}
	if out.Attribution == "" {
		out.Attribution = out.Tiles.Info().Attribution
	}
	return out, nil
}
