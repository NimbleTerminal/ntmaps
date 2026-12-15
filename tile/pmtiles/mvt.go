package pmtiles

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/tile"
)

// Errors returned by the Mapbox Vector Tile (MVT 2.1) wire decoder.
var (
	ErrInvalidMVT = errors.New("pmtiles: invalid MVT tile")
	ErrMVTLimit   = errors.New("pmtiles: MVT exceeds decode limits")
)

// MVTGeomType identifies the geometry class of a vector tile feature.
type MVTGeomType uint8

const (
	MVTGeomUnknown    MVTGeomType = 0
	MVTGeomPoint      MVTGeomType = 1
	MVTGeomLineString MVTGeomType = 2
	MVTGeomPolygon    MVTGeomType = 3
)

// MVTValueKind identifies which scalar field a property value holds.
type MVTValueKind uint8

const (
	MVTNull MVTValueKind = iota
	MVTString
	MVTFloat
	MVTDouble
	MVTInt
	MVTUint
	MVTSInt
	MVTBool
)

// MVTValue holds one decoded MVT property value without boxing allocations.
type MVTValue struct {
	Kind MVTValueKind
	str  string
	f64  float64
	i64  int64
	u64  uint64
}

// MVTStringVal constructs a string property value.
func MVTStringVal(s string) MVTValue { return MVTValue{Kind: MVTString, str: s} }

// MVTDoubleVal constructs a float64 property value.
func MVTDoubleVal(v float64) MVTValue { return MVTValue{Kind: MVTDouble, f64: v} }

// MVTFloatVal constructs a float32 property value.
func MVTFloatVal(v float32) MVTValue { return MVTValue{Kind: MVTFloat, f64: float64(v)} }

// MVTIntVal constructs an int64 property value.
func MVTIntVal(v int64) MVTValue { return MVTValue{Kind: MVTInt, i64: v} }

// MVTSIntVal constructs a ZigZag-encoded sint64 property value.
func MVTSIntVal(v int64) MVTValue { return MVTValue{Kind: MVTSInt, i64: v} }

// MVTUintVal constructs a uint64 property value.
func MVTUintVal(v uint64) MVTValue { return MVTValue{Kind: MVTUint, u64: v} }

// MVTBoolVal constructs a boolean property value.
func MVTBoolVal(v bool) MVTValue {
	var u uint64
	if v {
		u = 1
	}
	return MVTValue{Kind: MVTBool, u64: u}
}

