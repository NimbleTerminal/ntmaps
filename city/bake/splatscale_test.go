package bake

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"testing"
)

// spzArrays are an SPZ payload's arrays, decoded as far as the tests need.
type spzArrays struct {
	fraction  int
	positions [][3]float64 // in the payload's units
	sigmas    [][3]float64 // in the payload's units
	other     []byte       // alphas, colours, rotations and harmonics, as stored
}

func decodeSPZ(t *testing.T, payload []byte) spzArrays {
	t.Helper()
	raw := gunzipSPZ(t, payload)
	n := int(uint32(raw[8]) | uint32(raw[9])<<8 | uint32(raw[10])<<16 | uint32(raw[11])<<24)
	if len(raw) != 16+28*n {
		t.Fatalf("SPZ of %d splats is %d bytes", n, len(raw))
	}
	a := spzArrays{fraction: int(raw[13])}
	positions, rest := raw[16:16+9*n], raw[16+9*n:]
	alphasColors, rest := rest[:4*n], rest[4*n:]
	scales, rest := rest[:3*n], rest[3*n:]
	for i := range n {
		var p, s [3]float64
		for k := range 3 {
			b := positions[9*i+3*k:]
			fixed := int32(uint32(b[0])|uint32(b[1])<<8|uint32(b[2])<<16) << 8 >> 8
			p[k] = float64(fixed) / float64(int(1)<<a.fraction)
			s[k] = math.Exp(float64(scales[3*i+k])/16 - 10)
		}
		a.positions, a.sigmas = append(a.positions, p), append(a.sigmas, s)
	}
	a.other = append(append([]byte{}, alphasColors...), rest...)
	return a
}

// tileSplats decodes a splat tile's SPZ payload and returns it with the
// uniform scale its node's matrix carries, 1 when it carries none, and the
// matrix with that scale divided out: the tile's root matrix.
func tileSplats(t *testing.T, glb []byte) (spzArrays, float64, []float64, splatTile) {
	t.Helper()
	tile := readSplatTile(t, glb)
	_, view, matrix := tile.splatNode(t, int(binary.LittleEndian.Uint32(gunzipSPZ(t, spzPayload(tile))[8:])))
	// The root matrix turns and moves and does not scale, so the length of
	// its first column is the scale. It is a power of two, so dividing it
	// out is exact.
	scale := math.Round(math.Sqrt(matrix[0]*matrix[0] + matrix[1]*matrix[1] + matrix[2]*matrix[2]))
	root := slices.Clone(matrix)
	for i := range 12 {
		root[i] /= scale
	}
	v := tile.doc.BufferViews[view]
	return decodeSPZ(t, tile.bin[v.ByteOffset:v.ByteOffset+v.ByteLength]), scale, root, tile
}

// spzPayload is the SPZ payload of a splat tile.
func spzPayload(tile splatTile) []byte {
	v := tile.doc.BufferViews[*tile.doc.Meshes[0].Primitives[0].Extensions.Gaussian.Extensions.SPZ.BufferView]
	return tile.bin[v.ByteOffset : v.ByteOffset+v.ByteLength]
}

