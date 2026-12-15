package tiles3d

import (
	"context"
	"image"
	"math"
	"testing"

	nt3dgeo "nimbleterminal.dev/nt3d/geo"
	nt3dmath "nimbleterminal.dev/nt3d/math"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/geoid"
	"nimbleterminal.dev/ntmaps/tile"
)

// constantDEM is a Terrarium DEM source that is the same height, in metres
// above mean sea level, everywhere.
type constantDEM float64

func (constantDEM) Info() tile.Info {
	return tile.Info{Name: "constant-dem", TileSize: 256, MaxZoom: 15}
}

func (c constantDEM) Tile(context.Context, tile.ID) (image.Image, error) {
	img := image.NewNRGBA(image.Rect(0, 0, 256, 256))
	px := tile.EncodeTerrariumPixel(float64(c))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = px.R, px.G, px.B, px.A
	}
	return img, nil
}

// rootBox is a tileset root's bounds in frame: 400 m square around the
// frame's origin, from foot to top metres up.
func rootBox(foot, top float64) nt3dmath.OBBd {
	return nt3dmath.OBBd{
		Center: nt3dmath.Vec3d{Z: (foot + top) / 2},
		Axes:   [3]nt3dmath.Vec3d{{X: 200}, {Y: 200}, {Z: (top - foot) / 2}},
	}
}

// flatDEM is a DEM that is msl metres above mean sea level over the tiles
// covering b, and has no value beyond them.
func flatDEM(t *testing.T, b city.Bounds, msl float64) *tile.DEMGrid {
	t.Helper()
	dem, err := tile.LoadDEM(context.Background(), b.South-0.001, b.West-0.001, b.North+0.001, b.East+0.001, tile.DEMOptions{Source: constantDEM(msl)})
	if err != nil {
		t.Fatal(err)
	}
	return dem
}

// centreHeight is the ellipsoidal height of the middle vertex of the ground
// BuildGroundGeometry makes for plan over dem.
func centreHeight(t *testing.T, plan GroundPlan, dem *tile.DEMGrid) float64 {
	t.Helper()
	if !plan.ValidGeo {
		t.Fatalf("the plan has no place on the Earth: %+v", plan)
	}
	const grid = 8
	geom := BuildGroundGeometry(plan, dem, grid, nil)
	if want := (grid + 1) * (grid + 1); len(geom.Vertices) != want {
		t.Fatalf("the ground has %d vertices, want a %d-square terrain grid of %d", len(geom.Vertices), grid, want)
	}
	v := geom.Vertices[(grid/2)*(grid+1)+grid/2].Position
	o := plan.Origin()
	g, err := plan.Frame.Geodetic(nt3dmath.Vec3d{X: o[0] + float64(v.X), Y: o[1] + float64(v.Y), Z: o[2] + float64(v.Z)})
	if err != nil {
		t.Fatal(err)
	}
	return g.Height
}