// String formats v as plain text suitable for OSM-compatible tag maps.
func (v MVTValue) String() string {
	switch v.Kind {
	case MVTString:
		return v.str
	case MVTFloat:
		return strconv.FormatFloat(v.f64, 'g', 7, 32)
	case MVTDouble:
		return strconv.FormatFloat(v.f64, 'g', 15, 64)
	case MVTInt, MVTSInt:
		return strconv.FormatInt(v.i64, 10)
	case MVTUint:
		return strconv.FormatUint(v.u64, 10)
	case MVTBool:
		if v.u64 != 0 {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

// Float64 extracts v as a finite float64 if numeric or numeric string.
func (v MVTValue) Float64() (float64, bool) {
	var out float64
	switch v.Kind {
	case MVTFloat, MVTDouble:
		out = v.f64
	case MVTInt, MVTSInt:
		out = float64(v.i64)
	case MVTUint:
		out = float64(v.u64)
	case MVTString:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v.str), 64)
		if err != nil {
			return 0, false
		}
		out = parsed
	default:
		return 0, false
	}
	if math.IsNaN(out) || math.IsInf(out, 0) {
		return 0, false
	}
	return out, true
}

// Int64 extracts v as an int64 when integral.
func (v MVTValue) Int64() (int64, bool) {
	switch v.Kind {
	case MVTInt, MVTSInt:
		return v.i64, true
	case MVTUint:
		if v.u64 <= math.MaxInt64 {
			return int64(v.u64), true
		}
		return 0, false
	default:
		return 0, false
	}
}

// Bool extracts v as a bool when boolean.
func (v MVTValue) Bool() (bool, bool) {
	if v.Kind != MVTBool {
		return false, false
	}
	return v.u64 != 0, true
}

// MVTPoint is an integer coordinate in tile units ([0..Extent] inside the tile,
// with negative or >Extent values allowed in the tile's margin buffer).
type MVTPoint struct {
	X, Y int32
}

// MVTPolygonFeature holds one exterior ring and its associated interior holes,
// grouped according to MVT 2.1 §4.3.4.4 winding order. Every ring is closed
// (ring[0] == ring[len(ring)-1]).
type MVTPolygonFeature struct {
	Outer []MVTPoint
	Holes [][]MVTPoint
}

// MVTFeature is a decoded vector tile feature.
type MVTFeature struct {
	ID       uint64
	Type     MVTGeomType
	Tags     map[string]MVTValue
	Points   []MVTPoint
	Lines    [][]MVTPoint
	Polygons []MVTPolygonFeature
}

// MVTLayer is a named layer within an MVT tile.
type MVTLayer struct {
	Version  uint32
	Name     string
	Extent   uint32
	Features []MVTFeature
}

// MVTTile holds the decoded layers of a Mapbox Vector Tile.
type MVTTile struct {
	Layers []MVTLayer
}

// Layer looks up the first layer with name.
func (t MVTTile) Layer(name string) (MVTLayer, bool) {
	for _, l := range t.Layers {
		if l.Name == name {
			return l, true
		}
	}
	return MVTLayer{}, false
}

// MVTLimits bounds memory and CPU work when decoding untrusted MVT wire bytes.
// Zero fields select defaults; negative values are rejected with ErrMVTLimit.
type MVTLimits struct {
	MaxBytes          int
	MaxLayers         int
	MaxFeatures       int
	MaxKeys           int
	MaxValues         int
	MaxTagsPerFeature int
	MaxCoords         int
}

func (l MVTLimits) defaults() (MVTLimits, error) {
	if l.MaxBytes < 0 || l.MaxLayers < 0 || l.MaxFeatures < 0 || l.MaxKeys < 0 || l.MaxValues < 0 || l.MaxTagsPerFeature < 0 || l.MaxCoords < 0 {
		return l, ErrMVTLimit
	}
	if l.MaxBytes == 0 {
		l.MaxBytes = 16 << 20
	}
	if l.MaxLayers == 0 {
		l.MaxLayers = 128
	}
	if l.MaxFeatures == 0 {
		l.MaxFeatures = 100_000
	}
	if l.MaxKeys == 0 {
		l.MaxKeys = 16_384
	}
	if l.MaxValues == 0 {
		l.MaxValues = 65_536
	}
	if l.MaxTagsPerFeature == 0 {
		l.MaxTagsPerFeature = 256
	}
	if l.MaxCoords == 0 {
		l.MaxCoords = 250_000
	}
	return l, nil
}

// ReadMVT reads and decodes a Mapbox Vector Tile from a RawArchive.
// Raster archives return ErrUnsupported.
func (a *RawArchive) ReadMVT(ctx context.Context, id tile.ID) (MVTTile, error) {
	return a.ReadMVTWithLimits(ctx, id, MVTLimits{MaxBytes: a.archive.maxTile})
}

// ReadMVTWithLimits reads and decodes a Mapbox Vector Tile using explicit
// limits. No tile may be larger than the archive's Options.MaxTileBytes:
// a zero or larger limits.MaxBytes is that.
func (a *RawArchive) ReadMVTWithLimits(ctx context.Context, id tile.ID, limits MVTLimits) (MVTTile, error) {
	if limits.MaxBytes == 0 || limits.MaxBytes > a.archive.maxTile {
		limits.MaxBytes = a.archive.maxTile
	}
	if a.Header().TileType != TypeMVT {
		return MVTTile{}, fmt.Errorf("%w: tile type %d is not MVT", ErrUnsupported, a.Header().TileType)
	}
	raw, err := a.ReadTileRaw(ctx, id)
	if err != nil {
		return MVTTile{}, err
	}
	lim, err := limits.defaults()
	if err != nil {
		return MVTTile{}, err
	}
	// Some archives store gzipped MVT payloads while marking TileCompression=None.
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, zErr := gzip.NewReader(bytes.NewReader(raw))
		if zErr != nil {
			return MVTTile{}, fmt.Errorf("%w: %v", ErrInvalidMVT, zErr)
		}
		unzipped, rErr := io.ReadAll(io.LimitReader(zr, int64(lim.MaxBytes)+1))
		_ = zr.Close()
		if rErr != nil {
			return MVTTile{}, fmt.Errorf("%w: %v", ErrInvalidMVT, rErr)
		}
		if len(unzipped) > lim.MaxBytes {
			return MVTTile{}, ErrMVTLimit
		}
		raw = unzipped
	}
	return DecodeMVTWithLimits(raw, lim)
}

// MVTProject converts a tile-local MVT coordinate (X east, Y south in [0..extent],
// or outside [0..extent] in the tile buffer) to WGS84 latitude and longitude degrees.
func MVTProject(id tile.ID, extent uint32, p MVTPoint) (lat, lon float64) {
	if extent == 0 {
		extent = 4096
	}
	n := math.Exp2(float64(id.Z))
	if n <= 0 || math.IsInf(n, 0) {
		return 0, 0
	}
	u := (float64(id.X) + float64(p.X)/float64(extent)) / n
	v := (float64(id.Y) + float64(p.Y)/float64(extent)) / n
	v = max(0, min(1, v))
	lon = max(-180.0, min(180.0, u*360.0-180.0))
	lat = math.Atan(math.Sinh(math.Pi*(1-2*v))) * 180.0 / math.Pi
	return lat, lon
}

// DecodeMVT decodes uncompressed Mapbox Vector Tile 2.1 protobuf wire bytes
// using default resource limits.
func DecodeMVT(data []byte) (MVTTile, error) {
	return DecodeMVTWithLimits(data, MVTLimits{})
}

