package geocode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/internal/geohttp"
	"nimbleterminal.dev/ntmaps/internal/httpua"
)

// NTCloudEndpoint is the public NTCloud forward geocoding endpoint.
const NTCloudEndpoint = "https://geo.nimbleterminal.com/v1/geo/search"

// NTCloud implements Geocoder using the normalized NTCloud GeoResponse envelope.
// Requests are not paced locally; operators must configure upstream limits and caching.
// Fields are explicit configuration: this type does not read environment variables.
type NTCloud struct {
	// Endpoint is the full search URL. Empty selects NTCloudEndpoint.
	Endpoint string
	// ReverseEndpoint is the full reverse URL. Empty replaces the final "search"
	// path component of Endpoint with "reverse". Other custom paths require this field.
	ReverseEndpoint string
	// Token is an optional Bearer token. It requires HTTPS; reverse requests must
	// use the search origin, and redirects must stay on the request origin.
	Token     string
	UserAgent string
	// Client defaults to a client with a 15-second timeout.
	Client *http.Client
}

// Geocode returns the first result, preferring its label over its short name.
func (n *NTCloud) Geocode(ctx context.Context, query string) (Result, error) {
	endpoint := n.Endpoint
	if endpoint == "" {
		endpoint = NTCloudEndpoint
	}
	return n.lookup(ctx, endpoint, url.Values{"q": {query}, "limit": {"1"}})
}

// Reverse resolves a latitude/longitude to the first matching place.
func (n *NTCloud) Reverse(ctx context.Context, lat, lng float64) (Result, error) {
	if !validLocation(lat, lng) {
		return Result{}, fmt.Errorf("geocode: invalid reverse coordinates")
	}
	endpoint := n.ReverseEndpoint
	if endpoint == "" {
		search := n.Endpoint
		if search == "" {
			search = NTCloudEndpoint
		}
		u, err := url.Parse(search)
		if err != nil {
			return Result{}, fmt.Errorf("geocode: invalid endpoint URL")
		}
		if !strings.HasSuffix(u.Path, "/search") {
			return Result{}, fmt.Errorf("geocode: custom search path requires ReverseEndpoint")
		}
		u.Path = strings.TrimSuffix(u.Path, "/search") + "/reverse"
		u.RawPath = ""
		endpoint = u.String()
	}
	if n.Token != "" {
		search := n.Endpoint
		if search == "" {
			search = NTCloudEndpoint
		}
		a, errA := url.Parse(search)
		b, errB := url.Parse(endpoint)
		if errA != nil || errB != nil || !geohttp.SameOrigin(a, b) {
			return Result{}, fmt.Errorf("geocode: authenticated reverse endpoint must use the search origin")
		}
	}
	return n.lookup(ctx, endpoint, url.Values{"lat": {strconv.FormatFloat(lat, 'g', -1, 64)}, "lon": {strconv.FormatFloat(lng, 'g', -1, 64)}})
}

func validLocation(lat, lng float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(lng) && lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180
}

func (n *NTCloud) lookup(ctx context.Context, endpoint string, params url.Values) (Result, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return Result{}, fmt.Errorf("geocode: invalid endpoint URL")
	}
	q := u.Query()
	for key, values := range params {
		q[key] = values
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Result{}, err
	}
	httpua.Set(req, n.UserAgent)
	req.Header.Set("Accept", "application/json")
	client := n.Client
	if client == nil {
		client = defaultClient
	}
	resp, err := geohttp.Do(client, req, n.Token)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("geocode: NTCloud HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return Result{}, err
	}
	if len(body) > maxBodyBytes {
		return Result{}, fmt.Errorf("geocode: response exceeds %d bytes", maxBodyBytes)
	}
	var response struct {
		Results []struct {
			Lat   *float64 `json:"lat"`
			Lon   *float64 `json:"lon"`
			Label string   `json:"label"`
			Name  string   `json:"name"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return Result{}, fmt.Errorf("geocode: decode NTCloud response: %w", err)
	}
	if len(response.Results) == 0 {
		return Result{}, ErrNotFound
	}
	hit := response.Results[0]
	if hit.Lat == nil || hit.Lon == nil || !validLocation(*hit.Lat, *hit.Lon) {
		return Result{}, fmt.Errorf("geocode: invalid NTCloud result coordinates")
	}
	name := hit.Label
	if name == "" {
		name = hit.Name
	}
	return Result{Lat: *hit.Lat, Lng: *hit.Lon, Name: name}, nil
}
