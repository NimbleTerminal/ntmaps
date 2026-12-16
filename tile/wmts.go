package tile

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"maps"
	"math"
	"math/bits"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"nimbleterminal.dev/ntmaps/internal/geohttp"
	"nimbleterminal.dev/ntmaps/internal/httpua"
)

const (
	maxCapabilitiesBytes = 16 << 20
	maxCapabilitiesItems = 4096
	maxAttributionRunes  = 500
	defaultWMTSStyle     = "default"
	defaultWMTSMatrixSet = "GoogleMapsCompatible"
	defaultWMTSFormat    = "image/png"
)

// ErrUnsupportedCRS is returned when a capabilities or tileset document has
// no Web Mercator (EPSG:3857 / GoogleMapsCompatible / WebMercatorQuad) matrix set.
var ErrUnsupportedCRS = errors.New("tile: no Web Mercator tile matrix set")

// ErrUnsupportedFormat is returned when a layer or tileset offers no supported
// raster image format (PNG, JPEG, or WebP).
var ErrUnsupportedFormat = errors.New("tile: no supported raster image format")

// MatrixLimits bounds the valid tile columns and rows at one zoom level.
// Tiles outside these bounds return ErrNotFound immediately without an HTTP
// request, allowing FirstOf to fall through to a global basemap.
type MatrixLimits struct {
	MinCol, MaxCol int
	MinRow, MaxRow int
}

func (m MatrixLimits) contains(x, y int) bool {
	return x >= m.MinCol && x <= m.MaxCol && y >= m.MinRow && y <= m.MaxRow
}

// WMTS is a raster Source backed by an OGC Web Map Tile Service (WMTS 1.0.0)
// using a Web Mercator (EPSG:3857 / GoogleMapsCompatible) tile matrix set.
//
// URL is either a RESTful resource URL template containing {TileMatrix},
// {TileRow}, and {TileCol} (plus optional {Layer}, {Style}, {TileMatrixSet},
// and custom {Dimension} placeholders), or a KVP service endpoint when URL
// contains no tile coordinate placeholders and Layer is set.
// An empty URL is a valid "no tiles" source.
type WMTS struct {
	Name          string
	URL           string
	Layer         string
	Style         string
	TileMatrixSet string
	Format        string
	Dimensions    map[string]string
	MatrixIDs     map[int]string
	Limits        map[int]MatrixLimits
	Attribution   string
	TileSize      int
	MinZoom       int
	MaxZoom       int
	Placeholder   color.Color

	// Token is an optional Bearer token (for example for NTCloud).
	// Tokens require HTTPS; redirects must stay on the request origin.
	Token     string
	UserAgent string
	Client    *http.Client
}

// Info implements Source. When Name is empty, Info derives a collision-free
// cache key from the endpoint URL, layer, style, matrix set, format, and dimensions.
func (w WMTS) Info() Info {
	name := w.Name
	if name == "" && w.URL != "" {
		name = w.defaultCacheName()
	}
	return Info{
		Name:        name,
		Attribution: w.Attribution,
		TileSize:    w.TileSize,
		MaxZoom:     w.MaxZoom,
		Placeholder: w.Placeholder,
	}
}

func (w WMTS) defaultCacheName() string {
	style := w.Style
	if style == "" {
		style = defaultWMTSStyle
	}
	tms := w.TileMatrixSet
	if tms == "" {
		tms = defaultWMTSMatrixSet
	}
	format := w.Format
	if format == "" {
		format = defaultWMTSFormat
	}
	var b strings.Builder
	b.WriteString("wmts|url=")
	b.WriteString(sanitizeCacheEndpoint(w.URL))
	b.WriteString("|layer=")
	b.WriteString(w.Layer)
	b.WriteString("|style=")
	b.WriteString(style)
	b.WriteString("|tms=")
	b.WriteString(tms)
	b.WriteString("|fmt=")
	b.WriteString(format)
	if len(w.Dimensions) > 0 {
		keys := make([]string, 0, len(w.Dimensions))
		for k := range w.Dimensions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("|dim:")
			b.WriteString(strings.ToLower(k))
			b.WriteByte('=')
			b.WriteString(w.Dimensions[k])
		}
	}
	if len(w.MatrixIDs) > 0 {
		zooms := make([]int, 0, len(w.MatrixIDs))
		for z := range w.MatrixIDs {
			zooms = append(zooms, z)
		}
		sort.Ints(zooms)
		for _, z := range zooms {
			b.WriteString("|m")
			b.WriteString(strconv.Itoa(z))
			b.WriteByte('=')
			b.WriteString(w.MatrixIDs[z])
		}
	}
	return b.String()
}

func sanitizeCacheEndpoint(raw string) string {
	const openSentinel = "__NTMAPS_OPEN_BRACE__"
	const closeSentinel = "__NTMAPS_CLOSE_BRACE__"
	safe := strings.NewReplacer("{", openSentinel, "}", closeSentinel).Replace(strings.TrimSpace(raw))
	u, err := url.Parse(safe)
	if err != nil || u.Scheme == "" {
		return strings.TrimSpace(raw)
	}
	u.User = nil
	return strings.NewReplacer(
		openSentinel, "{",
		closeSentinel, "}",
		url.PathEscape(openSentinel), "{",
		url.PathEscape(closeSentinel), "}",
	).Replace(u.String())
}

