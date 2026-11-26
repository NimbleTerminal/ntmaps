// Package tiles3d streams OGC 3D Tiles 1.1 mesh tilesets (.glb, .gltf, .b3dm,
// and external sub-tilesets) into an nt3d.Scene in local WGS84 ENU meters.
package tiles3d

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	nt3dmath "nimbleterminal.dev/nt3d/math"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/internal/geohttp"
	"nimbleterminal.dev/ntmaps/internal/httpua"
)

const (
	MaxDocumentBytes = 16 << 20
	MaxPayloadBytes  = 64 << 20
	maxTilesetDepth  = 8
	maxTileNodes     = 8192
)

// Mat4d is a column-major 4×4 affine matrix in float64, matching 3D Tiles tile.transform.
type Mat4d [16]float64

// Identity4d returns the float64 4×4 identity matrix.
func Identity4d() Mat4d {
	return Mat4d{
		1, 0, 0, 0,
		0, 1, 0, 0,
		0, 0, 1, 0,
		0, 0, 0, 1,
	}
}

// Mul multiplies two column-major 4×4 float64 matrices (a * b).
func (a Mat4d) Mul(b Mat4d) (out Mat4d) {
	for c := range 4 {
		for r := range 4 {
			out[c*4+r] = a[r]*b[c*4] +
				a[4+r]*b[c*4+1] +
				a[8+r]*b[c*4+2] +
				a[12+r]*b[c*4+3]
		}
	}
	return out
}

// TransformPoint transforms a 3D position (x, y, z, 1) in float64.
func (a Mat4d) TransformPoint(p city.Vec3) city.Vec3 {
	return city.Vec3{
		X: a[0]*p.X + a[4]*p.Y + a[8]*p.Z + a[12],
		Y: a[1]*p.X + a[5]*p.Y + a[9]*p.Z + a[13],
		Z: a[2]*p.X + a[6]*p.Y + a[10]*p.Z + a[14],
	}
}

// TransformDir transforms a 3D vector (x, y, z, 0) in float64.
func (a Mat4d) TransformDir(v city.Vec3) city.Vec3 {
	return city.Vec3{
		X: a[0]*v.X + a[4]*v.Y + a[8]*v.Z,
		Y: a[1]*v.X + a[5]*v.Y + a[9]*v.Z,
		Z: a[2]*v.X + a[6]*v.Y + a[10]*v.Z,
	}
}

// InverseAffine inverts a 4×4 affine matrix with bottom row [0, 0, 0, 1].
func (a Mat4d) InverseAffine() (Mat4d, bool) {
	if a[3] != 0 || a[7] != 0 || a[11] != 0 || a[15] != 1 {
		return Mat4d{}, false
	}
	m00, m10, m20 := a[0], a[1], a[2]
	m01, m11, m21 := a[4], a[5], a[6]
	m02, m12, m22 := a[8], a[9], a[10]

	c00 := m11*m22 - m12*m21
	c01 := m12*m20 - m10*m22
	c02 := m10*m21 - m11*m20
	det := m00*c00 + m01*c01 + m02*c02
	if math.IsNaN(det) || math.IsInf(det, 0) || math.Abs(det) < 1e-18 {
		return Mat4d{}, false
	}
	invDet := 1.0 / det
	var inv Mat4d
	inv[0] = c00 * invDet
	inv[1] = c01 * invDet
	inv[2] = c02 * invDet
	inv[4] = (m02*m21 - m01*m22) * invDet
	inv[5] = (m00*m22 - m02*m20) * invDet
	inv[6] = (m01*m20 - m00*m21) * invDet
	inv[8] = (m01*m12 - m02*m11) * invDet
	inv[9] = (m02*m10 - m00*m12) * invDet
	inv[10] = (m00*m11 - m01*m10) * invDet
	tx, ty, tz := a[12], a[13], a[14]
	inv[12] = -(inv[0]*tx + inv[4]*ty + inv[8]*tz)
	inv[13] = -(inv[1]*tx + inv[5]*ty + inv[9]*tz)
	inv[14] = -(inv[2]*tx + inv[6]*ty + inv[10]*tz)
	inv[15] = 1
	return inv, true
}

