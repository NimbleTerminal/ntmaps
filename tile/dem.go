package tile

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
)

// DEMEncoding identifies how elevation in meters is packed into RGB raster tiles.
type DEMEncoding uint8

const (
	// DEMTerrarium decodes Mapzen / Tilezen / AWS Terrarium RGB tiles:
	//   meters = (R*256 + G + B/256) - 32768
	DEMTerrarium DEMEncoding = iota

	// DEMMapbox decodes Mapbox Terrain-RGB v1 / MapTiler Terrain-RGB tiles:
	//   meters = -10000 + (R*65536 + G*256 + B)*0.1
	DEMMapbox
)

func (e DEMEncoding) String() string {
	switch e {
	case DEMMapbox:
		return "mapbox"
	default:
		return "terrarium"
	}
}

// ParseDEMEncoding parses a DEM encoding name ("terrarium" or "mapbox" / "terrain-rgb").
// An empty string selects DEMTerrarium.
func ParseDEMEncoding(s string) (DEMEncoding, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "terrarium":
		return DEMTerrarium, nil
	case "mapbox", "terrain-rgb", "mapbox-rgb":
		return DEMMapbox, nil
	default:
		return DEMTerrarium, fmt.Errorf("tile: unsupported DEM encoding %q (want terrarium or mapbox)", s)
	}
}

const (
	minPlausibleElevation = -12000.0
	maxPlausibleElevation = 12000.0
	defaultDEMMaxZoom     = 15
	defaultDEMMaxTiles    = 16
	hardDEMMaxTiles       = 64
)

// DecodeDEMPixel converts an un-premultiplied NRGBA texel into meters.
// Transparent pixels (A == 0), Terrarium RGB(0,0,0) void sentinels (-32768 m),
// and values outside terrestrial range [-12000, 12000] return ok == false.
func DecodeDEMPixel(c color.NRGBA, enc DEMEncoding) (meters float64, ok bool) {
	if c.A == 0 {
		return 0, false
	}
	switch enc {
	case DEMTerrarium:
		meters = (float64(c.R)*256.0 + float64(c.G) + float64(c.B)/256.0) - 32768.0
	case DEMMapbox:
		raw := uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
		meters = -10000.0 + float64(raw)*0.1
	default:
		return 0, false
	}
	if math.IsNaN(meters) || math.IsInf(meters, 0) || meters < minPlausibleElevation || meters > maxPlausibleElevation {
		return 0, false
	}
	return meters, true
}

// EncodeTerrariumPixel packs meters into a Terrarium NRGBA pixel, clamping to
// the representable terrestrial range.
func EncodeTerrariumPixel(meters float64) color.NRGBA {
	v := max(minPlausibleElevation, min(maxPlausibleElevation, meters)) + 32768.0
	scaled := uint32(math.Round(v * 256.0))
	return color.NRGBA{
		R: uint8((scaled >> 16) & 0xff),
		G: uint8((scaled >> 8) & 0xff),
		B: uint8(scaled & 0xff),
		A: 0xff,
	}
}

// EncodeMapboxPixel packs meters into a Mapbox Terrain-RGB NRGBA pixel,
// clamping to [-10000, 12000].
func EncodeMapboxPixel(meters float64) color.NRGBA {
	v := max(-10000.0, min(maxPlausibleElevation, meters))
	scaled := uint32(math.Round((v + 10000.0) * 10.0))
	return color.NRGBA{
		R: uint8((scaled >> 16) & 0xff),
		G: uint8((scaled >> 8) & 0xff),
		B: uint8(scaled & 0xff),
		A: 0xff,
	}
}

// DEMOptions configures LoadDEM.
type DEMOptions struct {
	Source   Source
	Loader   *Loader
	Encoding DEMEncoding
	// Zoom selects an explicit tile zoom when positive. Zero chooses the
	// highest zoom (up to min(Source.Info().Max(), 15)) that fits MaxTiles.
	Zoom int
	// MaxTiles bounds the stitched tile count when Zoom is 0 (0 defaults to 16, capped at 64).
	MaxTiles int
}

// DEMGrid is an immutable, stitched Web Mercator elevation grid safe for
// concurrent bilinear sampling.
type DEMGrid struct {
	Zoom        int
	TileSize    int
	OriginX     int
	OriginY     int
	Width       int
	Height      int
	Attribution string
	heights     []float32
}

