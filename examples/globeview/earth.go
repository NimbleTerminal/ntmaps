// ntmaps - Copyright (c) 2026 Neomantra Corp.

package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"math"
	"time"
)

// The pictures wrapped round the globe, each 1,024 by 512 pixels in plain
// latitude and longitude: 180° W at the left edge, 90° N at the top.
// earth/SOURCE.md says where they came from and how to bake them again.
var (
	//go:embed earth/toon-dusk.png
	duskPNG []byte
	//go:embed earth/toon-day.png
	dayPNG []byte
	//go:embed earth/toon-lights.png
	lightsPNG []byte
)

// palette numbers the surfaces the globe can wear; e changes it.
type palette int

// The bundled surfaces, in order.
const (
	paletteDusk palette = iota
	paletteDay
)

// maxPixels bounds a picture handed in from outside, before it is decoded.
const maxPixels = 16 << 20

// pictureFile is an encoded PNG and what to call it.
type pictureFile struct {
	name string
	data []byte
}

// earth holds the decoded pictures: one surface or more, each with a name,
// and the city lights, which are transparent wherever there is no city.
type earth struct {
	surface []*image.NRGBA
	names   []string
	lights  *image.NRGBA
}

func decodeNRGBA(f pictureFile) (*image.NRGBA, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(f.data))
	if err != nil {
		return nil, fmt.Errorf("%s: not a PNG picture: %w", f.name, err)
	}
	if cfg.Width < 2 || cfg.Height < 1 || cfg.Width*cfg.Height > maxPixels {
		return nil, fmt.Errorf("%s: %d by %d pixels is outside what the globe takes (up to %d pixels)", f.name, cfg.Width, cfg.Height, maxPixels)
	}
	src, err := png.Decode(bytes.NewReader(f.data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.name, err)
	}
	out := image.NewNRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	draw.Draw(out, out.Bounds(), src, src.Bounds().Min, draw.Src)
	return out, nil
}

// bundled are the pictures built into the program.
func bundled() (surfaces []pictureFile, lights pictureFile) {
	return []pictureFile{{"dusk", duskPNG}, {"day", dayPNG}}, pictureFile{"lights", lightsPNG}
}

// loadEarth decodes the bundled pictures.
func loadEarth() (*earth, error) { return newEarth(bundled()) }

// newEarth decodes surfaces and lights, which must all be one size so that
// they line up: whole-Earth pictures in plain latitude and longitude, such
// as the overviews the recipes/earth jobs bake.
func newEarth(surfaces []pictureFile, lights pictureFile) (*earth, error) {
	if len(surfaces) == 0 {
		return nil, fmt.Errorf("no surface picture")
	}
	e := &earth{}
	var err error
	if e.lights, err = decodeNRGBA(lights); err != nil {
		return nil, err
	}
	size := e.lights.Bounds()
	for _, f := range surfaces {
		s, err := decodeNRGBA(f)
		if err != nil {
			return nil, err
		}
		if s.Bounds() != size {
			return nil, fmt.Errorf("the %s surface is %d by %d and the lights are %d by %d: they must line up, so give both at one size",
				f.name, s.Bounds().Dx(), s.Bounds().Dy(), size.Dx(), size.Dy())
		}
		e.surface = append(e.surface, s)
		e.names = append(e.names, f.name)
	}
	return e, nil
}

// subsolar returns the point of the Earth the sun is straight above at t:
// its latitude and east longitude in degrees. It is the low-precision
// formula of the Astronomical Almanac, good to about a hundredth of a
// degree for a century either side of 2000, which is far finer than a
// picture of the whole Earth can show.
func subsolar(t time.Time) (lat, lon float64) {
	// Days, and fractions of one, since noon UTC on 1 January 2000.
	n := float64(t.Unix()-946728000) / 86400
	rad := math.Pi / 180
	mean := math.Mod(280.460+0.9856474*n, 360)
	anomaly := math.Mod(357.528+0.9856003*n, 360) * rad
	ecliptic := (mean + 1.915*math.Sin(anomaly) + 0.020*math.Sin(2*anomaly)) * rad
	tilt := (23.439 - 0.0000004*n) * rad
	lat = math.Asin(math.Sin(tilt)*math.Sin(ecliptic)) / rad
	rightAscension := math.Atan2(math.Cos(tilt)*math.Sin(ecliptic), math.Cos(ecliptic)) / rad
	// Where Greenwich is turned to: sidereal time, in degrees.
	greenwich := math.Mod(280.46061837+360.98564736629*n, 360)
	lon = math.Mod(rightAscension-greenwich, 360)
	if lon > 180 {
		lon -= 360
	} else if lon < -180 {
		lon += 360
	}
	return lat, lon
}

const (
	// nightShade is how bright the surface stays where the sun is down.
	nightShade = 0.34
	// twilight is half the width of the band between day and night, as
	// the sine of the sun's height: about seven degrees either side.
	twilight = 0.12
)

// daylight is how much of full day a place has, 0 to 1, from the sine of
// the sun's height above its horizon.
func daylight(sinHeight float64) float64 {
	d := (sinHeight + twilight) / (2 * twilight)
	d = max(0, min(1, d))
	return d * d * (3 - 2*d)
}

// compose is the picture for the globe with the sun above sunLat, sunLon:
// the surface in full color by day and shaded by night, and, when lights
// is not nil, the city lights where it is night and only there. Nothing
// else lights the globe, so the picture is the whole look.
func compose(surface, lights *image.NRGBA, sunLat, sunLon float64) *image.RGBA {
	b := surface.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	rad := math.Pi / 180
	sinSun, cosSun := math.Sin(sunLat*rad), math.Cos(sunLat*rad)
	// The cosine of each column's longitude from the sun's.
	across := make([]float64, w)
	for x := range across {
		lon := (float64(x)+0.5)/float64(w)*360 - 180
		across[x] = math.Cos((lon - sunLon) * rad)
	}
	for y := range h {
		lat := 90 - (float64(y)+0.5)/float64(h)*180
		sinLat, cosLat := math.Sin(lat*rad), math.Cos(lat*rad)
		src := surface.Pix[y*surface.Stride:]
		dst := out.Pix[y*out.Stride:]
		var lit []uint8
		if lights != nil {
			lit = lights.Pix[y*lights.Stride:]
		}
		for x := range w {
			day := daylight(sinSun*sinLat + cosSun*cosLat*across[x])
			shade := nightShade + (1-nightShade)*day
			r, g, bl := float64(src[4*x])*shade, float64(src[4*x+1])*shade, float64(src[4*x+2])*shade
			if lit != nil && lit[4*x+3] != 0 && day < 1 {
				a := float64(lit[4*x+3]) / 255 * (1 - day)
				r += (float64(lit[4*x]) - r) * a
				g += (float64(lit[4*x+1]) - g) * a
				bl += (float64(lit[4*x+2]) - bl) * a
			}
			dst[4*x], dst[4*x+1], dst[4*x+2], dst[4*x+3] = uint8(r+0.5), uint8(g+0.5), uint8(bl+0.5), 255
		}
	}
	return out
}