// DecomposeToNode splits a tile-to-render-ENU float64 affine matrix into a
// float64 NodeOrigin translation and a float32 local linear Mat4 (zero translation).
func (a Mat4d) DecomposeToNode() (origin [3]float64, local nt3dmath.Mat4) {
	origin = [3]float64{a[12], a[13], a[14]}
	local = nt3dmath.Mat4{
		float32(a[0]), float32(a[1]), float32(a[2]), 0,
		float32(a[4]), float32(a[5]), float32(a[6]), 0,
		float32(a[8]), float32(a[9]), float32(a[10]), 0,
		0, 0, 0, 1,
	}
	return origin, local
}

// Tileset is a parsed OGC 3D Tiles 1.0 / 1.1 tileset.json document.
type Tileset struct {
	Asset          Asset   `json:"asset"`
	GeometricError float64 `json:"geometricError"`
	Root           Tile    `json:"root"`
}

// Asset holds tileset version and copyright/provenance metadata.
type Asset struct {
	Version   string          `json:"version"`
	Copyright string          `json:"copyright,omitempty"`
	Extras    json.RawMessage `json:"extras,omitempty"`
}

// Attribution returns bounded, single-line printable credit text from asset.copyright or asset.extras.
func (a Asset) Attribution() string {
	var parts []string
	if c := sanitizeLine(a.Copyright); c != "" {
		parts = append(parts, c)
	}
	if len(a.Extras) > 0 {
		var extras struct {
			Attribution string `json:"attribution"`
			Copyright   string `json:"copyright"`
		}
		if json.Unmarshal(a.Extras, &extras) == nil {
			for _, s := range []string{extras.Attribution, extras.Copyright} {
				if clean := sanitizeLine(s); clean != "" && !containsFold(parts, clean) {
					parts = append(parts, clean)
				}
			}
		}
	}
	return strings.Join(parts, " · ")
}

// BoundingVolume is a 3D Tiles box, region, or sphere.
type BoundingVolume struct {
	Box    *[12]float64 `json:"box,omitempty"`
	Region *[6]float64  `json:"region,omitempty"`
	Sphere *[4]float64  `json:"sphere,omitempty"`
}

// Content references a tile's renderable payload (.glb/.gltf/.b3dm) or an external tileset (.json).
type Content struct {
	URI string `json:"uri"`
	URL string `json:"url,omitempty"` // 3D Tiles 1.0 alias
}

func (c Content) ref() string {
	if c.URI != "" {
		return c.URI
	}
	return c.URL
}

// Tile is one node in a 3D Tiles hierarchy.
type Tile struct {
	BoundingVolume BoundingVolume `json:"boundingVolume"`
	GeometricError float64        `json:"geometricError"`
	Refine         string         `json:"refine,omitempty"`
	Transform      *[16]float64   `json:"transform,omitempty"`
	Content        *Content       `json:"content,omitempty"`
	Contents       []Content      `json:"contents,omitempty"`
	Children       []Tile         `json:"children,omitempty"`
}

func (t Tile) contents() []string {
	var out []string
	if t.Content != nil && t.Content.ref() != "" {
		out = append(out, t.Content.ref())
	}
	for _, c := range t.Contents {
		if ref := c.ref(); ref != "" {
			out = append(out, ref)
		}
	}
	return out
}

// ParseTileset decodes and validates a tileset.json document within MaxDocumentBytes.
func ParseTileset(data []byte) (Tileset, error) {
	if len(data) > MaxDocumentBytes {
		return Tileset{}, fmt.Errorf("tiles3d: tileset exceeds %d bytes", MaxDocumentBytes)
	}
	var ts Tileset
	if err := json.Unmarshal(data, &ts); err != nil {
		return Tileset{}, fmt.Errorf("tiles3d: decode tileset JSON: %w", err)
	}
	if ts.Asset.Version == "" {
		return Tileset{}, errors.New("tiles3d: missing asset.version")
	}
	count := 0
	if err := validateTile(&ts.Root, 0, &count); err != nil {
		return Tileset{}, err
	}
	return ts, nil
}