// LoadDEM fetches and decodes the raster DEM tiles covering [south..north] ×
// [west..east] into a stitched DEMGrid.
func LoadDEM(ctx context.Context, south, west, north, east float64, opts DEMOptions) (*DEMGrid, error) {
	if !Fetchable(opts.Source) {
		return nil, ErrNoSource
	}
	if !validDEMBounds(south, west, north, east) {
		return nil, fmt.Errorf("tile: invalid DEM bounds")
	}
	info := opts.Source.Info()
	tileSize := info.Size()
	if tileSize <= 0 || tileSize > MaxTileEdge {
		return nil, fmt.Errorf("tile: invalid DEM tile size %d", tileSize)
	}
	maxTiles := opts.MaxTiles
	if maxTiles <= 0 {
		maxTiles = defaultDEMMaxTiles
	}
	maxTiles = min(maxTiles, hardDEMMaxTiles)

	topZoom := min(info.Max(), defaultDEMMaxZoom)
	startZoom := topZoom
	minZoom := max(0, startZoom-4)
	if opts.Zoom > 0 {
		startZoom = min(opts.Zoom, min(info.Max(), MaxCoverZoom))
		minZoom = startZoom
	} else {
		foundZoom := false
		for z := topZoom; z >= 0; z-- {
			tx0, ty0, tx1, ty1 := demTileRange(south, west, north, east, z, tileSize)
			if (tx1-tx0+1)*(ty1-ty0+1) <= maxTiles {
				startZoom = z
				minZoom = max(0, z-4)
				foundZoom = true
				break
			}
		}
		if !foundZoom {
			tx0, ty0, tx1, ty1 := demTileRange(south, west, north, east, 0, tileSize)
			return nil, fmt.Errorf("tile: DEM region requires %d tiles (limit %d)", (tx1-tx0+1)*(ty1-ty0+1), maxTiles)
		}
	}

	var lastErr error
	for z := startZoom; z >= minZoom; z-- {
		grid, notFoundOnly, err := loadDEMAtZoom(ctx, south, west, north, east, z, tileSize, maxTiles, info.Attribution, opts)
		if err == nil {
			return grid, nil
		}
		lastErr = err
		if opts.Zoom > 0 || !notFoundOnly {
			return nil, err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrNotFound
}

func loadDEMAtZoom(ctx context.Context, south, west, north, east float64, zoom, tileSize, maxTiles int, attribution string, opts DEMOptions) (*DEMGrid, bool, error) {
	tx0, ty0, tx1, ty1 := demTileRange(south, west, north, east, zoom, tileSize)
	cols := tx1 - tx0 + 1
	rows := ty1 - ty0 + 1
	if cols <= 0 || rows <= 0 || cols*rows > maxTiles {
		return nil, false, fmt.Errorf("tile: DEM region requires %d tiles (limit %d)", cols*rows, maxTiles)
	}

	w := cols * tileSize
	h := rows * tileSize
	heights := make([]float32, w*h)
	nan := float32(math.NaN())
	for i := range heights {
		heights[i] = nan
	}

	n := 1 << uint(zoom)
	validSamples := 0
	anyFetched := false
	for ty := ty0; ty <= ty1; ty++ {
		if ty < 0 || ty >= n {
			continue
		}
		for tx := tx0; tx <= tx1; tx++ {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			wrappedX := ((tx % n) + n) % n
			id := ID{Z: zoom, X: wrappedX, Y: ty}
			var img image.Image
			var err error
			if opts.Loader != nil {
				img, err = opts.Loader.Fetch(ctx, opts.Source, id)
			} else {
				img, err = opts.Source.Tile(ctx, id)
			}
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, false, err
			}
			if img == nil {
				continue
			}
			anyFetched = true
			validSamples += decodeDEMTileInto(heights, w, (tx-tx0)*tileSize, (ty-ty0)*tileSize, tileSize, img, opts.Encoding)
		}
	}
	if validSamples == 0 {
		return nil, !anyFetched, ErrNotFound
	}
	return &DEMGrid{
		Zoom:        zoom,
		TileSize:    tileSize,
		OriginX:     tx0 * tileSize,
		OriginY:     ty0 * tileSize,
		Width:       w,
		Height:      h,
		Attribution: attribution,
		heights:     heights,
	}, false, nil
}

func decodeDEMTileInto(dst []float32, stride, dstX, dstY, tileSize int, img image.Image, enc DEMEncoding) int {
	b := img.Bounds()
	iw, ih := b.Dx(), b.Dy()
	if iw <= 0 || ih <= 0 {
		return 0
	}
	valid := 0
	nrgbaImg, isNRGBA := img.(*image.NRGBA)
	rgbaImg, isRGBA := img.(*image.RGBA)

	for py := 0; py < tileSize; py++ {
		sy := b.Min.Y + py*ih/tileSize
		rowOff := (dstY + py) * stride
		for px := 0; px < tileSize; px++ {
			sx := b.Min.X + px*iw/tileSize
			var c color.NRGBA
			switch {
			case isNRGBA:
				c = nrgbaImg.NRGBAAt(sx, sy)
			case isRGBA:
				rc := rgbaImg.RGBAAt(sx, sy)
				if rc.A == 0xff {
					c = color.NRGBA{R: rc.R, G: rc.G, B: rc.B, A: 0xff}
				} else if rc.A > 0 {
					a := uint32(rc.A)
					c = color.NRGBA{
						R: uint8((uint32(rc.R)*255 + a/2) / a),
						G: uint8((uint32(rc.G)*255 + a/2) / a),
						B: uint8((uint32(rc.B)*255 + a/2) / a),
						A: rc.A,
					}
				}
			default:
				c = color.NRGBAModel.Convert(img.At(sx, sy)).(color.NRGBA)
			}
			if m, ok := DecodeDEMPixel(c, enc); ok {
				dst[rowOff+dstX+px] = float32(m)
				valid++
			}
		}
	}
	return valid
}

// Sample bilinearly interpolates elevation in meters at (lat, lng).
// Coordinates outside the grid or over missing/nodata pixels return ok == false.
func (g *DEMGrid) Sample(lat, lng float64) (meters float64, ok bool) {
	if g == nil || g.Width <= 0 || g.Height <= 0 || len(g.heights) < g.Width*g.Height {
		return 0, false
	}
	if math.IsNaN(lat) || math.IsNaN(lng) || math.IsInf(lat, 0) || math.IsInf(lng, 0) || math.Abs(lat) > 85.05113 || math.Abs(lng) > 180 {
		return 0, false
	}
	wx, wy, _ := Project(lat, lng, g.Zoom, g.TileSize)
	if wx < float64(g.OriginX) || wx > float64(g.OriginX+g.Width) || wy < float64(g.OriginY) || wy > float64(g.OriginY+g.Height) {
		return 0, false
	}
	fx := max(0, min(float64(g.Width-1), wx-float64(g.OriginX)-0.5))
	fy := max(0, min(float64(g.Height-1), wy-float64(g.OriginY)-0.5))
	x0 := int(math.Floor(fx))
	y0 := int(math.Floor(fy))
	x1 := min(x0+1, g.Width-1)
	y1 := min(y0+1, g.Height-1)
	tx := fx - float64(x0)
	ty := fy - float64(y0)

	samples := [4]struct {
		h float32
		w float64
	}{
		{g.heights[y0*g.Width+x0], (1 - tx) * (1 - ty)},
		{g.heights[y0*g.Width+x1], tx * (1 - ty)},
		{g.heights[y1*g.Width+x0], (1 - tx) * ty},
		{g.heights[y1*g.Width+x1], tx * ty},
	}
	var sum, wsum float64
	for _, s := range samples {
		v := float64(s.h)
		if !math.IsNaN(v) && !math.IsInf(v, 0) && s.w > 0 {
			sum += v * s.w
			wsum += s.w
		}
	}
	if wsum <= 0 {
		// Fall back to nearest corner when exact texel hit has zero weight on valid neighbors.
		for _, s := range samples {
			v := float64(s.h)
			if !math.IsNaN(v) && !math.IsInf(v, 0) {
				return v, true
			}
		}
		return 0, false
	}
	return sum / wsum, true
}

func validDEMBounds(south, west, north, east float64) bool {
	for _, v := range []float64{south, west, north, east} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return south < north && west < east && math.Abs(south) <= 85.05113 && math.Abs(north) <= 85.05113 && math.Abs(west) <= 180 && math.Abs(east) <= 180
}

func demTileRange(south, west, north, east float64, zoom, tileSize int) (tx0, ty0, tx1, ty1 int) {
	x0, y0, _ := Project(north, west, zoom, tileSize)
	x1, y1, _ := Project(south, east, zoom, tileSize)
	n := (1 << uint(zoom)) - 1
	// Include a 2-pixel bilinear guard margin on every side, clamped to the
	// non-antimeridian world grid [0..n].
	tx0 = max(0, min(n, floorDiv(int(math.Floor(x0-2)), tileSize)))
	tx1 = max(0, min(n, floorDiv(int(math.Floor(x1+2)), tileSize)))
	ty0 = max(0, min(n, floorDiv(int(math.Floor(y0-2)), tileSize)))
	ty1 = max(0, min(n, floorDiv(int(math.Floor(y1+2)), tileSize)))
	return tx0, ty0, tx1, ty1
}
