// Package geoid gives the height of mean sea level above the WGS84
// ellipsoid, from the EGM96 15-arc-minute grid.
//
// A height from a source that measures above mean sea level (a DEM, a
// building's stated elevation) becomes an ellipsoidal height by adding
// Height at the same place.
//
// The grid is egm96_15.bin. It is converted from
// https://download.osgeo.org/proj/vdatum/egm96_15/egm96_15.gtx (NGA EGM96
// data, public domain). The source is big-endian: a 40-byte header, then
// 721 rows x 1440 columns of float32 metres, rows south to north, from
// latitude -90 and longitude -180 at 0.25 degree steps. The conversion
// rotates the columns to start at longitude 0 and writes little-endian
// int16 centimetres: row 0 is latitude -90, column 0 is longitude 0, and
// there is no repeated 360 degree column (2,076,480 bytes).
package geoid

import (
	_ "embed"
	"math"
)

const (
	rows = 721
	cols = 1440
	step = 0.25
)

//go:embed egm96_15.bin
var grid []byte

// at returns the grid value in metres. The column wraps around.
func at(row, col int) float64 {
	i := 2 * (row*cols + col%cols)
	return float64(int16(uint16(grid[i])|uint16(grid[i+1])<<8)) / 100
}

// Height returns the EGM96 geoid height above the WGS84 ellipsoid in
// metres at the given latitude and longitude in degrees, interpolated
// bilinearly. Longitude wraps; latitude is clamped to [-90, 90]. A NaN or
// infinite input returns 0.
func Height(lat, lon float64) float64 {
	if math.IsNaN(lat) || math.IsInf(lat, 0) || math.IsNaN(lon) || math.IsInf(lon, 0) {
		return 0
	}
	lat = math.Max(-90, math.Min(90, lat))
	lon = math.Mod(lon, 360)
	if lon < 0 {
		lon += 360
	}
	y := (lat + 90) / step
	x := lon / step
	r := math.Min(math.Floor(y), rows-2) // keep r+1 inside the grid at lat 90
	c := math.Floor(x)
	fy, fx := y-r, x-c
	r0, c0 := int(r), int(c)
	top := at(r0, c0)*(1-fx) + at(r0, c0+1)*fx
	bot := at(r0+1, c0)*(1-fx) + at(r0+1, c0+1)*fx
	return top*(1-fy) + bot*fy
}
