// Package georef places a 3D capture that arrives in its own arbitrary
// frame and scale into a local east, north, up frame on the Earth.
//
// Solve fits a similarity transform (one scale, a rotation and a
// translation) to pairs of matching points by least squares. The result is
// written as a small JSON file that other programs read without this
// package:
//
//	{
//	  "version": 1,
//	  "origin": { "lat": 0.0, "lon": 0.0, "height": 0.0 },
//	  "frame": "enu",
//	  "scale": 1.0,
//	  "rotation": [0, 0, 0, 1],
//	  "translation": [0, 0, 0],
//	  "source": "control-points",
//	  "residual_rms_m": 0.0,
//	  "control_points": [
//	    { "local": [0, 0, 0], "geodetic": [0.0, 0.0, 0.0], "residual_m": 0.0 }
//	  ]
//	}
//
// origin is WGS84 latitude and longitude in degrees with height in meters
// above the ellipsoid. A capture point p maps to meters east, north and up
// of the origin as scale * rotate(rotation, p) + translation, where
// rotation is a unit quaternion in x, y, z, w order. A control point's
// geodetic is latitude, longitude, ellipsoidal height.
package georef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	"nimbleterminal.dev/ntmaps/city"
)

// Version is the file format this package writes.
const Version = 1

const (
	maxFileBytes     = 4 << 20
	maxControlPoints = 10_000
)

// ErrDegenerate is wrapped by Solve's error when the pairs do not fix a
// transform: fewer than three, or all in one line.
var ErrDegenerate = errors.New("georef: control points do not determine a transform")

// ErrFile is wrapped by every error that a georeference file is unusable.
var ErrFile = errors.New("georef: invalid georeference file")

// Pair is one point known in both frames.
type Pair struct {
	Local    [3]float64    // in the capture's own frame and units
	Geodetic city.Geodetic // the same point on the Earth; height is ellipsoidal
}

// ControlPoint is a pair as recorded in the file, with how far the fitted
// transform leaves it from where it should be.
type ControlPoint struct {
	Local    [3]float64 `json:"local"`
	Geodetic [3]float64 `json:"geodetic"` // latitude, longitude, ellipsoidal height
	Residual float64    `json:"residual_m"`
}

// Transform is the georeference: where the local frame is, and how a
// capture point gets into it.
type Transform struct {
	Version     int           `json:"version"`
	Origin      city.Geodetic `json:"origin"`
	Frame       string        `json:"frame"`
	Scale       float64       `json:"scale"`
	Rotation    [4]float64    `json:"rotation"` // unit quaternion, x, y, z, w
	Translation [3]float64    `json:"translation"`
	// Source says how the transform was found: "control-points" from Solve.
	Source        string         `json:"source"`
	ResidualRMS   float64        `json:"residual_rms_m"`
	ControlPoints []ControlPoint `json:"control_points"`
}

func finite(v ...float64) bool {
	for _, f := range v {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
	}
	return true
}

type vec [3]float64

