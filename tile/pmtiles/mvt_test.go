package pmtiles

import (
	"bytes"
	"errors"
	"math"
	"testing"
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
