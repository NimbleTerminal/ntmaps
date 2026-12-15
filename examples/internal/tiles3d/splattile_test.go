package tiles3d

import (
	"bytes"
	"math"
	"strconv"
	"testing"

	"nimbleterminal.dev/nt3d"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	nt3dgltf "nimbleterminal.dev/nt3d/mesh/gltf"
	nt3dsh "nimbleterminal.dev/nt3d/sh"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/bake"
)

// splatColours are a splat's roof and wall colours, sRGB 0 to 1.
type splatColours struct{ roof, wall [3]float64 }

// sunEast and sunNorth are the bearing the bake lights walls from.
const sunEast, sunNorth = -0.5, -0.866

// harmonics are the degree-1 coefficients a splat of colours c carries, in
// the tile's glTF frame (x east, y up, z south): the wall colour at rest,
// the roof colour seen from above, and walls facing the sun brighter.
func (c splatColours) harmonics() [4][3]float64 {
	const y00, y1 = 0.28209479177387814, 0.4886025119029199
	var sh [4][3]float64
	for k := range 3 {
		sh[0][k] = (c.wall[k] - 0.5) / y00
		sh[1][k] = (c.roof[k] - c.wall[k]) / y1
		sh[2][k] = 0.18 * c.wall[k] * sunNorth / y1
		sh[3][k] = 0.18 * c.wall[k] * sunEast / y1
	}
	return sh
}

// colourAlong is the colour nt3d draws splat i of g in when the direction
// from the camera to the splat is ray, in the model's frame: its harmonics
// evaluated in their own frame, plus 0.5, as the renderers do.
func colourAlong(g nt3d.Geometry, i int, ray city.Vec3) [3]float64 {
	m := g.GaussianSHTransform
	if m == (nt3dmath.Mat4{}) {
		m = nt3dmath.Identity()
	}
	m[12], m[13], m[14] = 0, 0, 0
	n := len(g.GaussianSH) / len(g.Points)
	rgb := nt3dsh.Evaluate(g.GaussianSH[i*n:(i+1)*n], m.Direction(nt3dmath.Vec3{X: float32(ray.X), Y: float32(ray.Y), Z: float32(ray.Z)}))
	return [3]float64{float64(rgb[0]) + 0.5, float64(rgb[1]) + 0.5, float64(rgb[2]) + 0.5}
}

