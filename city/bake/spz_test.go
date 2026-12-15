package bake

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"math"
	"testing"
)

// gunzipSPZ returns the raw bytes of an SPZ stream.
func gunzipSPZ(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return raw
}

func TestEncodeSPZLayout(t *testing.T) {
	splats := []Splat{
		{Position: [3]float64{1, 2, 3}, Yaw: 0.3, Sigma: [3]float64{1, 2, 3}, Opacity: 0.5},
		// Yaw 4: cos(2) < 0, so the quaternion is negated to keep w >= 0.
		{Position: [3]float64{0, 0, 0}, Yaw: 4, Sigma: [3]float64{1, 1, 1}, Opacity: 1},
		{
			Position: [3]float64{-12.34, 55.5, 99.25},
			Yaw:      2.4, // sin(1.2), cos(1.2) > 0 and w stays positive
			Sigma:    [3]float64{0.7, 12.5, 30},
			Opacity:  0.95,
			SH: [4][3]float64{
				{0.8, -0.4, 0.1},
				{0.5, -0.5, 0.25},
				{-0.3, 0.2, 0},
				{0.05, 0.6, -0.9},
			},
		},
	}
	data, err := EncodeSPZ(splats)
	if err != nil {
		t.Fatalf("EncodeSPZ: %v", err)
	}
	raw := gunzipSPZ(t, data)
	n := len(splats)
	if want := 16 + 9*n + n + 3*n + 3*n + 3*n + 9*n; len(raw) != want {
		t.Fatalf("raw length = %d, want %d", len(raw), want)
	}
	le := binary.LittleEndian
	if got := le.Uint32(raw[0:]); got != 0x5053474e {
		t.Errorf("magic = %#x", got)
	}
	if got := le.Uint32(raw[4:]); got != 2 {
		t.Errorf("version = %d, want 2", got)
	}
	if got := le.Uint32(raw[8:]); got != uint32(n) {
		t.Errorf("points = %d, want %d", got, n)
	}
	if raw[12] != 1 {
		t.Errorf("SH degree = %d, want 1", raw[12])
	}
	fraction := int(raw[13])
	if fraction != 12 {
		t.Errorf("fractional bits = %d, want 12 for coordinates under 100 m", fraction)
	}
	if raw[14] != 0 || raw[15] != 0 {
		t.Errorf("flags, reserved = %d, %d, want 0, 0", raw[14], raw[15])
	}

	at := 16
	positions := raw[at : at+9*n]
	at += 9 * n
	alphas := raw[at : at+n]
	at += n
	colors := raw[at : at+3*n]
	at += 3 * n
	scales := raw[at : at+3*n]
	at += 3 * n
	rotations := raw[at : at+3*n]
	at += 3 * n
	harmonics := raw[at : at+9*n]

	for i, s := range splats {
		// Positions: 24-bit signed fixed point.
		for k := range 3 {
			b := positions[9*i+3*k:]
			fixed := int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16
			if fixed&0x800000 != 0 {
				fixed |= -1 << 24
			}
			got := float64(fixed) / float64(uint64(1)<<fraction)
			if math.Abs(got-s.Position[k]) > 1/float64(uint64(1)<<fraction) {
				t.Errorf("splat %d position[%d] = %g, want %g", i, k, got, s.Position[k])
			}
		}
		if got := float64(alphas[i]) / 255; math.Abs(got-s.Opacity) > 1.0/255 {
			t.Errorf("splat %d opacity = %g, want %g", i, got, s.Opacity)
		}
		for k := range 3 {
			c0 := (float64(colors[3*i+k])/255 - 0.5) / 0.15
			if math.Abs(c0-s.SH[0][k]) > 1.0/255/0.15 {
				t.Errorf("splat %d c0[%d] = %g, want %g", i, k, c0, s.SH[0][k])
			}
			sigma := math.Exp(float64(scales[3*i+k])/16 - 10)
			if math.Abs(sigma-s.Sigma[k])/s.Sigma[k] > 0.04 {
				t.Errorf("splat %d sigma[%d] = %g, want %g", i, k, sigma, s.Sigma[k])
			}
		}
		qx, qy, qz := float64(rotations[3*i])/127.5-1, float64(rotations[3*i+1])/127.5-1, float64(rotations[3*i+2])/127.5-1
		qw := math.Sqrt(max(0, 1-qx*qx-qy*qy-qz*qz))
		wantY, wantW := math.Sin(s.Yaw/2), math.Cos(s.Yaw/2)
		if wantW < 0 {
			wantY, wantW = -wantY, -wantW
		}
		if math.Abs(qx) > 1.0/127.5 || math.Abs(qz) > 1.0/127.5 {
			t.Errorf("splat %d quaternion x, z = %g, %g, want 0", i, qx, qz)
		}
		// One quantisation step in y moves the angle by about two steps.
		if math.Abs(qy-wantY) > 1.0/127.5 || math.Abs(qw-wantW) > 0.05 {
			t.Errorf("splat %d quaternion y, w = %g, %g, want %g, %g", i, qy, qw, wantY, wantW)
		}
		for j := 1; j <= 3; j++ {
			for k := range 3 {
				got := (float64(harmonics[3*(i*3+j-1)+k]) - 128) / 128
				if math.Abs(got-s.SH[j][k]) > 1.0/128 {
					t.Errorf("splat %d c%d[%d] = %g, want %g", i, j, k, got, s.SH[j][k])
				}
			}
		}
	}
}

