package georef

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
)

// ReadPairs reads control point pairs from text, one pair a line:
//
//	# x y z in the capture's frame, then latitude, longitude, ellipsoidal height
//	12.5 -3.0 0.8   40.757012 -73.986195 -17.2
//
// Numbers are separated by spaces, tabs or commas. Blank lines and lines
// beginning with # are skipped, as is anything after a # on a line.
func ReadPairs(r io.Reader) ([]Pair, error) {
	var pairs []Pair
	sc := bufio.NewScanner(io.LimitReader(r, maxFileBytes))
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for line := 1; sc.Scan(); line++ {
		text := sc.Text()
		if i := strings.IndexByte(text, '#'); i >= 0 {
			text = text[:i]
		}
		fields := strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' || r == '\r' })
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 6 {
			return nil, fmt.Errorf("georef: pairs line %d: %d numbers, want x y z latitude longitude height", line, len(fields))
		}
		var v [6]float64
		for i, f := range fields {
			n, err := strconv.ParseFloat(f, 64)
			if err != nil || !finite(n) {
				return nil, fmt.Errorf("georef: pairs line %d: %q is not a number", line, f)
			}
			v[i] = n
		}
		p := Pair{Local: [3]float64{v[0], v[1], v[2]}, Geodetic: city.Geodetic{Lat: v[3], Lon: v[4], Height: v[5]}}
		if !p.Geodetic.Valid() {
			return nil, fmt.Errorf("georef: pairs line %d: %v, %v, %v is not a place", line, v[3], v[4], v[5])
		}
		if len(pairs) >= maxControlPoints {
			return nil, fmt.Errorf("georef: more than %d pairs", maxControlPoints)
		}
		pairs = append(pairs, p)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("georef: pairs: %w", err)
	}
	return pairs, nil
}
