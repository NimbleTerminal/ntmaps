package pmtiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile"
)

func TestMVTEncodeDecodeRoundTripAndCursorSpec(t *testing.T) {
	// Courtyard polygon: exterior CW (0,0)->(400,0)->(400,400)->(0,400)->(0,0),
	// interior hole CCW (100,100)->(100,300)->(300,300)->(300,100)->(100,100).
	// Exercises MVT 2.1 §4.3.3.3: ClosePath does NOT move the cursor from (0,400)
	// back to (0,0) before the hole's MoveTo(100,100).
	orig := MVTTile{
		Layers: []MVTLayer{
			{
				Version: 2,
				Name:    "buildings",
				Extent:  4096,
				Features: []MVTFeature{
					{
						ID:   101,
						Type: MVTGeomPolygon,
						Tags: map[string]MVTValue{
							"pmap:kind":   MVTStringVal("building"),
							"height":      MVTDoubleVal(32.5),
							"roof_shape":  MVTStringVal("mansard"),
							"roof_height": MVTFloatVal(4.5),
							"levels":      MVTUintVal(9),
							"underground": MVTBoolVal(false),
							" elevation ": MVTSIntVal(-12),
							"osm_id":      MVTIntVal(987654),
						},
						Polygons: []MVTPolygonFeature{
							{
								Outer: []MVTPoint{{0, 0}, {400, 0}, {400, 400}, {0, 400}, {0, 0}},
								Holes: [][]MVTPoint{{{100, 100}, {100, 300}, {300, 300}, {300, 100}, {100, 100}}},
							},
						},
					},
				},
			},
			{
				Version: 2,
				Name:    "roads",
				Extent:  4096,
				Features: []MVTFeature{
					{
						ID:   202,
						Type: MVTGeomLineString,
						Tags: map[string]MVTValue{
							"pmap:kind":        MVTStringVal("major_road"),
							"pmap:kind_detail": MVTStringVal("primary"),
							"oneway":           MVTSIntVal(-1),
							"width":            MVTDoubleVal(11.0),
						},
						Lines: [][]MVTPoint{
							{{-64, 500}, {2048, 500}, {4160, 500}},
							{{2048, 0}, {2048, 4096}},
						},
					},
					{
						ID:     303,
						Type:   MVTGeomPoint,
						Tags:   map[string]MVTValue{"name": MVTStringVal("Plaza Pin")},
						Points: []MVTPoint{{1024, 1024}, {2048, 2048}},
					},
				},
			},
		},
	}

	wireA, err := EncodeMVT(orig)
	if err != nil {
		t.Fatalf("EncodeMVT: %v", err)
	}
	wireB, err := EncodeMVT(orig)
	if err != nil || !bytes.Equal(wireA, wireB) {
		t.Fatal("EncodeMVT is not deterministic")
	}

	got, err := DecodeMVT(wireA)
	if err != nil {
		t.Fatalf("DecodeMVT: %v", err)
	}
	if len(got.Layers) != 2 {
		t.Fatalf("got %d layers, want 2", len(got.Layers))
	}

	bLayer, ok := got.Layer("buildings")
	if !ok || len(bLayer.Features) != 1 {
		t.Fatalf("missing buildings layer: %+v", bLayer)
	}
	bf := bLayer.Features[0]
	if bf.ID != 101 || len(bf.Polygons) != 1 || len(bf.Polygons[0].Holes) != 1 {
		t.Fatalf("unexpected decoded polygon feature: %+v", bf)
	}
	if gotHoleStart := bf.Polygons[0].Holes[0][0]; gotHoleStart != (MVTPoint{X: 100, Y: 100}) {
		t.Fatalf("hole MoveTo drifted after ClosePath: got %+v, want (100,100)", gotHoleStart)
	}
	if h, ok := bf.Tags["height"].Float64(); !ok || math.Abs(h-32.5) > 1e-6 {
		t.Fatalf("height tag = %v (%v)", h, ok)
	}
	if sv, ok := bf.Tags[" elevation "].Int64(); !ok || sv != -12 {
		t.Fatalf("sint64 tag = %d (%v)", sv, ok)
	}
	if bv, ok := bf.Tags["underground"].Bool(); !ok || bv {
		t.Fatalf("bool tag = %v (%v)", bv, ok)
	}

	rLayer, ok := got.Layer("roads")
	if !ok || len(rLayer.Features) != 2 {
		t.Fatalf("unexpected roads layer: %+v", rLayer)
	}
	if len(rLayer.Features[0].Lines) != 2 || len(rLayer.Features[1].Points) != 2 {
		t.Fatalf("unexpected road/point geometries: %+v", rLayer.Features)
	}
}

