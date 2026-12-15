// ntmaps - Copyright (c) 2026 Neomantra Corp.

package vectortiles

import (
	"bytes"
	"context"
	"math"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// FuzzExtractCity exercises end-to-end MVT archive extraction and city.Build
// on arbitrary MVT tile payloads.
func FuzzExtractCity(f *testing.F) {
	id := tile.ID{Z: 15, X: 9649, Y: 12320}
	seed, err := pmtiles.EncodeMVT(pmtiles.MVTTile{
		Layers: []pmtiles.MVTLayer{
			{
				Name:   "buildings",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{{
					ID:   1,
					Type: pmtiles.MVTGeomPolygon,
					Tags: map[string]pmtiles.MVTValue{"height": pmtiles.MVTDoubleVal(20), "roof_shape": pmtiles.MVTStringVal("hipped")},
					Polygons: []pmtiles.MVTPolygonFeature{{
						Outer: []pmtiles.MVTPoint{{X: 1000, Y: 1000}, {X: 2000, Y: 1000}, {X: 2000, Y: 2000}, {X: 1000, Y: 2000}, {X: 1000, Y: 1000}},
					}},
				}},
			},
			{
				Name:   "roads",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{{
					ID:    2,
					Type:  pmtiles.MVTGeomLineString,
					Tags:  map[string]pmtiles.MVTValue{"highway": pmtiles.MVTStringVal("residential")},
					Lines: [][]pmtiles.MVTPoint{{{X: -32, Y: 1500}, {X: 4128, Y: 1500}}},
				}},
			},
		},
	})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)

	latN, lonW := pmtiles.MVTProject(id, 4096, pmtiles.MVTPoint{X: 512, Y: 512})
	latS, lonE := pmtiles.MVTProject(id, 4096, pmtiles.MVTPoint{X: 3584, Y: 3584})
	bounds := city.Bounds{South: latS, West: lonW, North: latN, East: lonE}

	f.Fuzz(func(t *testing.T, mvtBytes []byte) {
		if len(mvtBytes) == 0 || len(mvtBytes) > 32<<10 {
			return
		}
		var buf bytes.Buffer
		if err := pmtiles.Write(&buf, map[tile.ID][]byte{id: mvtBytes}, pmtiles.WriteOptions{TileType: pmtiles.TypeMVT}); err != nil {
			t.Fatal(err)
		}
		raw, err := pmtiles.NewRaw(bytes.NewReader(buf.Bytes()), pmtiles.Options{MaxDirectoryBytes: 1 << 20, MaxTileBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()

		ds, err := Extract(context.Background(), raw, bounds, Options{
			MVTLimits: pmtiles.MVTLimits{MaxBytes: 32 << 10, MaxFeatures: 256, MaxCoords: 2048},
		})
		if err != nil {
			return
		}
		scene, err := city.BuildWithOptions(ds, city.DefaultHeightPolicy(), city.BuildOptions{
			MaxBuildings: 256,
			MaxRoads:     512,
			MaxTriangles: 20000,
		})
		if err != nil {
			return
		}
		if math.IsNaN(scene.Scale()) || scene.Scale() <= 0 {
			t.Fatalf("invalid scene scale %g", scene.Scale())
		}
	})
}
