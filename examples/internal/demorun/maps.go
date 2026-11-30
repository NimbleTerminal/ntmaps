package demorun

import (
	"net/url"
	"os"
	"runtime"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/geocode"
	"nimbleterminal.dev/ntmaps/internal/geohttp"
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

func cloudGeocoder(baseURL string) geocode.Geocoder {
	endpoint := os.Getenv("NTMAPS_GEOCODER_URL")
	if endpoint == "" {
		endpoint = os.Getenv("GLOSS_GEOCODER")
	}
	if endpoint == "" {
		if baseURL == "" {
			baseURL = city.NTCloudBaseURL
		}
		trimmed := strings.TrimRight(baseURL, "/")
		if runtime.GOOS != "js" && trimmed == city.NTCloudBaseURL && GeoTokenFor(baseURL) == "" {
			return &geocode.Nominatim{UserAgent: UserAgent}
		}
		endpoint = trimmed + "/search"
	}
	return &geocode.NTCloud{Endpoint: endpoint, Token: geoTokenFor(endpoint), UserAgent: UserAgent}
}

// ConfigureGeo applies the -geo-url service root before creating a model.
// Full search URL environment overrides take precedence for geocoding only.
func ConfigureGeo(baseURL string) { Geocoder = cloudGeocoder(baseURL) }

// NeighborhoodClient configures cached neighborhood downloads. Native runs
// targeting the default NTCloud URL without NTCLOUD_TOKEN fall back to the
// public OpenStreetMap v0.6 neighborhood API.
func NeighborhoodClient(baseURL string) city.Client {
	if baseURL == "" {
		baseURL = city.NTCloudBaseURL
	}
	token := GeoTokenFor(baseURL)
	if runtime.GOOS != "js" && strings.TrimRight(baseURL, "/") == city.NTCloudBaseURL && token == "" {
		return city.Client{}
	}
	return city.NewNTCloudClient(baseURL, token)
}

// GeoTokenFor returns optional native credentials only when endpoint shares the
// explicitly trusted HTTPS origin (NTMAPS_GEO_TOKEN_ORIGIN, default NTCloud).
// Changing a service URL alone must never redirect an existing credential.
func GeoTokenFor(endpoint string) string {
	trusted := os.Getenv("NTMAPS_GEO_TOKEN_ORIGIN")
	if trusted == "" {
		trusted = city.NTCloudBaseURL
	}
	a, errA := url.Parse(trusted)
	b, errB := url.Parse(endpoint)
	if errA != nil || errB != nil || a.Scheme != "https" || !geohttp.SameOrigin(a, b) {
		return ""
	}
	return GeoToken()
}

func geoTokenFor(endpoint string) string { return GeoTokenFor(endpoint) }