// Valid reports whether w has enough configuration to address tiles.
func (w WMTS) Valid() bool {
	if w.URL == "" {
		return false
	}
	if w.isRESTTemplate() {
		return true
	}
	return w.Layer != ""
}

func (w WMTS) isRESTTemplate() bool {
	return hasCaseInsensitivePlaceholder(w.URL, "TileMatrix") &&
		hasCaseInsensitivePlaceholder(w.URL, "TileRow") &&
		hasCaseInsensitivePlaceholder(w.URL, "TileCol")
}

func (w WMTS) matrixID(z int) string {
	if id, ok := w.MatrixIDs[z]; ok && id != "" {
		return id
	}
	return strconv.Itoa(z)
}

func (w WMTS) inRange(id ID) bool {
	if id.Z < w.MinZoom || id.Z < 0 || id.Z > w.Info().Max() {
		return false
	}
	if w.Limits != nil {
		lim, ok := w.Limits[id.Z]
		if !ok || !lim.contains(id.X, id.Y) {
			return false
		}
	}
	return true
}

// dimensions are the name and value of each dimension, sorted by name. Two
// names that differ only in case are one dimension, as a server reads them:
// the one that sorts later is kept, so the same WMTS always asks for the
// same tile.
func (w WMTS) dimensions() [][2]string {
	keys := make([]string, 0, len(w.Dimensions))
	for k := range w.Dimensions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	at := make(map[string]int, len(keys))
	for _, k := range keys {
		lower := strings.ToLower(k)
		if i, ok := at[lower]; ok {
			out[i] = [2]string{k, w.Dimensions[k]}
			continue
		}
		at[lower] = len(out)
		out = append(out, [2]string{k, w.Dimensions[k]})
	}
	return out
}

