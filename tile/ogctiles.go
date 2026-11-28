package tile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// OGCTiles is a raster Source backed by an OGC API - Tiles 1.0 endpoint using
// the WebMercatorQuad (EPSG:3857) tiling scheme.
//
// URL is a URI template containing {tileMatrix}, {tileRow}, and {tileCol}, for
// example "https://geo.example/tiles/WebMercatorQuad/{tileMatrix}/{tileRow}/{tileCol}.png".
// An empty URL is a valid "no tiles" source.
type OGCTiles struct {
	Name        string
	URL         string
	Attribution string
	TileSize    int
	MinZoom     int
	MaxZoom     int
	MatrixIDs   map[int]string
	Limits      map[int]MatrixLimits
	Placeholder color.Color

	// Token is an optional Bearer token (for example for NTCloud).
	// Tokens require HTTPS; redirects must stay on the request origin.
	Token     string
	UserAgent string
	Client    *http.Client
}

// Info implements Source. When Name is empty, Info derives a collision-free
// cache key from the templated endpoint URL and matrix identifiers.
func (o OGCTiles) Info() Info {
	name := o.Name
	if name == "" && o.URL != "" {
		name = o.defaultCacheName()
	}
	return Info{
		Name:        name,
		Attribution: o.Attribution,
		TileSize:    o.TileSize,
		MaxZoom:     o.MaxZoom,
		Placeholder: o.Placeholder,
	}
}

func (o OGCTiles) defaultCacheName() string {
	var b strings.Builder
	b.WriteString("ogc-tiles|url=")
	b.WriteString(sanitizeCacheEndpoint(o.URL))
	if len(o.MatrixIDs) > 0 {
		zooms := make([]int, 0, len(o.MatrixIDs))
		for z := range o.MatrixIDs {
			zooms = append(zooms, z)
		}
		sort.Ints(zooms)
		for _, z := range zooms {
			b.WriteString("|m")
			b.WriteString(strconv.Itoa(z))
			b.WriteByte('=')
			b.WriteString(o.MatrixIDs[z])
		}
	}
	return b.String()
}

// Valid reports whether o has a complete OGC API - Tiles URI template.
func (o OGCTiles) Valid() bool {
	return o.URL != "" &&
		hasCaseInsensitivePlaceholder(o.URL, "tileMatrix") &&
		hasCaseInsensitivePlaceholder(o.URL, "tileRow") &&
		hasCaseInsensitivePlaceholder(o.URL, "tileCol")
}

func (o OGCTiles) matrixID(z int) string {
	if id, ok := o.MatrixIDs[z]; ok && id != "" {
		return id
	}
	return strconv.Itoa(z)
}

func (o OGCTiles) inRange(id ID) bool {
	if id.Z < o.MinZoom || id.Z < 0 || id.Z > o.Info().Max() {
		return false
	}
	if o.Limits != nil {
		lim, ok := o.Limits[id.Z]
		if !ok || !lim.contains(id.X, id.Y) {
			return false
		}
	}
	return true
}

// TileURL expands the OGC API - Tiles URI template for one tile.
func (o OGCTiles) TileURL(z, x, y int) string {
	if !o.Valid() {
		return ""
	}
	return expandTemplateCaseInsensitive(o.URL, map[string]string{
		"tilematrix": o.matrixID(z),
		"tilerow":    strconv.Itoa(y),
		"tilecol":    strconv.Itoa(x),
	})
}

// TileData implements DataSource.
func (o OGCTiles) TileData(ctx context.Context, id ID) ([]byte, error) {
	r, err := o.TileDataMeta(ctx, id, Validators{})
	return r.Data, err
}

// TileDataMeta implements MetadataSource.
func (o OGCTiles) TileDataMeta(ctx context.Context, id ID, validators Validators) (TileResponse, error) {
	if !o.Valid() {
		return TileResponse{}, ErrNoSource
	}
	if !o.inRange(id) {
		return TileResponse{}, ErrNotFound
	}
	return fetchTileHTTP(ctx, o.TileURL(id.Z, id.X, id.Y), o.Client, o.UserAgent, o.Token, validators)
}