type mvtBudget struct {
	limits   MVTLimits
	features int
	coords   int
}

// DecodeMVTWithLimits decodes uncompressed MVT 2.1 protobuf wire bytes within limits.
func DecodeMVTWithLimits(data []byte, limits MVTLimits) (MVTTile, error) {
	lim, err := limits.defaults()
	if err != nil {
		return MVTTile{}, err
	}
	if len(data) > lim.MaxBytes {
		return MVTTile{}, ErrMVTLimit
	}

	budget := &mvtBudget{limits: lim}
	var out MVTTile
	seenNames := map[string]bool{}

	pos := 0
	for pos < len(data) {
		fieldNum, wireType, n, err := readTag(data[pos:])
		if err != nil {
			return MVTTile{}, err
		}
		pos += n
		if fieldNum == 3 && wireType == 2 {
			if len(out.Layers) >= lim.MaxLayers {
				return MVTTile{}, ErrMVTLimit
			}
			sub, m, err := readLenBytes(data[pos:])
			if err != nil {
				return MVTTile{}, err
			}
			pos += m
			layer, err := decodeLayer(sub, budget)
			if err != nil {
				return MVTTile{}, err
			}
			if seenNames[layer.Name] {
				return MVTTile{}, fmt.Errorf("%w: duplicate layer %q", ErrInvalidMVT, layer.Name)
			}
			seenNames[layer.Name] = true
			out.Layers = append(out.Layers, layer)
			continue
		}
		m, err := skipField(data[pos:], wireType)
		if err != nil {
			return MVTTile{}, err
		}
		pos += m
	}
	return out, nil
}

type rawFeature struct {
	id   uint64
	typ  MVTGeomType
	tags []uint32
	geom []uint32
}