// A tile with a splat too wide for the SPZ scale byte stores its splats
// smaller, by a power of two, and scales their node's matrix up by it: the
// splats come back with their sizes and places, and everything else as it
// was.
func TestEncodeSplatTileScale(t *testing.T) {
	splats := []Splat{
		{Position: [3]float64{1_000_000, -70_000, -500_000}, Yaw: 0.4, Sigma: [3]float64{2000, 5, 300}, Opacity: 0.6,
			SH: [4][3]float64{{0.7, 0.6, 0.5}, {0.2, 0.2, 0.25}, {-0.2, -0.2, -0.15}, {-0.1, -0.1, -0.1}}},
		{Position: [3]float64{-120.25, 18, 340.5}, Yaw: -1, Sigma: [3]float64{3, 2, 3}, Opacity: 0.95,
			SH: [4][3]float64{{-0.3, 0.1, 0.9}, {0.5, -0.5, 0}, {}, {0.25, 0, 0}}},
	}
	glb, err := EncodeSplatTile(splats, testTileOrigin, "ntmaps test", "© test")
	if err != nil {
		t.Fatal(err)
	}
	got, scale, root, tile := tileSplats(t, glb)
	if scale != 8 {
		t.Fatalf("splat node scale %v, want 8: the least power of two that brings 2000 m to 256 m or under", scale)
	}
	step := scale / float64(int(1)<<got.fraction)
	if step > 2 {
		t.Errorf("positions are stored to %v m, want 2 m or finer at this extent", step)
	}
	for i, s := range splats {
		for k := range 3 {
			if d := math.Abs(got.positions[i][k]*scale - s.Position[k]); d > step/2 {
				t.Errorf("splat %d position[%d] = %v, want %v within %v", i, k, got.positions[i][k]*scale, s.Position[k], step/2)
			}
			// A scale byte is a sixteenth of a natural log: 6.4% a step.
			if r := got.sigmas[i][k] * scale / s.Sigma[k]; r < 1/1.065 || r > 1.065 {
				t.Errorf("splat %d sigma[%d] = %v, want %v within a scale byte's step", i, k, got.sigmas[i][k]*scale, s.Sigma[k])
			}
		}
	}
	// Opacity, colours, rotations and harmonics do not scale.
	plain, err := EncodeSPZ([]Splat{
		{Yaw: splats[0].Yaw, Sigma: [3]float64{1, 1, 1}, Opacity: splats[0].Opacity, SH: splats[0].SH},
		{Yaw: splats[1].Yaw, Sigma: [3]float64{1, 1, 1}, Opacity: splats[1].Opacity, SH: splats[1].SH},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := decodeSPZ(t, plain).other; !bytes.Equal(got.other, want) {
		t.Errorf("alphas, colours, rotations and harmonics changed with the scale:\n%v\n%v", got.other, want)
	}
	// The POSITION bounds are the stored positions', in the node's units.
	a := tile.doc.Accessors[tile.doc.Meshes[0].Primitives[0].Attributes["POSITION"]]
	for k := range 3 {
		lo, hi := math.Min(got.positions[0][k], got.positions[1][k]), math.Max(got.positions[0][k], got.positions[1][k])
		if a.Min[k] != lo || a.Max[k] != hi {
			t.Errorf("axis %d: POSITION spans %v to %v, the stored positions %v to %v", k, a.Min[k], a.Max[k], lo, hi)
		}
	}
	// The node's matrix is the tile's root matrix times the scale, exactly.
	m := enuToECEFGLTF(testTileOrigin)
	if !bytes.Equal(float64Bytes(root), float64Bytes(m[:])) {
		t.Errorf("node matrix over its scale %v, want the root matrix %v", root, m)
	}
	for i, v := range tile.doc.Nodes[0].Matrix {
		want := m[i]
		if i < 12 {
			want *= scale
		}
		if v != want {
			t.Errorf("matrix[%d] = %v, want %v: the root matrix with its first three columns times %v", i, v, want, scale)
		}
	}
}

func float64Bytes(v []float64) []byte {
	var b []byte
	for _, f := range v {
		u := math.Float64bits(f)
		for i := range 8 {
			b = append(b, byte(u>>(8*i)))
		}
	}
	return b
}

// The scale is 1, and the node's matrix is the root matrix alone, for every
// tile whose splats fit their scale bytes as they are, so that such a
// tile's payload is the bytes it always was; otherwise it is the least
// power of two that brings the widest sigma to splatScaleSigma or under.
func TestSplatNodeScaleRule(t *testing.T) {
	if splatScaleSigma != 256 || !(splatScaleSigma < spzMaxSigma) || math.Abs(spzMaxSigma-math.Exp(255.0/16-10)) > 1e-9 {
		t.Fatalf("splatScaleSigma %v, spzMaxSigma %v", splatScaleSigma, float64(spzMaxSigma))
	}
	for _, c := range []struct{ sigma, want float64 }{
		{0.5, 1}, {30, 1}, {256, 1}, {256.01, 1}, {379, 1}, {390, 1}, {392, 2}, {512, 2}, {513, 4}, {800, 4}, {2217, 16}, {6400, 32}, {1e6, 4096},
	} {
		splats := []Splat{{Sigma: [3]float64{1, 2, 1}, Opacity: 1}, {Sigma: [3]float64{3, 1, c.sigma}, Opacity: 1}}
		if got := splatNodeScale(splats); got != c.want {
			t.Errorf("widest sigma %v: scale %v, want %v", c.sigma, got, c.want)
		}
		glb, err := EncodeSplatTile(splats, testTileOrigin, "", "")
		if err != nil {
			t.Fatalf("widest sigma %v: %v", c.sigma, err)
		}
		_, scale, root, tile := tileSplats(t, glb)
		m := enuToECEFGLTF(testTileOrigin)
		if scale != c.want || !slices.Equal(root, m[:]) {
			t.Errorf("widest sigma %v: node scale %v over root matrix %v, want %v over %v", c.sigma, scale, root, c.want, m)
		}
		if want, err := EncodeSPZ(splats); c.want == 1 && (err != nil || !bytes.Equal(spzPayload(tile), want)) {
			t.Errorf("widest sigma %v: the payload of a tile with no scale is not EncodeSPZ's (%v)", c.sigma, err)
		}
	}
}

// An overview tile at level 4 reaches some 1,250 km from its centre, where
// its tangent plane is over 100 km above the ground, with splats 800 m
// wide and more: its positions still come back to well under a metre.
func TestEncodeSplatTileScaleLevel4Extent(t *testing.T) {
	splats := []Splat{
		{Position: [3]float64{-1_250_000, -150_000, 640_000}, Sigma: [3]float64{800, 4, 800}, Opacity: 0.3},
		{Position: [3]float64{1_249_999.7, -149_000.2, -639_000.9}, Sigma: [3]float64{2217, 9, 1100}, Opacity: 0.9},
		{Position: [3]float64{3200.4, 12.3, -6400.6}, Sigma: [3]float64{800, 2, 800}, Opacity: 0.5},
	}
	glb, err := EncodeSplatTile(splats, testTileOrigin, "", "")
	if err != nil {
		t.Fatal(err)
	}
	got, scale, _, _ := tileSplats(t, glb)
	if scale != 16 {
		t.Fatalf("scale %v, want 16", scale)
	}
	step := scale / float64(int(1)<<got.fraction)
	if step > 0.5 {
		t.Errorf("positions are stored to %v m (%d fractional bits at scale %v), want 0.5 m or finer", step, got.fraction, scale)
	}
	for i, s := range splats {
		for k := range 3 {
			if d := math.Abs(got.positions[i][k]*scale - s.Position[k]); d > step/2 {
				t.Errorf("splat %d position[%d] is %v m off, want within %v", i, k, d, step/2)
			}
		}
		if r := got.sigmas[i][1] * scale / s.Sigma[1]; r < 1/1.065 || r > 1.065 {
			t.Errorf("splat %d: sigma up %v, want %v", i, got.sigmas[i][1]*scale, s.Sigma[1])
		}
	}
}

// A sigma the scale byte cannot hold is an error, not a narrower splat.
func TestEncodeSPZRejectsWideSigma(t *testing.T) {
	ok := Splat{Sigma: [3]float64{379, 1, 1}, Opacity: 1}
	data, err := EncodeSPZ([]Splat{ok})
	if err != nil {
		t.Fatalf("sigma 379: %v", err)
	}
	if got := decodeSPZ(t, data).sigmas[0][0]; math.Abs(got-spzMaxSigma) > 1e-9 {
		t.Errorf("sigma 379 is stored as %v, want the widest, %v", got, float64(spzMaxSigma))
	}
	for _, sigma := range []float64{400, 2000, 1e9} {
		if _, err := EncodeSPZ([]Splat{ok, {Sigma: [3]float64{1, sigma, 1}, Opacity: 1}}); err == nil {
			t.Errorf("sigma %v is accepted", sigma)
		}
	}
}