func TestEncodeSPZFractionBits(t *testing.T) {
	tests := []struct {
		name    string
		extent  float64
		want    int
		wantErr bool
	}{
		{"100 m", 100, 12, false},
		{"50 km", 50000, 7, false},
		{"9000 km", 9000000, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := EncodeSPZ([]Splat{
				{Position: [3]float64{tc.extent, -tc.extent / 2, 1}, Sigma: [3]float64{1, 1, 1}, Opacity: 1},
			})
			if tc.wantErr {
				if err == nil {
					t.Fatal("EncodeSPZ succeeded, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("EncodeSPZ: %v", err)
			}
			raw := gunzipSPZ(t, data)
			if int(raw[13]) != tc.want {
				t.Errorf("fractional bits = %d, want %d", raw[13], tc.want)
			}
		})
	}
}

// The fractional bits are the most that fit every coordinate of every
// splat, at the exact edges of 24-bit fixed point: 2^23 - 1 is the largest
// value and -2^23 the least.
func TestEncodeSPZFractionBitsEdges(t *testing.T) {
	const top = float64(1<<23-1) / 4096 // 2047.999755859375
	for _, tc := range []struct {
		name      string
		positions [][3]float64
		want      int
	}{
		{"largest at 12 bits", [][3]float64{{1, 2, 3}, {0, top, 0}}, 12},
		{"just over", [][3]float64{{1, 2, 3}, {0, 0, 2048}}, 11},
		{"least at 12 bits", [][3]float64{{-2048, 0, 0}, {1, 2, 3}}, 12},
		{"just under", [][3]float64{{1, 2, 3}, {0, -2048.0002, 0}}, 11},
		{"both ends", [][3]float64{{-2048, 0, 0}, {0, 0, 2048}, {0, 4096, 0}}, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var splats []Splat
			for _, p := range tc.positions {
				splats = append(splats, Splat{Position: p, Sigma: [3]float64{1, 1, 1}, Opacity: 1})
			}
			data, err := EncodeSPZ(splats)
			if err != nil {
				t.Fatalf("EncodeSPZ: %v", err)
			}
			if raw := gunzipSPZ(t, data); int(raw[13]) != tc.want {
				t.Errorf("fractional bits = %d, want %d", raw[13], tc.want)
			}
		})
	}
}