// Tile implements Source.
func (o OGCTiles) Tile(ctx context.Context, id ID) (image.Image, error) {
	data, err := o.TileData(ctx, id)
	if err != nil {
		return nil, err
	}
	img, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("tile: decode %d/%d/%d: %w", id.Z, id.X, id.Y, err)
	}
	return img, nil
}

// OGCTilesOptions configures an OGCTiles source parsed from a TileSet or
// TileSets metadata document.
type OGCTilesOptions struct {
	Name        string
	Format      string
	TileSize    int
	Attribution string
	Placeholder color.Color
	BaseURL     string
	Token       string
	UserAgent   string
	Client      *http.Client
}

type ogcCRS struct {
	URI string
}

func (c *ogcCRS) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		c.URI = s
		return nil
	}
	var obj struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(data, &obj); err == nil {
		c.URI = obj.URI
		return nil
	}
	return nil
}

type ogcLink struct {
	Href      string `json:"href"`
	Rel       string `json:"rel"`
	Type      string `json:"type"`
	Templated *bool  `json:"templated,omitempty"`
}

type ogcMatrixLimit struct {
	TileMatrix string `json:"tileMatrix"`
	MinTileRow int    `json:"minTileRow"`
	MaxTileRow int    `json:"maxTileRow"`
	MinTileCol int    `json:"minTileCol"`
	MaxTileCol int    `json:"maxTileCol"`
}

type ogcTileSetDoc struct {
	Title               string           `json:"title"`
	Attribution         string           `json:"attribution"`
	DataType            string           `json:"dataType"`
	CRS                 ogcCRS           `json:"crs"`
	TileMatrixSetURI    string           `json:"tileMatrixSetURI"`
	TileMatrixSetID     string           `json:"tileMatrixSetId"`
	Links               []ogcLink        `json:"links"`
	TileMatrixSetLimits []ogcMatrixLimit `json:"tileMatrixSetLimits"`
	TileSets            []ogcTileSetDoc  `json:"tilesets"`
}

// ParseOGCTileSet parses an OGC API - Tiles 1.0 TileSet JSON document (or a
// TileSets collection containing an inline templated item link) into an OGCTiles Source.
func ParseOGCTileSet(r io.Reader, o OGCTilesOptions) (OGCTiles, error) {
	doc, err := decodeOGCTileSetDoc(r)
	if err != nil {
		return OGCTiles{}, err
	}
	if len(doc.TileSets) > 0 {
		entryErr := ErrUnsupportedCRS
		for i := range doc.TileSets {
			src, err := buildOGCTilesFromDoc(doc.TileSets[i], o)
			if err == nil {
				return src, nil
			}
			if !errors.Is(err, ErrUnsupportedCRS) {
				entryErr = err
			}
		}
		if len(doc.Links) > 0 {
			if src, err := buildOGCTilesFromDoc(doc, o); err == nil {
				return src, nil
			}
		}
		return OGCTiles{}, entryErr
	}
	return buildOGCTilesFromDoc(doc, o)
}

// OpenOGCTiles fetches an OGC API - Tiles TileSet (or TileSets list) JSON
// document and returns a configured OGCTiles Source.
func OpenOGCTiles(ctx context.Context, tilesetURL string, o OGCTilesOptions) (OGCTiles, error) {
	body, finalURL, err := fetchMetadataDoc(ctx, tilesetURL, "application/json", o.Client, o.UserAgent, o.Token)
	if err != nil {
		return OGCTiles{}, err
	}
	if o.BaseURL == "" {
		o.BaseURL = finalURL
	}
	doc, err := decodeOGCTileSetDoc(bytes.NewReader(body))
	if err != nil {
		return OGCTiles{}, err
	}
	if len(doc.TileSets) > 0 {
		for _, entry := range doc.TileSets {
			if !isOGCTileSetCompatible(entry) {
				continue
			}
			if src, err := buildOGCTilesFromDoc(entry, o); err == nil {
				return src, nil
			}
			if selfHref := pickOGCSelfLink(entry.Links); selfHref != "" {
				resolved, err := resolveResourceURL(o.BaseURL, selfHref, o.Token)
				if err != nil {
					return OGCTiles{}, err
				}
				subBody, subFinal, err := fetchMetadataDoc(ctx, resolved, "application/json", o.Client, o.UserAgent, o.Token)
				if err != nil {
					return OGCTiles{}, err
				}
				subOpts := o
				subOpts.BaseURL = subFinal
				return ParseOGCTileSet(bytes.NewReader(subBody), subOpts)
			}
		}
		return OGCTiles{}, ErrUnsupportedCRS
	}
	return buildOGCTilesFromDoc(doc, o)
}

