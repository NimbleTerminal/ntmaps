// Package tiles3d holds what the 3D Tiles viewer needs beyond nt3d's own
// packages: the bundled Stamford sample tileset, and opening a tileset named
// on the command line. Reading tilesets is nt3d/tiles3d, and streaming them
// into a scene is nt3d/tiles3d/scene.
package tiles3d

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	nt3dgeo "nimbleterminal.dev/nt3d/geo"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	"nimbleterminal.dev/ntmaps/city"
)

// SampleFrame is the east-north-up frame the bundled sample is drawn in:
// SampleOrigin, as nt3d/geo writes it.
func SampleFrame() nt3dgeo.ENU {
	return nt3dgeo.ENU{Origin: nt3dgeo.Geodetic{Lat: SampleOrigin.Lat, Lon: SampleOrigin.Lon, Height: SampleOrigin.Height}}
}

// NTCloudTilesetURL resolves a named NTCloud 3D Tileset ID against a /v1/geo
// service root (<baseURL>/3dtiles/<id>/tileset.json), rejecting path traversal
// or URL metacharacters in id.
func NTCloudTilesetURL(baseURL, id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || id == "." || id == ".." {
		return "", fmt.Errorf("invalid tileset id %q", id)
	}
	for _, r := range id {
		if r == '/' || r == '\\' || r == '?' || r == '#' || unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return "", fmt.Errorf("invalid tileset id %q", id)
		}
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = city.NTCloudBaseURL
	}
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/3dtiles/" + url.PathEscape(id) + "/tileset.json", nil
}

// OpenTarget returns how to fetch the tileset target names, and the URI of
// its tileset.json: an http or https URL, a path to a tileset.json, or a
// directory holding one. Requests to a server carry userAgent, and token as
// a bearer token only to https on the tileset's own host.
func OpenTarget(target, userAgent, token string) (nt3dtiles3d.Fetcher, string, error) {
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		bearer := nt3dtiles3d.Bearer(token, target)
		return &nt3dtiles3d.HTTP{Prepare: func(r *http.Request) {
			if userAgent != "" {
				r.Header.Set("User-Agent", userAgent)
			}
			bearer(r)
		}}, target, nil
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, "", err
	}
	dir, name := filepath.Dir(target), filepath.Base(target)
	if info.IsDir() {
		dir, name = target, "tileset.json"
	}
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		return nil, "", fmt.Errorf("no tileset at %s: %w", filepath.Join(dir, name), err)
	}
	return nt3dtiles3d.FS(os.DirFS(dir)), name, nil
}
