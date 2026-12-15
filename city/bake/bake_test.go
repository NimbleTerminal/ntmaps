package bake

import (
	"encoding/json"
	"io/fs"
	"math"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/geoid"
)

// A scene's heights are above mean sea level (its Datum is the ground's
// elevation at its origin), and a 3D Tiles tileset's are above the WGS84
// ellipsoid: Bake3DTiles places the root at the datum plus the EGM96 geoid
// there, and its region's heights move with it. A flat scene stands at sea
// level, the geoid's height.
func TestBake3DTilesEllipsoidalHeights(t *testing.T) {
	const lat, lon = 49.4106, 8.6936 // Heidelberg, geoid about +48 m
	b, err := city.Around(city.Coordinate{Lat: lat, Lon: lon}, 60)
	if err != nil {
		t.Fatal(err)
	}
	d := city.Dataset{
		Bounds: b,
		Buildings: []city.Building{{
			ID: "way/1",
			Footprint: []city.Coordinate{
				{Lat: lat - 0.0001, Lon: lon - 0.0001}, {Lat: lat - 0.0001, Lon: lon + 0.0001},
				{Lat: lat + 0.0001, Lon: lon + 0.0001}, {Lat: lat + 0.0001, Lon: lon - 0.0001},
				{Lat: lat - 0.0001, Lon: lon - 0.0001},
			},
			Tags: map[string]string{"building": "yes", "height": "20"},
		}},
	}
	scene, err := city.Build(d, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	origin := scene.Projection.Origin
	sea := geoid.Height(origin.Lat, origin.Lon)
	for _, datum := range []float64{0, 120} {
		scene.Datum = datum
		baked, err := Bake3DTiles(d, scene, TilesetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		data, err := fs.ReadFile(baked, "tileset.json")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Root struct {
				BoundingVolume struct {
					Region [6]float64 `json:"region"`
				} `json:"boundingVolume"`
				Transform [16]float64 `json:"transform"`
			} `json:"root"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		m := doc.Root.Transform
		at, ok := city.ECEFToGeodetic(city.Vec3{X: m[12], Y: m[13], Z: m[14]})
		if !ok {
			t.Fatalf("datum %g: the root's origin %v is not on the Earth", datum, m[12:15])
		}
		if want := datum + sea; math.Abs(at.Height-want) > 0.01 || math.Abs(at.Lat-origin.Lat) > 1e-9 || math.Abs(at.Lon-origin.Lon) > 1e-9 {
			t.Fatalf("datum %g: the root's origin is %.9f, %.9f at %.3f m, want %.9f, %.9f at %.3f m (datum plus geoid)",
				datum, at.Lat, at.Lon, at.Height, origin.Lat, origin.Lon, want)
		}
		// The building stands from the ground to 20 m, and the region
		// adds half a metre each way.
		if r := doc.Root.BoundingVolume.Region; math.Abs(r[4]-(datum+sea-0.5)) > 0.01 || math.Abs(r[5]-(datum+sea+20.5)) > 0.01 {
			t.Fatalf("datum %g: the region's heights are %.3f to %.3f m, want %.3f to %.3f (datum plus geoid)",
				datum, r[4], r[5], datum+sea-0.5, datum+sea+20.5)
		}
	}
}
