package cityview

import (
	"context"
	"math"
	"strings"

	chart "github.com/NimbleMarkets/ntcharts3d"
	"nimbleterminal.dev/ntmaps"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile"
)

// GroundDrape is a north-up raster map or orthoimagery texture aligned to a
// neighborhood's geographic bounds on Scene.Ground.
type GroundDrape struct {
	Texture     *chart.Texture
	UV          [4]chart.UV // SW, SE, NE, NW matching Scene.Ground[0..3]
	Label       string
	Attribution string
	Zoom        int
}

// GroundOptions configures a ground-drape tile composition for a 3D scene.
type GroundOptions struct {
	Source    tile.Source
	Overlays  []tile.Source
	Loader    *tile.Loader
	Label     string
	UserAgent string
	MaxPixels int // maximum texture edge in pixels; 0 defaults to 1024
}

// SceneGroundBounds returns the geographic bounds of scene.Ground (which
// includes any apron added around boundary-straddling buildings).
func SceneGroundBounds(scene city.Scene, fallback city.Bounds) city.Bounds {
	sw := scene.Projection.Unproject(scene.Ground[0].X, scene.Ground[0].Y)
	ne := scene.Projection.Unproject(scene.Ground[2].X, scene.Ground[2].Y)
	b := city.Bounds{South: sw.Lat, West: sw.Lon, North: ne.Lat, East: ne.Lon}
	if b.Validate() == nil {
		return b
	}
	return fallback
}

// RenderGround composes the tiles covering bounds and returns a texture with
// exact Web Mercator UV coordinates for Scene.Ground's four corners.
func RenderGround(ctx context.Context, bounds city.Bounds, opts GroundOptions) (*GroundDrape, error) {
	if err := bounds.Validate(); err != nil {
		return nil, err
	}
	if !tile.Fetchable(opts.Source) {
		return nil, tile.ErrNoSource
	}
	maxPixels := opts.MaxPixels
	if maxPixels <= 0 {
		maxPixels = 1536
	}
	maxPixels = max(64, min(2048, maxPixels))

	info := opts.Source.Info()
	tileSize := info.Size()
	maxZoom := min(info.Max(), 19)

	zoom := 1
	w, h := maxPixels, maxPixels
	for z := maxZoom; z >= 1; z-- {
		xWest, yNorth, _ := tile.Project(bounds.North, bounds.West, z, tileSize)
		xEast, ySouth, _ := tile.Project(bounds.South, bounds.East, z, tileSize)
		// Keep a two-pixel guard ring outside the neighborhood bounds so GPU
		// bilinear sampling at the ground edges reads real neighbor texels.
		needW := int(math.Ceil(xEast-xWest)) + 4
		needH := int(math.Ceil(ySouth-yNorth)) + 4
		if (needW <= maxPixels && needH <= maxPixels) || z == 1 {
			zoom = z
			w = max(4, min(maxPixels, needW))
			h = max(4, min(maxPixels, needH))
			break
		}
	}

	xWest, yNorth, _ := tile.Project(bounds.North, bounds.West, zoom, tileSize)
	xEast, ySouth, _ := tile.Project(bounds.South, bounds.East, zoom, tileSize)
	centerLat, centerLng := tile.Unproject((xWest+xEast)/2, (yNorth+ySouth)/2, zoom, tileSize)
	cx, cy, _ := tile.Project(centerLat, centerLng, zoom, tileSize)

	img, err := ntmaps.Render(ctx, ntmaps.RenderOptions{
		Source:        opts.Source,
		Overlays:      opts.Overlays,
		Loader:        opts.Loader,
		Lat:           centerLat,
		Lng:           centerLng,
		Zoom:          zoom,
		Width:         w,
		Height:        h,
		NoAttribution: true,
		UserAgent:     opts.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	tex, err := chart.NewTexture(img)
	if err != nil {
		return nil, err
	}

	originX := float64(int(math.Floor(cx)) - w/2)
	originY := float64(int(math.Floor(cy)) - h/2)
	uWest := clampUV((xWest - originX) / float64(w))
	uEast := clampUV((xEast - originX) / float64(w))
	vNorth := clampUV((yNorth - originY) / float64(h))
	vSouth := clampUV((ySouth - originY) / float64(h))

	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = info.Name
		if label == "" {
			label = "map"
		}
	}

	return &GroundDrape{
		Texture: tex,
		UV: [4]chart.UV{
			{U: uWest, V: vSouth}, // Ground[0]: SW (west, south)
			{U: uEast, V: vSouth}, // Ground[1]: SE (east, south)
			{U: uEast, V: vNorth}, // Ground[2]: NE (east, north)
			{U: uWest, V: vNorth}, // Ground[3]: NW (west, north)
		},
		Label:       label,
		Attribution: drapeAttribution(opts.Source, opts.Overlays),
		Zoom:        zoom,
	}, nil
}

func clampUV(v float64) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return float32(v)
}

func drapeAttribution(base tile.Source, overlays []tile.Source) string {
	var credits []string
	seen := map[string]bool{}
	add := func(s tile.Source) {
		if s == nil {
			return
		}
		a := strings.TrimSpace(s.Info().Attribution)
		if a != "" && !seen[a] {
			seen[a] = true
			credits = append(credits, a)
		}
	}
	add(base)
	for _, ov := range overlays {
		add(ov)
	}
	return strings.Join(credits, " · ")
}