// TileURL expands the RESTful template or builds a KVP GetTile URL for (z, x, y).
func (w WMTS) TileURL(z, x, y int) string {
	if !w.Valid() {
		return ""
	}
	style := w.Style
	if style == "" {
		style = defaultWMTSStyle
	}
	tms := w.TileMatrixSet
	if tms == "" {
		tms = defaultWMTSMatrixSet
	}
	format := w.Format
	if format == "" {
		format = defaultWMTSFormat
	}
	matrix := w.matrixID(z)
	row := strconv.Itoa(y)
	col := strconv.Itoa(x)

	if w.isRESTTemplate() {
		vars := make(map[string]string, 6+len(w.Dimensions))
		for _, d := range w.dimensions() {
			vars[strings.ToLower(d[0])] = url.PathEscape(d[1])
		}
		vars["layer"] = url.PathEscape(w.Layer)
		vars["style"] = url.PathEscape(style)
		vars["tilematrixset"] = url.PathEscape(tms)
		vars["tilematrix"] = url.PathEscape(matrix)
		vars["tilerow"] = row
		vars["tilecol"] = col
		return expandTemplateCaseInsensitive(w.URL, vars)
	}

	u, err := url.Parse(w.URL)
	if err != nil {
		return ""
	}
	q := u.Query()
	setQueryCaseInsensitive(q, "SERVICE", "WMTS")
	setQueryCaseInsensitive(q, "REQUEST", "GetTile")
	setQueryCaseInsensitive(q, "VERSION", "1.0.0")
	q.Set("LAYER", w.Layer)
	q.Set("STYLE", style)
	q.Set("FORMAT", format)
	q.Set("TILEMATRIXSET", tms)
	q.Set("TILEMATRIX", matrix)
	q.Set("TILEROW", row)
	q.Set("TILECOL", col)
	for _, d := range w.dimensions() {
		q.Set(d[0], d[1])
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// TileData implements DataSource.
func (w WMTS) TileData(ctx context.Context, id ID) ([]byte, error) {
	r, err := w.TileDataMeta(ctx, id, Validators{})
	return r.Data, err
}

// TileDataMeta implements MetadataSource, including conditional GETs,
// per-zoom matrix limits, and Bearer token origin protection.
func (w WMTS) TileDataMeta(ctx context.Context, id ID, validators Validators) (TileResponse, error) {
	if !w.Valid() {
		return TileResponse{}, ErrNoSource
	}
	if !w.inRange(id) {
		return TileResponse{}, ErrNotFound
	}
	return fetchTileHTTP(ctx, w.TileURL(id.Z, id.X, id.Y), w.Client, w.UserAgent, w.Token, validators)
}

// Tile implements Source.
func (w WMTS) Tile(ctx context.Context, id ID) (image.Image, error) {
	data, err := w.TileData(ctx, id)
	if err != nil {
		return nil, err
	}
	img, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("tile: decode %d/%d/%d: %w", id.Z, id.X, id.Y, err)
	}
	return img, nil
}

// WMTSOptions selects a layer, style, format, and matrix set when building a
// WMTS source from a GetCapabilities document. Empty fields choose sensible
// defaults (first Web Mercator layer, default style, PNG/WebP/JPEG).
type WMTSOptions struct {
	Name          string
	Layer         string
	Style         string
	TileMatrixSet string
	Format        string
	Dimensions    map[string]string
	Attribution   string
	Placeholder   color.Color
	BaseURL       string
	Token         string
	UserAgent     string
	Client        *http.Client
}

// WMTSCapabilities holds the parsed contents of an OGC WMTS GetCapabilities document.
type WMTSCapabilities struct {
	Title       string
	Attribution string
	GetTileKVP  string
	Layers      []WMTSLayer
	MatrixSets  []WMTSTileMatrixSet
}

// WMTSLayer describes one layer advertised by WMTS GetCapabilities.
type WMTSLayer struct {
	Identifier     string
	Title          string
	WGS84Bounds    *[4]float64 // optional [west, south, east, north] in degrees
	Styles         []WMTSStyle
	Formats        []string
	Dimensions     []WMTSDimension
	ResourceURLs   []WMTSResourceURL
	MatrixSetLinks []WMTSMatrixSetLink
}

// WMTSStyle describes a layer style in WMTS GetCapabilities.
type WMTSStyle struct {
	Identifier string
	IsDefault  bool
}

// WMTSDimension describes an extra layer dimension such as Time.
type WMTSDimension struct {
	Identifier string
	Default    string
	Values     []string
}

// WMTSResourceURL is a RESTful URL template advertised for a layer.
type WMTSResourceURL struct {
	Format       string
	ResourceType string
	Template     string
}

// WMTSMatrixSetLink links a layer to a TileMatrixSet with optional tile limits.
type WMTSMatrixSetLink struct {
	TileMatrixSet string
	Limits        map[string]MatrixLimits // keyed by TileMatrix Identifier
}

// WMTSTileMatrixSet describes a tiling grid in WMTS GetCapabilities.
type WMTSTileMatrixSet struct {
	Identifier        string
	SupportedCRS      string
	WellKnownScaleSet string
	Matrices          []WMTSTileMatrix
}

// WMTSTileMatrix describes one zoom matrix in a WMTSTileMatrixSet.
type WMTSTileMatrix struct {
	Identifier   string
	TileWidth    int
	TileHeight   int
	MatrixWidth  int
	MatrixHeight int
}

type xmlCapabilities struct {
	ServiceIdentification struct {
		Title             string `xml:"Title"`
		AccessConstraints string `xml:"AccessConstraints"`
	} `xml:"ServiceIdentification"`
	ServiceProvider struct {
		ProviderName string `xml:"ProviderName"`
	} `xml:"ServiceProvider"`
	OperationsMetadata struct {
		Operations []struct {
			Name string `xml:"name,attr"`
			DCP  []struct {
				HTTP struct {
					Get []struct {
						Href        string `xml:"href,attr"`
						Constraints []struct {
							Name          string   `xml:"name,attr"`
							AllowedValues []string `xml:"AllowedValues>Value"`
						} `xml:"Constraint"`
					} `xml:"Get"`
				} `xml:"HTTP"`
			} `xml:"DCP"`
		} `xml:"Operation"`
	} `xml:"OperationsMetadata"`
	Contents struct {
		Layers []struct {
			Identifier       string   `xml:"Identifier"`
			Title            string   `xml:"Title"`
			Formats          []string `xml:"Format"`
			WGS84BoundingBox []struct {
				LowerCorner string `xml:"LowerCorner"`
				UpperCorner string `xml:"UpperCorner"`
			} `xml:"WGS84BoundingBox"`
			Styles []struct {
				Identifier string `xml:"Identifier"`
				IsDefault  bool   `xml:"isDefault,attr"`
			} `xml:"Style"`
			Dimensions []struct {
				Identifier string   `xml:"Identifier"`
				Default    string   `xml:"Default"`
				Values     []string `xml:"Value"`
			} `xml:"Dimension"`
			MatrixSetLinks []struct {
				TileMatrixSet string `xml:"TileMatrixSet"`
				Limits        []struct {
					TileMatrix string `xml:"TileMatrix"`
					MinTileRow int    `xml:"MinTileRow"`
					MaxTileRow int    `xml:"MaxTileRow"`
					MinTileCol int    `xml:"MinTileCol"`
					MaxTileCol int    `xml:"MaxTileCol"`
				} `xml:"TileMatrixSetLimits>TileMatrixLimits"`
			} `xml:"TileMatrixSetLink"`
			ResourceURLs []struct {
				Format       string `xml:"format,attr"`
				ResourceType string `xml:"resourceType,attr"`
				Template     string `xml:"template,attr"`
			} `xml:"ResourceURL"`
		} `xml:"Layer"`
		TileMatrixSets []struct {
			Identifier        string `xml:"Identifier"`
			SupportedCRS      string `xml:"SupportedCRS"`
			WellKnownScaleSet string `xml:"WellKnownScaleSet"`
			Matrices          []struct {
				Identifier   string `xml:"Identifier"`
				TileWidth    int    `xml:"TileWidth"`
				TileHeight   int    `xml:"TileHeight"`
				MatrixWidth  int    `xml:"MatrixWidth"`
				MatrixHeight int    `xml:"MatrixHeight"`
			} `xml:"TileMatrix"`
		} `xml:"TileMatrixSet"`
	} `xml:"Contents"`
}

// ParseWMTSCapabilities decodes an OGC WMTS 1.0.0 GetCapabilities XML document.
func ParseWMTSCapabilities(r io.Reader) (*WMTSCapabilities, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxCapabilitiesBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxCapabilitiesBytes {
		return nil, fmt.Errorf("tile: capabilities document exceeds %d bytes", maxCapabilitiesBytes)
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Entity = map[string]string{}
	var root xml.StartElement
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("tile: decode WMTS capabilities: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok {
			root = se
			break
		}
	}
	if root.Name.Local != "Capabilities" {
		return nil, fmt.Errorf("tile: unexpected WMTS root element <%s>", root.Name.Local)
	}
	var doc xmlCapabilities
	if err := dec.DecodeElement(&doc, &root); err != nil {
		return nil, fmt.Errorf("tile: decode WMTS capabilities: %w", err)
	}
	if len(doc.Contents.Layers) > maxCapabilitiesItems || len(doc.Contents.TileMatrixSets) > maxCapabilitiesItems {
		return nil, errors.New("tile: WMTS capabilities exceeds element limit")
	}

	out := &WMTSCapabilities{
		Title:       plainText(doc.ServiceIdentification.Title),
		Attribution: capabilitiesAttribution(doc.ServiceIdentification.AccessConstraints, doc.ServiceProvider.ProviderName),
	}
	for _, op := range doc.OperationsMetadata.Operations {
		if !strings.EqualFold(op.Name, "GetTile") {
			continue
		}
		for _, dcp := range op.DCP {
			for _, g := range dcp.HTTP.Get {
				href := strings.TrimSpace(g.Href)
				if href == "" {
					continue
				}
				if out.GetTileKVP == "" || allowsKVPEncoding(g.Constraints) {
					out.GetTileKVP = href
					if allowsKVPEncoding(g.Constraints) {
						break
					}
				}
			}
		}
	}
	for _, l := range doc.Contents.Layers {
		id := strings.TrimSpace(l.Identifier)
		if id == "" {
			continue
		}
		layer := WMTSLayer{
			Identifier: id,
			Title:      plainText(l.Title),
		}
		for _, bb := range l.WGS84BoundingBox {
			if b, ok := parseWGS84BoundingBox(bb.LowerCorner, bb.UpperCorner); ok {
				layer.WGS84Bounds = &b
				break
			}
		}
		for _, f := range l.Formats {
			if f = strings.TrimSpace(f); f != "" {
				layer.Formats = append(layer.Formats, f)
			}
		}
		for _, st := range l.Styles {
			if sid := strings.TrimSpace(st.Identifier); sid != "" {
				layer.Styles = append(layer.Styles, WMTSStyle{Identifier: sid, IsDefault: st.IsDefault})
			}
		}
		for _, dim := range l.Dimensions {
			if did := strings.TrimSpace(dim.Identifier); did != "" {
				layer.Dimensions = append(layer.Dimensions, WMTSDimension{
					Identifier: did,
					Default:    strings.TrimSpace(dim.Default),
					Values:     dim.Values,
				})
			}
		}
		for _, ru := range l.ResourceURLs {
			if tmpl := strings.TrimSpace(ru.Template); tmpl != "" {
				layer.ResourceURLs = append(layer.ResourceURLs, WMTSResourceURL{
					Format:       strings.TrimSpace(ru.Format),
					ResourceType: strings.TrimSpace(ru.ResourceType),
					Template:     tmpl,
				})
			}
		}
		for _, link := range l.MatrixSetLinks {
			tms := strings.TrimSpace(link.TileMatrixSet)
			if tms == "" {
				continue
			}
			ml := WMTSMatrixSetLink{TileMatrixSet: tms}
			if len(link.Limits) > 0 && len(link.Limits) <= maxCapabilitiesItems {
				ml.Limits = make(map[string]MatrixLimits, len(link.Limits))
				for _, lim := range link.Limits {
					mid := strings.TrimSpace(lim.TileMatrix)
					if mid == "" || lim.MinTileCol < 0 || lim.MaxTileCol < lim.MinTileCol || lim.MinTileRow < 0 || lim.MaxTileRow < lim.MinTileRow {
						continue
					}
					ml.Limits[mid] = MatrixLimits{
						MinCol: lim.MinTileCol,
						MaxCol: lim.MaxTileCol,
						MinRow: lim.MinTileRow,
						MaxRow: lim.MaxTileRow,
					}
				}
			}
			layer.MatrixSetLinks = append(layer.MatrixSetLinks, ml)
		}
		out.Layers = append(out.Layers, layer)
	}
	for _, ms := range doc.Contents.TileMatrixSets {
		id := strings.TrimSpace(ms.Identifier)
		if id == "" || len(ms.Matrices) > maxCapabilitiesItems {
			continue
		}
		set := WMTSTileMatrixSet{
			Identifier:        id,
			SupportedCRS:      strings.TrimSpace(ms.SupportedCRS),
			WellKnownScaleSet: strings.TrimSpace(ms.WellKnownScaleSet),
		}
		for _, m := range ms.Matrices {
			if mid := strings.TrimSpace(m.Identifier); mid != "" {
				set.Matrices = append(set.Matrices, WMTSTileMatrix{
					Identifier:   mid,
					TileWidth:    m.TileWidth,
					TileHeight:   m.TileHeight,
					MatrixWidth:  m.MatrixWidth,
					MatrixHeight: m.MatrixHeight,
				})
			}
		}
		out.MatrixSets = append(out.MatrixSets, set)
	}
	return out, nil
}

// OpenWMTS fetches a WMTS GetCapabilities document and configures a WMTS Source.
func OpenWMTS(ctx context.Context, capabilitiesURL string, o WMTSOptions) (WMTS, error) {
	body, finalURL, err := fetchMetadataDoc(ctx, capabilitiesURL, "application/xml, text/xml;q=0.9, */*;q=0.1", o.Client, o.UserAgent, o.Token)
	if err != nil {
		return WMTS{}, err
	}
	caps, err := ParseWMTSCapabilities(bytes.NewReader(body))
	if err != nil {
		return WMTS{}, err
	}
	if o.BaseURL == "" {
		o.BaseURL = finalURL
	}
	return caps.NewSource(o)
}

// NewSource configures a Web Mercator WMTS Source from parsed capabilities.
func (c *WMTSCapabilities) NewSource(o WMTSOptions) (WMTS, error) {
	if c == nil || len(c.Layers) == 0 {
		return WMTS{}, errors.New("tile: WMTS capabilities contains no layers")
	}
	sets := make(map[string]WMTSTileMatrixSet, len(c.MatrixSets))
	for _, ms := range c.MatrixSets {
		sets[ms.Identifier] = ms
	}

	var chosenLayer *WMTSLayer
	var chosenLink WMTSMatrixSetLink
	var chosenSet WMTSTileMatrixSet
	var tileSize, minZoom, maxZoom int
	var matrixIDs map[int]string
	var limits map[int]MatrixLimits
	for i := range c.Layers {
		l := &c.Layers[i]
		if o.Layer != "" && l.Identifier != o.Layer {
			continue
		}
		link, set, sz, minZ, maxZ, ids, lims, ok := pickWebMercatorMatrices(l.MatrixSetLinks, sets, o.TileMatrixSet)
		if !ok {
			if o.Layer != "" {
				return WMTS{}, ErrUnsupportedCRS
			}
			continue
		}
		chosenLayer, chosenLink, chosenSet = l, link, set
		tileSize, minZoom, maxZoom, matrixIDs, limits = sz, minZ, maxZ, ids, lims
		if limits == nil && l.WGS84Bounds != nil {
			limits = wgs84BoundsToMatrixLimits(*l.WGS84Bounds, matrixIDs)
		}
		_ = chosenLink
		break
	}
	if chosenLayer == nil {
		if o.Layer != "" {
			return WMTS{}, fmt.Errorf("tile: WMTS layer %q not found", o.Layer)
		}
		return WMTS{}, ErrUnsupportedCRS
	}

	style := o.Style
	if style == "" {
		for _, st := range chosenLayer.Styles {
			if st.IsDefault {
				style = st.Identifier
				break
			}
		}
		if style == "" && len(chosenLayer.Styles) > 0 {
			style = chosenLayer.Styles[0].Identifier
		}
		if style == "" {
			style = defaultWMTSStyle
		}
	}

	templateURL, format, err := pickWMTSResource(*chosenLayer, c.GetTileKVP, o.Format)
	if err != nil {
		return WMTS{}, err
	}
	resolvedURL, err := resolveResourceURL(o.BaseURL, templateURL, o.Token)
	if err != nil {
		return WMTS{}, err
	}

	dims := make(map[string]string)
	for _, d := range chosenLayer.Dimensions {
		if d.Default != "" {
			dims[d.Identifier] = d.Default
		}
	}
	// A caller's value replaces the layer's default for the same dimension
	// however either is capitalized, under the layer's spelling.
	given := slices.Sorted(maps.Keys(o.Dimensions))
	for _, k := range given {
		name := k
		for have := range dims {
			if strings.EqualFold(have, k) {
				name = have
				break
			}
		}
		dims[name] = o.Dimensions[k]
	}

	attr := o.Attribution
	if attr == "" {
		attr = c.Attribution
	}

	src := WMTS{
		Name:          o.Name,
		URL:           resolvedURL,
		Layer:         chosenLayer.Identifier,
		Style:         style,
		TileMatrixSet: chosenSet.Identifier,
		Format:        format,
		Dimensions:    dims,
		MatrixIDs:     matrixIDs,
		Limits:        limits,
		Attribution:   plainText(attr),
		TileSize:      tileSize,
		MinZoom:       minZoom,
		MaxZoom:       maxZoom,
		Placeholder:   o.Placeholder,
		Token:         o.Token,
		UserAgent:     o.UserAgent,
		Client:        o.Client,
	}
	if src.Name == "" {
		src.Name = src.defaultCacheName()
	}
	if !src.Valid() {
		return WMTS{}, ErrNoSource
	}
	return src, nil
}

// pickWebMercatorMatrices prefers well-known GoogleMapsCompatible /
// WebMercatorQuad matrix sets over custom EPSG:3857 scale sets (such as ArcGIS
// Server's default028mm), and skips links whose matrices are not a 2^z×2^z grid.
func pickWebMercatorMatrices(links []WMTSMatrixSetLink, sets map[string]WMTSTileMatrixSet, requested string) (WMTSMatrixSetLink, WMTSTileMatrixSet, int, int, int, map[int]string, map[int]MatrixLimits, bool) {
	for _, wellKnownOnly := range []bool{true, false} {
		for _, link := range links {
			if requested != "" && link.TileMatrixSet != requested {
				continue
			}
			set, ok := sets[link.TileMatrixSet]
			if !ok {
				continue
			}
			wellKnown := isWellKnownMercatorName(set.WellKnownScaleSet) || isWellKnownMercatorName(set.Identifier)
			if wellKnownOnly && requested == "" && !wellKnown {
				continue
			}
			if !wellKnown && !isWebMercatorMatrixSet(set) {
				continue
			}
			tileSize, minZ, maxZ, ids, lims, err := resolveMercatorMatrices(set, link.Limits)
			if err == nil {
				return link, set, tileSize, minZ, maxZ, ids, lims, true
			}
		}
	}
	return WMTSMatrixSetLink{}, WMTSTileMatrixSet{}, 0, 0, 0, nil, nil, false
}

func isWebMercatorMatrixSet(s WMTSTileMatrixSet) bool {
	return isWebMercatorCRS(s.SupportedCRS) || isWellKnownMercatorName(s.WellKnownScaleSet) || isWellKnownMercatorName(s.Identifier)
}

func isWellKnownMercatorName(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return s == "googlemapscompatible" || s == "webmercatorquad" ||
		strings.HasSuffix(s, "/googlemapscompatible") || strings.HasSuffix(s, "/webmercatorquad") ||
		s == "epsg:3857" || s == "epsg:900913"
}

func isWebMercatorCRS(crs string) bool {
	c := strings.ToLower(strings.TrimSpace(crs))
	if c == "" {
		return false
	}
	return c == "epsg:3857" || c == "epsg:900913" ||
		strings.HasSuffix(c, ":3857") || strings.HasSuffix(c, "/3857") ||
		strings.HasSuffix(c, ":900913") || strings.HasSuffix(c, "/900913")
}

func resolveMercatorMatrices(set WMTSTileMatrixSet, rawLimits map[string]MatrixLimits) (tileSize, minZoom, maxZoom int, ids map[int]string, limits map[int]MatrixLimits, err error) {
	if len(set.Matrices) == 0 {
		return 0, 0, 0, nil, nil, ErrUnsupportedCRS
	}
	ids = make(map[int]string)
	if len(rawLimits) > 0 {
		limits = make(map[int]MatrixLimits)
	}
	minZoom = MaxCoverZoom + 1
	maxZoom = -1
	for _, m := range set.Matrices {
		if m.TileWidth <= 0 || m.TileWidth != m.TileHeight || m.TileWidth > MaxTileEdge {
			continue
		}
		if m.MatrixWidth <= 0 || m.MatrixWidth != m.MatrixHeight || bits.OnesCount(uint(m.MatrixWidth)) != 1 {
			continue
		}
		z := bits.TrailingZeros(uint(m.MatrixWidth))
		if z < 0 || z > MaxCoverZoom {
			continue
		}
		if tileSize == 0 {
			tileSize = m.TileWidth
		} else if m.TileWidth != tileSize {
			continue
		}
		ids[z] = m.Identifier
		n := 1 << uint(z)
		if rawLimits != nil {
			lim, ok := rawLimits[m.Identifier]
			if !ok {
				continue
			}
			lim.MaxCol = min(lim.MaxCol, n-1)
			lim.MaxRow = min(lim.MaxRow, n-1)
			if lim.MinCol > lim.MaxCol || lim.MinRow > lim.MaxRow {
				continue
			}
			limits[z] = lim
		}
		minZoom = min(minZoom, z)
		maxZoom = max(maxZoom, z)
	}
	if maxZoom < 0 {
		return 0, 0, 0, nil, nil, ErrUnsupportedCRS
	}
	return tileSize, minZoom, maxZoom, ids, limits, nil
}

// preferredRasterFormats orders raster MIME types advertised by WMTS and OGC
// API - Tiles servers, including ArcGIS mixed JPEG/PNG ("image/jpgpng") and
// OGC/GeoServer mixed or bit-depth PNG variants. Decode sniffs actual image
// magic bytes on each tile response.
var preferredRasterFormats = []string{
	"image/png",
	"image/png32",
	"image/png24",
	"image/png8",
	"image/webp",
	"image/jpgpng",
	"image/vnd.jpeg-png",
	"image/vnd.jpeg-png8",
	"image/jpeg",
	"image/jpg",
}

func supportedRasterFormat(mime string) bool {
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	for _, want := range preferredRasterFormats {
		if base == want {
			return true
		}
	}
	return false
}

func parseWGS84BoundingBox(lower, upper string) ([4]float64, bool) {
	lf := strings.Fields(lower)
	uf := strings.Fields(upper)
	if len(lf) < 2 || len(uf) < 2 {
		return [4]float64{}, false
	}
	west, err1 := strconv.ParseFloat(lf[0], 64)
	south, err2 := strconv.ParseFloat(lf[1], 64)
	east, err3 := strconv.ParseFloat(uf[0], 64)
	north, err4 := strconv.ParseFloat(uf[1], 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return [4]float64{}, false
	}
	if math.IsNaN(west) || math.IsNaN(south) || math.IsNaN(east) || math.IsNaN(north) ||
		math.IsInf(west, 0) || math.IsInf(south, 0) || math.IsInf(east, 0) || math.IsInf(north, 0) {
		return [4]float64{}, false
	}
	if west < -180 || east > 180 || west > east || south < -90 || north > 90 || south > north {
		return [4]float64{}, false
	}
	return [4]float64{west, south, east, north}, true
}

func wgs84BoundsToMatrixLimits(b [4]float64, matrixIDs map[int]string) map[int]MatrixLimits {
	west, south, east, north := b[0], b[1], b[2], b[3]
	if west <= -179.9 && east >= 179.9 && south <= -85 && north >= 85 {
		return nil
	}
	limits := make(map[int]MatrixLimits, len(matrixIDs))
	for z := range matrixIDs {
		if z < 0 || z > MaxCoverZoom {
			continue
		}
		n := 1 << uint(z)
		minX, minY, _ := Project(north, west, z, 1)
		maxX, maxY, _ := Project(south, east, z, 1)
		limits[z] = MatrixLimits{
			MinCol: max(0, min(n-1, int(math.Floor(minX)))),
			MaxCol: max(0, min(n-1, int(math.Floor(maxX)))),
			MinRow: max(0, min(n-1, int(math.Floor(minY)))),
			MaxRow: max(0, min(n-1, int(math.Floor(maxY)))),
		}
	}
	if len(limits) == 0 {
		return nil
	}
	return limits
}

func pickWMTSResource(layer WMTSLayer, kvpHref, requestedFormat string) (urlStr, format string, err error) {
	candidates := preferredRasterFormats
	if requestedFormat != "" {
		if !supportedRasterFormat(requestedFormat) {
			return "", "", ErrUnsupportedFormat
		}
		candidates = []string{requestedFormat}
	}

	for _, want := range candidates {
		for _, ru := range layer.ResourceURLs {
			if (ru.ResourceType == "" || strings.EqualFold(ru.ResourceType, "tile")) &&
				strings.EqualFold(strings.SplitN(ru.Format, ";", 2)[0], strings.SplitN(want, ";", 2)[0]) &&
				hasCaseInsensitivePlaceholder(ru.Template, "TileMatrix") &&
				hasCaseInsensitivePlaceholder(ru.Template, "TileRow") &&
				hasCaseInsensitivePlaceholder(ru.Template, "TileCol") {
				return ru.Template, ru.Format, nil
			}
		}
	}
	if kvpHref != "" {
		for _, want := range candidates {
			if len(layer.Formats) == 0 {
				return kvpHref, want, nil
			}
			for _, f := range layer.Formats {
				if strings.EqualFold(strings.SplitN(f, ";", 2)[0], strings.SplitN(want, ";", 2)[0]) {
					return kvpHref, f, nil
				}
			}
		}
	}
	return "", "", ErrUnsupportedFormat
}

func allowsKVPEncoding(constraints []struct {
	Name          string   `xml:"name,attr"`
	AllowedValues []string `xml:"AllowedValues>Value"`
}) bool {
	for _, c := range constraints {
		if strings.EqualFold(c.Name, "GetEncoding") {
			for _, v := range c.AllowedValues {
				if strings.EqualFold(strings.TrimSpace(v), "KVP") {
					return true
				}
			}
			return false
		}
	}
	return true
}

func capabilitiesAttribution(constraints, provider string) string {
	c := plainText(constraints)
	if strings.EqualFold(c, "none") {
		c = ""
	}
	p := plainText(provider)
	switch {
	case c != "" && p != "" && !strings.Contains(strings.ToLower(c), strings.ToLower(p)):
		return p + " · " + c
	case c != "":
		return c
	default:
		return p
	}
}

func plainText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxAttributionRunes {
		s = string(r[:maxAttributionRunes]) + "…"
	}
	return s
}