func validateTile(t *Tile, depth int, count *int) error {
	if depth > 64 {
		return errors.New("tiles3d: tile hierarchy too deep")
	}
	*count++
	if *count > maxTileNodes {
		return fmt.Errorf("tiles3d: tileset exceeds %d tile nodes", maxTileNodes)
	}
	if math.IsNaN(t.GeometricError) || math.IsInf(t.GeometricError, 0) || t.GeometricError < 0 {
		return errors.New("tiles3d: invalid geometricError")
	}
	if t.BoundingVolume.Box == nil && t.BoundingVolume.Region == nil && t.BoundingVolume.Sphere == nil {
		return errors.New("tiles3d: tile missing boundingVolume")
	}
	if t.BoundingVolume.Box != nil && !allFinite(t.BoundingVolume.Box[:]) {
		return errors.New("tiles3d: non-finite box boundingVolume")
	}
	if t.BoundingVolume.Sphere != nil && (!allFinite(t.BoundingVolume.Sphere[:]) || t.BoundingVolume.Sphere[3] < 0) {
		return errors.New("tiles3d: invalid sphere boundingVolume")
	}
	if t.BoundingVolume.Region != nil {
		r := t.BoundingVolume.Region
		if !allFinite(r[:]) || r[1] < -math.Pi/2-1e-6 || r[3] > math.Pi/2+1e-6 || r[1] > r[3] || r[4] > r[5] {
			return errors.New("tiles3d: invalid region boundingVolume")
		}
	}
	if t.Transform != nil && !allFinite(t.Transform[:]) {
		return errors.New("tiles3d: non-finite tile transform")
	}
	switch strings.ToUpper(t.Refine) {
	case "", "REPLACE", "ADD":
	default:
		return fmt.Errorf("tiles3d: unsupported refine mode %q", t.Refine)
	}
	for i := range t.Children {
		if err := validateTile(&t.Children[i], depth+1, count); err != nil {
			return err
		}
	}
	return nil
}

// Bound is a tile's bounding volume expressed in the rendering ENU frame (meters).
type Bound struct {
	Min, Max city.Vec3
	Center   city.Vec3
	Radius   float64
}

// DistanceTo returns the Euclidean distance in meters from eye to the nearest
// point of the bounding box (0 when eye is inside).
func (b Bound) DistanceTo(eye [3]float64) float64 {
	cx := max(b.Min.X, min(b.Max.X, eye[0]))
	cy := max(b.Min.Y, min(b.Max.Y, eye[1]))
	cz := max(b.Min.Z, min(b.Max.Z, eye[2]))
	dx, dy, dz := eye[0]-cx, eye[1]-cy, eye[2]-cz
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}

// ecefCenter estimates a boundingVolume's center in global ECEF meters so a
// tileset without an explicit rendering origin can anchor ENU at its root.
func ecefCenter(bv BoundingVolume, worldECEF Mat4d) city.Vec3 {
	switch {
	case bv.Region != nil:
		r := bv.Region
		west, south, east, north := r[0], r[1], r[2], r[3]
		lonMid := (west + east) * 0.5
		if west > east {
			lonMid = math.Mod(lonMid+math.Pi, 2*math.Pi)
			if lonMid > math.Pi {
				lonMid -= 2 * math.Pi
			}
		}
		latMid := (south + north) * 0.5
		hMid := (r[4] + r[5]) * 0.5
		return (city.Geodetic{Lat: latMid * 180 / math.Pi, Lon: lonMid * 180 / math.Pi, Height: hMid}).ECEF()
	case bv.Box != nil:
		b := bv.Box
		return worldECEF.TransformPoint(city.Vec3{X: b[0], Y: b[1], Z: b[2]})
	case bv.Sphere != nil:
		s := bv.Sphere
		return worldECEF.TransformPoint(city.Vec3{X: s[0], Y: s[1], Z: s[2]})
	default:
		return city.Vec3{X: city.WGS84A}
	}
}

