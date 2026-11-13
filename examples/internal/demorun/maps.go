package demorun

import (
	"os"
	"runtime"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/geocode"
	"nimbleterminal.dev/ntmaps/tile"
)

// UserAgent identifies the interactive examples to their selected services.
const UserAgent = "ntmaps-examples/0.6.1 (+https://github.com/NimbleTerminal/ntmaps)"

// OpenStreetMap opts the interactive examples into the public tile service.
// Keep map prefetch disabled with this provider.
func OpenStreetMap() tile.Provider {
	p := tile.OpenStreetMap()
	p.UserAgent = UserAgent
	return p
}

// Geocoder is the shared geocoder used by the examples.
var Geocoder geocode.Geocoder = cloudGeocoder(GeoURL())

// GeoURL returns the configured service root, ending in /v1/geo.
func GeoURL() string {
	if value := os.Getenv("NTMAPS_GEO_URL"); value != "" {
		return value
	}
	return city.NTCloudBaseURL
}

// GeoToken reads optional native credentials. Browser builds do not load tokens
// from the environment; anonymous requests use the public service.
func GeoToken() string {
	if runtime.GOOS == "js" {
		return ""
	}
	return os.Getenv("NTCLOUD_TOKEN")
}

func cloudGeocoder(baseURL string) *geocode.NTCloud {
	endpoint := os.Getenv("NTMAPS_GEOCODER_URL")
	if endpoint == "" {
		endpoint = os.Getenv("GLOSS_GEOCODER")
	}
	if endpoint == "" {
		endpoint = strings.TrimRight(baseURL, "/") + "/search"
	}
	return &geocode.NTCloud{Endpoint: endpoint, Token: GeoToken(), UserAgent: UserAgent}
}

// ConfigureGeo applies the -geo-url service root before creating a model.
// Full search URL environment overrides take precedence for geocoding only.
func ConfigureGeo(baseURL string) { Geocoder = cloudGeocoder(baseURL) }

// NeighborhoodClient configures cached neighborhood downloads.
func NeighborhoodClient(baseURL string) city.Client {
	return city.NewNTCloudClient(baseURL, GeoToken())
}
