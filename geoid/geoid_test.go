package geoid_test

import (
	"math"
	"testing"

	"nimbleterminal.dev/ntmaps/geoid"
)

func TestHeightKnownPlaces(t *testing.T) {
	for _, c := range []struct {
		name                string
		lat, lon, want, tol float64
	}{
		{"New York", 40.71, -74.01, -32.7, 1.0},
		{"Paris", 48.85, 2.35, 44.6, 1.0},
		{"Delft", 52.01, 4.36, 43.5, 1.5},
		{"south of Sri Lanka", 4.7, 78.8, -105, 3},
	} {
		if got := geoid.Height(c.lat, c.lon); math.Abs(got-c.want) > c.tol {
			t.Errorf("%s: %.2f, want %.1f±%.1f", c.name, got, c.want, c.tol)
		}
	}
}

func TestHeightEdges(t *testing.T) {
	if a, b := geoid.Height(10, 180), geoid.Height(10, -180); math.Abs(a-b) > 1e-9 {
		t.Fatal("antimeridian seam")
	}
	if a, b := geoid.Height(10, 359.9), geoid.Height(10, -0.1); math.Abs(a-b) > 1e-9 {
		t.Fatal("wrap")
	}
	for _, lat := range []float64{90, -90, 95, math.NaN()} {
		_ = geoid.Height(lat, 0) // no panic
	}
	if geoid.Height(math.NaN(), 0) != 0 {
		t.Fatal("NaN")
	}
}