// boundInENU projects a 3D Tiles boundingVolume into the rendering ENU frame.
// Per the 3D Tiles specification, region is global WGS84 (unaffected by tile.transform),
// whereas box and sphere live in the tile's transform frame.
func boundInENU(bv BoundingVolume, tileToENU Mat4d, enu city.ENU) Bound {
	switch {
	case bv.Region != nil:
		r := bv.Region
		west, south, east, north, minH, maxH := r[0], r[1], r[2], r[3], r[4], r[5]
		lonMid := (west + east) * 0.5
		if west > east {
			lonMid += math.Pi
		}
		latMid := (south + north) * 0.5
		lons := []float64{west, east, lonMid}
		lats := []float64{south, north, latMid}
		if south < 0 && north > 0 {
			lats = append(lats, 0)
		}
		var lo, hi city.Vec3
		first := true
		for _, latR := range lats {
			for _, lonR := range lons {
				for _, h := range []float64{minH, maxH} {
					p := enu.Project(city.Geodetic{
						Lat:    latR * 180 / math.Pi,
						Lon:    lonR * 180 / math.Pi,
						Height: h,
					})
					if first {
						lo, hi, first = p, p, false
					} else {
						lo = city.Vec3{X: min(lo.X, p.X), Y: min(lo.Y, p.Y), Z: min(lo.Z, p.Z)}
						hi = city.Vec3{X: max(hi.X, p.X), Y: max(hi.Y, p.Y), Z: max(hi.Z, p.Z)}
					}
				}
			}
		}
		return finishBound(lo, hi)

	case bv.Box != nil:
		b := bv.Box
		center := tileToENU.TransformPoint(city.Vec3{X: b[0], Y: b[1], Z: b[2]})
		hx := tileToENU.TransformDir(city.Vec3{X: b[3], Y: b[4], Z: b[5]})
		hy := tileToENU.TransformDir(city.Vec3{X: b[6], Y: b[7], Z: b[8]})
		hz := tileToENU.TransformDir(city.Vec3{X: b[9], Y: b[10], Z: b[11]})
		ex := math.Abs(hx.X) + math.Abs(hy.X) + math.Abs(hz.X)
		ey := math.Abs(hx.Y) + math.Abs(hy.Y) + math.Abs(hz.Y)
		ez := math.Abs(hx.Z) + math.Abs(hy.Z) + math.Abs(hz.Z)
		return finishBound(
			city.Vec3{X: center.X - ex, Y: center.Y - ey, Z: center.Z - ez},
			city.Vec3{X: center.X + ex, Y: center.Y + ey, Z: center.Z + ez},
		)

	case bv.Sphere != nil:
		s := bv.Sphere
		center := tileToENU.TransformPoint(city.Vec3{X: s[0], Y: s[1], Z: s[2]})
		sx := vecLen(tileToENU.TransformDir(city.Vec3{X: 1}))
		sy := vecLen(tileToENU.TransformDir(city.Vec3{Y: 1}))
		sz := vecLen(tileToENU.TransformDir(city.Vec3{Z: 1}))
		rad := s[3] * max(sx, sy, sz)
		return Bound{
			Min:    city.Vec3{X: center.X - rad, Y: center.Y - rad, Z: center.Z - rad},
			Max:    city.Vec3{X: center.X + rad, Y: center.Y + rad, Z: center.Z + rad},
			Center: center,
			Radius: rad,
		}
	}
	return Bound{}
}

func finishBound(lo, hi city.Vec3) Bound {
	c := city.Vec3{X: (lo.X + hi.X) * 0.5, Y: (lo.Y + hi.Y) * 0.5, Z: (lo.Z + hi.Z) * 0.5}
	r := vecLen(city.Vec3{X: hi.X - c.X, Y: hi.Y - c.Y, Z: hi.Z - c.Z})
	return Bound{Min: lo, Max: hi, Center: c, Radius: r}
}

func vecLen(v city.Vec3) float64 { return math.Sqrt(v.X*v.X + v.Y*v.Y + v.Z*v.Z) }

// UnwrapB3DM extracts the embedded GLB payload and optional float64 RTC_CENTER
// from a legacy Batched 3D Model (.b3dm) tile.
func UnwrapB3DM(data []byte) (glb []byte, rtc [3]float64, err error) {
	if len(data) < 28 || string(data[:4]) != "b3dm" {
		return nil, rtc, errors.New("tiles3d: not a b3dm payload")
	}
	version := binary.LittleEndian.Uint32(data[4:8])
	if version != 1 {
		return nil, rtc, fmt.Errorf("tiles3d: unsupported b3dm version %d", version)
	}
	total := binary.LittleEndian.Uint32(data[8:12])
	ftJSON := binary.LittleEndian.Uint32(data[12:16])
	ftBin := binary.LittleEndian.Uint32(data[16:20])
	btJSON := binary.LittleEndian.Uint32(data[20:24])
	btBin := binary.LittleEndian.Uint32(data[24:28])
	if uint64(total) > uint64(len(data)) {
		return nil, rtc, errors.New("tiles3d: truncated b3dm payload")
	}
	headerAndTables := uint64(28) + uint64(ftJSON) + uint64(ftBin) + uint64(btJSON) + uint64(btBin)
	if headerAndTables > uint64(total) {
		return nil, rtc, errors.New("tiles3d: b3dm table lengths exceed payload")
	}
	if ftJSON > 0 {
		var ft struct {
			RTCCenter *[3]float64 `json:"RTC_CENTER"`
		}
		trimmed := bytes.TrimRight(data[28:28+ftJSON], " \t\r\n\x00")
		if json.Unmarshal(trimmed, &ft) == nil && ft.RTCCenter != nil && allFinite(ft.RTCCenter[:]) {
			rtc = *ft.RTCCenter
		}
	}
	return data[headerAndTables:total], rtc, nil
}

