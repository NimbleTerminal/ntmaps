package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nimbleterminal.dev/ntmaps/city/worldtiles"
)

// extractMargin is how far, in degrees, past a bake cell's edges extract
// rows are loaded, so a building's parts and its outline meet when they
// lie on both sides of an edge.
const extractMargin = 0.05

// extractSpan is the 1° cells, by the longitude and latitude of their
// west and south edges, that overlap cell grown by extractMargin.
func extractSpan(cell worldtiles.Tile) (lon0, lon1, lat0, lat1 int) {
	lon0 = max(-180, int(math.Floor(cell.West()-extractMargin)))
	lon1 = min(179, int(math.Ceil(cell.East()+extractMargin))-1)
	lat0 = max(-90, int(math.Floor(cell.South()-extractMargin)))
	lat1 = min(89, int(math.Ceil(cell.North()+extractMargin))-1)
	return lon0, lon1, lat0, lat1
}

// extractNames lists the extract files of the 1° cells from lon0 to lon1
// and lat0 to lat1, south row first.
func extractNames(lon0, lon1, lat0, lat1 int) []string {
	var names []string
	for lat := lat0; lat <= lat1; lat++ {
		for lon := lon0; lon <= lon1; lon++ {
			names = append(names, fmt.Sprintf("c_%d_%d.ndjson.gz", lon, lat))
		}
	}
	return names
}

// maxNeedsNamed is the most extract files extractNeeds names one by one.
const maxNeedsNamed = 32

// extractNeeds says which extract files in dir the bake cells need. Polar
// cells read nothing and are left out. The other cells of a box are a full
// grid (polar cells are whole rows at its top and bottom), and each one's
// span depends only on its column or its row, so together they need every
// 1° cell of one rectangle; past maxNeedsNamed files it is given as ranges.
func extractNeeds(dir string, cells []worldtiles.Tile) string {
	lon0, lon1, lat0, lat1 := 0, -1, 0, -1
	for _, c := range cells {
		if c.Polar() {
			continue
		}
		w, e, s, n := extractSpan(c)
		if lon1 < lon0 {
			lon0, lon1, lat0, lat1 = w, e, s, n
			continue
		}
		lon0, lon1, lat0, lat1 = min(lon0, w), max(lon1, e), min(lat0, s), max(lat1, n)
	}
	if lon1 < lon0 {
		return "0 extract files"
	}
	count := (lon1 - lon0 + 1) * (lat1 - lat0 + 1)
	if count > maxNeedsNamed {
		return fmt.Sprintf("%d extract files in %s: c_<lon>_<lat>.ndjson.gz for every lon from %d to %d and lat from %d to %d", count, dir, lon0, lon1, lat0, lat1)
	}
	return fmt.Sprintf("%d extract files in %s: %s", count, dir, strings.Join(extractNames(lon0, lon1, lat0, lat1), ", "))
}

// extractFiles lists the extract files overlapping cell grown by
// extractMargin: those that exist and those that do not.
func (b *baker) extractFiles(cell worldtiles.Tile) (present, absent []string, err error) {
	for _, name := range extractNames(extractSpan(cell)) {
		_, err := os.Stat(filepath.Join(b.extract, name))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			absent = append(absent, name)
		case err != nil:
			return present, absent, err
		default:
			present = append(present, name)
		}
	}
	return present, absent, nil
}

// load reads the extract files overlapping cell grown by extractMargin and
// keeps the rows whose box centre is inside that grown cell; files holds
// each file's read report. An empty file has no rows. Files that do not
// exist are listed in absent and, unless allowMissing, fail the cell before
// any file is read: the extract writes a file for every 1° cell it covers,
// so a missing one was not extracted.
func (b *baker) load(ctx context.Context, cell worldtiles.Tile) (features []worldtiles.Feature, files map[string]worldtiles.ReadReport, absent []string, err error) {
	present, absent, err := b.extractFiles(cell)
	if err != nil {
		return nil, nil, absent, err
	}
	if len(absent) > 0 && !b.allowMissing {
		return nil, nil, absent, fmt.Errorf("extract files missing from %s: %s; run the extract for them (or use -allow-missing if they are ocean)",
			b.extract, strings.Join(absent, ", "))
	}
	west, east := cell.West()-extractMargin, cell.East()+extractMargin
	south, north := cell.South()-extractMargin, cell.North()+extractMargin
	files = map[string]worldtiles.ReadReport{}
	for _, name := range present {
		path := filepath.Join(b.extract, name)
		f, err := os.Open(path)
		if err != nil {
			return nil, files, absent, err
		}
		rows := 0
		rep, err := readExtractFile(f, func(ft worldtiles.Feature) error {
			if rows++; rows%1024 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			if lat, lon := featureCentre(ft); lat >= south && lat < north && lon >= west && lon < east {
				features = append(features, ft)
			}
			return nil
		})
		f.Close()
		if err != nil {
			return nil, files, absent, fmt.Errorf("%s: %w", path, err)
		}
		files[name] = rep
	}
	return features, files, absent, nil
}