func decodeLayer(data []byte, budget *mvtBudget) (MVTLayer, error) {
	layer := MVTLayer{
		Version: 1,
		Extent:  4096,
	}
	hasName := false
	hasExplicitVersion := false

	var keys []string
	var values []MVTValue
	var rawFeats [][]byte

	pos := 0
	for pos < len(data) {
		fieldNum, wireType, n, err := readTag(data[pos:])
		if err != nil {
			return MVTLayer{}, err
		}
		pos += n
		switch fieldNum {
		case 1: // name (string)
			if wireType != 2 {
				return MVTLayer{}, ErrInvalidMVT
			}
			b, m, err := readLenBytes(data[pos:])
			if err != nil {
				return MVTLayer{}, err
			}
			pos += m
			layer.Name = string(b)
			hasName = true
		case 2: // features (Layer.Feature)
			if wireType != 2 {
				return MVTLayer{}, ErrInvalidMVT
			}
			if budget.features >= budget.limits.MaxFeatures {
				return MVTLayer{}, ErrMVTLimit
			}
			budget.features++
			b, m, err := readLenBytes(data[pos:])
			if err != nil {
				return MVTLayer{}, err
			}
			pos += m
			rawFeats = append(rawFeats, b)
		case 3: // keys (string)
			if wireType != 2 {
				return MVTLayer{}, ErrInvalidMVT
			}
			if len(keys) >= budget.limits.MaxKeys {
				return MVTLayer{}, ErrMVTLimit
			}
			b, m, err := readLenBytes(data[pos:])
			if err != nil {
				return MVTLayer{}, err
			}
			pos += m
			keys = append(keys, string(b))
		case 4: // values (Layer.Value)
			if wireType != 2 {
				return MVTLayer{}, ErrInvalidMVT
			}
			if len(values) >= budget.limits.MaxValues {
				return MVTLayer{}, ErrMVTLimit
			}
			b, m, err := readLenBytes(data[pos:])
			if err != nil {
				return MVTLayer{}, err
			}
			pos += m
			val, err := decodeValue(b)
			if err != nil {
				return MVTLayer{}, err
			}
			values = append(values, val)
		case 5: // extent (uint32)
			if wireType != 0 {
				return MVTLayer{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return MVTLayer{}, err
			}
			pos += m
			if v == 0 || v > math.MaxUint32 {
				return MVTLayer{}, ErrInvalidMVT
			}
			layer.Extent = uint32(v)
		case 15: // version (uint32)
			if wireType != 0 {
				return MVTLayer{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return MVTLayer{}, err
			}
			pos += m
			if v != 1 && v != 2 {
				return MVTLayer{}, fmt.Errorf("%w: unsupported MVT version %d", ErrInvalidMVT, v)
			}
			layer.Version = uint32(v)
			hasExplicitVersion = true
		default:
			m, err := skipField(data[pos:], wireType)
			if err != nil {
				return MVTLayer{}, err
			}
			pos += m
		}
	}

	if !hasName || layer.Name == "" {
		return MVTLayer{}, fmt.Errorf("%w: layer missing name", ErrInvalidMVT)
	}
	_ = hasExplicitVersion

	layer.Features = make([]MVTFeature, 0, len(rawFeats))
	for _, fb := range rawFeats {
		rf, err := decodeRawFeature(fb, budget.limits.MaxTagsPerFeature*2, budget.limits.MaxCoords*3+16)
		if err != nil {
			return MVTLayer{}, err
		}
		if len(rf.tags)%2 != 0 {
			return MVTLayer{}, fmt.Errorf("%w: odd feature tags count", ErrInvalidMVT)
		}
		var tags map[string]MVTValue
		if len(rf.tags) > 0 {
			tags = make(map[string]MVTValue, len(rf.tags)/2)
			for i := 0; i < len(rf.tags); i += 2 {
				ki, vi := int(rf.tags[i]), int(rf.tags[i+1])
				if ki >= len(keys) || vi >= len(values) {
					return MVTLayer{}, fmt.Errorf("%w: tag index out of bounds", ErrInvalidMVT)
				}
				tags[keys[ki]] = values[vi]
			}
		}
		feat := MVTFeature{
			ID:   rf.id,
			Type: rf.typ,
			Tags: tags,
		}
		switch rf.typ {
		case MVTGeomUnknown:
			// Unknown features hold no decoded geometry.
		case MVTGeomPoint:
			pts, err := decodePointGeometry(rf.geom, budget)
			if err != nil {
				return MVTLayer{}, err
			}
			feat.Points = pts
		case MVTGeomLineString:
			lines, err := decodeLineGeometry(rf.geom, budget)
			if err != nil {
				return MVTLayer{}, err
			}
			feat.Lines = lines
		case MVTGeomPolygon:
			polys, err := decodePolygonGeometry(rf.geom, budget)
			if err != nil {
				return MVTLayer{}, err
			}
			feat.Polygons = polys
		default:
			return MVTLayer{}, fmt.Errorf("%w: unknown geom type %d", ErrInvalidMVT, rf.typ)
		}
		layer.Features = append(layer.Features, feat)
	}
	return layer, nil
}

func decodeValue(data []byte) (MVTValue, error) {
	var out MVTValue
	pos := 0
	for pos < len(data) {
		fieldNum, wireType, n, err := readTag(data[pos:])
		if err != nil {
			return MVTValue{}, err
		}
		pos += n
		switch fieldNum {
		case 1: // string_value
			if wireType != 2 {
				return MVTValue{}, ErrInvalidMVT
			}
			b, m, err := readLenBytes(data[pos:])
			if err != nil {
				return MVTValue{}, err
			}
			pos += m
			out = MVTStringVal(string(b))
		case 2: // float_value (fixed32)
			if wireType != 5 || len(data[pos:]) < 4 {
				return MVTValue{}, ErrInvalidMVT
			}
			bits := binary.LittleEndian.Uint32(data[pos:])
			pos += 4
			out = MVTFloatVal(math.Float32frombits(bits))
		case 3: // double_value (fixed64)
			if wireType != 1 || len(data[pos:]) < 8 {
				return MVTValue{}, ErrInvalidMVT
			}
			bits := binary.LittleEndian.Uint64(data[pos:])
			pos += 8
			out = MVTDoubleVal(math.Float64frombits(bits))
		case 4: // int_value
			if wireType != 0 {
				return MVTValue{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return MVTValue{}, err
			}
			pos += m
			out = MVTIntVal(int64(v))
		case 5: // uint_value
			if wireType != 0 {
				return MVTValue{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return MVTValue{}, err
			}
			pos += m
			out = MVTUintVal(v)
		case 6: // sint_value (zigzag64)
			if wireType != 0 {
				return MVTValue{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return MVTValue{}, err
			}
			pos += m
			out = MVTSIntVal(unzigzag64(v))
		case 7: // bool_value
			if wireType != 0 {
				return MVTValue{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return MVTValue{}, err
			}
			pos += m
			out = MVTBoolVal(v != 0)
		default:
			m, err := skipField(data[pos:], wireType)
			if err != nil {
				return MVTValue{}, err
			}
			pos += m
		}
	}
	return out, nil
}

func decodeRawFeature(data []byte, maxTagInts, maxGeomInts int) (rawFeature, error) {
	var rf rawFeature
	pos := 0
	for pos < len(data) {
		fieldNum, wireType, n, err := readTag(data[pos:])
		if err != nil {
			return rawFeature{}, err
		}
		pos += n
		switch fieldNum {
		case 1: // id
			if wireType != 0 {
				return rawFeature{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return rawFeature{}, err
			}
			pos += m
			rf.id = v
		case 2: // tags (packed or unpacked uint32)
			m, err := appendPackedOrSingleUint32(&rf.tags, data[pos:], wireType, maxTagInts)
			if err != nil {
				return rawFeature{}, err
			}
			pos += m
		case 3: // type (GeomType)
			if wireType != 0 {
				return rawFeature{}, ErrInvalidMVT
			}
			v, m, err := readVarint(data[pos:])
			if err != nil {
				return rawFeature{}, err
			}
			pos += m
			if v > 3 {
				return rawFeature{}, ErrInvalidMVT
			}
			rf.typ = MVTGeomType(v)
		case 4: // geometry (packed or unpacked uint32)
			m, err := appendPackedOrSingleUint32(&rf.geom, data[pos:], wireType, maxGeomInts)
			if err != nil {
				return rawFeature{}, err
			}
			pos += m
		default:
			m, err := skipField(data[pos:], wireType)
			if err != nil {
				return rawFeature{}, err
			}
			pos += m
		}
	}
	return rf, nil
}

func appendPackedOrSingleUint32(dst *[]uint32, data []byte, wireType uint8, limit int) (int, error) {
	switch wireType {
	case 0:
		if len(*dst) >= limit {
			return 0, ErrMVTLimit
		}
		v, m, err := readVarint(data)
		if err != nil {
			return 0, err
		}
		if v > math.MaxUint32 {
			return 0, ErrInvalidMVT
		}
		*dst = append(*dst, uint32(v))
		return m, nil
	case 2:
		sub, m, err := readLenBytes(data)
		if err != nil {
			return 0, err
		}
		p := 0
		for p < len(sub) {
			if len(*dst) >= limit {
				return 0, ErrMVTLimit
			}
			v, k, err := readVarint(sub[p:])
			if err != nil {
				return 0, err
			}
			if v > math.MaxUint32 {
				return 0, ErrInvalidMVT
			}
			*dst = append(*dst, uint32(v))
			p += k
		}
		return m, nil
	default:
		return 0, ErrInvalidMVT
	}
}

func stepCursor(cx, cy int64, dx, dy int32) (int64, int64, MVTPoint, error) {
	nx := cx + int64(dx)
	ny := cy + int64(dy)
	if nx < math.MinInt32 || nx > math.MaxInt32 || ny < math.MinInt32 || ny > math.MaxInt32 {
		return 0, 0, MVTPoint{}, ErrInvalidMVT
	}
	return nx, ny, MVTPoint{X: int32(nx), Y: int32(ny)}, nil
}

func decodePointGeometry(geom []uint32, budget *mvtBudget) ([]MVTPoint, error) {
	var pts []MVTPoint
	var cx, cy int64
	i := 0
	for i < len(geom) {
		cmd := geom[i]
		i++
		cmdID := cmd & 0x7
		count := int(cmd >> 3)
		if cmdID != 1 || count <= 0 {
			return nil, ErrInvalidMVT
		}
		if len(geom)-i < count*2 {
			return nil, ErrInvalidMVT
		}
		if budget.coords+count > budget.limits.MaxCoords {
			return nil, ErrMVTLimit
		}
		budget.coords += count
		for range count {
			dx := unzigzag32(geom[i])
			dy := unzigzag32(geom[i+1])
			i += 2
			var pt MVTPoint
			var err error
			cx, cy, pt, err = stepCursor(cx, cy, dx, dy)
			if err != nil {
				return nil, err
			}
			pts = append(pts, pt)
		}
	}
	return pts, nil
}

func decodeLineGeometry(geom []uint32, budget *mvtBudget) ([][]MVTPoint, error) {
	var lines [][]MVTPoint
	var cur []MVTPoint
	var cx, cy int64
	i := 0
	for i < len(geom) {
		cmd := geom[i]
		i++
		cmdID := cmd & 0x7
		count := int(cmd >> 3)
		switch cmdID {
		case 1: // MoveTo(1)
			if count != 1 || len(geom)-i < 2 {
				return nil, ErrInvalidMVT
			}
			if len(cur) >= 2 {
				lines = append(lines, cur)
			} else if len(cur) == 1 {
				return nil, ErrInvalidMVT
			}
			if budget.coords+1 > budget.limits.MaxCoords {
				return nil, ErrMVTLimit
			}
			budget.coords++
			dx := unzigzag32(geom[i])
			dy := unzigzag32(geom[i+1])
			i += 2
			var pt MVTPoint
			var err error
			cx, cy, pt, err = stepCursor(cx, cy, dx, dy)
			if err != nil {
				return nil, err
			}
			cur = []MVTPoint{pt}
		case 2: // LineTo(count >= 1)
			if count < 1 || len(cur) == 0 || len(geom)-i < count*2 {
				return nil, ErrInvalidMVT
			}
			if budget.coords+count > budget.limits.MaxCoords {
				return nil, ErrMVTLimit
			}
			budget.coords += count
			for range count {
				dx := unzigzag32(geom[i])
				dy := unzigzag32(geom[i+1])
				i += 2
				var pt MVTPoint
				var err error
				cx, cy, pt, err = stepCursor(cx, cy, dx, dy)
				if err != nil {
					return nil, err
				}
				cur = append(cur, pt)
			}
		default:
			return nil, ErrInvalidMVT
		}
	}
	if len(cur) >= 2 {
		lines = append(lines, cur)
	} else if len(cur) == 1 {
		return nil, ErrInvalidMVT
	}
	return lines, nil
}

func decodePolygonGeometry(geom []uint32, budget *mvtBudget) ([]MVTPolygonFeature, error) {
	var polys []MVTPolygonFeature
	var cur []MVTPoint
	var cx, cy int64
	i := 0
	for i < len(geom) {
		cmd := geom[i]
		i++
		cmdID := cmd & 0x7
		count := int(cmd >> 3)
		switch cmdID {
		case 1: // MoveTo(1)
			if count != 1 || len(geom)-i < 2 || len(cur) != 0 {
				return nil, ErrInvalidMVT
			}
			if budget.coords+1 > budget.limits.MaxCoords {
				return nil, ErrMVTLimit
			}
			budget.coords++
			dx := unzigzag32(geom[i])
			dy := unzigzag32(geom[i+1])
			i += 2
			var pt MVTPoint
			var err error
			cx, cy, pt, err = stepCursor(cx, cy, dx, dy)
			if err != nil {
				return nil, err
			}
			cur = []MVTPoint{pt}
		case 2: // LineTo(count >= 2)
			if count < 2 || len(cur) == 0 || len(geom)-i < count*2 {
				return nil, ErrInvalidMVT
			}
			if budget.coords+count > budget.limits.MaxCoords {
				return nil, ErrMVTLimit
			}
			budget.coords += count
			for range count {
				dx := unzigzag32(geom[i])
				dy := unzigzag32(geom[i+1])
				i += 2
				var pt MVTPoint
				var err error
				cx, cy, pt, err = stepCursor(cx, cy, dx, dy)
				if err != nil {
					return nil, err
				}
				cur = append(cur, pt)
			}
		case 7: // ClosePath(1) — does NOT move (cx, cy) per MVT 2.1 §4.3.3.3!
			if count != 1 || len(cur) < 3 {
				return nil, ErrInvalidMVT
			}
			if cur[len(cur)-1] != cur[0] {
				cur = append(cur, cur[0])
			}
			area2 := ringSignedArea2(cur)
			if area2 > 0 {
				// Exterior ring (clockwise in Y-down tile space).
				polys = append(polys, MVTPolygonFeature{Outer: cur})
			} else if area2 < 0 && len(polys) > 0 {
				// Interior hole ring (counterclockwise in Y-down tile space).
				polys[len(polys)-1].Holes = append(polys[len(polys)-1].Holes, cur)
			}
			cur = nil
		default:
			return nil, ErrInvalidMVT
		}
	}
	if len(cur) != 0 {
		return nil, ErrInvalidMVT
	}
	return polys, nil
}

// ringSignedArea2 computes twice the shoelace signed area in Y-down tile space:
// positive for clockwise exterior rings, negative for counterclockwise holes.
func ringSignedArea2(ring []MVTPoint) int64 {
	var sum int64
	for i := 0; i+1 < len(ring); i++ {
		a, b := ring[i], ring[i+1]
		sum += int64(a.X)*int64(b.Y) - int64(b.X)*int64(a.Y)
	}
	return sum
}

func readTag(b []byte) (fieldNum uint32, wireType uint8, n int, err error) {
	v, n, err := readVarint(b)
	if err != nil {
		return 0, 0, 0, err
	}
	wt := uint8(v & 0x7)
	fn := v >> 3
	if fn == 0 || fn > (1<<29-1) {
		return 0, 0, 0, ErrInvalidMVT
	}
	if wt != 0 && wt != 1 && wt != 2 && wt != 5 {
		return 0, 0, 0, ErrInvalidMVT
	}
	return uint32(fn), wt, n, nil
}

func readVarint(b []byte) (uint64, int, error) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, ErrInvalidMVT
	}
	return v, n, nil
}

func readLenBytes(b []byte) ([]byte, int, error) {
	length, n, err := readVarint(b)
	if err != nil {
		return nil, 0, err
	}
	rem := b[n:]
	if length > uint64(len(rem)) {
		return nil, 0, ErrInvalidMVT
	}
	end := int(length)
	return rem[:end], n + end, nil
}

func skipField(b []byte, wireType uint8) (int, error) {
	switch wireType {
	case 0:
		_, n, err := readVarint(b)
		return n, err
	case 1:
		if len(b) < 8 {
			return 0, ErrInvalidMVT
		}
		return 8, nil
	case 2:
		_, n, err := readLenBytes(b)
		return n, err
	case 5:
		if len(b) < 4 {
			return 0, ErrInvalidMVT
		}
		return 4, nil
	default:
		return 0, ErrInvalidMVT
	}
}

func zigzag32(v int32) uint32   { return (uint32(v) << 1) ^ uint32(v>>31) }
func unzigzag32(u uint32) int32 { return int32((u >> 1) ^ uint32(-int32(u&1))) }
func zigzag64(v int64) uint64   { return (uint64(v) << 1) ^ uint64(v>>63) }
func unzigzag64(u uint64) int64 { return int64((u >> 1) ^ uint64(-int64(u&1))) }

// EncodeMVT serializes an MVTTile into deterministic Mapbox Vector Tile 2.1
// protobuf wire bytes.
func EncodeMVT(t MVTTile) ([]byte, error) {
	var out []byte
	seen := map[string]bool{}
	for _, layer := range t.Layers {
		if layer.Name == "" || seen[layer.Name] {
			return nil, fmt.Errorf("%w: invalid or duplicate layer name %q", ErrInvalidMVT, layer.Name)
		}
		seen[layer.Name] = true
		lb, err := encodeMVTLayer(layer)
		if err != nil {
			return nil, err
		}
		out = appendTag(out, 3, 2)
		out = appendLenBytes(out, lb)
	}
	return out, nil
}

func encodeMVTLayer(layer MVTLayer) ([]byte, error) {
	ver := layer.Version
	if ver == 0 {
		ver = 2
	}
	if ver != 1 && ver != 2 {
		return nil, ErrInvalidMVT
	}
	extent := layer.Extent
	if extent == 0 {
		extent = 4096
	}

	keyIndex := map[string]uint32{}
	var keys []string
	type valKey struct {
		kind MVTValueKind
		str  string
		bits uint64
	}
	valIndex := map[valKey]uint32{}
	var values []MVTValue

	internKey := func(k string) uint32 {
		if idx, ok := keyIndex[k]; ok {
			return idx
		}
		idx := uint32(len(keys))
		keys = append(keys, k)
		keyIndex[k] = idx
		return idx
	}
	internVal := func(v MVTValue) uint32 {
		var vk valKey
		vk.kind = v.Kind
		switch v.Kind {
		case MVTString:
			vk.str = v.str
		case MVTFloat:
			vk.bits = uint64(math.Float32bits(float32(v.f64)))
		case MVTDouble:
			vk.bits = math.Float64bits(v.f64)
		case MVTInt, MVTSInt:
			vk.bits = uint64(v.i64)
		case MVTUint, MVTBool:
			vk.bits = v.u64
		}
		if idx, ok := valIndex[vk]; ok {
			return idx
		}
		idx := uint32(len(values))
		values = append(values, v)
		valIndex[vk] = idx
		return idx
	}

	var featBlobs [][]byte
	for _, f := range layer.Features {
		geom, err := encodeFeatureGeom(f)
		if err != nil {
			return nil, err
		}
		var tagNames []string
		for k, v := range f.Tags {
			if v.Kind != MVTNull {
				tagNames = append(tagNames, k)
			}
		}
		sort.Strings(tagNames)
		var tagInts []uint32
		for _, k := range tagNames {
			tagInts = append(tagInts, internKey(k), internVal(f.Tags[k]))
		}

		var fb []byte
		if f.ID != 0 {
			fb = appendTag(fb, 1, 0)
			fb = binary.AppendUvarint(fb, f.ID)
		}
		if len(tagInts) > 0 {
			var packed []byte
			for _, ti := range tagInts {
				packed = binary.AppendUvarint(packed, uint64(ti))
			}
			fb = appendTag(fb, 2, 2)
			fb = appendLenBytes(fb, packed)
		}
		if f.Type != MVTGeomUnknown {
			fb = appendTag(fb, 3, 0)
			fb = binary.AppendUvarint(fb, uint64(f.Type))
		}
		if len(geom) > 0 {
			var packed []byte
			for _, gi := range geom {
				packed = binary.AppendUvarint(packed, uint64(gi))
			}
			fb = appendTag(fb, 4, 2)
			fb = appendLenBytes(fb, packed)
		}
		featBlobs = append(featBlobs, fb)
	}

	var out []byte
	out = appendTag(out, 15, 0)
	out = binary.AppendUvarint(out, uint64(ver))
	out = appendTag(out, 1, 2)
	out = appendLenBytes(out, []byte(layer.Name))
	for _, fb := range featBlobs {
		out = appendTag(out, 2, 2)
		out = appendLenBytes(out, fb)
	}
	for _, k := range keys {
		out = appendTag(out, 3, 2)
		out = appendLenBytes(out, []byte(k))
	}
	for _, v := range values {
		vb := encodeMVTValue(v)
		out = appendTag(out, 4, 2)
		out = appendLenBytes(out, vb)
	}
	out = appendTag(out, 5, 0)
	out = binary.AppendUvarint(out, uint64(extent))
	return out, nil
}

func encodeMVTValue(v MVTValue) []byte {
	var out []byte
	switch v.Kind {
	case MVTString:
		out = appendTag(out, 1, 2)
		out = appendLenBytes(out, []byte(v.str))
	case MVTFloat:
		out = appendTag(out, 2, 5)
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(float32(v.f64)))
	case MVTDouble:
		out = appendTag(out, 3, 1)
		out = binary.LittleEndian.AppendUint64(out, math.Float64bits(v.f64))
	case MVTInt:
		out = appendTag(out, 4, 0)
		out = binary.AppendUvarint(out, uint64(v.i64))
	case MVTUint:
		out = appendTag(out, 5, 0)
		out = binary.AppendUvarint(out, v.u64)
	case MVTSInt:
		out = appendTag(out, 6, 0)
		out = binary.AppendUvarint(out, zigzag64(v.i64))
	case MVTBool:
		out = appendTag(out, 7, 0)
		if v.u64 != 0 {
			out = binary.AppendUvarint(out, 1)
		} else {
			out = binary.AppendUvarint(out, 0)
		}
	}
	return out
}

func encodeFeatureGeom(f MVTFeature) ([]uint32, error) {
	var geom []uint32
	var cx, cy int32
	emitDelta := func(pt MVTPoint) error {
		dx := int64(pt.X) - int64(cx)
		dy := int64(pt.Y) - int64(cy)
		if dx < math.MinInt32 || dx > math.MaxInt32 || dy < math.MinInt32 || dy > math.MaxInt32 {
			return ErrInvalidMVT
		}
		geom = append(geom, zigzag32(int32(dx)), zigzag32(int32(dy)))
		cx, cy = pt.X, pt.Y
		return nil
	}

	switch f.Type {
	case MVTGeomUnknown:
		return nil, nil
	case MVTGeomPoint:
		if len(f.Points) == 0 {
			return nil, ErrInvalidMVT
		}
		geom = append(geom, uint32(len(f.Points)<<3)|1)
		for _, pt := range f.Points {
			if err := emitDelta(pt); err != nil {
				return nil, err
			}
		}
	case MVTGeomLineString:
		if len(f.Lines) == 0 {
			return nil, ErrInvalidMVT
		}
		for _, line := range f.Lines {
			if len(line) < 2 {
				return nil, ErrInvalidMVT
			}
			geom = append(geom, (1<<3)|1)
			if err := emitDelta(line[0]); err != nil {
				return nil, err
			}
			geom = append(geom, uint32((len(line)-1)<<3)|2)
			for _, pt := range line[1:] {
				if err := emitDelta(pt); err != nil {
					return nil, err
				}
			}
		}
	case MVTGeomPolygon:
		if len(f.Polygons) == 0 {
			return nil, ErrInvalidMVT
		}
		emitRing := func(ring []MVTPoint, wantPositive bool) error {
			pts := ring
			if len(pts) >= 2 && pts[0] == pts[len(pts)-1] {
				pts = pts[:len(pts)-1]
			}
			if len(pts) < 3 {
				return ErrInvalidMVT
			}
			closed := append(append([]MVTPoint(nil), pts...), pts[0])
			area := ringSignedArea2(closed)
			if area == 0 {
				return ErrInvalidMVT
			}
			if (wantPositive && area < 0) || (!wantPositive && area > 0) {
				// Reverse pts[1:] so pts[0] stays the start vertex while flipping winding.
				rev := make([]MVTPoint, len(pts))
				rev[0] = pts[0]
				for i := 1; i < len(pts); i++ {
					rev[i] = pts[len(pts)-i]
				}
				pts = rev
			}
			geom = append(geom, (1<<3)|1)
			if err := emitDelta(pts[0]); err != nil {
				return err
			}
			geom = append(geom, uint32((len(pts)-1)<<3)|2)
			for _, pt := range pts[1:] {
				if err := emitDelta(pt); err != nil {
					return err
				}
			}
			// ClosePath(1) leaves (cx, cy) at pts[len(pts)-1] per MVT 2.1 §4.3.3.3.
			geom = append(geom, (1<<3)|7)
			return nil
		}
		for _, poly := range f.Polygons {
			if err := emitRing(poly.Outer, true); err != nil {
				return nil, err
			}
			for _, hole := range poly.Holes {
				if err := emitRing(hole, false); err != nil {
					return nil, err
				}
			}
		}
	default:
		return nil, ErrInvalidMVT
	}
	return geom, nil
}

func appendTag(dst []byte, fieldNum uint32, wireType uint8) []byte {
	return binary.AppendUvarint(dst, (uint64(fieldNum)<<3)|uint64(wireType))
}

func appendLenBytes(dst []byte, b []byte) []byte {
	dst = binary.AppendUvarint(dst, uint64(len(b)))
	return append(dst, b...)
}

// MVTProjectExact projects floating-point tile coordinates (used when clipping
// lines to exact [0..extent] tile boundaries) to WGS84 degrees.
func MVTProjectExact(id tile.ID, extent, px, py float64) (lat, lon float64) {
	if extent <= 0 {
		extent = 4096
	}
	n := math.Exp2(float64(id.Z))
	if n <= 0 || math.IsInf(n, 0) {
		return 0, 0
	}
	u := (float64(id.X) + px/extent) / n
	v := max(0, min(1, (float64(id.Y)+py/extent)/n))
	lon = max(-180.0, min(180.0, u*360.0-180.0))
	lat = math.Atan(math.Sinh(math.Pi*(1-2*v))) * 180.0 / math.Pi
	return lat, lon
}
