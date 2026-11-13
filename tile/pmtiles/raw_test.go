package pmtiles

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nimbleterminal.dev/ntmaps/tile"
)

func TestRawMVTArchives(t *testing.T) {
	id := tile.ID{}
	// A small protobuf payload. The archive reader does not interpret geometry.
	payload := []byte{0x1a, 0x07, 0x0a, 0x05, 'w', 'a', 't', 'e', 'r'}
	for _, compression := range []uint8{CompressionNone, CompressionGzip} {
		data := buildArchive(t, map[tile.ID][]byte{id: payload}, fixture{tileType: TypeMVT, tileCompress: compression})
		a, err := NewRaw(bytes.NewReader(data), Options{})
		if err != nil {
			t.Fatal(err)
		}
		check := func(a *RawArchive) {
			t.Helper()
			got, err := a.ReadTileRaw(context.Background(), id)
			if err != nil || !bytes.Equal(got, payload) || a.Header().TileType != TypeMVT {
				t.Fatalf("%x %v", got, err)
			}
			if _, ok := any(a).(tile.Source); ok {
				t.Fatal("raw archive implements raster Source")
			}
			if _, ok := any(a).(tile.DataSource); ok {
				t.Fatal("raw archive implements raster DataSource")
			}
			if _, err := a.Metadata(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := a.ReadTileRaw(ctx, id); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if _, err := a.ReadTileRaw(context.Background(), tile.ID{Z: 1}); !errors.Is(err, tile.ErrNotFound) {
				t.Fatal(err)
			}
		}
		check(a)
		path := filepath.Join(t.TempDir(), "vector.pmtiles")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		local, err := OpenRaw(path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		check(local)
		local.Close()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.ServeContent(w, r, "vector.pmtiles", time.Time{}, bytes.NewReader(data))
		}))
		remote, err := OpenRawURL(server.URL, server.Client(), "test", Options{})
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		check(remote)
		remote.Close()
		server.Close()
		limited, err := NewRaw(bytes.NewReader(data), Options{MaxTileBytes: 1})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := limited.ReadTileRaw(context.Background(), id); !errors.Is(err, ErrTooLarge) {
			t.Fatal("raw read limit", err)
		}
	}
}

type rawRoundTripFunc func(*http.Request) (*http.Response, error)

func (f rawRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type unreadBody struct {
	reads  int
	closed bool
}

func (b *unreadBody) Read([]byte) (int, error) { b.reads++; return 0, io.ErrUnexpectedEOF }
func (b *unreadBody) Close() error             { b.closed = true; return nil }

func TestRangeFailureDoesNotReadBody(t *testing.T) {
	for _, status := range []int{200, 403, 404, 416, 500} {
		body := &unreadBody{}
		client := &http.Client{Transport: rawRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Range") != "bytes=0-126" {
				t.Error("range", r.Header.Get("Range"))
			}
			return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: body, Header: make(http.Header)}, nil
		})}
		if _, err := OpenRawURL("https://example.invalid/archive.pmtiles", client, "test", Options{}); err == nil {
			t.Fatal("bad HTTP status accepted")
		}
		if body.reads != 0 || !body.closed {
			t.Fatalf("status %d read body %d times, closed=%v", status, body.reads, body.closed)
		}
	}
}