// A splat tile reads back with nt3d's glTF decoder as one Gaussian cloud,
// with no warning: each splat where it was put, to the centimetre, turned
// the way it was turned, the roof colour seen from straight above, and the
// wall colour seen level, brighter on the faces that look toward the sun.
//
// This pins the frame of the SPZ payload. The bake writes positions,
// rotations and harmonics in the glTF frame of the tile's node (x east, y
// up, z south) and a reader must take them as they stand: nt3d does, and
// so does CesiumJS, which unpacks SPZ with the coordinate system
// unspecified. The splats are laid out with no symmetry, east and west,
// north and south, each at its own height and yaw, so that a reader that
// negated an axis on the way in (as one that took SPZ's right-up-back for
// another frame would) puts them somewhere else, turns them the other way
// and lights the wrong walls. The second case scales the node's matrix,
// as a tile with a splat too wide for its scale byte does.
func TestSplatTileRoundTrip(t *testing.T) {
	origin := city.Geodetic{Lat: 41.0534, Lon: -73.5387, Height: 12}
	frame := city.ENU{Origin: origin}
	sampled := [3]float64{150.0 / 255, 96.0 / 255, 70.0 / 255}
	var wall [3]float64
	for k, grey := range [3]float64{0.60, 0.56, 0.52} {
		wall[k] = 0.85 * (0.5*sampled[k] + 0.5*grey)
	}
	colours := []splatColours{
		{roof: sampled, wall: wall},
		{roof: [3]float64{208.0 / 255, 206.0 / 255, 198.0 / 255}, wall: [3]float64{178.0 / 255, 176.0 / 255, 168.0 / 255}},
		{roof: [3]float64{0.25, 0.4, 0.3}, wall: [3]float64{0.5, 0.45, 0.4}},
	}
	enu := []city.Vec3{{X: 40, Y: 25, Z: 9}, {X: -120.5, Y: 310, Z: 4}, {X: 600, Y: -450, Z: 22}}
	for _, c := range []struct {
		name  string
		long  float64 // the sigma along each splat's turned x, its longest
		scale bool    // the node's matrix carries a scale
	}{
		{"metres", 12, false},
		{"a scaled node", 900, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			splats := make([]bake.Splat, len(enu))
			for i, p := range enu {
				splats[i] = bake.Splat{
					Position: [3]float64{p.X, p.Z, -p.Y},
					Yaw:      0.4 + 0.5*float64(i),
					Sigma:    [3]float64{c.long, p.Z / 2, 4},
					Opacity:  0.95,
					SH:       colours[i].harmonics(),
				}
			}
			glb, err := bake.EncodeSplatTile(splats, origin, "ntmaps test", "© test")
			if err != nil {
				t.Fatal(err)
			}
			if scaled := !bytes.Contains(glb, []byte(`"matrix":[`+strconv.FormatFloat(enuMatrix0(origin), 'g', -1, 64)+`,`)); scaled != c.scale {
				t.Fatalf("the node's matrix carries a scale: %v, want %v", scaled, c.scale)
			}
			model, err := nt3dgltf.Decode(glb, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(model.Warnings) != 0 {
				t.Errorf("warnings %q", model.Warnings)
			}
			var clouds []nt3d.Geometry
			for _, o := range model.Objects {
				if g := o.Geometry; g.PointStyle.Shape == nt3d.GaussianPoint && len(g.Points) > 0 && len(g.Indices) == 0 {
					clouds = append(clouds, g)
				} else {
					t.Errorf("object %q is not a Gaussian cloud", o.Name)
				}
			}
			if len(clouds) != 1 || len(clouds[0].Points) != len(splats) {
				t.Fatalf("%d Gaussian geometries: want one of %d splats", len(clouds), len(splats))
			}
			cloud := clouds[0]
			if len(cloud.GaussianSH) != 4*len(cloud.Points) {
				t.Fatalf("%d harmonics for %d splats: want degree 1", len(cloud.GaussianSH), len(cloud.Points))
			}

			// The model's frame is ECEF's axes about model.Origin: directions
			// in it are ECEF directions.
			m := frame.Matrix()
			east := city.Vec3{X: m[0], Y: m[1], Z: m[2]}
			north := city.Vec3{X: m[4], Y: m[5], Z: m[6]}
			up := city.Vec3{X: m[8], Y: m[9], Z: m[10]}
			along := func(e, n, u float64) city.Vec3 {
				return city.Vec3{
					X: e*east.X + n*north.X + u*up.X,
					Y: e*east.Y + n*north.Y + u*up.Y,
					Z: e*east.Z + n*north.Z + u*up.Z,
				}
			}
			const tolerance = 3.0 / 255
			// A scaled payload stores positions more coarsely.
			reach := 0.01
			if c.scale {
				reach = 0.05
			}
			for s, p := range enu {
				want := frame.ToECEF(p)
				i, gap := -1, math.Inf(1)
				for j, q := range cloud.Points {
					got := city.Vec3{X: model.Origin.X + float64(q.Position.X), Y: model.Origin.Y + float64(q.Position.Y), Z: model.Origin.Z + float64(q.Position.Z)}
					if d := math.Sqrt((got.X-want.X)*(got.X-want.X) + (got.Y-want.Y)*(got.Y-want.Y) + (got.Z-want.Z)*(got.Z-want.Z)); d < gap {
						i, gap = j, d
					}
				}
				if gap > reach {
					t.Errorf("splat %d: nearest decoded splat is %.4f m from %+v", s, gap, p)
					continue
				}

				// Its longest axis lies along its turned x: yaw turns east
				// toward north, so it points cos(yaw) east and sin(yaw)
				// north, and is as long as it was made.
				var longest nt3dmath.Vec3
				for _, axis := range cloud.Points[i].GaussianAxes {
					if vecLen(axis) > vecLen(longest) {
						longest = axis
					}
				}
				yaw := splats[s].Yaw
				dir := along(math.Cos(yaw), math.Sin(yaw), 0)
				length := vecLen(longest)
				cosine := (float64(longest.X)*dir.X + float64(longest.Y)*dir.Y + float64(longest.Z)*dir.Z) / length
				// A scale byte is a sixteenth of a natural log, and a
				// rotation byte about half a degree.
				if length < c.long/1.07 || length > c.long*1.07 || math.Abs(cosine) < math.Cos(2*math.Pi/180) {
					t.Errorf("splat %d: its longest axis is %.2f m long, %.2f degrees from its yaw of %.2f rad; want %.0f m along it",
						s, length, math.Acos(math.Min(1, math.Abs(cosine)))*180/math.Pi, yaw, c.long)
				}

				// Straight down: the camera looks along −up.
				col := colours[s]
				if got := colourAlong(cloud, i, along(0, 0, -1)); !nearColour(got, col.roof, tolerance) {
					t.Errorf("splat %d from above: colour %.4f, want the roof's %.4f", s, got, col.roof)
				}

				// Level: the camera looks along (e, n) and sees the face
				// whose outward normal is (−e, −n), lit by the sun as it
				// faces it.
				for _, v := range []struct {
					name string
					e, n float64
				}{
					{"looking east", 1, 0},
					{"looking west", -1, 0},
					{"looking north", 0, 1},
					{"looking south", 0, -1},
					{"looking at the sunlit face", -sunEast, -sunNorth},
					{"looking at the shaded face", sunEast, sunNorth},
				} {
					facing := -(v.e*sunEast + v.n*sunNorth)
					var want [3]float64
					for k := range 3 {
						want[k] = col.wall[k] * (1 + 0.18*facing)
					}
					if got := colourAlong(cloud, i, along(v.e, v.n, 0)); !nearColour(got, want, tolerance) {
						t.Errorf("splat %d %s: colour %.4f, want %.4f (wall %.4f)", s, v.name, got, want, col.wall)
					}
				}
				// The sunlit face is the brighter one: the harmonics point
				// at the sun's side, south-west, not at its mirror image.
				lit, shaded := colourAlong(cloud, i, along(-sunEast, -sunNorth, 0)), colourAlong(cloud, i, along(sunEast, sunNorth, 0))
				if !(lit[0] > shaded[0]+0.05) {
					t.Errorf("splat %d: the face toward the sun is %.3f and the one away from it %.3f; want the sunlit one brighter", s, lit[0], shaded[0])
				}
			}
		})
	}
}

// enuMatrix0 is the first element of the matrix a tile at origin has on
// its node when it carries no scale: the east axis's x in the glTF frame
// of ECEF.
func enuMatrix0(origin city.Geodetic) float64 {
	return city.ENU{Origin: origin}.Matrix()[0]
}

// vecLen is v's length.
func vecLen(v nt3dmath.Vec3) float64 {
	return math.Sqrt(float64(v.X)*float64(v.X) + float64(v.Y)*float64(v.Y) + float64(v.Z)*float64(v.Z))
}

func nearColour(a, b [3]float64, tolerance float64) bool {
	for k := range 3 {
		if math.Abs(a[k]-b[k]) > tolerance {
			return false
		}
	}
	return true
}
