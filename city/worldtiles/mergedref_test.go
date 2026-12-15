package worldtiles

import (
	"fmt"
	"image/color"
	"math"
	"math/rand"
	"sort"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

// mergedSplatsReference is MergedSplats as it was before squares were
// split out of it (main at 5a1c085), kept word for word as the reference
// the merged splats of levels 8 to 11 are held to.
func mergedSplatsReference(bs []Building, f SplatFrame, sizeM float64) []bake.Splat {
	type squareSums struct {
		area, x, y, xx, xy, yy float64
		block, mid, base       float64
		roof, wall             [3]float64
	}
	if !(sizeM > 0) {
		return nil
	}
	enu := city.ENU{Origin: f.Origin}
	squares := map[[2]int]*squareSums{}
	for _, b := range bs {
		offset := f.geoid(b) + enu.Project(city.Geodetic{Lat: b.Lat, Lon: b.Lon}).Z
		for _, fp := range b.Footprints {
			box, ok := boxOf(enu, fp)
			if !ok {
				continue
			}
			base := footprintGround(fp) + offset
			area := 4 * box.ha * box.hb
			key := [2]int{int(math.Floor(box.cx / sizeM)), int(math.Floor(box.cy / sizeM))}
			s := squares[key]
			if s == nil {
				s = &squareSums{}
				squares[key] = s
			}
			co, si := math.Cos(box.yaw), math.Sin(box.yaw)
			va, vb := box.ha*box.ha/3, box.hb*box.hb/3
			s.area += area
			s.x += area * box.cx
			s.y += area * box.cy
			s.xx += area * (box.cx*box.cx + va*co*co + vb*si*si)
			s.yy += area * (box.cy*box.cy + va*si*si + vb*co*co)
			s.xy += area * (box.cx*box.cy + (va-vb)*co*si)
			s.block += area * box.block
			s.mid += area * (box.low + box.block/2)
			s.base += area * base
			roof, wall := f.colors(fp)
			for k := range 3 {
				s.roof[k] += area * roof[k]
				s.wall[k] += area * wall[k]
			}
		}
	}

	keys := make([][2]int, 0, len(squares))
	for k := range squares {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	out := make([]bake.Splat, 0, len(keys))
	for _, key := range keys {
		s := squares[key]
		mx, my := s.x/s.area, s.y/s.area
		sxx, syy, sxy := s.xx/s.area-mx*mx, s.yy/s.area-my*my, s.xy/s.area-mx*my
		tr, det := sxx+syy, sxx*syy-sxy*sxy
		d := math.Sqrt(math.Max(tr*tr/4-det, 0))
		l1, l2 := tr/2+d, math.Max(tr/2-d, 0)
		height := s.block / s.area
		var roof, wall [3]float64
		for k := range 3 {
			roof[k], wall[k] = s.roof[k]/s.area, s.wall[k]/s.area
		}
		out = append(out, bake.Splat{
			Position: [3]float64{mx, s.base/s.area + s.mid/s.area, -my},
			Yaw:      0.5 * math.Atan2(2*sxy, sxx-syy),
			Sigma: [3]float64{
				math.Max(mergeSpreadScale*math.Sqrt(max(l1, 0)), mergeMinSigma),
				math.Max(splatSigmaFraction*height/2, mergeMinSigmaUp),
				math.Max(mergeSpreadScale*math.Sqrt(l2), mergeMinSigma),
			},
			Opacity: splatOpacity * math.Min(1, mergeBaseOpacity+mergeOpacityGain*s.area/(sizeM*sizeM)),
			SH:      authorSH(roof, wall),
		})
	}
	return out
}

// denseTown is a few thousand buildings of one to three footprints,
// turned every way, crowded into a few kilometres far from the frame's
// origin, on sloping ground: many footprints to a square.
func denseTown(seed int64, n int) []Building {
	rng := rand.New(rand.NewSource(seed))
	var bs []Building
	for i := range n {
		cx, cy := 40000+6000*rng.Float64(), -25000+6000*rng.Float64()
		var b Building
		for j := range 1 + rng.Intn(3) {
			w, h, a := 4+40*rng.Float64(), 4+25*rng.Float64(), math.Pi*rng.Float64()
			px, py := cx+30*float64(j), cy+10*rng.Float64()
			co, si := math.Cos(a), math.Sin(a)
			var pts [][2]float64
			for _, c := range [][2]float64{{-w / 2, -h / 2}, {w / 2, -h / 2}, {w / 2, h / 2}, {-w / 2, h / 2}} {
				pts = append(pts, [2]float64{px + c[0]*co - c[1]*si, py + c[0]*si + c[1]*co})
			}
			fp := city.Footprint{ID: fmt.Sprint(i, "#", j), Outer: splatRing(pts...), Height: 3 + 80*rng.Float64(), HasHeight: true,
				MinHeight: 5 * rng.Float64() * float64(j), Ground: 137.3 + cx/900 + 40*rng.Float64(), HasGround: true}
			b.Footprints = append(b.Footprints, fp)
		}
		g, _ := city.ENU{Origin: splatOrigin}.Unproject(city.Vec3{X: cx, Y: cy})
		b.Lat, b.Lon = g.Lat, g.Lon
		bs = append(bs, b)
	}
	return bs
}

// The merged splats of levels 8 to 11 are, bit for bit, what MergedSplats
// made before squares were taken from the same sums.
func TestMergedSplatsMatchReference(t *testing.T) {
	f := splatFrame()
	f.Geoid = func(lat, lon float64) float64 { return -31.7 + 3*math.Sin(lat*50) + 2*math.Cos(lon*40) }
	f.Colors = func(fp city.Footprint) (roof, wall color.RGBA) {
		v := uint8(int(fp.Height*7) % 256)
		return color.RGBA{v, 255 - v, v / 2, 255}, color.RGBA{v / 3, v, 200, 255}
	}
	bs := denseTown(1, 4000)
	for _, size := range []float64{400, 200, 100, 50} {
		got, want := MergedSplats(bs, f, size), mergedSplatsReference(bs, f, size)
		if len(got) != len(want) || len(got) == 0 {
			t.Fatalf("size %v: %d splats, the reference %d", size, len(got), len(want))
		}
		differ, worst := 0, 0.0
		for i := range got {
			if got[i] != want[i] {
				differ++
			}
			g, w := flatten(got[i:i+1]), flatten(want[i:i+1])
			for k := range g {
				worst = max(worst, math.Abs(g[k]-w[k]))
			}
		}
		if differ != 0 {
			t.Errorf("size %v: %d of %d splats differ from the reference, by up to %g", size, differ, len(got), worst)
		}
	}
}
