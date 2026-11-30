package city

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

type geoVectors struct {
	GeodeticECEF []struct {
		Name     string   `json:"name"`
		Geodetic Geodetic `json:"geodetic"`
		ECEF     Vec3     `json:"ecef"`
	} `json:"geodeticECEF"`
	StamfordENU struct {
		Origin Geodetic `json:"origin"`
		Points []struct {
			Name     string   `json:"name"`
			Geodetic Geodetic `json:"geodetic"`
			ENU      Vec3     `json:"enu"`
		} `json:"points"`
	} `json:"stamfordENU"`
	Region struct {
		Radians [6]float64 `json:"radians"`
		Corners [8]Vec3    `json:"cornersECEF"`
	} `json:"region"`
}

func TestSharedGeoVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/geo-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v geoVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.GeodeticECEF) == 0 || len(v.StamfordENU.Points) == 0 {
		t.Fatal("missing test vectors")
	}

	for _, tc := range v.GeodeticECEF {
		t.Run("ecef/"+tc.Name, func(t *testing.T) {
			if !tc.Geodetic.Valid() {
				t.Fatalf("invalid geodetic vector %+v", tc.Geodetic)
			}
			got := tc.Geodetic.ECEF()
			if d := dist3(got, tc.ECEF); d > 1e-6 {
				t.Fatalf("ECEF = %+v, want %+v (err %g m)", got, tc.ECEF, d)
			}
			back, ok := ECEFToGeodetic(tc.ECEF)
			if !ok {
				t.Fatal("ECEFToGeodetic failed")
			}
			// Re-projecting back to ECEF avoids longitude ambiguity at the poles.
			if d := dist3(back.ECEF(), tc.ECEF); d > 1e-6 {
				t.Fatalf("inverse ECEF round-trip error %g m (got %+v)", d, back)
			}
			if math.Abs(back.Height-tc.Geodetic.Height) > 1e-6 || math.Abs(back.Lat-tc.Geodetic.Lat) > 1e-11 {
				t.Fatalf("Geodetic = %+v, want %+v", back, tc.Geodetic)
			}
			if math.Abs(tc.Geodetic.Lat) < 89.999 && math.Abs(angularDiffDeg(back.Lon, tc.Geodetic.Lon)) > 1e-11 {
				t.Fatalf("Lon = %.12f, want %.12f", back.Lon, tc.Geodetic.Lon)
			}
		})
	}

	frame := ENU{Origin: v.StamfordENU.Origin}
	mat := frame.Matrix()
	for _, tc := range v.StamfordENU.Points {
		t.Run("enu/"+tc.Name, func(t *testing.T) {
			got := frame.Project(tc.Geodetic)
			if d := dist3(got, tc.ENU); d > 1e-6 {
				t.Fatalf("ENU = %+v, want %+v (err %g m)", got, tc.ENU, d)
			}
			// Verify Matrix() column-major ENU -> ECEF agrees with ToECEF and Geodetic.ECEF.
			ecef := frame.ToECEF(got)
			matECEF := Vec3{
				X: mat[0]*got.X + mat[4]*got.Y + mat[8]*got.Z + mat[12],
				Y: mat[1]*got.X + mat[5]*got.Y + mat[9]*got.Z + mat[13],
				Z: mat[2]*got.X + mat[6]*got.Y + mat[10]*got.Z + mat[14],
			}
			if d := dist3(ecef, matECEF); d > 1e-9 {
				t.Fatalf("Matrix mismatch: %+v vs %+v", matECEF, ecef)
			}
			if d := dist3(ecef, tc.Geodetic.ECEF()); d > 1e-6 {
				t.Fatalf("ToECEF mismatch: %g m", d)
			}
			back, ok := frame.Unproject(tc.ENU)
			if !ok {
				t.Fatal("ENU.Unproject failed")
			}
			if d := dist3(back.ECEF(), tc.Geodetic.ECEF()); d > 1e-6 {
				t.Fatalf("ENU round-trip error %g m", d)
			}
		})
	}

	// Verify 3D Tiles region [west, south, east, north, minH, maxH] corners (radians + ellipsoidal height).
	r := v.Region.Radians
	west, south, east, north := r[0]*180/math.Pi, r[1]*180/math.Pi, r[2]*180/math.Pi, r[3]*180/math.Pi
	minH, maxH := r[4], r[5]
	corners := [8]Geodetic{
		{Lat: south, Lon: west, Height: minH},
		{Lat: south, Lon: east, Height: minH},
		{Lat: north, Lon: east, Height: minH},
		{Lat: north, Lon: west, Height: minH},
		{Lat: south, Lon: west, Height: maxH},
		{Lat: south, Lon: east, Height: maxH},
		{Lat: north, Lon: east, Height: maxH},
		{Lat: north, Lon: west, Height: maxH},
	}
	for i, c := range corners {
		got := c.ECEF()
		if d := dist3(got, v.Region.Corners[i]); d > 1e-5 {
			t.Fatalf("region corner %d: got %+v, want %+v (err %g m)", i, got, v.Region.Corners[i], d)
		}
	}
}

func TestCityProjectionMatchesWGS84ENU(t *testing.T) {
	origin := Coordinate{Lat: 41.0465, Lon: -73.5418} // Stamford Transportation Center
	proj := Projection{Origin: origin}
	enu := ENU{Origin: Geodetic{Lat: origin.Lat, Lon: origin.Lon, Height: 0}}

	for _, c := range []Coordinate{
		origin,
		{Lat: 41.0555, Lon: -73.5299}, // ~1.4 km NE
		{Lat: 41.1365, Lon: -73.4228}, // ~14 km NE
		{Lat: 41.0352, Lon: -73.5387}, // Stamford Harbor
	} {
		px, py := proj.Project(c)
		ev := enu.Project(Geodetic{Lat: c.Lat, Lon: c.Lon, Height: 0})
		if math.Abs(px-ev.X) > 1e-9 || math.Abs(py-ev.Y) > 1e-9 {
			t.Fatalf("Projection(%+v) = (%g, %g), ENU = (%g, %g)", c, px, py, ev.X, ev.Y)
		}
		back := proj.Unproject(px, py)
		if math.Abs(back.Lat-c.Lat) > 1e-11 || math.Abs(back.Lon-c.Lon) > 1e-11 {
			t.Fatalf("Unproject(%g, %g) = %+v, want %+v", px, py, back, c)
		}
	}
}

func TestGeoRejectsNonFinite(t *testing.T) {
	if (Geodetic{Lat: math.NaN()}).Valid() || (Geodetic{Lat: 91}).Valid() || (Geodetic{Lon: -181}).Valid() {
		t.Fatal("accepted invalid geodetic")
	}
	if _, ok := ECEFToGeodetic(Vec3{X: math.NaN()}); ok {
		t.Fatal("accepted NaN ECEF")
	}
	if _, ok := ECEFToGeodetic(Vec3{Z: math.Inf(1)}); ok {
		t.Fatal("accepted Inf ECEF")
	}
	// Earth center should not panic or return NaN.
	if g, ok := ECEFToGeodetic(Vec3{}); !ok || !g.Valid() {
		t.Fatalf("origin ECEF failed: %+v %v", g, ok)
	}
}

func dist3(a, b Vec3) float64 {
	dx, dy, dz := a.X-b.X, a.Y-b.Y, a.Z-b.Z
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}

func angularDiffDeg(a, b float64) float64 {
	d := math.Mod(a-b+540, 360) - 180
	return d
}
