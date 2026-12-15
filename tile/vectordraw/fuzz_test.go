package vectordraw

import (
	"context"
	"testing"
	"testing/fstest"

	"nimbleterminal.dev/ntmaps/geodata"
	"nimbleterminal.dev/ntmaps/tile"
)

// FuzzStyle feeds arbitrary bytes to the style reader. A style that parses
// must also validate, and wrong input is an error, never a panic.
func FuzzStyle(f *testing.F) {
	f.Add([]byte(`{"background":"#0b1d2e","layers":[{"file":"land.geojson","fill":"#24402b"},{"file":"coast.geojson","stroke":"#9fb8c8","width":1}]}`))
	f.Add([]byte(`{"layers":[{"file":"p.geojson","filter":{"attribute":"POP_MAX","min":100000},"point":{"color":"#ffe9a8","radius":1,"scale":{"attribute":"POP_MAX","type":"sqrt","domain":[100000,20000000],"radius":[0.6,4],"brightness":[0.4,1]}}}]}`))
	f.Add([]byte(`{"layers":[{"file":"a","fill":"#fff","filter":{"attribute":"x","equals":true},"min_zoom":1,"max_zoom":3}]}`))
	f.Add([]byte(`{"layers":[{"file":"../a","fill":"#ggg"}]}`))
	f.Add([]byte(`{"sizes":"globe","layers":[{"file":"a","stroke":"#000","width":1.5,"off":true},{"file":"b","fill":"#fff"}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := ParseStyle(data)
		if err != nil {
			return
		}
		if err := s.Validate(); err != nil {
			t.Fatalf("a parsed style does not validate: %v", err)
		}
	})
}

var fuzzLimits = geodata.Limits{Bytes: 1 << 16, Points: 2000, Features: 200}

// FuzzDraw draws small tiles from arbitrary GeoJSON under a style that
// uses every kind of layer. Whatever the shapes, drawing must not panic
// and must give a tile of the right size.
func FuzzDraw(f *testing.F) {
	const style = `{"background":"#102030","layers":[
		{"file":"d","fill":"#3a6","stroke":"#fff","width":1.5},
		{"file":"d","stroke":"#f80c","width":5,"filter":{"attribute":"k","equals":"x"}},
		{"file":"d","point":{"color":"#ff0","radius":2,"scale":{"attribute":"n","type":"log","domain":[1,1000],"radius":[0.2,9],"brightness":[0.1,1]}}}]}`
	st, err := ParseStyle([]byte(style))
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte(`{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"k":"x","n":50},"geometry":{"type":"Polygon","coordinates":[[[-100,-50],[80,-50],[80,60],[-100,60],[-100,-50]],[[-30,-20],[10,-20],[10,15],[-30,15],[-30,-20]]]}}]}`), uint8(0), uint16(0), uint16(0))
	f.Add([]byte(`{"type":"Feature","properties":{"n":1e300},"geometry":{"type":"MultiPoint","coordinates":[[180,90],[-180,-90],[0,0]]}}`), uint8(3), uint16(7), uint16(0))
	f.Add([]byte(`{"type":"LineString","coordinates":[[179.99,85.06],[-179.99,-85.06],[0,0],[0,0]]}`), uint8(20), uint16(65535), uint16(1))
	f.Add([]byte(`{"type":"Polygon","coordinates":[[[0,0],[0,0],[0,0],[0,0]]]}`), uint8(1), uint16(1), uint16(1))
	f.Fuzz(func(t *testing.T, data []byte, z uint8, x, y uint16) {
		if len(data) > 1<<12 {
			return
		}
		s, err := Open(st, fstest.MapFS{"d": {Data: data}}, Options{TileSize: 16, Limits: fuzzLimits})
		if err != nil {
			return
		}
		zoom := int(z % 25)
		n := 1 << uint(zoom)
		id := tile.ID{Z: zoom, X: int(x) % n, Y: int(y) % n}
		img, err := s.Tile(context.Background(), id)
		if err != nil {
			t.Fatalf("tile %v: %v", id, err)
		}
		if b := img.Bounds(); b.Dx() != 16 || b.Dy() != 16 {
			t.Fatalf("tile %v is %v", id, b)
		}
		if _, err := s.Equirect(context.Background(), 16, 8); err != nil {
			t.Fatalf("equirect: %v", err)
		}
	})
}