func sub(a, b vec) vec     { return vec{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func dot(a, b vec) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }

// rotate turns v by the unit quaternion q (x, y, z, w).
func rotate(q [4]float64, v vec) vec {
	x, y, z, w := q[0], q[1], q[2], q[3]
	// v + 2w(u × v) + 2u × (u × v), with u the vector part.
	cx, cy, cz := y*v[2]-z*v[1], z*v[0]-x*v[2], x*v[1]-y*v[0]
	dx, dy, dz := y*cz-z*cy, z*cx-x*cz, x*cy-y*cx
	return vec{v[0] + 2*(w*cx+dx), v[1] + 2*(w*cy+dy), v[2] + 2*(w*cz+dz)}
}

// Apply maps a capture point to meters east, north and up of the origin.
func (t Transform) Apply(p [3]float64) [3]float64 {
	r := rotate(t.Rotation, p)
	return [3]float64{t.Scale*r[0] + t.Translation[0], t.Scale*r[1] + t.Translation[1], t.Scale*r[2] + t.Translation[2]}
}

// Geodetic maps a capture point to latitude, longitude and ellipsoidal
// height.
func (t Transform) Geodetic(p [3]float64) (city.Geodetic, bool) {
	e := t.Apply(p)
	if !finite(e[0], e[1], e[2]) {
		return city.Geodetic{}, false
	}
	return city.ENU{Origin: t.Origin}.Unproject(city.Vec3{X: e[0], Y: e[1], Z: e[2]})
}

// eigenSym returns the eigenvalues and eigenvectors (as columns) of a
// symmetric n by n matrix by Jacobi rotations.
func eigenSym(a [][]float64) ([]float64, [][]float64) {
	n := len(a)
	v := make([][]float64, n)
	for i := range v {
		v[i] = make([]float64, n)
		v[i][i] = 1
	}
	for range 64 {
		off := 0.0
		for i := range n {
			for j := i + 1; j < n; j++ {
				off += a[i][j] * a[i][j]
			}
		}
		if off < 1e-300 {
			break
		}
		for p := range n {
			for q := p + 1; q < n; q++ {
				if a[p][q] == 0 {
					continue
				}
				theta := (a[q][q] - a[p][p]) / (2 * a[p][q])
				t := 1 / (math.Abs(theta) + math.Sqrt(theta*theta+1))
				if theta < 0 {
					t = -t
				}
				c := 1 / math.Sqrt(t*t+1)
				s := t * c
				for k := range n {
					akp, akq := a[k][p], a[k][q]
					a[k][p], a[k][q] = c*akp-s*akq, s*akp+c*akq
				}
				for k := range n {
					apk, aqk := a[p][k], a[q][k]
					a[p][k], a[q][k] = c*apk-s*aqk, s*apk+c*aqk
				}
				for k := range n {
					vkp, vkq := v[k][p], v[k][q]
					v[k][p], v[k][q] = c*vkp-s*vkq, s*vkp+c*vkq
				}
			}
		}
	}
	vals := make([]float64, n)
	for i := range n {
		vals[i] = a[i][i]
	}
	return vals, v
}

// spread reports whether points reach in at least two directions: the
// second largest extent of the cloud, relative to its largest.
func spread(ps []vec, mean vec) (ratio, size float64) {
	m := [][]float64{{0, 0, 0}, {0, 0, 0}, {0, 0, 0}}
	for _, p := range ps {
		d := sub(p, mean)
		for i := range 3 {
			for j := range 3 {
				m[i][j] += d[i] * d[j]
			}
		}
	}
	vals, _ := eigenSym(m)
	a, b := 0.0, 0.0 // the two largest
	for _, v := range vals {
		v = max(v, 0)
		if v > a {
			a, b = v, a
		} else if v > b {
			b = v
		}
	}
	if a == 0 {
		return 0, 0
	}
	return math.Sqrt(b / a), math.Sqrt(a / float64(len(ps)))
}

// Solve fits the similarity transform that best carries each pair's local
// point onto its place on the Earth, in the east, north, up frame at
// origin, minimizing the sum of squared distances. Each pair's residual
// and the overall RMS, in meters, are in the result.
//
// Three pairs not in a line are the least that fix a transform; with
// fewer, or with every point in one line, the error wraps ErrDegenerate.
// A capture that is a mirror image of the world cannot be fitted by a
// rotation and shows up as large residuals.
func Solve(pairs []Pair, origin city.Geodetic) (Transform, error) {
	if !origin.Valid() {
		return Transform{}, errors.New("georef: invalid origin")
	}
	if len(pairs) < 3 {
		return Transform{}, fmt.Errorf("%w: %d pairs, at least 3 are needed", ErrDegenerate, len(pairs))
	}
	if len(pairs) > maxControlPoints {
		return Transform{}, fmt.Errorf("georef: %d pairs is over the limit of %d", len(pairs), maxControlPoints)
	}
	frame := city.ENU{Origin: origin}
	local := make([]vec, len(pairs))
	world := make([]vec, len(pairs))
	var lm, wm vec
	for i, p := range pairs {
		if !finite(p.Local[0], p.Local[1], p.Local[2]) {
			return Transform{}, fmt.Errorf("georef: pair %d: local point is not finite", i)
		}
		if !p.Geodetic.Valid() {
			return Transform{}, fmt.Errorf("georef: pair %d: %v, %v, %v is not a place", i, p.Geodetic.Lat, p.Geodetic.Lon, p.Geodetic.Height)
		}
		e := frame.Project(p.Geodetic)
		local[i], world[i] = p.Local, vec{e.X, e.Y, e.Z}
		for k := range 3 {
			lm[k] += local[i][k] / float64(len(pairs))
			wm[k] += world[i][k] / float64(len(pairs))
		}
	}
	// Collinear points leave the rotation about their line free. A cloud
	// a thousand times longer than it is wide is treated as a line: its
	// width is then no bigger than ordinary survey error.
	const thin = 1e-3
	for what, set := range map[string]struct {
		ps   []vec
		mean vec
	}{"local": {local, lm}, "geodetic": {world, wm}} {
		ratio, size := spread(set.ps, set.mean)
		if size == 0 {
			return Transform{}, fmt.Errorf("%w: the %s points coincide", ErrDegenerate, what)
		}
		if ratio < thin {
			return Transform{}, fmt.Errorf("%w: the %s points lie in one line", ErrDegenerate, what)
		}
	}

	// Horn's closed form: the rotation is the eigenvector, for the largest
	// eigenvalue, of a symmetric 4 by 4 matrix built from the covariance
	// of the two centered clouds.
	var s [3][3]float64
	localVar := 0.0
	for i := range pairs {
		a, b := sub(local[i], lm), sub(world[i], wm)
		localVar += dot(a, a)
		for r := range 3 {
			for c := range 3 {
				s[r][c] += a[r] * b[c]
			}
		}
	}
	n := [][]float64{
		{s[0][0] + s[1][1] + s[2][2], s[1][2] - s[2][1], s[2][0] - s[0][2], s[0][1] - s[1][0]},
		{s[1][2] - s[2][1], s[0][0] - s[1][1] - s[2][2], s[0][1] + s[1][0], s[2][0] + s[0][2]},
		{s[2][0] - s[0][2], s[0][1] + s[1][0], -s[0][0] + s[1][1] - s[2][2], s[1][2] + s[2][1]},
		{s[0][1] - s[1][0], s[2][0] + s[0][2], s[1][2] + s[2][1], -s[0][0] - s[1][1] + s[2][2]},
	}
	vals, vecs := eigenSym(n)
	best := 0
	for i, v := range vals {
		if v > vals[best] {
			best = i
		}
	}
	// The eigenvector is (w, x, y, z).
	q := [4]float64{vecs[1][best], vecs[2][best], vecs[3][best], vecs[0][best]}
	norm := math.Sqrt(q[0]*q[0] + q[1]*q[1] + q[2]*q[2] + q[3]*q[3])
	if !(norm > 0) || !finite(norm) {
		return Transform{}, fmt.Errorf("%w: no rotation fits", ErrDegenerate)
	}
	if q[3] < 0 {
		norm = -norm // the same rotation, written with w positive
	}
	for k := range q {
		q[k] /= norm
	}

	// The scale that minimizes the error for that rotation.
	num := 0.0
	for i := range pairs {
		num += dot(rotate(q, sub(local[i], lm)), sub(world[i], wm))
	}
	scale := num / localVar
	if !(scale > 0) || !finite(scale) {
		return Transform{}, fmt.Errorf("%w: no positive scale fits", ErrDegenerate)
	}
	rm := rotate(q, lm)
	t := Transform{
		Version:     Version,
		Origin:      origin,
		Frame:       "enu",
		Scale:       scale,
		Rotation:    q,
		Translation: [3]float64{wm[0] - scale*rm[0], wm[1] - scale*rm[1], wm[2] - scale*rm[2]},
		Source:      "control-points",
	}
	sum := 0.0
	for i, p := range pairs {
		d := sub(t.Apply(p.Local), world[i])
		r := math.Sqrt(dot(d, d))
		sum += r * r
		t.ControlPoints = append(t.ControlPoints, ControlPoint{
			Local:    p.Local,
			Geodetic: [3]float64{p.Geodetic.Lat, p.Geodetic.Lon, p.Geodetic.Height},
			Residual: r,
		})
	}
	t.ResidualRMS = math.Sqrt(sum / float64(len(pairs)))
	return t, nil
}

// Validate reports the first thing wrong with a transform.
func (t Transform) Validate() error {
	if t.Version != Version {
		return fmt.Errorf("%w: version %d, this reads %d", ErrFile, t.Version, Version)
	}
	if t.Frame != "enu" {
		return fmt.Errorf("%w: frame %q, this reads \"enu\"", ErrFile, t.Frame)
	}
	if !t.Origin.Valid() {
		return fmt.Errorf("%w: origin %v, %v, %v is not a place", ErrFile, t.Origin.Lat, t.Origin.Lon, t.Origin.Height)
	}
	if !finite(t.Scale) || t.Scale <= 0 {
		return fmt.Errorf("%w: scale %v", ErrFile, t.Scale)
	}
	q := t.Rotation
	if n := q[0]*q[0] + q[1]*q[1] + q[2]*q[2] + q[3]*q[3]; !finite(q[0], q[1], q[2], q[3]) || math.Abs(n-1) > 1e-6 {
		return fmt.Errorf("%w: rotation %v is not a unit quaternion", ErrFile, q)
	}
	if !finite(t.Translation[0], t.Translation[1], t.Translation[2]) {
		return fmt.Errorf("%w: translation %v", ErrFile, t.Translation)
	}
	if !finite(t.ResidualRMS) || t.ResidualRMS < 0 {
		return fmt.Errorf("%w: residual %v", ErrFile, t.ResidualRMS)
	}
	if len(t.ControlPoints) > maxControlPoints {
		return fmt.Errorf("%w: %d control points is over the limit of %d", ErrFile, len(t.ControlPoints), maxControlPoints)
	}
	for i, c := range t.ControlPoints {
		g := city.Geodetic{Lat: c.Geodetic[0], Lon: c.Geodetic[1], Height: c.Geodetic[2]}
		if !finite(c.Local[0], c.Local[1], c.Local[2], c.Residual) || c.Residual < 0 || !g.Valid() {
			return fmt.Errorf("%w: control point %d", ErrFile, i)
		}
	}
	return nil
}

// Marshal encodes the transform as a georeference file.
func (t Transform) Marshal() ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if t.ControlPoints == nil {
		t.ControlPoints = []ControlPoint{}
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Write writes the transform as a georeference file.
func (t Transform) Write(w io.Writer) error {
	data, err := t.Marshal()
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// Parse decodes and validates a georeference file. Members it does not
// know are ignored, so that later versions may add them.
func Parse(data []byte) (Transform, error) {
	if len(data) > maxFileBytes {
		return Transform{}, fmt.Errorf("%w: over %d bytes", ErrFile, maxFileBytes)
	}
	var t Transform
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&t); err != nil {
		return Transform{}, fmt.Errorf("%w: %v", ErrFile, err)
	}
	if dec.More() {
		return Transform{}, fmt.Errorf("%w: text after the document", ErrFile)
	}
	if err := t.Validate(); err != nil {
		return Transform{}, err
	}
	return t, nil
}

// Read reads a georeference file.
func Read(r io.Reader) (Transform, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxFileBytes+1))
	if err != nil {
		return Transform{}, fmt.Errorf("%w: %v", ErrFile, err)
	}
	return Parse(data)
}
