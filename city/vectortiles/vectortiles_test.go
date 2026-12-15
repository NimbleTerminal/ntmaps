// ntmaps - Copyright (c) 2026 Neomantra Corp.

package vectortiles

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

func TestExtractCityMultiTileProtomapsAndOpenMapTiles(t *testing.T) {
	// Pick a 2-tile neighborhood at zoom 15 around Manhattan.
	const zoom = 15
	tx, ty := 9649, 12320
	westID := tile.ID{Z: zoom, X: tx, Y: ty}
	eastID := tile.ID{Z: zoom, X: tx + 1, Y: ty}

	// Compute bounds straddling the shared vertical seam between westID and eastID.
	seamLatN, _ := pmtiles.MVTProject(westID, 4096, pmtiles.MVTPoint{X: 4096, Y: 1400})
	seamLatS, _ := pmtiles.MVTProject(westID, 4096, pmtiles.MVTPoint{X: 4096, Y: 2800})
	_, westLon := pmtiles.MVTProject(westID, 4096, pmtiles.MVTPoint{X: 2800, Y: 2000})
	_, eastLon := pmtiles.MVTProject(eastID, 4096, pmtiles.MVTPoint{X: 1400, Y: 2000})
	bounds := city.Bounds{
		South: seamLatS,
		West:  westLon,
		North: seamLatN,
		East:  eastLon,
	}
	if err := bounds.Validate(); err != nil {
		t.Fatalf("seam bounds invalid: %v (%+v)", err, bounds)
	}

	// West tile (Protomaps schema):
	//  - Building 500: courtyard outline (height=22) + buffered duplicate in East tile
	//  - Building 501: hipped tower crown part inside Building 500's west wing (min_height=22, height=34, roof_shape=hipped)
	//  - Road 600: primary arterial extending across x=4096 into the 64-unit buffer (x=4160)
	//  - Road 601: sidewalk path + Road 602: rail line (must be ignored)
	westMVT, err := pmtiles.EncodeMVT(pmtiles.MVTTile{
		Layers: []pmtiles.MVTLayer{
			{
				Name:   "buildings",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{
					{
						ID:   500,
						Type: pmtiles.MVTGeomPolygon,
						Tags: map[string]pmtiles.MVTValue{
							"pmap:kind": pmtiles.MVTStringVal("building"),
							"height":    pmtiles.MVTDoubleVal(22),
							"colour":    pmtiles.MVTStringVal("limestone"),
						},
						Polygons: []pmtiles.MVTPolygonFeature{{
							Outer: []pmtiles.MVTPoint{{X: 3200, Y: 1700}, {X: 3900, Y: 1700}, {X: 3900, Y: 2400}, {X: 3200, Y: 2400}, {X: 3200, Y: 1700}},
							Holes: [][]pmtiles.MVTPoint{{{X: 3450, Y: 1950}, {X: 3450, Y: 2150}, {X: 3650, Y: 2150}, {X: 3650, Y: 1950}, {X: 3450, Y: 1950}}},
						}},
					},
					{
						ID:   501,
						Type: pmtiles.MVTGeomPolygon,
						Tags: map[string]pmtiles.MVTValue{
							"pmap:kind":   pmtiles.MVTStringVal("building_part"),
							"min_height":  pmtiles.MVTDoubleVal(22),
							"height":      pmtiles.MVTDoubleVal(34),
							"roof_shape":  pmtiles.MVTStringVal("hipped"),
							"roof_height": pmtiles.MVTDoubleVal(5),
						},
						Polygons: []pmtiles.MVTPolygonFeature{{
							Outer: []pmtiles.MVTPoint{{X: 3220, Y: 1720}, {X: 3420, Y: 1720}, {X: 3420, Y: 1920}, {X: 3220, Y: 1920}, {X: 3220, Y: 1720}},
						}},
					},
				},
			},
			{
				Name:   "roads",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{
					{
						ID:   600,
						Type: pmtiles.MVTGeomLineString,
						Tags: map[string]pmtiles.MVTValue{
							"pmap:kind":        pmtiles.MVTStringVal("major_road"),
							"pmap:kind_detail": pmtiles.MVTStringVal("primary"),
							"name":             pmtiles.MVTStringVal("Cross-Seam Avenue"),
							"width":            pmtiles.MVTDoubleVal(10),
						},
						Lines: [][]pmtiles.MVTPoint{{{X: 3000, Y: 2550}, {X: 4160, Y: 2550}}},
					},
					{
						ID:   601,
						Type: pmtiles.MVTGeomLineString,
						Tags: map[string]pmtiles.MVTValue{
							"pmap:kind":        pmtiles.MVTStringVal("path"),
							"pmap:kind_detail": pmtiles.MVTStringVal("sidewalk"),
						},
						Lines: [][]pmtiles.MVTPoint{{{X: 3100, Y: 2500}, {X: 3950, Y: 2500}}},
					},
					{
						ID:   602,
						Type: pmtiles.MVTGeomLineString,
						Tags: map[string]pmtiles.MVTValue{
							"pmap:kind": pmtiles.MVTStringVal("rail"),
						},
						Lines: [][]pmtiles.MVTPoint{{{X: 3000, Y: 2600}, {X: 4000, Y: 2600}}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// East tile (OpenMapTiles schema + buffered copy of Building 500 at negative X):
	eastMVT, err := pmtiles.EncodeMVT(pmtiles.MVTTile{
		Layers: []pmtiles.MVTLayer{
			{
				Name:   "building",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{
					{
						// Duplicate unclipped buffer copy of Building 500 from West tile (shifted by -4096 in X).
						ID:   500,
						Type: pmtiles.MVTGeomPolygon,
						Tags: map[string]pmtiles.MVTValue{"render_height": pmtiles.MVTDoubleVal(22)},
						Polygons: []pmtiles.MVTPolygonFeature{{
							Outer: []pmtiles.MVTPoint{{X: 3200 - 4096, Y: 1700}, {X: 3900 - 4096, Y: 1700}, {X: 3900 - 4096, Y: 2400}, {X: 3200 - 4096, Y: 2400}, {X: 3200 - 4096, Y: 1700}},
						}},
					},
					{
						ID:   700,
						Type: pmtiles.MVTGeomPolygon,
						Tags: map[string]pmtiles.MVTValue{
							"render_height": pmtiles.MVTDoubleVal(26),
							"roof_shape":    pmtiles.MVTStringVal("mansard"),
							"roof_height":   pmtiles.MVTDoubleVal(5),
							"colour":        pmtiles.MVTStringVal("#cc6644"),
						},
						Polygons: []pmtiles.MVTPolygonFeature{{
							Outer: []pmtiles.MVTPoint{{X: 300, Y: 1800}, {X: 900, Y: 1800}, {X: 900, Y: 2300}, {X: 300, Y: 2300}, {X: 300, Y: 1800}},
						}},
					},
				},
			},
			{
				Name:   "transportation",
				Extent: 4096,
				Features: []pmtiles.MVTFeature{
					{
						ID:   600,
						Type: pmtiles.MVTGeomLineString,
						Tags: map[string]pmtiles.MVTValue{
							"class":  pmtiles.MVTStringVal("primary"),
							"ramp":   pmtiles.MVTBoolVal(true),
							"oneway": pmtiles.MVTIntVal(-1),
						},
						// Starts at -64 in buffer, crosses seam at x=0 (y=2550) to x=1100.
						Lines: [][]pmtiles.MVTPoint{{{X: -64, Y: 2550}, {X: 1100, Y: 2550}}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var archiveBuf bytes.Buffer
	err = pmtiles.Write(&archiveBuf, map[tile.ID][]byte{
		westID: westMVT,
		eastID: eastMVT,
	}, pmtiles.WriteOptions{
		Name:            "Protomaps + OpenMapTiles Test",
		Attribution:     "© OpenStreetMap contributors",
		TileType:        pmtiles.TypeMVT,
		TileCompression: pmtiles.CompressionGzip,
	})
	if err != nil {
		t.Fatalf("pmtiles.Write pmtiles.TypeMVT archive: %v", err)
	}

	raw, err := pmtiles.NewRaw(bytes.NewReader(archiveBuf.Bytes()), pmtiles.Options{})
	if err != nil {
		t.Fatalf("pmtiles.NewRaw: %v", err)
	}
	defer raw.Close()

	ds, err := Extract(context.Background(), raw, bounds, Options{})
	if err != nil {
		t.Fatalf("ExtractCity: %v", err)
	}
	// Expect 3 buildings (500 outline, 501 part, 700 mansard — buffered duplicate 500 deduplicated!)
	if len(ds.Buildings) != 3 {
		t.Fatalf("buildings = %d, want 3 (deduplicated across seam): %+v", len(ds.Buildings), ds.Buildings)
	}
	// Expect 3 roads (west primary, west sidewalk, east primary_link — rail excluded!)
	if len(ds.Roads) != 3 {
		t.Fatalf("roads = %d, want 3 (rail excluded): %+v", len(ds.Roads), ds.Roads)
	}

	// Verify the east oneway=-1 ramp reversed direction and shares the exact welded seam NodeID with west road 600!
	var westEndNode, eastEndNode int64
	for _, r := range ds.Roads {
		if r.Highway == "primary" {
			westEndNode = r.NodeIDs[len(r.NodeIDs)-1]
		}
		if r.Highway == "primary_link" {
			if !r.OneWay {
				t.Fatalf("expected OneWay=true on reversed ramp: %+v", r)
			}
			// Reversed: ends at seam (x=0).
			eastEndNode = r.NodeIDs[len(r.NodeIDs)-1]
		}
	}
	if westEndNode == 0 || westEndNode != eastEndNode {
		t.Fatalf("seam road endpoints did not weld to same NodeID: west=%d east=%d", westEndNode, eastEndNode)
	}

	scene, err := city.Build(ds, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatalf("city.Build on MVT dataset: %v (issues=%v)", err, scene.Issues)
	}
	if len(scene.Sidewalks) == 0 {
		t.Fatal("expected Protomaps sidewalk path in scene.Sidewalks")
	}
	var sawHipped, sawMansard bool
	for _, b := range scene.Buildings {
		if b.Height.RoofShape == city.RoofHipped {
			sawHipped = true
		}
		if b.Height.RoofShape == city.RoofMansard {
			sawMansard = true
		}
	}
	if !sawHipped || !sawMansard {
		t.Fatalf("missing S3DB roofs from MVT extraction: hipped=%v mansard=%v", sawHipped, sawMansard)
	}

	// Verify a standalone courtyard building preserves Volume.Holes cleanly.
	courtyardOnly := ds
	courtyardOnly.Buildings = ds.Buildings[:1] // Building 500 without part 501 superseding it
	cScene, err := city.Build(courtyardOnly, city.DefaultHeightPolicy())
	if err != nil || len(cScene.Buildings) != 1 || len(cScene.Buildings[0].Holes) != 1 {
		t.Fatalf("expected 1 courtyard hole on MVT building 500, got buildings=%d err=%v", len(cScene.Buildings), err)
	}

	// Verify PMTiles v3 §5 vector_layers metadata was automatically derived by pmtiles.Write.
	metaRaw, err := raw.Metadata()
	if err != nil {
		t.Fatalf("raw.Metadata: %v", err)
	}
	var metaDoc struct {
		Format       string                `json:"format"`
		VectorLayers []pmtiles.VectorLayer `json:"vector_layers"`
	}
	if err := json.Unmarshal(metaRaw, &metaDoc); err != nil {
		t.Fatalf("unmarshal MVT metadata: %v", err)
	}
	if metaDoc.Format != "pbf" || len(metaDoc.VectorLayers) == 0 {
		t.Fatalf("missing vector_layers in MVT archive metadata: %s", string(metaRaw))
	}
	byID := map[string]pmtiles.VectorLayer{}
	for _, vl := range metaDoc.VectorLayers {
		byID[vl.ID] = vl
		if vl.Fields == nil {
			t.Fatalf("vector_layers entry %q has nil fields map", vl.ID)
		}
	}
	if bVL, ok := byID["buildings"]; !ok || bVL.Fields["height"] != "Number" || bVL.Fields["pmap:kind"] != "String" || bVL.MinZoom == nil || *bVL.MinZoom != zoom {
		t.Fatalf("unexpected derived buildings vector_layer: %+v", bVL)
	}
	if _, ok := byID["roads"]; !ok {
		t.Fatalf("missing roads in derived vector_layers: %+v", metaDoc.VectorLayers)
	}
}