func decodeOGCTileSetDoc(r io.Reader) (ogcTileSetDoc, error) {
	var doc ogcTileSetDoc
	raw, err := io.ReadAll(io.LimitReader(r, maxCapabilitiesBytes+1))
	if err != nil {
		return doc, err
	}
	if len(raw) > maxCapabilitiesBytes {
		return doc, fmt.Errorf("tile: OGC tileset document exceeds %d bytes", maxCapabilitiesBytes)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, fmt.Errorf("tile: decode OGC tileset JSON: %w", err)
	}
	if len(doc.Links) > maxCapabilitiesItems || len(doc.TileMatrixSetLimits) > maxCapabilitiesItems || len(doc.TileSets) > maxCapabilitiesItems {
		return doc, errors.New("tile: OGC tileset exceeds element limit")
	}
	return doc, nil
}

func isOGCTileSetCompatible(doc ogcTileSetDoc) bool {
	dt := strings.ToLower(strings.TrimSpace(doc.DataType))
	if dt == "vector" {
		return false
	}
	if dt != "" && dt != "map" && dt != "coverage" {
		return false
	}
	if doc.CRS.URI == "" && doc.TileMatrixSetURI == "" && doc.TileMatrixSetID == "" {
		return true
	}
	return isWebMercatorCRS(doc.CRS.URI) || isWellKnownMercatorName(doc.TileMatrixSetURI) || isWellKnownMercatorName(doc.TileMatrixSetID)
}

func pickOGCSelfLink(links []ogcLink) string {
	for _, l := range links {
		rel := strings.ToLower(strings.TrimSpace(l.Rel))
		if rel == "self" || strings.HasSuffix(rel, "/tileset") || strings.HasSuffix(rel, "/tileset-metadata") {
			if l.Type == "" || strings.Contains(strings.ToLower(l.Type), "json") {
				return l.Href
			}
		}
	}
	return ""
}