// Fetcher loads tileset JSON and tile content payloads without hardcoding I/O in the runtime.
type Fetcher interface {
	Fetch(ctx context.Context, uri string) ([]byte, error)
}

// FSFetcher serves a tileset tree from an fs.FS (embedded or local directory).
type FSFetcher struct {
	FS fs.FS
}

// Fetch implements Fetcher.
func (f FSFetcher) Fetch(_ context.Context, uri string) ([]byte, error) {
	clean := path.Clean(strings.TrimPrefix(strings.SplitN(uri, "?", 2)[0], "/"))
	if !fs.ValidPath(clean) {
		return nil, fmt.Errorf("tiles3d: invalid path %q", uri)
	}
	rc, err := f.FS.Open(clean)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, MaxPayloadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxPayloadBytes {
		return nil, fmt.Errorf("tiles3d: %q exceeds %d bytes", clean, MaxPayloadBytes)
	}
	return data, nil
}

// HTTPFetcher serves a tileset tree over HTTP/HTTPS with optional origin-bound Bearer auth.
type HTTPFetcher struct {
	Client    *http.Client
	UserAgent string
	Token     string
	Origin    *url.URL
}

// Fetch implements Fetcher.
func (h HTTPFetcher) Fetch(ctx context.Context, uri string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	if req.URL.User != nil {
		return nil, errors.New("tiles3d: userinfo in URL is forbidden")
	}
	httpua.Set(req, h.UserAgent)
	client := h.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	token := ""
	if h.Token != "" && h.Origin != nil && geohttp.SameOrigin(h.Origin, req.URL) {
		token = h.Token
	}
	var resp *http.Response
	if token != "" {
		resp, err = geohttp.Do(client, req, token)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tiles3d: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxPayloadBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxPayloadBytes {
		return nil, fmt.Errorf("tiles3d: payload exceeds %d bytes", MaxPayloadBytes)
	}
	return data, nil
}

// OpenTarget returns a Fetcher and root tileset URI for an HTTP(S) URL, a local
// tileset.json file path, or a local directory containing tileset.json.
func OpenTarget(target, userAgent, token string) (Fetcher, string, error) {
	if strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://") {
		u, err := url.Parse(target)
		if err != nil {
			return nil, "", err
		}
		if strings.HasSuffix(u.Path, "/") {
			u.Path += "tileset.json"
		}
		return HTTPFetcher{UserAgent: userAgent, Token: token, Origin: u}, u.String(), nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, "", err
	}
	if info.IsDir() {
		return FSFetcher{FS: os.DirFS(target)}, "tileset.json", nil
	}
	return FSFetcher{FS: os.DirFS(filepath.Dir(target))}, filepath.Base(target), nil
}

func resolveURI(base, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errors.New("tiles3d: empty URI")
	}
	if strings.HasPrefix(base, "https://") || strings.HasPrefix(base, "http://") {
		b, err := url.Parse(base)
		if err != nil {
			return "", err
		}
		r, err := url.Parse(ref)
		if err != nil {
			return "", err
		}
		out := b.ResolveReference(r)
		if out.Scheme != "https" && out.Scheme != "http" {
			return "", fmt.Errorf("tiles3d: unsupported URI scheme %q", out.Scheme)
		}
		return out.String(), nil
	}
	if strings.Contains(ref, "://") {
		return "", fmt.Errorf("tiles3d: external scheme in local tileset URI %q", ref)
	}
	dir := path.Dir(base)
	clean := path.Clean(path.Join(dir, ref))
	if !fs.ValidPath(clean) {
		return "", fmt.Errorf("tiles3d: path %q escapes tileset root", ref)
	}
	return clean, nil
}

func allFinite(xs []float64) bool {
	for _, x := range xs {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
	}
	return true
}

func sanitizeLine(s string) string {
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
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

func containsFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(s, target) {
			return true
		}
	}
	return false
}
