package bake

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// SPZ, Niantic's compressed Gaussian splat format, version 2: one gzip
// stream holding a 16-byte header and then six arrays.
const (
	spzMagic          = 0x5053474e // "NGSP", little-endian.
	spzVersion        = 2
	spzSHDegree       = 1
	spzMaxFractional  = 12
	spzFixedMax       = 1<<23 - 1 // Largest 24-bit signed value.
	spzFixedMin       = -(1 << 23)
	spzColorScale     = 0.15 // A colour byte is 255 × (0.15 × c0 + 0.5).
	spzScaleLogOffset = 10   // A scale byte is 16 × (ln sigma + 10).
)

// spzMaxSigma is the widest sigma a scale byte holds, e^(255/16 − 10): about
// 379 in the payload's units. The narrowest, byte 0, is e^−10, 45 millionths
// of a unit, far under any sigma a tile has even after a tile encoder has
// divided it by its splat node's scale; a narrower one is stored as that.
var spzMaxSigma = math.Exp(255.0/16 - spzScaleLogOffset)

// Splat is one Gaussian in a tile's glTF frame (x east, y up, z south),
// metres.
type Splat struct {
	Position [3]float64
	Yaw      float64       // Radians about +y, turning +x toward −z (north).
	Sigma    [3]float64    // One-sigma along turned x, y (up), turned z, metres.
	Opacity  float64       // 0..1.
	SH       [4][3]float64 // Degree-1 harmonics c0..c3, one RGB triple each.
}

// EncodeSPZ packs splats as an SPZ version 2 file with spherical harmonics
// of degree 1. The output is deterministic: the gzip header carries no name
// or timestamp. It is an error to pass no splats, a non-finite value, a
// sigma that is not positive or is too wide for its scale byte (one that
// would round past spzMaxSigma, about 379), or a position too large for
// 24-bit fixed point with no fractional bits. Positions and sigmas are
// stored as given: a tile encoder divides both by its splat node's scale first,
// so a tile's splats can be wider than the payload's.
func EncodeSPZ(splats []Splat) ([]byte, error) {
	payload, _, err := encodeSPZ(splats)
	return payload, err
}

// encodeSPZ is EncodeSPZ, also returning the count of fractional bits the
// payload stores positions with.
func encodeSPZ(splats []Splat) (payload []byte, fraction int, err error) {
	if len(splats) == 0 {
		return nil, 0, errors.New("bake: spz: no splats")
	}
	for i, s := range splats {
		if err := s.check(); err != nil {
			return nil, 0, fmt.Errorf("bake: spz: splat %d: %w", i, err)
		}
	}
	if fraction, err = spzFractionBits(splats); err != nil {
		return nil, 0, err
	}

	n := len(splats)
	raw := make([]byte, 16, 16+27*n)
	binary.LittleEndian.PutUint32(raw[0:], spzMagic)
	binary.LittleEndian.PutUint32(raw[4:], spzVersion)
	binary.LittleEndian.PutUint32(raw[8:], uint32(n))
	raw[12] = spzSHDegree
	raw[13] = byte(fraction)

	positions := make([]byte, 0, 9*n)
	alphas := make([]byte, 0, n)
	colors := make([]byte, 0, 3*n)
	scales := make([]byte, 0, 3*n)
	rotations := make([]byte, 0, 3*n)
	harmonics := make([]byte, 0, 9*n)
	factor := float64(uint64(1) << fraction)
	for _, s := range splats {
		for _, v := range s.Position {
			fixed := int32(math.Round(v * factor))
			positions = append(positions, byte(fixed), byte(fixed>>8), byte(fixed>>16))
		}
		alphas = append(alphas, spzByte(s.Opacity*255))
		for k := range 3 {
			colors = append(colors, spzByte(255*(spzColorScale*s.SH[0][k]+0.5)))
			scales = append(scales, spzByte(spzScale(s.Sigma[k])))
		}
		// The format stores x, y, z and recovers w ≥ 0. A zero component is
		// stored as byte 128 (127.5 rounded), which decodes to 128/127.5 − 1
		// ≈ +0.0039, not 0: a limit of the format, a tilt of about half a
		// degree.
		qy, qw := math.Sin(s.Yaw/2), math.Cos(s.Yaw/2)
		if qw < 0 {
			qy = -qy
		}
		rotations = append(rotations, spzByte(127.5), spzByte(127.5*(qy+1)), spzByte(127.5))
		for j := 1; j <= 3; j++ {
			for k := range 3 {
				harmonics = append(harmonics, spzByte(128*s.SH[j][k]+128))
			}
		}
	}
	for _, a := range [][]byte{positions, alphas, colors, scales, rotations, harmonics} {
		raw = append(raw, a...)
	}

	var out bytes.Buffer
	zw, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
	if err != nil {
		return nil, 0, fmt.Errorf("bake: spz: %w", err)
	}
	if _, err := zw.Write(raw); err != nil {
		return nil, 0, fmt.Errorf("bake: spz: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, 0, fmt.Errorf("bake: spz: %w", err)
	}
	return out.Bytes(), fraction, nil
}

// check rejects a splat the format cannot hold.
func (s Splat) check() error {
	if err := s.checkFinite(); err != nil {
		return err
	}
	for _, v := range s.Sigma {
		// Stored narrower, it would be drawn narrower than it is.
		if spzScale(v) > 255 {
			return fmt.Errorf("sigma %g is too wide for a scale byte, which holds up to %.0f", v, spzMaxSigma)
		}
	}
	return nil
}

// checkFinite rejects a splat with a value that is not a finite number or
// a sigma that is not positive.
func (s Splat) checkFinite() error {
	finite := finite64(s.Yaw) && finite64(s.Opacity)
	for _, v := range s.Position {
		finite = finite && finite64(v)
	}
	for _, c := range s.SH {
		for _, v := range c {
			finite = finite && finite64(v)
		}
	}
	if !finite {
		return errors.New("non-finite value")
	}
	for _, v := range s.Sigma {
		if !(v > 0) || math.IsInf(v, 0) {
			return fmt.Errorf("sigma %g is not a positive finite length", v)
		}
	}
	return nil
}

// spzFractionBits is the largest count of fractional bits, at most 12, for
// which every coordinate fits in 24 signed bits. Rounding keeps order, so
// only the least and the greatest coordinate are tried, found in one scan.
func spzFractionBits(splats []Splat) (int, error) {
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range splats {
		for _, v := range s.Position {
			lo, hi = min(lo, v), max(hi, v)
		}
	}
	for fraction := spzMaxFractional; fraction >= 0; fraction-- {
		factor := float64(uint64(1) << fraction)
		if math.Round(hi*factor) <= spzFixedMax && math.Round(lo*factor) >= spzFixedMin {
			return fraction, nil
		}
	}
	return 0, errors.New("bake: spz: a coordinate does not fit in 24 bits with no fractional bits")
}

// spzScale is a sigma's scale byte before it is clamped to a byte: rounded,
// 16 × (ln sigma + 10).
func spzScale(sigma float64) float64 {
	return math.Round(16 * (math.Log(sigma) + spzScaleLogOffset))
}

// spzByte rounds v to the nearest byte, clamped to 0..255.
func spzByte(v float64) byte {
	return byte(math.Min(255, math.Max(0, math.Round(v))))
}