// A DEM's heights are above mean sea level and a georeferenced tileset's
// above the WGS84 ellipsoid: ground drawn at its true height stands the
// geoid's height above the DEM's number (about -33 m in New York, +43 m in
// Delft). A world tileset opened with -focus is at true heights. A tileset
// whose foot is at sea level with the ground well above it, a scene
// exported with no DEM, keeps the ground at its foot. Otherwise a tileset
// is taken to be at true heights when the DEM's ground, so placed, lies
// within its root's heights; a tileset at heights of its own, such as the
// bundled sample, keeps the ground at its foot with the relief relative to
// it.
func TestGroundUsesGeoid(t *testing.T) {
	enu := func(lat, lon float64) nt3dgeo.ENU {
		return nt3dgeo.ENU{Origin: nt3dgeo.Geodetic{Lat: lat, Lon: lon}}
	}
	const nyLat, nyLon = 40.7128, -74.0060
	const delftLat, delftLon = 51.9926, 4.3472
	const heidLat, heidLon = 49.4106, 8.6936
	stamford := SampleOrigin
	stamfordSea := geoid.Height(stamford.Lat, stamford.Lon) // about -31 m
	heidSea := geoid.Height(heidLat, heidLon)               // about +48 m
	// flatExport is the root of a scene exported with no DEM
	// (city/bake.Bake3DTiles): it stands at sea level, with half a metre
	// of region below its foot and above its tallest building.
	flatExport := func(tallest float64) GroundPlan {
		return PlanGround(enu(stamford.Lat, stamford.Lon), rootBox(stamfordSea-0.5, stamfordSea+tallest+0.5), true)
	}
	for _, tc := range []struct {
		name     string
		plan     GroundPlan
		msl      float64
		noDEM    bool // the DEM has no value under the ground
		want     float64
		wantNote string
	}{
		{
			name:     "a root standing above the ellipsoid in New York",
			plan:     PlanGround(enu(nyLat, nyLon), rootBox(-40, 120), true),
			msl:      20,
			want:     20 + geoid.Height(nyLat, nyLon),
			wantNote: "the DEM plus the geoid",
		},
		{
			// 3D BAG's root reaches 57 m below Delft's ground.
			name:     "a root reaching far below the ground in Delft",
			plan:     PlanGround(enu(delftLat, delftLon), rootBox(-15.5, 393), true),
			msl:      -1.5,
			want:     -1.5 + geoid.Height(delftLat, delftLon),
			wantNote: "the DEM plus the geoid",
		},
		{
			name:     "a tileset at true heights where the DEM has no value",
			plan:     PlanGround(enu(delftLat, delftLon), rootBox(-15.5, 393), true),
			noDEM:    true,
			want:     geoid.Height(delftLat, delftLon),
			wantNote: "sea level",
		},
		{
			// Stamford's ground is 9 m above sea level and the geoid
			// -31 m: 17 m below the sample's foot.
			name:     "the bundled sample, its foot at its own zero",
			plan:     PlanGround(SampleFrame(), rootBox(-5, 125), true),
			msl:      9,
			want:     -5,
			wantNote: "the root's foot",
		},
		{
			// Sea level is 9 m below Stamford's ground: the buildings
			// stand on the terrain rather than sunk 9 m into it,
			// however tall they are.
			name:     "a scene exported with no DEM, 5 m tall",
			plan:     flatExport(5),
			msl:      9,
			want:     stamfordSea - 0.5,
			wantNote: "the root's foot",
		},
		{
			name:     "a scene exported with no DEM, 200 m tall",
			plan:     flatExport(200),
			msl:      9,
			want:     stamfordSea - 0.5,
			wantNote: "the root's foot",
		},
		{
			// A scene exported over a DEM: its datum, 139 m, is the
			// ground at its middle, and its valley is 30 m lower.
			name:     "a scene exported over a DEM in Heidelberg",
			plan:     PlanGround(enu(heidLat, heidLon), rootBox(heidSea+139-30-0.5, heidSea+139+120.5), true),
			msl:      139,
			want:     139 + heidSea,
			wantNote: "the DEM plus the geoid",
		},
		{
			// Its foot is at sea level with the ground 9 m above, as a
			// scene exported with no DEM is, but -focus says the
			// tileset is at true heights.
			name:     "a world tileset opened with -focus over Stamford",
			plan:     PlanGroundAt(nt3dgeo.ENU{Origin: nt3dgeo.Geodetic{Lat: stamford.Lat, Lon: stamford.Lon, Height: stamfordSea}}, 2000),
			msl:      9,
			want:     9 + stamfordSea,
			wantNote: "the DEM plus the geoid",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dem := flatDEM(t, tc.plan.Bounds, tc.msl)
			if tc.noDEM {
				dem = flatDEM(t, city.Bounds{South: -0.01, West: -0.01, North: 0.01, East: 0.01}, tc.msl)
			}
			if got := centreHeight(t, tc.plan, dem); math.Abs(got-tc.want) > 0.5 {
				t.Fatalf("the ground's middle is %.2f m above the ellipsoid, want %.2f (%s)", got, tc.want, tc.wantNote)
			}
		})
	}
}

// -focus plans the ground as a square around the frame's origin, which
// stands on the geoid: with no DEM the ground is at sea level there, and
// with one at the DEM's true height, the tileset being at true heights
// whatever its root says.
func TestPlanGroundAt(t *testing.T) {
	const lat, lon, extent = 40.7128, -74.0060, 2000.0
	frame := nt3dgeo.ENU{Origin: nt3dgeo.Geodetic{Lat: lat, Lon: lon, Height: geoid.Height(lat, lon)}}
	plan := PlanGroundAt(frame, extent)
	if !plan.ValidGeo || plan.Extent != extent || plan.CenterX != 0 || plan.CenterY != 0 || plan.FootZ != 0 {
		t.Fatalf("the plan is not a %g m square on the origin: %+v", extent, plan)
	}
	if math.Abs(plan.CenterLat-lat) > 1e-9 || math.Abs(plan.CenterLon-lon) > 1e-9 || math.Abs(plan.FootGeoHeight-frame.Origin.Height) > 1e-6 {
		t.Fatalf("the plan's centre is %.6f, %.6f at %.2f m, want the origin %+v", plan.CenterLat, plan.CenterLon, plan.FootGeoHeight, frame.Origin)
	}
	b := plan.Bounds
	for _, edge := range []struct {
		name string
		at   nt3dgeo.Geodetic
		got  func(nt3dmath.Vec3d) float64
		want float64
	}{
		{"north", nt3dgeo.Geodetic{Lat: b.North, Lon: lon}, func(p nt3dmath.Vec3d) float64 { return p.Y }, extent},
		{"south", nt3dgeo.Geodetic{Lat: b.South, Lon: lon}, func(p nt3dmath.Vec3d) float64 { return p.Y }, -extent},
		{"east", nt3dgeo.Geodetic{Lat: lat, Lon: b.East}, func(p nt3dmath.Vec3d) float64 { return p.X }, extent},
		{"west", nt3dgeo.Geodetic{Lat: lat, Lon: b.West}, func(p nt3dmath.Vec3d) float64 { return p.X }, -extent},
	} {
		if got := edge.got(frame.Point(edge.at)); math.Abs(got-edge.want) > extent/100 {
			t.Fatalf("the bounds' %s edge is %.1f m from the origin, want %.0f", edge.name, got, edge.want)
		}
	}
	if o := plan.Origin(); o != [3]float64{0, 0, -groundSurfaceBias} {
		t.Fatalf("with no DEM the ground stands at %v, want just under the origin", o)
	}
	if got, want := centreHeight(t, plan, flatDEM(t, plan.Bounds, 20)), 20+geoid.Height(lat, lon); math.Abs(got-want) > 0.5 {
		t.Fatalf("the ground's middle is %.2f m above the ellipsoid, want %.2f (the DEM plus the geoid)", got, want)
	}
}