// hasCaseInsensitivePlaceholder reports whether a URL template has {name} in
// the part of it that is sent. A fragment never is: with a placeholder there,
// every tile would be the same request.
func hasCaseInsensitivePlaceholder(tmpl, name string) bool {
	sent, _, _ := strings.Cut(tmpl, "#")
	lower := strings.ToLower(sent)
	return strings.Contains(lower, "{"+strings.ToLower(name)+"}")
}

func expandTemplateCaseInsensitive(tmpl string, vars map[string]string) string {
	var b strings.Builder
	b.Grow(len(tmpl) + 32)
	for i := 0; i < len(tmpl); {
		open := strings.IndexByte(tmpl[i:], '{')
		if open < 0 {
			b.WriteString(tmpl[i:])
			break
		}
		b.WriteString(tmpl[i : i+open])
		rest := tmpl[i+open+1:]
		closeIdx := strings.IndexByte(rest, '}')
		if closeIdx < 0 {
			b.WriteString(tmpl[i+open:])
			break
		}
		key := strings.ToLower(strings.TrimSpace(rest[:closeIdx]))
		if val, ok := vars[key]; ok {
			b.WriteString(val)
		} else {
			b.WriteByte('{')
			b.WriteString(rest[:closeIdx])
			b.WriteByte('}')
		}
		i += open + 1 + closeIdx + 1
	}
	return b.String()
}

