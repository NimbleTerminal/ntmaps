package tile

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCartoSendsTheKeyWithEveryTile(t *testing.T) {
	for _, tc := range []struct {
		p    Provider
		want string
	}{
		{CartoLight("k1"), "https://b.basemaps.cartocdn.com/light_all/1/0/1.png?key=k1"},
		{CartoDark("k1"), "https://b.basemaps.cartocdn.com/dark_all/1/0/1.png?key=k1"},
		// A key is data: it can neither add a parameter nor be read as part
		// of the URL template.
		{CartoLight("a&b={z}"), "https://b.basemaps.cartocdn.com/light_all/1/0/1.png?key=a%26b%3D%7Bz%7D"},
	} {
		if got := tc.p.TileURL(1, 0, 1); got != tc.want {
			t.Errorf("TileURL = %q, want %q", got, tc.want)
		}
	}
}

// Without a key CARTO answers 200 with a blank tile stamped "API KEY
// REQUIRED", so the missing key has to be caught before asking.
func TestCartoWithoutAKeyIsAnErrorAndFetchesNothing(t *testing.T) {
	for _, p := range []Provider{CartoLight(""), CartoDark(""), CartoLight(" \n")} {
		p.Client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Errorf("%s: fetched %s", p.Name, r.URL)
			return nil, errors.New("unexpected request")
		})}
		if !Fetchable(p) {
			t.Errorf("%s: a source missing its key must report it, not draw the placeholder in silence", p.Name)
		}
		err := NewLoader(Options{}).FetchAll(context.Background(), p, []ID{{1, 0, 0}, {1, 1, 0}}, nil)
		if !errors.Is(err, ErrKeyRequired) {
			t.Errorf("%s: FetchAll returned %v, want ErrKeyRequired", p.Name, err)
		}
		if err == nil || !strings.Contains(err.Error(), "https://carto.com/basemaps/apikey") {
			t.Errorf("%s: error %v does not say where to get a key", p.Name, err)
		}
	}
}

// Fetch errors reach the screen: the map widget shows them in place of the
// map.
func TestCartoKeyStaysOutOfErrors(t *testing.T) {
	const key = "s3cret"
	respond := func(status int, body io.Reader) roundTripFunc {
		return func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("key") != key {
				t.Errorf("request %s carries no key", r.URL)
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(body), Request: r}, nil
		}
	}
	for name, rt := range map[string]roundTripFunc{
		"refused": respond(http.StatusForbidden, strings.NewReader("")),
		"cut off": respond(http.StatusOK, io.MultiReader(strings.NewReader("x"), failingReader{})),
		"no network": func(*http.Request) (*http.Response, error) {
			return nil, errors.New("no route to host")
		},
	} {
		p := CartoLight(key)
		p.Client = &http.Client{Transport: rt}
		_, err := p.TileData(context.Background(), ID{1, 0, 0})
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if strings.Contains(err.Error(), key) {
			t.Errorf("%s: error shows the key: %v", name, err)
		}
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

// Up to v0.9.0 the sources were named carto-light and carto-dark and cached
// stamped tiles on disk under those names. A map given a key must not show
// them.
func TestCartoDoesNotReuseTilesCachedWithoutAKey(t *testing.T) {
	if got := CartoLight("k").Name; got == "carto-light" {
		t.Errorf("CartoLight is still named %q", got)
	}
	if got := CartoDark("k").Name; got == "carto-dark" {
		t.Errorf("CartoDark is still named %q", got)
	}
}
