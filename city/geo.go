package city

import "math"

// WGS84 ellipsoid parameters (EPSG:4979 / EPSG:4978).
const (
	WGS84A = 6378137.0
	WGS84F = 1.0 / 298.257223563

	wgs84B   = WGS84A * (1 - WGS84F)
	wgs84E2  = WGS84F * (2 - WGS84F)
	wgs84EP2 = (WGS84A*WGS84A - wgs84B*wgs84B) / (wgs84B * wgs84B)
)

// Geodetic is a WGS84 latitude and longitude in degrees with height in meters
// above the WGS84 ellipsoid (not orthometric / geoid height).
type Geodetic struct {
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Height float64 `json:"height"`
}

// Valid reports whether g has finite coordinates with latitude in [-90, 90]
// and longitude in [-180, 180].
func (g Geodetic) Valid() bool {
	return finite(g.Lat) && finite(g.Lon) && finite(g.Height) &&
		math.Abs(g.Lat) <= 90 && math.Abs(g.Lon) <= 180
}

// ECEF converts g to Earth-centered, Earth-fixed meters (WGS84, EPSG:4978):
// X through (0°, 0°), Y through (0°, 90°E), Z through the north pole.
func (g Geodetic) ECEF() Vec3 {
	sinLat, cosLat := sincosDeg(g.Lat)
	sinLon, cosLon := sincosDeg(g.Lon)
	n := WGS84A / math.Sqrt(1-wgs84E2*sinLat*sinLat)
	r := (n + g.Height) * cosLat
	return Vec3{
		X: r * cosLon,
		Y: r * sinLon,
		Z: (n*(1-wgs84E2) + g.Height) * sinLat,
	}
}

// ECEFToGeodetic converts Earth-centered, Earth-fixed meters to WGS84
// latitude, longitude, and ellipsoidal height using Bowring's iteration.
// Non-finite inputs return false.
func ECEFToGeodetic(p Vec3) (Geodetic, bool) {
	if !finite(p.X) || !finite(p.Y) || !finite(p.Z) {
		return Geodetic{}, false
	}
	r := math.Hypot(p.X, p.Y)
	if r < 1e-12 {
		if p.Z == 0 {
			return Geodetic{Height: -WGS84A}, true
		}
		if p.Z > 0 {
			return Geodetic{Lat: 90, Height: p.Z - wgs84B}, true
		}
		return Geodetic{Lat: -90, Height: -p.Z - wgs84B}, true
	}
	lon := math.Atan2(p.Y, p.X) * 180 / math.Pi
	beta := math.Atan2(WGS84A*p.Z, wgs84B*r)
	var phi float64
	for range 4 {
		sinB, cosB := math.Sincos(beta)
		phi = math.Atan2(p.Z+wgs84EP2*wgs84B*sinB*sinB*sinB, r-wgs84E2*WGS84A*cosB*cosB*cosB)
		sinPhi, cosPhi := math.Sincos(phi)
		beta = math.Atan2((1-WGS84F)*sinPhi, cosPhi)
	}
	sinPhi, cosPhi := math.Sincos(phi)
	n := WGS84A / math.Sqrt(1-wgs84E2*sinPhi*sinPhi)
	h := r*cosPhi + (p.Z+wgs84E2*n*sinPhi)*sinPhi - n
	return Geodetic{Lat: phi * 180 / math.Pi, Lon: lon, Height: h}, true
}

// ENU is a local East-North-Up tangent frame in meters at a WGS84 origin
// (X = east, Y = north, Z = up), matching nt3d's Z-up world frame.
type ENU struct {
	Origin Geodetic
}

func (f ENU) basis() (origin, east, north, up Vec3) {
	sinLat, cosLat := sincosDeg(f.Origin.Lat)
	sinLon, cosLon := sincosDeg(f.Origin.Lon)
	n := WGS84A / math.Sqrt(1-wgs84E2*sinLat*sinLat)
	r := (n + f.Origin.Height) * cosLat
	origin = Vec3{
		X: r * cosLon,
		Y: r * sinLon,
		Z: (n*(1-wgs84E2) + f.Origin.Height) * sinLat,
	}
	east = Vec3{X: -sinLon, Y: cosLon, Z: 0}
	north = Vec3{X: -sinLat * cosLon, Y: -sinLat * sinLon, Z: cosLat}
	up = Vec3{X: cosLat * cosLon, Y: cosLat * sinLon, Z: sinLat}
	return origin, east, north, up
}

// Matrix returns the column-major 4×4 affine matrix taking local ENU meters
// into ECEF meters, matching the 3D Tiles tile.transform layout.
func (f ENU) Matrix() [16]float64 {
	o, e, n, u := f.basis()
	return [16]float64{
		e.X, e.Y, e.Z, 0,
		n.X, n.Y, n.Z, 0,
		u.X, u.Y, u.Z, 0,
		o.X, o.Y, o.Z, 1,
	}
}

// FromECEF expresses an ECEF position in local East-North-Up meters.
func (f ENU) FromECEF(ecef Vec3) Vec3 {
	o, e, n, u := f.basis()
	dx, dy, dz := ecef.X-o.X, ecef.Y-o.Y, ecef.Z-o.Z
	return Vec3{
		X: dx*e.X + dy*e.Y + dz*e.Z,
		Y: dx*n.X + dy*n.Y + dz*n.Z,
		Z: dx*u.X + dy*u.Y + dz*u.Z,
	}
}

// ToECEF converts local East-North-Up meters into ECEF meters.
func (f ENU) ToECEF(local Vec3) Vec3 {
	o, e, n, u := f.basis()
	return Vec3{
		X: o.X + local.X*e.X + local.Y*n.X + local.Z*u.X,
		Y: o.Y + local.X*e.Y + local.Y*n.Y + local.Z*u.Y,
		Z: o.Z + local.X*e.Z + local.Y*n.Z + local.Z*u.Z,
	}
}

// Project converts a WGS84 geodetic point to local East-North-Up meters.
func (f ENU) Project(g Geodetic) Vec3 {
	return f.FromECEF(g.ECEF())
}

// Unproject converts local East-North-Up meters back to WGS84 geodetic coordinates.
func (f ENU) Unproject(local Vec3) (Geodetic, bool) {
	return ECEFToGeodetic(f.ToECEF(local))
}

func sincosDeg(deg float64) (sin, cos float64) {
	switch deg {
	case 90:
		return 1, 0
	case -90:
		return -1, 0
	case 180, -180:
		return 0, -1
	case 0:
		return 0, 1
	}
	return math.Sincos(deg * math.Pi / 180)
}