func setQueryCaseInsensitive(q url.Values, key, val string) {
	for k := range q {
		if strings.EqualFold(k, key) {
			delete(q, k)
		}
	}
	q.Set(key, val)
}

// resolveResourceURL resolves a potentially templated href against baseURL
// without percent-escaping the template braces, and enforces http/https and
// same-origin rules when a Bearer token is present.
func resolveResourceURL(baseURL, href, token string) (string, error) {
	href = strings.TrimSpace(href)
	if href == "" {
		return "", ErrNoSource
	}
	const openSentinel = "__NTMAPS_OPEN_BRACE__"
	const closeSentinel = "__NTMAPS_CLOSE_BRACE__"
	safeHref := strings.NewReplacer("{", openSentinel, "}", closeSentinel).Replace(href)
	parsed, err := url.Parse(safeHref)
	if err != nil {
		return "", fmt.Errorf("tile: invalid resource URL: %w", err)
	}
	var base *url.URL
	if baseURL != "" {
		base, err = url.Parse(baseURL)
		if err != nil {
			return "", fmt.Errorf("tile: invalid base URL: %w", err)
		}
		if base.User != nil {
			return "", errors.New("tile: base URL userinfo is forbidden")
		}
		parsed = base.ResolveReference(parsed)
	}
	if parsed.User != nil {
		return "", errors.New("tile: resource URL userinfo is forbidden")
	}
	if !strings.EqualFold(parsed.Scheme, "https") && !strings.EqualFold(parsed.Scheme, "http") {
		return "", fmt.Errorf("tile: unsupported URL scheme %q", parsed.Scheme)
	}
	if parsed.Hostname() == "" {
		return "", errors.New("tile: resource URL missing host")
	}
	if token != "" {
		if !strings.EqualFold(parsed.Scheme, "https") {
			return "", errors.New("tile: bearer authentication requires HTTPS")
		}
		if base != nil && !geohttp.SameOrigin(base, parsed) {
			return "", errors.New("tile: authenticated resource URL must match capabilities origin")
		}
	}
	restored := strings.NewReplacer(
		openSentinel, "{",
		closeSentinel, "}",
		url.PathEscape(openSentinel), "{",
		url.PathEscape(closeSentinel), "}",
	).Replace(parsed.String())
	return restored, nil
}