// readExtractFile reads one gzipped extract file. A file of zero bytes is
// a cell with no rows, as is a gzip of nothing.
func readExtractFile(r io.Reader, fn func(worldtiles.Feature) error) (worldtiles.ReadReport, error) {
	zr, err := gzip.NewReader(r)
	if errors.Is(err, io.EOF) {
		return worldtiles.ReadReport{}, nil
	}
	if err != nil {
		return worldtiles.ReadReport{}, err
	}
	defer zr.Close()
	return worldtiles.ReadExtract(zr, fn)
}

// roofsDir is where the roof colour sidecars of a release's extract are:
// <extract>/<release>/roofs, one per extract file, by the same name.
func roofsDir(extract string) string {
	return filepath.Join(extract, "roofs")
}

// eachSidecar calls fn, in sorted name order, with each roof sidecar in
// dir of the extract files names, opened; those that do not exist are
// skipped. An error naming the sidecar stops it.
func eachSidecar(dir string, names []string, fn func(name string, f *os.File) error) error {
	for _, name := range slices.Sorted(slices.Values(names)) {
		path := filepath.Join(dir, name)
		f, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err // a path error names the file
		}
		err = fn(name, f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// roofsHash builds Manifest.RoofsSHA256 one sidecar at a time, in sorted
// name order.
type roofsHash struct{ h hash.Hash }

// add hashes one sidecar: its name, a zero byte, then its bytes as stored.
func (rh *roofsHash) add(name string, r io.Reader) error {
	if rh.h == nil {
		rh.h = sha256.New()
	}
	rh.h.Write([]byte(name))
	rh.h.Write([]byte{0})
	_, err := io.Copy(rh.h, r)
	return err
}

// sum is the hex SHA-256 of the sidecars added, or "" when there were none.
func (rh *roofsHash) sum() string {
	if rh.h == nil {
		return ""
	}
	return hex.EncodeToString(rh.h.Sum(nil))
}

// roofsSHA256 is the Manifest.RoofsSHA256 of the roof sidecars in dir of
// the extract files names, read from disk without parsing them.
func roofsSHA256(dir string, names []string) (string, error) {
	var rh roofsHash
	err := eachSidecar(dir, names, func(name string, f *os.File) error { return rh.add(name, f) })
	return rh.sum(), err
}

// featureIDs is the ids a cell's colours are looked up by: each feature's
// id and its parent building's.
func featureIDs(features []worldtiles.Feature) map[string]bool {
	ids := make(map[string]bool, len(features))
	for _, f := range features {
		ids[f.ID] = true
		if f.BuildingID != "" {
			ids[f.BuildingID] = true
		}
	}
	return ids
}

// loadRoofs reads the roof sidecars in dir of the extract files names and
// merges the rows whose id is in keep (Overture ids are unique across
// files); a 1° sidecar holds far more rows than one cell uses. It returns
// the names of the sidecars it read and their Manifest.RoofsSHA256, hashed
// from all the bytes it parsed. A sidecar that does not exist leaves its
// buildings in the default colours; one that does not read is an error
// naming it.
func loadRoofs(dir string, names []string, keep map[string]bool) (roofs worldtiles.Roofs, read []string, sum string, err error) {
	var rh roofsHash
	err = eachSidecar(dir, names, func(name string, f *os.File) error {
		data, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		if err := rh.add(name, bytes.NewReader(data)); err != nil {
			return err
		}
		rows, err := readRoofsFile(bytes.NewReader(data))
		if err != nil {
			return err
		}
		if roofs == nil {
			roofs = worldtiles.Roofs{}
		}
		for id, c := range rows {
			if keep[id] {
				roofs[id] = c
			}
		}
		read = append(read, name)
		return nil
	})
	if err != nil {
		return nil, nil, "", err
	}
	return roofs, read, rh.sum(), nil
}

// readRoofsFile reads one gzipped roof sidecar: the rows ReadRoofs keeps.
// A file of zero bytes has no rows, as does a gzip of nothing.
func readRoofsFile(r io.Reader) (worldtiles.Roofs, error) {
	zr, err := gzip.NewReader(r)
	if errors.Is(err, io.EOF) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	roofs, _, err := worldtiles.ReadRoofs(zr)
	return roofs, err
}

// featureCentre is the middle of the bounding box of a feature's outer
// rings.
func featureCentre(f worldtiles.Feature) (lat, lon float64) {
	minLat, maxLat := math.Inf(1), math.Inf(-1)
	minLon, maxLon := math.Inf(1), math.Inf(-1)
	for _, poly := range f.Polygons {
		for _, p := range poly[0] {
			minLat, maxLat = min(minLat, p.Lat), max(maxLat, p.Lat)
			minLon, maxLon = min(minLon, p.Lon), max(maxLon, p.Lon)
		}
	}
	return (minLat + maxLat) / 2, (minLon + maxLon) / 2
}
