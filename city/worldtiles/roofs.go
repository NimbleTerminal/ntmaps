package worldtiles

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"io"
	"math"
	"slices"
)

// Roof sidecar rule: a row is used only when it has at least roofMinPixels
// pixels and a vegetation index below roofMaxNDVI, and only for buildings
// lower than roofMaxHeightM; everything else takes the cell's fallback
// colour (fallbackRoof), or the default colours where it has none.
const (
	roofMinPixels  = 4
	roofMaxNDVI    = 0.3
	roofMaxHeightM = 50.0
)

// roofFallbackMinSampled is how many of a cell's footprints must be
// coloured from a row for the cell to have a fallback roof colour.
const roofFallbackMinSampled = 50

// RoofColor is a sampled roof colour in sRGB.
type RoofColor struct{ R, G, B uint8 }

// Roofs maps an Overture building id to its sampled roof colour.
type Roofs map[string]RoofColor

// roofRow is one ndjson line of the sidecar; other fields are ignored.
type roofRow struct {
	ID   string  `json:"id"`
	RGB  []int   `json:"rgb"`
	NPix int     `json:"npix"`
	NDVI float64 `json:"ndvi"`
}

// ReadRoofs reads the plain ndjson roof sidecar from r (the caller removes any
// gzip layer). Blank lines are skipped. It returns the rows that pass the
// npix/ndvi rule and the number of well-formed rows skipped by it.
func ReadRoofs(r io.Reader) (Roofs, int, error) {
	rs := Roofs{}
	skipped := 0
	br := bufio.NewReader(r)
	for line := 1; ; line++ {
		b, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, 0, fmt.Errorf("worldtiles: roofs: line %d: %w", line, err)
		}
		if b = bytes.TrimSpace(b); len(b) > 0 {
			var row roofRow
			if jerr := json.Unmarshal(b, &row); jerr != nil {
				return nil, 0, fmt.Errorf("worldtiles: roofs: line %d: %w", line, jerr)
			}
			if len(row.RGB) != 3 {
				return nil, 0, fmt.Errorf("worldtiles: roofs: line %d: rgb has %d values, want 3", line, len(row.RGB))
			}
			for _, v := range row.RGB {
				if v < 0 || v > 255 {
					return nil, 0, fmt.Errorf("worldtiles: roofs: line %d: rgb value %d outside 0-255", line, v)
				}
			}
			if row.NPix >= roofMinPixels && row.NDVI < roofMaxNDVI {
				rs[row.ID] = RoofColor{uint8(row.RGB[0]), uint8(row.RGB[1]), uint8(row.RGB[2])}
			} else {
				skipped++
			}
		}
		if err != nil { // io.EOF after the final line
			return rs, skipped, nil
		}
	}
}

// DefaultColors returns the mesher's default roof and wall colours.
func DefaultColors() (roof, wall color.RGBA) {
	return color.RGBA{208, 206, 198, 255}, color.RGBA{178, 176, 168, 255}
}

// Colors returns the roof and wall colours for a building. It looks up id,
// then parentID; sampled reports whether a sidecar row was used. Buildings
// roofMaxHeightM or taller, and buildings with no row, get the defaults.
func (rs Roofs) Colors(id, parentID string, heightM float64) (roof, wall color.RGBA, sampled bool) {
	if heightM < roofMaxHeightM {
		c, ok := rs[id]
		if !ok && parentID != "" {
			c, ok = rs[parentID]
		}
		if ok {
			roof, wall = c.colors()
			return roof, wall, true
		}
	}
	roof, wall = DefaultColors()
	return roof, wall, false
}

// colors returns c as an opaque roof colour and the wall derived from it.
func (c RoofColor) colors() (roof, wall color.RGBA) {
	return color.RGBA{c.R, c.G, c.B, 255}, wallFromRoof(c)
}

// fallbackRoof returns the roof colour a cell gives its footprints with no
// sampled colour: the median of the sampled roof colours, channel by
// channel, the lower of the two middle values for an even count, so it is
// one of the channel's values whatever their order. ok is false when fewer
// than roofFallbackMinSampled were sampled.
func fallbackRoof(sampled []RoofColor) (c RoofColor, ok bool) {
	if len(sampled) < roofFallbackMinSampled {
		return RoofColor{}, false
	}
	median := func(channel func(RoofColor) uint8) uint8 {
		vs := make([]uint8, len(sampled))
		for i, s := range sampled {
			vs[i] = channel(s)
		}
		slices.Sort(vs)
		return vs[(len(vs)-1)/2]
	}
	return RoofColor{
		R: median(func(c RoofColor) uint8 { return c.R }),
		G: median(func(c RoofColor) uint8 { return c.G }),
		B: median(func(c RoofColor) uint8 { return c.B }),
	}, true
}

// wallFromRoof derives a wall colour from a sampled roof colour:
// 0.85 × (0.5 × roof + 0.5 × (0.60, 0.56, 0.52)) on sRGB values in 0–1.
func wallFromRoof(c RoofColor) color.RGBA {
	base := [3]float64{0.60, 0.56, 0.52}
	in := [3]uint8{c.R, c.G, c.B}
	var out [3]uint8
	for i := range out {
		v := 0.85 * (0.5*float64(in[i])/255 + 0.5*base[i])
		out[i] = uint8(math.Round(v * 255))
	}
	return color.RGBA{out[0], out[1], out[2], 255}
}