func fetchMetadataDoc(ctx context.Context, endpoint, accept string, client *http.Client, userAgent, token string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	if req.URL.User != nil {
		return nil, "", errors.New("tile: endpoint userinfo is forbidden")
	}
	httpua.Set(req, userAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if client == nil {
		client = defaultClient
	}
	var resp *http.Response
	if token != "" {
		resp, err = geohttp.Do(client, req, token)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		shown := endpoint
		if token != "" {
			shown = "[redacted]"
		}
		return nil, "", &HTTPError{StatusCode: resp.StatusCode, URL: shown}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCapabilitiesBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) > maxCapabilitiesBytes {
		return nil, "", fmt.Errorf("tile: metadata response exceeds %d bytes", maxCapabilitiesBytes)
	}
	finalURL := endpoint
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return body, finalURL, nil
}

func fetchTileHTTP(ctx context.Context, tileURL string, client *http.Client, userAgent, token string, validators Validators) (TileResponse, error) {
	var result TileResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tileURL, nil)
	if err != nil {
		return result, err
	}
	if req.URL.User != nil {
		return result, errors.New("tile: endpoint userinfo is forbidden")
	}
	httpua.Set(req, userAgent)
	if validators.ETag != "" {
		req.Header.Set("If-None-Match", validators.ETag)
	}
	if validators.LastModified != "" {
		req.Header.Set("If-Modified-Since", validators.LastModified)
	}
	if client == nil {
		client = defaultClient
	}
	var resp *http.Response
	if token != "" {
		resp, err = geohttp.Do(client, req, token)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	result.Header = resp.Header
	switch {
	case resp.StatusCode == http.StatusNotModified:
		result.NotModified = true
		return result, nil
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNoContent:
		return result, ErrNotFound
	case resp.StatusCode == http.StatusBadRequest:
		// WMTS 1.0.0 Table 24 returns HTTP 400 with exceptionCode="TileOutOfRange"
		// when a requested tile lies outside a layer's sparse coverage; ArcGIS
		// ImageServer/MapServer WMTS endpoints return HTTP 400 "Invalid URL" HTML
		// for uncached tiles outside the raster footprint.
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if bytes.Contains(snippet, []byte("TileOutOfRange")) ||
			(bytes.Contains(snippet, []byte("ArcGIS REST")) && bytes.Contains(snippet, []byte("Invalid URL"))) {
			return result, ErrNotFound
		}
		shown := tileURL
		if token != "" {
			shown = "[redacted]"
		}
		return result, &HTTPError{StatusCode: resp.StatusCode, URL: shown}
	case resp.StatusCode != http.StatusOK:
		shown := tileURL
		if token != "" {
			shown = "[redacted]"
		}
		return result, &HTTPError{StatusCode: resp.StatusCode, URL: shown}
	}
	result.Data, err = io.ReadAll(io.LimitReader(resp.Body, maxTileBytes+1))
	if len(result.Data) > maxTileBytes {
		return TileResponse{}, fmt.Errorf("tile: response exceeds %d bytes", maxTileBytes)
	}
	if err != nil {
		shown := req.URL.String()
		if token != "" {
			shown = "[redacted]"
		}
		return result, &url.Error{Op: "read", URL: shown, Err: err}
	}
	return result, nil
}
