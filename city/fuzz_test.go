package city

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

// fuzzBounds is a small neighborhood near the equator, where the sample
// sources in the unit tests also live.
var fuzzBounds = Bounds{0, 0, .01, .01}

// maxFuzzSource keeps one input cheap: footprint checks and ear clipping
// are quadratic and cubic in ring size, and a shared fuzzing host runs
// each input on one CPU.
const maxFuzzSource = 32 << 10

// FuzzDecodeBuild decodes arbitrary bytes as OSM JSON and compiles what
// decodes into a scene. A decoder may refuse any input; what it accepts
// must respect the dataset bounds, and every mesh built from it must
// index its own vertices and hold finite geometry.
func FuzzDecodeBuild(f *testing.F) {
	f.Add([]byte(`{"elements":[
 {"type":"node","id":1,"lat":0.001,"lon":0.001},
 {"type":"node","id":2,"lat":0.001,"lon":0.002},
 {"type":"node","id":3,"lat":0.002,"lon":0.001},
 {"type":"way","id":10,"nodes":[1,2,3,1],"tags":{"building":"yes","height":"12 m"}},
 {"type":"way","id":11,"nodes":[1,99,3,1],"tags":{"building":"yes"}},
 {"type":"way","id":12,"nodes":[1,2,3,1],"tags":{"building":"yes","building:levels":"4","roof:levels":"1"}},
 {"type":"way","id":13,"nodes":[1,2],"tags":{"highway":"residential"}},
 {"type":"relation","id":20,"members":[{"type":"way","ref":12}],"tags":{"building":"yes","type":"multipolygon"}}
 ]}`))
	f.Add([]byte(`{"elements":[
 {"type":"way","id":30,"geometry":[{"lat":0.001,"lon":0.001},{"lat":0.001,"lon":0.003},{"lat":0.003,"lon":0.003},{"lat":0.003,"lon":0.001},{"lat":0.001,"lon":0.001}],"tags":{"building":"yes","min_height":"3","height":"40ft"}},
 {"type":"way","id":31,"geometry":[{"lat":0.0015,"lon":0.0015},{"lat":0.0015,"lon":0.002},{"lat":0.002,"lon":0.002},{"lat":0.0015,"lon":0.0015}],"tags":{"building:part":"yes","height":"20"}},
 {"type":"way","id":32,"geometry":[{"lat":-0.5,"lon":0.0},{"lat":0.5,"lon":0.02}],"tags":{"highway":"primary"}}
 ]}`))
	f.Add([]byte(`{"elements":[
 {"type":"way","id":40,"geometry":[{"lat":0.001,"lon":0.001},{"lat":0.001,"lon":0.002},{"lat":0.002,"lon":0.002},{"lat":0.002,"lon":0.001},{"lat":0.001,"lon":0.001}],"tags":{"building":"yes","height":"24","roof:height":"6","roof:shape":"pyramidal"}},
 {"type":"way","id":41,"geometry":[{"lat":0.003,"lon":0.001},{"lat":0.003,"lon":0.003},{"lat":0.004,"lon":0.003},{"lat":0.004,"lon":0.001},{"lat":0.003,"lon":0.001}],"tags":{"building":"house","building:levels":"2","roof:shape":"gabled","roof:orientation":"across"}},
 {"type":"way","id":42,"geometry":[{"lat":0.005,"lon":0.001},{"lat":0.005,"lon":0.002},{"lat":0.006,"lon":0.002},{"lat":0.006,"lon":0.001},{"lat":0.005,"lon":0.001}],"tags":{"building":"yes","height":"15","roof:levels":"1","roof:shape":"skillion","roof:direction":"NW"}},
 {"type":"way","id":43,"geometry":[{"lat":0.001,"lon":0.004},{"lat":0.001,"lon":0.007},{"lat":0.002,"lon":0.007},{"lat":0.002,"lon":0.004},{"lat":0.001,"lon":0.004}],"tags":{"building":"yes","height":"18","roof:height":"5","roof:shape":"hipped"}},
 {"type":"way","id":44,"geometry":[{"lat":0.003,"lon":0.004},{"lat":0.003,"lon":0.006},{"lat":0.0045,"lon":0.006},{"lat":0.0045,"lon":0.004},{"lat":0.003,"lon":0.004}],"tags":{"building":"apartments","height":"21","roof:height":"4","roof:shape":"mansard"}},
 {"type":"way","id":45,"geometry":[{"lat":0.005,"lon":0.004},{"lat":0.005,"lon":0.005},{"lat":0.006,"lon":0.005},{"lat":0.006,"lon":0.004},{"lat":0.005,"lon":0.004}],"tags":{"building:part":"yes","height":"30","roof:height":"8","roof:shape":"dome"}},
 {"type":"way","id":46,"geometry":[{"lat":0.007,"lon":0.004},{"lat":0.007,"lon":0.007},{"lat":0.008,"lon":0.007},{"lat":0.008,"lon":0.004},{"lat":0.007,"lon":0.004}],"tags":{"building":"barn","height":"14","roof:height":"5","roof:shape":"gambrel"}}
 ]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"remark":"runtime error: Query timed out","elements":[]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxFuzzSource {
			return
		}
		d, err := DecodeWithBounds(bytes.NewReader(data), fuzzBounds)
		if err != nil {
			return
		}
		for _, b := range d.Buildings {
			n := len(b.Footprint)
			if n < 4 || n > 512 || b.Footprint[0] != b.Footprint[n-1] {
				t.Fatalf("building %s kept an open or oversized footprint of %d points", b.ID, n)
			}
			for _, c := range b.Footprint {
				if !c.Valid() {
					t.Fatalf("building %s holds coordinate %v", b.ID, c)
				}
			}
		}
		for i, r := range d.Roads {
			if len(r.Points) < 2 || len(r.Points) > 512 {
				t.Fatalf("road %d has %d points", i, len(r.Points))
			}
			for _, c := range r.Points {
				if !c.Valid() {
					t.Fatalf("road %d holds coordinate %v", i, c)
				}
			}
		}
		s, err := Build(d, DefaultHeightPolicy())
		if err != nil {
			return // over a scene budget
		}
		checkScene(t, s)

		sTerrain, err := BuildWithOptions(d, DefaultHeightPolicy(), BuildOptions{
			TerrainGrid: 4,
			Elevation: func(c Coordinate) (float64, bool) {
				return 50.0 + c.Lat*2000.0 - c.Lon*1500.0, true
			},
		})
		if err == nil {
			checkScene(t, sTerrain)
		}
	})
}

func checkScene(t *testing.T, s Scene) {
	if s.HasTerrain() {
		if len(s.Terrain.Indices)%3 != 0 {
			t.Fatalf("terrain has %d indices", len(s.Terrain.Indices))
		}
		for _, k := range s.Terrain.Indices {
			if int(k) >= len(s.Terrain.Vertices) {
				t.Fatalf("terrain indexes vertex %d of %d", k, len(s.Terrain.Vertices))
			}
		}
		for _, vert := range s.Terrain.Vertices {
			if !finiteVec(vert.Position) || !finiteVec(vert.Normal) {
				t.Fatalf("terrain has nonfinite vertex %+v", vert)
			}
		}
	}
	for _, v := range s.Buildings {
		h := v.Height
		if !finite(h.Top) || !finite(h.Eaves) || !finite(h.Base) || (!s.HasTerrain() && h.Base < 0) || h.Base >= h.Top || h.Eaves < h.Base || h.Eaves > h.Top {
			t.Fatalf("building %s has height %+v", v.ID, h)
		}
		m := v.Mesh
		if len(m.Indices)%3 != 0 {
			t.Fatalf("building %s has %d indices", v.ID, len(m.Indices))
		}
		for _, k := range m.Indices {
			if int(k) >= len(m.Vertices) {
				t.Fatalf("building %s indexes vertex %d of %d", v.ID, k, len(m.Vertices))
			}
		}
		for _, vert := range m.Vertices {
			if !finiteVec(vert.Position) || !finiteVec(vert.Normal) {
				t.Fatalf("building %s has vertex %+v", v.ID, vert)
			}
		}
	}
	for i, r := range s.Roads {
		if len(r) != 2 || !finiteVec(r[0]) || !finiteVec(r[1]) {
			t.Fatalf("road segment %d is %v", i, r)
		}
	}
	for _, issue := range s.Issues {
		if issue.Reason == "" {
			t.Fatalf("issue for %q has no reason", issue.ID)
		}
	}
	if s.Min.X > s.Max.X || s.Min.Y > s.Max.Y || s.Min.Z > s.Max.Z || !finiteVec(s.Min) || !finiteVec(s.Max) {
		t.Fatalf("scene extent %+v to %+v", s.Min, s.Max)
	}
	if k := s.Scale(); !finite(k) || k <= 0 {
		t.Fatalf("scene scale %g", k)
	}
}

// FuzzGeoRoundTrip exercises WGS84 Geodetic/ECEF/ENU and Projection across
// arbitrary coordinates, heights, and local offsets without panicking or
// losing millimeter accuracy in normal terrestrial bounds.
func FuzzGeoRoundTrip(f *testing.F) {
	f.Add(41.0465, -73.5418, 12.5, 150.0, -240.0)
	f.Add(0.0, 0.0, 0.0, 0.0, 0.0)
	f.Add(90.0, 180.0, -500.0, 1000.0, 1000.0)
	f.Add(-85.0, -179.999, 10000.0, -5000.0, 5000.0)
	f.Add(math.NaN(), math.Inf(1), -1e9, 1e20, -1e20)
	f.Fuzz(func(t *testing.T, lat, lon, height, dx, dy float64) {
		g := Geodetic{Lat: lat, Lon: lon, Height: height}
		if g.Valid() && math.Abs(height) <= 100_000 {
			ecef := g.ECEF()
			if !finiteVec(ecef) {
				t.Fatalf("non-finite ECEF for %+v: %+v", g, ecef)
			}
			back, ok := ECEFToGeodetic(ecef)
			if !ok || !back.Valid() {
				t.Fatalf("ECEFToGeodetic(%+v) = %+v, %v", ecef, back, ok)
			}
			d := math.Sqrt((ecef.X-back.ECEF().X)*(ecef.X-back.ECEF().X) +
				(ecef.Y-back.ECEF().Y)*(ecef.Y-back.ECEF().Y) +
				(ecef.Z-back.ECEF().Z)*(ecef.Z-back.ECEF().Z))
			if d > 1e-3 {
				t.Fatalf("round-trip drift %g m for %+v -> %+v", d, g, back)
			}
		}
		orig := Coordinate{Lat: lat, Lon: lon}
		if orig.Valid() && finite(dx) && finite(dy) && math.Hypot(dx, dy) <= 50_000 {
			p := Projection{Origin: orig}
			c := p.Unproject(dx, dy)
			if !finite(c.Lat) || !finite(c.Lon) {
				t.Fatalf("non-finite Unproject(%g, %g) at %+v", dx, dy, orig)
			}
			rx, ry := p.Project(c)
			if math.Hypot(rx-dx, ry-dy) > 1e-3 {
				t.Fatalf("Projection round-trip (%g, %g) -> %+v -> (%g, %g)", dx, dy, c, rx, ry)
			}
		}
	})
}

// FuzzReadFootprints feeds arbitrary bytes to the footprints reader and
// builds a district from whatever it keeps. Wrong input is an error or a
// counted skip, never a panic, and every built mesh must be well formed.
func FuzzReadFootprints(f *testing.F) {
	f.Add([]byte(`{"type":"FeatureCollection","features":[{"type":"Feature","properties":{"h":"100","g":32.5,"id":7},"geometry":{"type":"Polygon","coordinates":[[[-73.9862,40.7570],[-73.9860,40.7570],[-73.9860,40.7572],[-73.9862,40.7572],[-73.9862,40.7570]],[[-73.98615,40.75705],[-73.98605,40.75705],[-73.98605,40.75715],[-73.98615,40.75705]]]}}]}`))
	f.Add([]byte(`{"features":[{"geometry":{"type":"MultiPolygon","coordinates":[[[[-73.985,40.758],[-73.9848,40.758],[-73.9848,40.7582]]],[[[0,0],[1,0],[1,1]]]]},"properties":{"h":1e308,"g":-1e308}}],"x":[{}]}`))
	f.Add([]byte(`{"features":[{"geometry":{"type":"Polygon","coordinates":[[[-73.986,40.757],[-73.985,40.758],[-73.985,40.757],[-73.986,40.758]]]}},{"geometry":null},{"geometry":{"type":"Point","coordinates":[1,2]}}]}`))
	f.Add([]byte(`{"features":[`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<12 {
			return
		}
		fps, rep, err := ReadFootprints(bytes.NewReader(data), FootprintOptions{
			Bounds:          Bounds{South: 40.7, West: -74.1, North: 40.8, East: -73.9},
			HeightAttribute: "h", HeightUnit: Feet, GroundAttribute: "g", IDAttribute: "id", MaxFootprints: 64,
		})
		if err != nil {
			return
		}
		if rep.Kept != len(fps) {
			t.Fatalf("report keeps %d, got %d", rep.Kept, len(fps))
		}
		d, err := BuildDistrict(fps, DistrictOptions{
			Origin: Geodetic{Lat: 40.757, Lon: -73.9862, Height: -20}, GeoidOffset: -32, MaxTriangles: 200, CellSize: 100,
		})
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if d.Report.Triangles > 200 {
			t.Fatalf("%d triangles over a budget of 200", d.Report.Triangles)
		}
		for _, c := range d.Cells {
			if len(c.Rise) != len(c.Mesh.Vertices) || len(c.Mesh.Indices)%3 != 0 {
				t.Fatalf("cell %s is malformed", c.Name)
			}
			for _, i := range c.Mesh.Indices {
				if int(i) >= len(c.Mesh.Vertices) {
					t.Fatalf("cell %s: index out of range", c.Name)
				}
			}
			for _, v := range c.Mesh.Vertices {
				if p := v.Position; math.IsNaN(p.X+p.Y+p.Z) || math.IsInf(p.X+p.Y+p.Z, 0) {
					t.Fatalf("cell %s: position %v", c.Name, p)
				}
			}
		}
	})
}

func encodeFuzzRoofSeed(rawFloat bool, shapeIdx, flags byte, base, eaves, top, dir float64, outer [][2]float64, holes [][][2]float64) []byte {
	var buf bytes.Buffer
	buf.WriteByte(shapeIdx)
	if rawFloat {
		flags |= 0x80
	}
	buf.WriteByte(flags)
	buf.WriteByte(byte(len(outer)))
	buf.WriteByte(byte(len(holes)))
	putF := func(v float64) {
		if rawFloat {
			var b [8]byte
			binary.LittleEndian.PutUint64(b[:], math.Float64bits(v))
			buf.Write(b[:])
		} else {
			var b [2]byte
			q := int16(max(-32000, min(32000, math.Round(v*20))))
			binary.LittleEndian.PutUint16(b[:], uint16(q))
			buf.Write(b[:])
		}
	}
	putF(base)
	putF(eaves)
	putF(top)
	putF(dir)
	for _, p := range outer {
		putF(p[0])
		putF(p[1])
	}
	for _, h := range holes {
		buf.WriteByte(byte(len(h)))
		for _, p := range h {
			putF(p[0])
			putF(p[1])
		}
	}
	return buf.Bytes()
}

// FuzzRoofMesh feeds arbitrary rings, courtyard holes, and Height parameters
// (both meter-scale and raw IEEE-754 float64 bit patterns) into RoofMesh.
// Rejected inputs must return empty meshes; accepted roofs must have finite
// geometry within [h.Eaves, h.Top], valid indices, upward roof normals, and
// vertical end-wall normals.
func FuzzRoofMesh(f *testing.F) {
	rect := [][2]float64{{-12, -7}, {12, -7}, {12, 7}, {-12, 7}}
	lRing := [][2]float64{{0, 0}, {18, 0}, {18, 8}, {8, 8}, {8, 14}, {0, 14}}
	hole := [][2]float64{{-4, -3}, {4, -3}, {4, 3}, {-4, 3}}
	for idx := byte(0); idx < 9; idx++ {
		f.Add(encodeFuzzRoofSeed(false, idx, 0, 0, 10, 15, 0, rect, nil))
		f.Add(encodeFuzzRoofSeed(false, idx, 0x03, 0, 8, 14, 135, lRing, nil))
	}
	f.Add(encodeFuzzRoofSeed(false, 0, 0x01, 0, 10, 16, 45, rect, [][][2]float64{hole}))
	f.Add(encodeFuzzRoofSeed(true, 2, 0x01, 0, 3.1, 14.7, math.NaN(), rect, nil))
	f.Add(encodeFuzzRoofSeed(true, 1, 0, 0, -1e308, 1e308, 0, [][2]float64{{0, 0}, {1e200, 0}, {1e200, 1e200}}, nil))
	f.Add([]byte{})

	shapes := []RoofShape{
		RoofSkillion, RoofPyramidal, RoofGabled, RoofHipped,
		RoofMansard, RoofDome, RoofGambrel, RoofFlat, "", "round",
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 4 || len(data) > 4096 {
			return
		}
		shape := shapes[int(data[0])%len(shapes)]
		flags := data[1]
		rawFloat := flags&0x80 != 0
		nOuter := int(data[2]) % 65
		nHoles := int(data[3]) % 5
		pos := 4

		readF := func() (float64, bool) {
			if rawFloat {
				if pos+8 > len(data) {
					return 0, false
				}
				v := math.Float64frombits(binary.LittleEndian.Uint64(data[pos : pos+8]))
				pos += 8
				return v, true
			}
			if pos+2 > len(data) {
				return 0, false
			}
			q := int16(binary.LittleEndian.Uint16(data[pos : pos+2]))
			pos += 2
			return float64(q) * 0.05, true
		}

		base, ok1 := readF()
		eaves, ok2 := readF()
		top, ok3 := readF()
		dir, ok4 := readF()
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return
		}

		outer := make([]Vec3, 0, nOuter)
		for range nOuter {
			x, okX := readF()
			y, okY := readF()
			if !okX || !okY {
				break
			}
			z := 0.0
			if flags&0x04 != 0 {
				z = math.NaN() // Z of inputs must be ignored even if non-finite.
			}
			outer = append(outer, Vec3{X: x, Y: y, Z: z})
		}

		var holes [][]Vec3
		for range nHoles {
			if pos >= len(data) {
				break
			}
			nh := int(data[pos]) % 17
			pos++
			hr := make([]Vec3, 0, nh)
			for range nh {
				x, okX := readF()
				y, okY := readF()
				if !okX || !okY {
					break
				}
				hr = append(hr, Vec3{X: x, Y: y})
			}
			holes = append(holes, hr)
		}

		h := Height{
			Base:             base,
			Eaves:            eaves,
			Top:              top,
			RoofShape:        shape,
			RoofDirection:    dir,
			HasRoofDirection: flags&0x01 != 0,
			RoofAcross:       flags&0x02 != 0,
		}

		_ = ParseRoofShape(string(shape))
		if deg, ok := ParseRoofDirection(string(data[pos:])); ok {
			if !finite(deg) || deg < 0 || deg >= 360 {
				t.Fatalf("ParseRoofDirection(%q) = (%g, true)", string(data[pos:]), deg)
			}
		}
		roof, ends, ok := RoofMesh(outer, holes, h)
		if !ok {
			if len(roof.Vertices) != 0 || len(roof.Indices) != 0 || len(ends.Vertices) != 0 || len(ends.Indices) != 0 {
				t.Fatalf("!ok returned non-empty meshes: roof=(%d,%d) ends=(%d,%d)",
					len(roof.Vertices), len(roof.Indices), len(ends.Vertices), len(ends.Indices))
			}
			return
		}

		if h.RoofShape == "" || h.RoofShape == RoofFlat {
			t.Fatalf("ok for flat/empty shape %q", h.RoofShape)
		}
		if !finite(h.Eaves) || !finite(h.Top) || !finite(h.Top-h.Eaves) || h.Top-h.Eaves <= 1e-4 {
			t.Fatalf("ok for invalid height %+v", h)
		}
		if len(roof.Indices) == 0 || len(roof.Indices)%3 != 0 || len(ends.Indices)%3 != 0 {
			t.Fatalf("bad index counts: roof=%d ends=%d", len(roof.Indices), len(ends.Indices))
		}

		checkM := func(name string, m Mesh, wantRoof bool) {
			for _, idx := range m.Indices {
				if int(idx) >= len(m.Vertices) {
					t.Fatalf("%s index %d >= %d", name, idx, len(m.Vertices))
				}
			}
			for i, v := range m.Vertices {
				if !finiteVec(v.Position) || !finiteVec(v.Normal) {
					t.Fatalf("%s vertex %d non-finite: %+v", name, i, v)
				}
				if v.Position.Z < h.Eaves || v.Position.Z > h.Top {
					t.Fatalf("%s vertex %d Z=%g outside [%g, %g]", name, i, v.Position.Z, h.Eaves, h.Top)
				}
				nl := math.Sqrt(v.Normal.X*v.Normal.X + v.Normal.Y*v.Normal.Y + v.Normal.Z*v.Normal.Z)
				if !finite(nl) || math.Abs(nl-1) > 1e-4 {
					t.Fatalf("%s vertex %d bad normal %+v (len=%g)", name, i, v.Normal, nl)
				}
				if wantRoof && v.Normal.Z <= 0 {
					t.Fatalf("roof vertex %d non-upward normal %+v", i, v.Normal)
				}
				if !wantRoof && math.Abs(v.Normal.Z) > 1e-9 {
					t.Fatalf("ends vertex %d non-vertical normal %+v", i, v.Normal)
				}
			}
		}
		checkM("roof", roof, true)
		checkM("ends", ends, false)
	})
}
