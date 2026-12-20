package city

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image/color"
	"math"
	"os"
	"runtime"
	"slices"
	"testing"
)

func TestParseRoofShape(t *testing.T) {
	cases := []struct {
		in   string
		want RoofShape
	}{
		{"pyramidal", RoofPyramidal},
		{"  PYRAMIDAL\t", RoofPyramidal},
		{"gabled", RoofGabled},
		{"Gabled", RoofGabled},
		{"skillion", RoofSkillion},
		{"hipped", RoofHipped},
		{"half-hipped", RoofHipped},
		{"Half-Hipped", RoofHipped},
		{"mansard", RoofMansard},
		{"dome", RoofDome},
		{"onion", RoofDome},
		{"ONION", RoofDome},
		{"gambrel", RoofGambrel},
		{"flat", RoofFlat},
		{"", RoofFlat},
		{"   ", RoofFlat},
		// S3DB "round" is a barrel vault (cylindrical arch along one ridge axis),
		// not a radial dome cupola; ParseRoofShape keeps it mapped to RoofFlat.
		{"round", RoofFlat},
		{"ROUND", RoofFlat},
		{"saltbox", RoofFlat},
		{"quadruple_saltbox", RoofFlat},
		{"many", RoofFlat},
	}
	for _, tc := range cases {
		if got := ParseRoofShape(tc.in); got != tc.want {
			t.Fatalf("ParseRoofShape(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseRoofDirection(t *testing.T) {
	good := []struct {
		in   string
		want float64
	}{
		{"N", 0}, {"n", 0}, {"north", 0}, {"North", 0},
		{"NNE", 22.5}, {"nne", 22.5},
		{"NE", 45}, {"ne", 45}, {"northeast", 45}, {"NorthEast", 45},
		{"ENE", 67.5}, {"ene", 67.5},
		{"E", 90}, {" e ", 90}, {"east", 90}, {"EAST", 90},
		{"ESE", 112.5}, {"ese", 112.5},
		{"SE", 135}, {"se", 135}, {"southeast", 135},
		{"SSE", 157.5}, {"sse", 157.5},
		{"S", 180}, {"s", 180}, {"south", 180},
		{"SSW", 202.5}, {"ssw", 202.5},
		{"SW", 225}, {"sw", 225}, {"southwest", 225},
		{"WSW", 247.5}, {"wsw", 247.5},
		{"W", 270}, {"w", 270}, {"west", 270},
		{"WNW", 292.5}, {"wnw", 292.5},
		{"NW", 315}, {"nw", 315}, {"northwest", 315},
		{"NNW", 337.5}, {"nnw", 337.5},
		{"0", 0},
		{"-0", 0},
		{"360", 0},
		{"-360", 0},
		{"90", 90},
		{"-90", 270},
		{"450", 90},
		{"90°", 90},
		{" 90 ° ", 90},
		{"-90°", 270},
		{"247.5°", 247.5},
		{"-1e-20", 0},
	}
	for _, tc := range good {
		got, ok := ParseRoofDirection(tc.in)
		if !ok || !finite(got) || got < 0 || got >= 360 || math.Abs(got-tc.want) > 1e-9 {
			t.Fatalf("ParseRoofDirection(%q) = (%g, %v), want (%g, true)", tc.in, got, ok, tc.want)
		}
	}

	bad := []string{
		"", "   ", "°", " ° ", "up", "along", "across",
		"NaN", "-NaN", "+NaN", "Inf", "+Inf", "-Inf", "infinity",
		"90deg", "north-east", "1e500",
	}
	for _, in := range bad {
		got, ok := ParseRoofDirection(in)
		if ok || !finite(got) || got != 0 {
			t.Fatalf("ParseRoofDirection(%q) = (%g, %v), want (0, false)", in, got, ok)
		}
	}
}

func checkRoofAndEnds(t *testing.T, label string, outer []Vec3, holes [][]Vec3, h Height, roof, ends Mesh, wantEnds bool) {
	t.Helper()
	if len(roof.Indices) == 0 || len(roof.Indices)%3 != 0 {
		t.Fatalf("%s: bad roof indices len=%d", label, len(roof.Indices))
	}
	if len(ends.Indices)%3 != 0 {
		t.Fatalf("%s: bad ends indices len=%d", label, len(ends.Indices))
	}
	if wantEnds && len(ends.Indices) == 0 {
		t.Fatalf("%s: expected non-empty vertical ends", label)
	}
	if !wantEnds && (len(ends.Indices) != 0 || len(ends.Vertices) != 0) {
		t.Fatalf("%s: expected empty ends, got verts=%d idx=%d", label, len(ends.Vertices), len(ends.Indices))
	}

	wantColor := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	checkMeshBasics := func(kind string, m Mesh) float64 {
		maxZ := math.Inf(-1)
		used := make([]bool, len(m.Vertices))
		for _, idx := range m.Indices {
			if int(idx) >= len(m.Vertices) {
				t.Fatalf("%s (%s): index %d out of range %d", label, kind, idx, len(m.Vertices))
			}
			used[idx] = true
		}
		for i, u := range used {
			if !u {
				t.Fatalf("%s (%s): unreferenced vertex %d", label, kind, i)
			}
		}
		for i, v := range m.Vertices {
			if !finiteVec(v.Position) || !finiteVec(v.Normal) {
				t.Fatalf("%s (%s): non-finite vertex %d: %+v", label, kind, i, v)
			}
			if v.Position.Z < h.Eaves || v.Position.Z > h.Top+1e-9 {
				t.Fatalf("%s (%s): vertex %d Z=%g outside [Eaves=%g, Top=%g]", label, kind, i, v.Position.Z, h.Eaves, h.Top)
			}
			maxZ = max(maxZ, v.Position.Z)
			nLen := math.Sqrt(v.Normal.X*v.Normal.X + v.Normal.Y*v.Normal.Y + v.Normal.Z*v.Normal.Z)
			if math.Abs(nLen-1) > 1e-6 {
				t.Fatalf("%s (%s): vertex %d non-unit normal %+v (len=%g)", label, kind, i, v.Normal, nLen)
			}
			if v.Color != wantColor {
				t.Fatalf("%s (%s): vertex %d color=%+v, want %+v", label, kind, i, v.Color, wantColor)
			}
		}
		for i := 0; i+2 < len(m.Indices); i += 3 {
			va, vb, vc := m.Vertices[m.Indices[i]], m.Vertices[m.Indices[i+1]], m.Vertices[m.Indices[i+2]]
			ux, uy, uz := vb.Position.X-va.Position.X, vb.Position.Y-va.Position.Y, vb.Position.Z-va.Position.Z
			wx, wy, wz := vc.Position.X-va.Position.X, vc.Position.Y-va.Position.Y, vc.Position.Z-va.Position.Z
			nx, ny, nz := uy*wz-uz*wy, uz*wx-ux*wz, ux*wy-uy*wx
			cLen := math.Sqrt(nx*nx + ny*ny + nz*nz)
			if cLen <= 1e-9 {
				t.Fatalf("%s (%s): degenerate triangle %d", label, kind, i/3)
			}
			for _, v := range []Vertex{va, vb, vc} {
				dot := (nx*v.Normal.X + ny*v.Normal.Y + nz*v.Normal.Z) / cLen
				if dot < 0.999 {
					t.Fatalf("%s (%s): triangle %d normal %+v mismatches geometric normal (%g,%g,%g) dot=%g",
						label, kind, i/3, v.Normal, nx/cLen, ny/cLen, nz/cLen, dot)
				}
			}
		}
		return maxZ
	}

	maxZ := checkMeshBasics("roof", roof)
	if math.Abs(maxZ-h.Top) > 1e-6 {
		t.Fatalf("%s: roof peak Z=%g, want Top=%g", label, maxZ, h.Top)
	}
	if len(ends.Indices) > 0 {
		endsMaxZ := checkMeshBasics("ends", ends)
		if endsMaxZ > h.Top+1e-6 {
			t.Fatalf("%s: ends max Z=%g exceeds Top=%g", label, endsMaxZ, h.Top)
		}
	}

	// Clean outer (CCW) and holes (CW) for projected area and outwardness checks.
	cleanOut, err := cleanRing(zeroZCopy(outer))
	if err != nil {
		t.Fatalf("%s: clean outer: %v", label, err)
	}
	var cleanHs [][]Vec3
	for _, hole := range holes {
		ch, err := cleanRing(zeroZCopy(hole))
		if err != nil {
			t.Fatalf("%s: clean hole: %v", label, err)
		}
		slices.Reverse(ch)
		cleanHs = append(cleanHs, ch)
	}

	// Roof normals must point upward/outward, and projected XY area must equal footprint area.
	projArea := 0.0
	for i := 0; i+2 < len(roof.Indices); i += 3 {
		va, vb, vc := roof.Vertices[roof.Indices[i]], roof.Vertices[roof.Indices[i+1]], roof.Vertices[roof.Indices[i+2]]
		for _, v := range []Vertex{va, vb, vc} {
			if v.Normal.Z <= 0 {
				t.Fatalf("%s: roof normal not upward/outward: %+v", label, v.Normal)
			}
		}
		projArea += 0.5 * cross(va.Position, vb.Position, vc.Position)
	}
	wantArea := math.Abs(ringArea(cleanOut))
	for _, ch := range cleanHs {
		wantArea -= math.Abs(ringArea(ch))
	}
	if math.Abs(projArea-wantArea) > 1e-3 {
		t.Fatalf("%s: roof projected XY area=%g, want %g", label, projArea, wantArea)
	}

	// Ends must be vertical (Normal.Z == 0) with normals pointing outward from the solid footprint.
	for i := 0; i+2 < len(ends.Indices); i += 3 {
		va, vb, vc := ends.Vertices[ends.Indices[i]], ends.Vertices[ends.Indices[i+1]], ends.Vertices[ends.Indices[i+2]]
		for _, v := range []Vertex{va, vb, vc} {
			if math.Abs(v.Normal.Z) > 1e-9 {
				t.Fatalf("%s: non-vertical end normal %+v", label, v.Normal)
			}
		}
		mid := Vec3{
			X: (va.Position.X + vb.Position.X + vc.Position.X) / 3,
			Y: (va.Position.Y + vb.Position.Y + vc.Position.Y) / 3,
		}
		const eps = 1e-3
		outPt := Vec3{X: mid.X + eps*va.Normal.X, Y: mid.Y + eps*va.Normal.Y}
		inPt := Vec3{X: mid.X - eps*va.Normal.X, Y: mid.Y - eps*va.Normal.Y}
		if containsWithHoles(cleanOut, cleanHs, outPt) && !onRingBoundary(cleanOut, outPt) {
			t.Fatalf("%s: end triangle %d normal %+v points into footprint from %+v", label, i/3, va.Normal, mid)
		}
		if !containsWithHoles(cleanOut, cleanHs, inPt) {
			t.Fatalf("%s: end triangle %d -normal from %+v leaves footprint", label, i/3, mid)
		}
	}
}

func zeroZCopy(in []Vec3) []Vec3 {
	out := make([]Vec3, len(in))
	for i, p := range in {
		out[i] = Vec3{X: p.X, Y: p.Y}
	}
	return out
}

func TestRoofMeshShapesOnRectangleAndL(t *testing.T) {
	rect := []Vec3{
		{X: -12, Y: -7, Z: 99},
		{X: 12, Y: -7, Z: -42},
		{X: 12, Y: 7, Z: 15},
		{X: -12, Y: 7, Z: 0},
	}
	lAsym := []Vec3{
		{X: 0, Y: 0, Z: 5},
		{X: 18, Y: 0, Z: 5},
		{X: 18, Y: 8, Z: 5},
		{X: 8, Y: 8, Z: 5},
		{X: 8, Y: 14, Z: 5},
		{X: 0, Y: 14, Z: 5},
	}
	lSym := []Vec3{
		{X: 0, Y: 0},
		{X: 10, Y: 0},
		{X: 10, Y: 4},
		{X: 4, Y: 4},
		{X: 4, Y: 10},
		{X: 0, Y: 10},
	}

	shapes := []struct {
		shape    RoofShape
		wantEnds bool
	}{
		{RoofSkillion, true},
		{RoofPyramidal, false},
		{RoofGabled, true},
		{RoofHipped, false},
		{RoofMansard, false},
		{RoofDome, false},
		{RoofGambrel, true},
	}

	footprints := []struct {
		name string
		ring []Vec3
	}{
		{"rect", rect},
		{"L-asym", lAsym},
		{"L-sym", lSym},
	}

	for _, fp := range footprints {
		for _, sh := range shapes {
			for _, cw := range []bool{false, true} {
				in := slices.Clone(fp.ring)
				if cw {
					slices.Reverse(in)
				}
				origCopy := slices.Clone(in)
				h := Height{
					Base:      2,
					Eaves:     11,
					Top:       16,
					RoofShape: sh.shape,
				}
				roof, ends, ok := RoofMesh(in, nil, h)
				label := fp.name + "/" + string(sh.shape)
				if cw {
					label += "/cw"
				}
				if !ok {
					t.Fatalf("%s: RoofMesh returned !ok", label)
				}
				if !slices.Equal(in, origCopy) {
					t.Fatalf("%s: RoofMesh mutated caller outer slice", label)
				}
				checkRoofAndEnds(t, label, in, nil, h, roof, ends, sh.wantEnds)
			}
		}
	}

	// Also verify orientation=across and explicit RoofDirection on rectangle.
	for _, sh := range shapes {
		for _, variant := range []struct {
			tag string
			h   Height
		}{
			{"across", Height{Base: 0, Eaves: 3.1, Top: 14.7, RoofShape: sh.shape, RoofAcross: true}},
			{"dir135", Height{Base: 0, Eaves: 8, Top: 13, RoofShape: sh.shape, RoofDirection: 135, HasRoofDirection: true}},
		} {
			roof, ends, ok := RoofMesh(rect, nil, variant.h)
			label := "rect/" + string(sh.shape) + "/" + variant.tag
			if !ok {
				t.Fatalf("%s: RoofMesh returned !ok", label)
			}
			checkRoofAndEnds(t, label, rect, nil, variant.h, roof, ends, sh.wantEnds)
		}
	}
}

func TestRoofMeshEdgeCasesAndRejections(t *testing.T) {
	rect := []Vec3{{X: 0, Y: 0}, {X: 20, Y: 0}, {X: 20, Y: 14}, {X: 0, Y: 14}}
	hole := []Vec3{{X: 6, Y: 4}, {X: 14, Y: 4}, {X: 14, Y: 10}, {X: 6, Y: 10}}

	// 1. Eaves == Base (roof-only volume, no walls) is valid, both at 0 and elevated.
	for _, base := range []float64{0, 12.5, -4.5} {
		h := Height{Base: base, Eaves: base, Top: base + 5, RoofShape: RoofGabled}
		roof, ends, ok := RoofMesh(rect, nil, h)
		if !ok {
			t.Fatalf("Eaves==Base (%g) failed", base)
		}
		checkRoofAndEnds(t, "eaves==base", rect, nil, h, roof, ends, true)
	}

	// 2. Skillion with courtyard hole (either hole winding) builds with courtyard end walls.
	for _, revHole := range []bool{false, true} {
		hIn := slices.Clone(hole)
		if revHole {
			slices.Reverse(hIn)
		}
		origHole := slices.Clone(hIn)
		h := Height{Base: 0, Eaves: 10, Top: 15, RoofShape: RoofSkillion, RoofDirection: 60, HasRoofDirection: true}
		roof, ends, ok := RoofMesh(rect, [][]Vec3{hIn}, h)
		if !ok {
			t.Fatalf("skillion courtyard (rev=%v) returned !ok", revHole)
		}
		if !slices.Equal(hIn, origHole) {
			t.Fatal("RoofMesh mutated caller hole slice")
		}
		checkRoofAndEnds(t, "skillion-courtyard", rect, [][]Vec3{hIn}, h, roof, ends, true)
	}

	assertNotOK := func(label string, outer []Vec3, holes [][]Vec3, h Height) {
		t.Helper()
		roof, ends, ok := RoofMesh(outer, holes, h)
		if ok || len(roof.Vertices) != 0 || len(roof.Indices) != 0 || len(ends.Vertices) != 0 || len(ends.Indices) != 0 {
			t.Fatalf("%s: expected (!ok, empty, empty), got ok=%v roof=(%d,%d) ends=(%d,%d)",
				label, ok, len(roof.Vertices), len(roof.Indices), len(ends.Vertices), len(ends.Indices))
		}
	}

	// 3. Top <= Eaves and Top - Eaves <= 1e-4 are !ok.
	assertNotOK("top==eaves", rect, nil, Height{Base: 0, Eaves: 10, Top: 10, RoofShape: RoofGabled})
	assertNotOK("top<eaves", rect, nil, Height{Base: 0, Eaves: 10, Top: 8, RoofShape: RoofPyramidal})
	assertNotOK("tiny-rise", rect, nil, Height{Base: 0, Eaves: 10, Top: 10 + 1e-5, RoofShape: RoofSkillion})

	// 4. Flat, empty, and unmodeled shapes are !ok.
	assertNotOK("flat", rect, nil, Height{Base: 0, Eaves: 10, Top: 14, RoofShape: RoofFlat})
	assertNotOK("empty-shape", rect, nil, Height{Base: 0, Eaves: 10, Top: 14, RoofShape: ""})
	assertNotOK("round-shape", rect, nil, Height{Base: 0, Eaves: 10, Top: 14, RoofShape: "round"})

	// 5. Holes on non-skillion shapes (pyramidal, gabled, hipped, mansard, dome, gambrel) are !ok.
	for _, sh := range []RoofShape{RoofPyramidal, RoofGabled, RoofHipped, RoofMansard, RoofDome, RoofGambrel} {
		assertNotOK("hole-"+string(sh), rect, [][]Vec3{hole}, Height{Base: 0, Eaves: 10, Top: 15, RoofShape: sh})
	}
	// Invalid hole outside outer on skillion is !ok.
	outsideHole := []Vec3{{X: 25, Y: 4}, {X: 30, Y: 4}, {X: 30, Y: 10}, {X: 25, Y: 10}}
	assertNotOK("hole-outside", rect, [][]Vec3{outsideHole}, Height{Base: 0, Eaves: 10, Top: 15, RoofShape: RoofSkillion})

	// 6. Non-star-kernel U-shape on pyramidal, mansard, dome is !ok.
	uShape := []Vec3{
		{X: -30, Y: -30}, {X: 0, Y: -30}, {X: 0, Y: -5},
		{X: -20, Y: -5}, {X: -20, Y: 5}, {X: 0, Y: 5},
		{X: 0, Y: 30}, {X: -30, Y: 30},
	}
	for _, sh := range []RoofShape{RoofPyramidal, RoofMansard, RoofDome} {
		assertNotOK("u-"+string(sh), uShape, nil, Height{Base: 0, Eaves: 12, Top: 18, RoofShape: sh})
	}

	// 7. Degenerate, self-intersecting, oversized, and non-finite inputs are !ok.
	validH := Height{Base: 0, Eaves: 10, Top: 15, RoofShape: RoofPyramidal}
	assertNotOK("nil-ring", nil, nil, validH)
	assertNotOK("two-pts", []Vec3{{X: 0, Y: 0}, {X: 10, Y: 0}}, nil, validH)
	assertNotOK("collinear", []Vec3{{X: 0, Y: 0}, {X: 5, Y: 0}, {X: 10, Y: 0}, {X: 15, Y: 0}}, nil, validH)
	assertNotOK("duplicates", []Vec3{{X: 1, Y: 1}, {X: 1, Y: 1}, {X: 1, Y: 1}}, nil, validH)
	assertNotOK("sliver", []Vec3{{X: 0, Y: 0}, {X: 1e-4, Y: 0}, {X: 0, Y: 1e-4}}, nil, validH)
	assertNotOK("bowtie", []Vec3{{X: 0, Y: 0}, {X: 10, Y: 10}, {X: 10, Y: 0}, {X: 0, Y: 10}}, nil, validH)
	assertNotOK("nan-coord", []Vec3{{X: math.NaN(), Y: 0}, {X: 10, Y: 0}, {X: 10, Y: 10}}, nil, validH)
	assertNotOK("inf-coord", []Vec3{{X: 0, Y: 0}, {X: math.Inf(1), Y: 0}, {X: 10, Y: 10}}, nil, validH)
	assertNotOK("overflow-coord", []Vec3{{X: 0, Y: 0}, {X: 1e200, Y: 0}, {X: 1e200, Y: 1e200}}, nil, validH)
	assertNotOK("nan-top", rect, nil, Height{Eaves: 10, Top: math.NaN(), RoofShape: RoofGabled})
	assertNotOK("inf-eaves", rect, nil, Height{Eaves: math.Inf(-1), Top: 15, RoofShape: RoofGabled})
	assertNotOK("nan-dir", rect, nil, Height{Eaves: 10, Top: 15, RoofShape: RoofGabled, HasRoofDirection: true, RoofDirection: math.NaN()})
	assertNotOK("overflow-rise", rect, nil, Height{Eaves: -1e308, Top: 1e308, RoofShape: RoofSkillion})

	oversized := make([]Vec3, maxRingPoints+1)
	for i := range oversized {
		a := 2 * math.Pi * float64(i) / float64(len(oversized))
		oversized[i] = Vec3{X: 20 * math.Cos(a), Y: 20 * math.Sin(a)}
	}
	assertNotOK("oversized", oversized, nil, validH)
}

// hashSceneMeshes digests every volume's ID, resolved Height, micrometer-rounded
// vertex positions and micro-unit normals, RGBA colors, and triangle indices so
// the digest is architecture-independent (FMA arm64 vs non-FMA amd64/wasm).
// meshHash is a hashSceneMeshes result recorded from the code before RoofMesh
// split roofs from walls. Go fuses multiply-adds on arm64 but not on amd64, so
// a coordinate can round to the other side of a 1e-6 step of the hash: amd64
// holds the amd64 hash where it differs from arm64's, and is empty otherwise.
type meshHash struct{ arm64, amd64 string }

// checkMeshHash reports a mesh hash that differs from the one recorded for
// runtime.GOARCH. A GOARCH with none recorded logs its hash instead, since
// other architectures may fuse differently again.
func checkMeshHash(t *testing.T, name, got string, want meshHash) {
	t.Helper()
	w := want.arm64
	switch runtime.GOARCH {
	case "arm64":
	case "amd64":
		if want.amd64 != "" {
			w = want.amd64
		}
	default:
		t.Logf("%s mesh hash on %s, which has none recorded: %s", name, runtime.GOARCH, got)
		return
	}
	if got != w {
		t.Errorf("%s mesh hash changed on %s:\n got: %s\nwant: %s", name, runtime.GOARCH, got, w)
	}
}

func hashSceneMeshes(s Scene) string {
	h := sha256.New()
	var buf [8]byte
	putU32 := func(v uint32) {
		binary.LittleEndian.PutUint32(buf[:4], v)
		h.Write(buf[:4])
	}
	putQ := func(v, scale float64) {
		binary.LittleEndian.PutUint64(buf[:8], uint64(int64(math.Round(v*scale))))
		h.Write(buf[:8])
	}
	putStr := func(str string) {
		putU32(uint32(len(str)))
		h.Write([]byte(str))
	}

	putU32(uint32(len(s.Buildings)))
	for _, b := range s.Buildings {
		putStr(b.ID)
		putQ(b.Height.Base, 1e6)
		putQ(b.Height.Eaves, 1e6)
		putQ(b.Height.Top, 1e6)
		putStr(string(b.Height.RoofShape))
		putU32(uint32(len(b.Mesh.Vertices)))
		for _, v := range b.Mesh.Vertices {
			putQ(v.Position.X, 1e6)
			putQ(v.Position.Y, 1e6)
			putQ(v.Position.Z, 1e6)
			putQ(v.Normal.X, 1e6)
			putQ(v.Normal.Y, 1e6)
			putQ(v.Normal.Z, 1e6)
			h.Write([]byte{v.Color.R, v.Color.G, v.Color.B, v.Color.A})
		}
		putU32(uint32(len(b.Mesh.Indices)))
		for _, idx := range b.Mesh.Indices {
			putU32(idx)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func roofFixtureDataset() Dataset {
	b, _ := Around(Coordinate{Lat: 41.0465, Lon: -73.5418}, 200)
	proj := Projection{Origin: b.Center()}
	rect := func(x0, y0, x1, y1 float64) []Coordinate {
		return []Coordinate{
			proj.Unproject(x0, y0),
			proj.Unproject(x1, y0),
			proj.Unproject(x1, y1),
			proj.Unproject(x0, y1),
			proj.Unproject(x0, y0),
		}
	}
	ngon := func(cx, cy, r float64, n int) []Coordinate {
		pts := make([]Coordinate, n+1)
		for i := 0; i < n; i++ {
			a := 2 * math.Pi * float64(i) / float64(n)
			pts[i] = proj.Unproject(cx+r*math.Cos(a), cy+r*math.Sin(a))
		}
		pts[n] = pts[0]
		return pts
	}
	lShape := []Coordinate{
		proj.Unproject(-90, -10), proj.Unproject(-72, -10), proj.Unproject(-72, -2),
		proj.Unproject(-82, -2), proj.Unproject(-82, 4), proj.Unproject(-90, 4),
		proj.Unproject(-90, -10),
	}
	uShape := []Coordinate{
		proj.Unproject(-30, -30), proj.Unproject(0, -30), proj.Unproject(0, -5),
		proj.Unproject(-20, -5), proj.Unproject(-20, 5), proj.Unproject(0, 5),
		proj.Unproject(0, 30), proj.Unproject(-30, 30), proj.Unproject(-30, -30),
	}
	return Dataset{
		Bounds: b,
		Buildings: []Building{
			{ID: "pyramid-tower", Footprint: rect(10, 10, 30, 30), Tags: map[string]string{"building": "yes", "height": "40", "roof:height": "12", "roof:shape": "pyramidal"}},
			{ID: "gable-along", Footprint: rect(40, 10, 70, 26), Tags: map[string]string{"building": "house", "height": "11", "roof:height": "4", "roof:shape": "gabled"}},
			{ID: "gable-across", Footprint: rect(40, 35, 70, 51), Tags: map[string]string{"building": "house", "height": "11", "roof:height": "4", "roof:shape": "gabled", "roof:orientation": "across"}},
			{ID: "skillion-shed", Footprint: rect(-60, 10, -40, 30), Tags: map[string]string{"building": "yes", "height": "15", "roof:height": "5", "roof:shape": "skillion", "roof:direction": "90"}},
			{ID: "skillion-courtyard", Footprint: rect(-95, 20, -65, 50), Holes: [][]Coordinate{rect(-87, 28, -73, 42)}, Tags: map[string]string{"building": "yes", "height": "18", "roof:height": "4", "roof:shape": "skillion", "roof:direction": "SSW"}},
			{ID: "hipped-hall", Footprint: rect(10, -60, 46, -42), Tags: map[string]string{"building": "yes", "height": "16", "roof:height": "5", "roof:shape": "hipped"}},
			{ID: "hipped-square", Footprint: rect(-60, -60, -44, -44), Tags: map[string]string{"building": "yes", "height": "16", "roof:height": "5", "roof:shape": "half-hipped"}},
			{ID: "mansard-townhouse", Footprint: rect(-30, 40, -6, 58), Tags: map[string]string{"building": "apartments", "height": "20", "roof:height": "4.5", "roof:shape": "mansard"}},
			{ID: "dome-cupola", Footprint: ngon(20, -25, 9, 8), Tags: map[string]string{"building:part": "yes", "min_height": "10", "height": "26", "roof:height": "9", "roof:shape": "dome"}},
			{ID: "onion-turret", Footprint: ngon(-50, 45, 6, 6), Tags: map[string]string{"building:part": "yes", "height": "22", "roof:height": "7", "roof:shape": "onion"}},
			{ID: "gambrel-barn", Footprint: rect(45, -35, 75, -17), Tags: map[string]string{"building": "barn", "height": "14", "roof:height": "5.5", "roof:shape": "gambrel"}},
			{ID: "gambrel-across", Footprint: rect(45, -62, 75, -44), Tags: map[string]string{"building": "house", "height": "14", "roof:height": "5", "roof:shape": "gambrel", "roof:orientation": "across"}},
			{ID: "gambrel-l-fallback", Footprint: lShape, Tags: map[string]string{"building": "house", "height": "13", "roof:height": "4", "roof:shape": "gambrel"}},
			{ID: "u-pyramid-fallback", Footprint: uShape, Tags: map[string]string{"building": "yes", "height": "18", "roof:height": "6", "roof:shape": "pyramidal"}},
		},
	}
}

func TestBuildingMeshesUnchanged(t *testing.T) {
	policy := DefaultHeightPolicy()
	fix := roofFixtureDataset()

	sFlat, err := Build(fix, policy)
	if err != nil {
		t.Fatal(err)
	}
	checkMeshHash(t, "synthetic-flat", hashSceneMeshes(sFlat),
		meshHash{arm64: "62e17a802c99de01e8bc53ae5f7de12d792edf7a8c80cfc278c0f901fb3b212e"})

	// Verify RoofMesh emits the exact roof prefix of every pitched volume in Build.
	for _, vol := range sFlat.Buildings {
		roof, _, ok := RoofMesh(vol.Footprint, vol.Holes, vol.Height)
		if vol.ID == "u-pyramid-fallback" {
			if ok {
				t.Fatalf("%s: expected RoofMesh !ok fallback", vol.ID)
			}
			continue
		}
		if !ok {
			t.Fatalf("%s: expected RoofMesh ok", vol.ID)
		}
		for i, rv := range roof.Vertices {
			bv := vol.Mesh.Vertices[i]
			if rv.Position != bv.Position || rv.Normal != bv.Normal {
				t.Fatalf("%s: roof vertex %d mismatch: RoofMesh=%+v Build=%+v", vol.ID, i, rv, bv)
			}
		}
		for i, ri := range roof.Indices {
			if ri != vol.Mesh.Indices[i] {
				t.Fatalf("%s: roof index %d mismatch: RoofMesh=%d Build=%d", vol.ID, i, ri, vol.Mesh.Indices[i])
			}
		}
	}

	sTerr, err := BuildWithOptions(fix, policy, BuildOptions{
		TerrainGrid: 16,
		Elevation: func(c Coordinate) (float64, bool) {
			return 80 + (c.Lat-41.0465)*1200 + (c.Lon+73.5418)*900, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	checkMeshHash(t, "synthetic-terrain", hashSceneMeshes(sTerr),
		meshHash{arm64: "5d5509898710ee839030167d03c77a89a41506e9b4aaeaba89881002a6ac312c"})

	bundled := []struct {
		file    string
		terrain bool
		want    meshHash
	}{
		{"neighborhood.json", false, meshHash{
			arm64: "4468cecfc05ff72250b67e59d1d85a070e5d666a9c3ca800845a6135e6868cba",
			amd64: "82fae4e9e901f297d08922829d9541ea7d6abc9631b1275b0d3bbdf10d94296c",
		}},
		{"heidelberg.json", false, meshHash{arm64: "12741fde99fd8c9605da4d7cbeeff74a6ab94270a8a6fd108452d71d3b2dc6d3"}},
		{"heidelberg.json", true, meshHash{arm64: "2060f19c538ba383f0158bb0567671ae91412f1242f35f114edf9a44711b16eb"}},
		{"stamford.json", false, meshHash{arm64: "c32dc0d24ead425ac083483a97c8ca3bd5b6b49bc9f5fb490a95b066f9df7089"}},
	}
	for _, tc := range bundled {
		raw, err := os.ReadFile("../examples/internal/cityview/" + tc.file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		d, err := Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		opts := BuildOptions{
			MaxBuildings: 20000,
			MaxRoads:     30000,
			MaxTriangles: 2000000,
			MaxHeight:    1500,
		}
		if tc.terrain {
			opts.TerrainGrid = 16
			opts.Elevation = func(c Coordinate) (float64, bool) {
				return 115 + (c.Lat-49.41)*2500 + (c.Lon-8.71)*1800, true
			}
		}
		s, err := BuildWithOptions(d, policy, opts)
		if err != nil {
			t.Fatal(err)
		}
		checkMeshHash(t, fmt.Sprintf("%s (terrain=%v)", tc.file, tc.terrain), hashSceneMeshes(s), tc.want)
	}
}