func buildOGCTilesFromDoc(doc ogcTileSetDoc, o OGCTilesOptions) (OGCTiles, error) {
	if strings.EqualFold(strings.TrimSpace(doc.DataType), "vector") {
		return OGCTiles{}, ErrUnsupportedFormat
	}
	if !isOGCTileSetCompatible(doc) {
		return OGCTiles{}, ErrUnsupportedCRS
	}
	itemHref, err := pickOGCItemTemplate(doc.Links, o.Format)
	if err != nil {
		return OGCTiles{}, err
	}
	resolvedURL, err := resolveResourceURL(o.BaseURL, itemHref, o.Token)
	if err != nil {
		return OGCTiles{}, err
	}

	var limits map[int]MatrixLimits
	var matrixIDs map[int]string
	minZoom, maxZoom := 0, 0
	if len(doc.TileMatrixSetLimits) > 0 {
		limits = make(map[int]MatrixLimits, len(doc.TileMatrixSetLimits))
		matrixIDs = make(map[int]string, len(doc.TileMatrixSetLimits))
		minZoom = MaxCoverZoom + 1
		maxZoom = -1
		for _, lim := range doc.TileMatrixSetLimits {
			z, ok := parseMatrixZoom(lim.TileMatrix)
			if !ok || z < 0 || z > MaxCoverZoom {
				continue
			}
			n := 1 << uint(z)
			if lim.MinTileCol < 0 || lim.MaxTileCol < lim.MinTileCol || lim.MinTileRow < 0 || lim.MaxTileRow < lim.MinTileRow {
				continue
			}
			clamped := MatrixLimits{
				MinCol: lim.MinTileCol,
				MaxCol: min(lim.MaxTileCol, n-1),
				MinRow: lim.MinTileRow,
				MaxRow: min(lim.MaxTileRow, n-1),
			}
			if clamped.MinCol > clamped.MaxCol || clamped.MinRow > clamped.MaxRow {
				continue
			}
			limits[z] = clamped
			matrixIDs[z] = strings.TrimSpace(lim.TileMatrix)
			minZoom = min(minZoom, z)
			maxZoom = max(maxZoom, z)
		}
		if maxZoom < 0 {
			return OGCTiles{}, ErrUnsupportedCRS
		}
	}

	attr := o.Attribution
	if attr == "" {
		attr = doc.Attribution
	}

	src := OGCTiles{
		Name:        o.Name,
		URL:         resolvedURL,
		Attribution: plainText(attr),
		TileSize:    o.TileSize,
		MinZoom:     minZoom,
		MaxZoom:     maxZoom,
		MatrixIDs:   matrixIDs,
		Limits:      limits,
		Placeholder: o.Placeholder,
		Token:       o.Token,
		UserAgent:   o.UserAgent,
		Client:      o.Client,
	}
	if src.Name == "" {
		src.Name = src.defaultCacheName()
	}
	if !src.Valid() {
		return OGCTiles{}, ErrNoSource
	}
	return src, nil
}

func pickOGCItemTemplate(links []ogcLink, requestedFormat string) (string, error) {
	candidates := preferredRasterFormats
	if requestedFormat != "" {
		if !supportedRasterFormat(requestedFormat) {
			return "", ErrUnsupportedFormat
		}
		candidates = []string{requestedFormat}
	}
	for _, want := range candidates {
		for _, l := range links {
			if !strings.EqualFold(strings.TrimSpace(l.Rel), "item") {
				continue
			}
			if l.Templated != nil && !*l.Templated {
				continue
			}
			if !hasCaseInsensitivePlaceholder(l.Href, "tileMatrix") ||
				!hasCaseInsensitivePlaceholder(l.Href, "tileRow") ||
				!hasCaseInsensitivePlaceholder(l.Href, "tileCol") {
				continue
			}
			if l.Type == "" {
				if matchesFormatExtension(l.Href, want) {
					return l.Href, nil
				}
				continue
			}
			if strings.EqualFold(strings.SplitN(strings.TrimSpace(l.Type), ";", 2)[0], strings.SplitN(want, ";", 2)[0]) {
				return l.Href, nil
			}
		}
	}
	return "", ErrUnsupportedFormat
}

func matchesFormatExtension(href, mime string) bool {
	path := strings.ToLower(strings.SplitN(href, "?", 2)[0])
	switch strings.ToLower(mime) {
	case "image/png", "image/png8", "image/png24", "image/png32":
		return strings.HasSuffix(path, ".png")
	case "image/webp":
		return strings.HasSuffix(path, ".webp")
	case "image/jpeg", "image/jpg":
		return strings.HasSuffix(path, ".jpg") || strings.HasSuffix(path, ".jpeg")
	case "image/jpgpng", "image/vnd.jpeg-png", "image/vnd.jpeg-png8":
		return strings.HasSuffix(path, ".jpgpng")
	}
	return false
}

func parseMatrixZoom(id string) (int, bool) {
	id = strings.TrimSpace(id)
	if z, err := strconv.Atoi(id); err == nil {
		return z, true
	}
	if idx := strings.LastIndexByte(id, ':'); idx >= 0 {
		if z, err := strconv.Atoi(id[idx+1:]); err == nil {
			return z, true
		}
	}
	return 0, false
}
