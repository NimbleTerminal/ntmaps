package pmtiles

import (
	"context"
	"io"
	"net/http"
	"os"

	"nimbleterminal.dev/ntmaps/tile"
)

// RawArchive reads encoded raster or MVT tiles without interpreting their
// contents. It deliberately does not implement tile.Source or tile.DataSource:
// MVT bytes must pass through a vector renderer before entering the image cache.
// Reads use the same compression, size limits, and directory cache as Archive.
type RawArchive struct{ archive *Archive }

// NewRaw opens raster or MVT data from a ReaderAt. The caller owns r.
func NewRaw(r io.ReaderAt, o Options) (*RawArchive, error) {
	a, err := newArchive(r, o, true)
	if err != nil {
		return nil, err
	}
	return &RawArchive{archive: a}, nil
}

// OpenRaw opens a local raster or MVT archive. Close releases the file.
func OpenRaw(path string, o Options) (*RawArchive, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	a, err := NewRaw(f, o)
	if err != nil {
		f.Close()
		return nil, err
	}
	a.archive.closer = f
	return a, nil
}

// OpenRawURL opens a raster or MVT archive using HTTP Range requests.
// A custom client can set request timeouts. userAgent is omitted in browsers.
func OpenRawURL(url string, client *http.Client, userAgent string, o Options) (*RawArchive, error) {
	return NewRaw(&httpReaderAt{url: url, client: client, ua: userAgent}, o)
}

// ReadTileRaw returns a tile after undoing archive compression. MVT bytes are
// protobuf, not an image. The returned buffer belongs to the caller.
func (a *RawArchive) ReadTileRaw(ctx context.Context, id tile.ID) ([]byte, error) {
	return a.archive.TileData(ctx, id)
}

// Header returns the header, including TileType and TileCompression.
func (a *RawArchive) Header() Header { return a.archive.Header() }

// Metadata returns decompressed archive JSON, including vector_layers if present.
func (a *RawArchive) Metadata() ([]byte, error) { return a.archive.Metadata() }

// Bounds returns the declared geographic extent.
func (a *RawArchive) Bounds() (south, west, north, east float64) { return a.archive.Bounds() }

// Close releases the underlying file, if any.
func (a *RawArchive) Close() error { return a.archive.Close() }