func TestEncodeSPZClamps(t *testing.T) {
	data, err := EncodeSPZ([]Splat{
		{Sigma: [3]float64{1, 1, 1}, Opacity: 2, SH: [4][3]float64{{}, {3, -3, 0}, {}, {}}},
		// A sigma under the narrowest a scale byte holds is stored as that;
		// one over the widest is an error (TestEncodeSPZRejectsWideSigma).
		{Sigma: [3]float64{1e-9, 379, 1}, Opacity: -1, SH: [4][3]float64{{50, -50, 0}, {}, {}, {}}},
	})
	if err != nil {
		t.Fatalf("EncodeSPZ: %v", err)
	}
	raw := gunzipSPZ(t, data)
	const n = 2
	alphas := raw[16+9*n:]
	colors := alphas[n:]
	scales := colors[3*n:]
	harmonics := scales[3*n+3*n:]
	if harmonics[0] != 255 || harmonics[1] != 0 {
		t.Errorf("splat 0 c1 bytes = %d, %d, want 255, 0", harmonics[0], harmonics[1])
	}
	if alphas[0] != 255 || alphas[1] != 0 {
		t.Errorf("alpha bytes = %d, %d, want 255, 0", alphas[0], alphas[1])
	}
	if colors[3] != 255 || colors[4] != 0 {
		t.Errorf("splat 1 colour bytes = %d, %d, want 255, 0", colors[3], colors[4])
	}
	if scales[3] != 0 || scales[4] != 255 {
		t.Errorf("splat 1 scale bytes = %d, %d, want 0, 255", scales[3], scales[4])
	}
}

func TestEncodeSPZRejects(t *testing.T) {
	good := Splat{Sigma: [3]float64{1, 1, 1}, Opacity: 1}
	nan, inf := math.NaN(), math.Inf(1)
	tests := []struct {
		name   string
		splats []Splat
	}{
		{"empty", nil},
		{"NaN position", []Splat{{Position: [3]float64{nan, 0, 0}, Sigma: good.Sigma, Opacity: 1}}},
		{"infinite position", []Splat{{Position: [3]float64{0, inf, 0}, Sigma: good.Sigma, Opacity: 1}}},
		{"NaN yaw", []Splat{{Yaw: nan, Sigma: good.Sigma, Opacity: 1}}},
		{"NaN opacity", []Splat{{Sigma: good.Sigma, Opacity: nan}}},
		{"NaN harmonic", []Splat{{Sigma: good.Sigma, Opacity: 1, SH: [4][3]float64{{}, {}, {0, nan, 0}, {}}}}},
		{"zero sigma", []Splat{{Sigma: [3]float64{1, 0, 1}, Opacity: 1}}},
		{"negative sigma", []Splat{{Sigma: [3]float64{1, 1, -1}, Opacity: 1}}},
		{"infinite sigma", []Splat{{Sigma: [3]float64{inf, 1, 1}, Opacity: 1}}},
		{"NaN sigma", []Splat{good, {Sigma: [3]float64{1, nan, 1}, Opacity: 1}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if data, err := EncodeSPZ(tc.splats); err == nil {
				t.Errorf("EncodeSPZ succeeded with %d bytes, want an error", len(data))
			}
		})
	}
}

func TestEncodeSPZDeterministic(t *testing.T) {
	splats := []Splat{
		{Position: [3]float64{10, 20, 30}, Yaw: 1, Sigma: [3]float64{2, 3, 4}, Opacity: 0.9, SH: [4][3]float64{{0.1, 0.2, 0.3}, {}, {}, {}}},
		{Position: [3]float64{-5, 6, 7}, Yaw: -2, Sigma: [3]float64{1, 1, 1}, Opacity: 0.4},
	}
	a, err := EncodeSPZ(splats)
	if err != nil {
		t.Fatal(err)
	}
	b, err := EncodeSPZ(splats)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Error("two encodings of the same splats differ")
	}
	// Fixed gzip header: no flags, no modification time, no name.
	if a[3] != 0 || !bytes.Equal(a[4:8], []byte{0, 0, 0, 0}) {
		t.Errorf("gzip header = % x, want no name and no mod time", a[:10])
	}
}