func TestMVTLimitsAndMalformedInputs(t *testing.T) {
	valid, err := EncodeMVT(MVTTile{
		Layers: []MVTLayer{{
			Name:   "buildings",
			Extent: 4096,
			Features: []MVTFeature{{
				ID:     1,
				Type:   MVTGeomPoint,
				Points: []MVTPoint{{10, 20}, {30, 40}, {50, 60}},
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := DecodeMVTWithLimits(valid, MVTLimits{MaxBytes: 4}); !errors.Is(err, ErrMVTLimit) {
		t.Fatalf("expected ErrMVTLimit for MaxBytes, got %v", err)
	}
	if _, err := DecodeMVTWithLimits(valid, MVTLimits{MaxCoords: 2}); !errors.Is(err, ErrMVTLimit) {
		t.Fatalf("expected ErrMVTLimit for MaxCoords, got %v", err)
	}

	// Duplicate layer names must fail per MVT 2.1.
	dup := append(append([]byte(nil), valid...), valid...)
	if _, err := DecodeMVT(dup); !errors.Is(err, ErrInvalidMVT) {
		t.Fatalf("expected ErrInvalidMVT on duplicate layer name, got %v", err)
	}

	// Truncated varint / length-delimited payload must fail cleanly without panicking.
	for cut := 1; cut < len(valid); cut++ {
		_, _ = DecodeMVT(valid[:cut])
	}
}

func TestExtractCityMultiTileProtomapsAndOpenMapTiles(t *testing.T) {
	// Pick a 2-tile neighborhood at zoom 15 around Manhattan.
	const zoom = 15
	tx, ty := 9649, 12320
	westID := tile.ID{Z: zoom, X: tx, Y: ty}
	eastID := tile.ID{Z: zoom, X: tx + 1, Y: ty}

	// Compute bounds straddling the shared vertical seam between westID and eastID.
	seamLatN, _ := MVTProject(westID, 4096, MVTPoint{X: 4096, Y: 1400})
	seamLatS, _ := MVTProject(westID, 4096, MVTPoint{X: 4096, Y: 2800})
	_, westLon := MVTProject(westID, 4096, MVTPoint{X: 2800, Y: 2000})
	_, eastLon := MVTProject(eastID, 4096, MVTPoint{X: 1400, Y: 2000})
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
	westMVT, err := EncodeMVT(MVTTile{
		Layers: []MVTLayer{
			{
				Name:   "buildings",
				Extent: 4096,
				Features: []MVTFeature{
					{
						ID:   500,
						Type: MVTGeomPolygon,
						Tags: map[string]MVTValue{
							"pmap:kind": MVTStringVal("building"),
							"height":    MVTDoubleVal(22),
							"colour":    MVTStringVal("limestone"),
						},
						Polygons: []MVTPolygonFeature{{
							Outer: []MVTPoint{{3200, 1700}, {3900, 1700}, {3900, 2400}, {3200, 2400}, {3200, 1700}},
							Holes: [][]MVTPoint{{{3450, 1950}, {3450, 2150}, {3650, 2150}, {3650, 1950}, {3450, 1950}}},
						}},
					},
					{
						ID:   501,
						Type: MVTGeomPolygon,
						Tags: map[string]MVTValue{
							"pmap:kind":   MVTStringVal("building_part"),
							"min_height":  MVTDoubleVal(22),
							"height":      MVTDoubleVal(34),
							"roof_shape":  MVTStringVal("hipped"),
							"roof_height": MVTDoubleVal(5),
						},
						Polygons: []MVTPolygonFeature{{
							Outer: []MVTPoint{{3220, 1720}, {3420, 1720}, {3420, 1920}, {3220, 1920}, {3220, 1720}},
						}},
					},
				},
			},
			{
				Name:   "roads",
				Extent: 4096,
				Features: []MVTFeature{
					{
						ID:   600,
						Type: MVTGeomLineString,
						Tags: map[string]MVTValue{
							"pmap:kind":        MVTStringVal("major_road"),
							"pmap:kind_detail": MVTStringVal("primary"),
							"name":             MVTStringVal("Cross-Seam Avenue"),
							"width":            MVTDoubleVal(10),
						},
						Lines: [][]MVTPoint{{{3000, 2550}, {4160, 2550}}},
					},
					{
						ID:   601,
						Type: MVTGeomLineString,
						Tags: map[string]MVTValue{
							"pmap:kind":        MVTStringVal("path"),
							"pmap:kind_detail": MVTStringVal("sidewalk"),
						},
						Lines: [][]MVTPoint{{{3100, 2500}, {3950, 2500}}},
					},
					{
						ID:   602,
						Type: MVTGeomLineString,
						Tags: map[string]MVTValue{
							"pmap:kind": MVTStringVal("rail"),
						},
						Lines: [][]MVTPoint{{{3000, 2600}, {4000, 2600}}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// East tile (OpenMapTiles schema + buffered copy of Building 500 at negative X):
	eastMVT, err := EncodeMVT(MVTTile{
		Layers: []MVTLayer{
			{
				Name:   "building",
				Extent: 4096,
				Features: []MVTFeature{
					{
						// Duplicate unclipped buffer copy of Building 500 from West tile (shifted by -4096 in X).
						ID:   500,
						Type: MVTGeomPolygon,
						Tags: map[string]MVTValue{"render_height": MVTDoubleVal(22)},
						Polygons: []MVTPolygonFeature{{
							Outer: []MVTPoint{{3200 - 4096, 1700}, {3900 - 4096, 1700}, {3900 - 4096, 2400}, {3200 - 4096, 2400}, {3200 - 4096, 1700}},
						}},
					},
					{
						ID:   700,
						Type: MVTGeomPolygon,
						Tags: map[string]MVTValue{
							"render_height": MVTDoubleVal(26),
							"roof_shape":    MVTStringVal("mansard"),
							"roof_height":   MVTDoubleVal(5),
							"colour":        MVTStringVal("#cc6644"),
						},
						Polygons: []MVTPolygonFeature{{
							Outer: []MVTPoint{{300, 1800}, {900, 1800}, {900, 2300}, {300, 2300}, {300, 1800}},
						}},
					},
				},
			},
			{
				Name:   "transportation",
				Extent: 4096,
				Features: []MVTFeature{
					{
						ID:   600,
						Type: MVTGeomLineString,
						Tags: map[string]MVTValue{
							"class":  MVTStringVal("primary"),
							"ramp":   MVTBoolVal(true),
							"oneway": MVTIntVal(-1),
						},
						// Starts at -64 in buffer, crosses seam at x=0 (y=2550) to x=1100.
						Lines: [][]MVTPoint{{{-64, 2550}, {1100, 2550}}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var archiveBuf bytes.Buffer
	err = Write(&archiveBuf, map[tile.ID][]byte{
		westID: westMVT,
		eastID: eastMVT,
	}, WriteOptions{
		Name:            "Protomaps + OpenMapTiles Test",
		Attribution:     "© OpenStreetMap contributors",
		TileType:        TypeMVT,
		TileCompression: CompressionGzip,
	})
	if err != nil {
		t.Fatalf("Write TypeMVT archive: %v", err)
	}

	raw, err := NewRaw(bytes.NewReader(archiveBuf.Bytes()), Options{})
	if err != nil {
		t.Fatalf("NewRaw: %v", err)
	}
	defer raw.Close()

	ds, err := raw.ExtractCity(context.Background(), bounds, CityOptions{})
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

	// Verify PMTiles v3 §5 vector_layers metadata was automatically derived by Write.
	metaRaw, err := raw.Metadata()
	if err != nil {
		t.Fatalf("raw.Metadata: %v", err)
	}
	var metaDoc struct {
		Format       string        `json:"format"`
		VectorLayers []VectorLayer `json:"vector_layers"`
	}
	if err := json.Unmarshal(metaRaw, &metaDoc); err != nil {
		t.Fatalf("unmarshal MVT metadata: %v", err)
	}
	if metaDoc.Format != "pbf" || len(metaDoc.VectorLayers) == 0 {
		t.Fatalf("missing vector_layers in MVT archive metadata: %s", string(metaRaw))
	}
	byID := map[string]VectorLayer{}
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
