package city

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"nimbleterminal.dev/ntmaps/internal/geohttp"
)

const MaxSourceBytes = 64 << 20

type osmElement struct {
	Type     string            `json:"type"`
	ID       int64             `json:"id"`
	Lat      float64           `json:"lat,omitempty"`
	Lon      float64           `json:"lon,omitempty"`
	Nodes    []int64           `json:"nodes,omitempty"`
	Geometry []Coordinate      `json:"geometry,omitempty"`
	Tags     map[string]string `json:"tags,omitempty"`
	Members  []struct {
		Type string `json:"type"`
		Ref  int64  `json:"ref"`
		Role string `json:"role,omitempty"`
	} `json:"members,omitempty"`
}

// Decode accepts OSM Map API JSON (nodes + way references) or Overpass JSON
// with full, unclipped way geometry. A valid top-level bounds object is required.
// Building relations are counted and omitted:
// this first implementation does not fill courtyard holes or join member ways.
func Decode(r io.Reader) (Dataset, error) { return decode(r, nil) }

// DecodeWithBounds overrides any bounds embedded in the source.
func DecodeWithBounds(r io.Reader, bounds Bounds) (Dataset, error) {
	return decode(r, &bounds)
}

type osmDocument struct {
	Bounds   Bounds       `json:"bounds"`
	Elements []osmElement `json:"elements"`
	Remark   string       `json:"remark,omitempty"`
}

func readDocument(r io.Reader) (osmDocument, error) {
	var doc osmDocument
	raw, err := io.ReadAll(io.LimitReader(r, MaxSourceBytes+1))
	if err != nil {
		return doc, err
	}
	if len(raw) > MaxSourceBytes {
		return doc, fmt.Errorf("city: source exceeds %d bytes", MaxSourceBytes)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return doc, fmt.Errorf("city: decode OSM JSON: %w", err)
	}
	if doc.Remark != "" {
		return doc, fmt.Errorf("city: incomplete source: %s", doc.Remark)
	}
	return doc, nil
}
func decode(r io.Reader, override *Bounds) (Dataset, error) {
	d := Dataset{Attribution: "© OpenStreetMap contributors (ODbL)"}
	doc, err := readDocument(r)
	if err != nil {
		return d, err
	}
	d.Bounds = doc.Bounds
	if override != nil {
		d.Bounds = *override
	}
	if err := d.Bounds.Validate(); err != nil {
		return d, err
	}
	nodes := make(map[int64]Coordinate)
	excluded := make(map[int64]bool)
	for _, e := range doc.Elements {
		if e.Type == "node" {
			nodes[e.ID] = Coordinate{e.Lat, e.Lon}
		}
		if e.Type == "relation" && (buildingTag(e.Tags["building"]) || buildingTag(e.Tags["building:part"])) {
			d.SkippedRelations++
			for _, m := range e.Members {
				if m.Type == "way" {
					excluded[m.Ref] = true
				}
			}
		}
	}
	for _, e := range doc.Elements {
		if e.Type != "way" {
			continue
		}
		part := buildingTag(e.Tags["building:part"])
		building := buildingTag(e.Tags["building"]) || part
		road := e.Tags["highway"] != ""
		if !building && !road {
			continue
		}
		points := e.Geometry
		if len(points) == 0 {
			points = make([]Coordinate, 0, len(e.Nodes))
			for _, id := range e.Nodes {
				p, ok := nodes[id]
				if !ok {
					points = nil
					break
				}
				points = append(points, p)
			}
		}
		valid := len(points) >= 2 && len(points) <= 512
		for _, p := range points {
			if !p.Valid() {
				valid = false
			}
		}
		if building {
			// Require topological closure when node references are supplied.
			closed := len(points) > 3 && points[0] == points[len(points)-1]
			if len(e.Nodes) > 0 {
				closed = closed && e.Nodes[0] == e.Nodes[len(e.Nodes)-1]
			}
			if !valid || !closed || excluded[e.ID] {
				d.SkippedWays++
			} else {
				d.Buildings = append(d.Buildings, Building{"way/" + strconv.FormatInt(e.ID, 10), points, e.Tags, part})
			}
		}
		if road && !valid && !building {
			d.SkippedWays++
		}
		if road && valid {
			ids := slices.Clone(e.Nodes)
			if len(ids) != len(points) {
				ids = nil
			}
			points = slices.Clone(points)
			if e.Tags["oneway"] == "-1" {
				slices.Reverse(points)
				slices.Reverse(ids)
			}
			width, widthOK := meters(e.Tags["width"])
			if !widthOK {
				width = 0
			}
			oneWay := e.Tags["oneway"]
			d.Roads = append(d.Roads, Road{ID: "way/" + strconv.FormatInt(e.ID, 10), Name: e.Tags["name"], Highway: e.Tags["highway"], OneWay: oneWay == "yes" || oneWay == "true" || oneWay == "1" || oneWay == "-1" || (oneWay == "" && e.Tags["junction"] == "roundabout"), Width: width, Points: points, NodeIDs: ids, Tags: e.Tags})
		}
	}
	return d, nil
}
func buildingTag(s string) bool { return s != "" && s != "no" }

// Client is an explicit, bounded one-shot neighborhood download. The viewer
// uses bundled/file data by default; there are no automatic requests on movement.
type Client struct {
	HTTP             *http.Client
	Endpoint         string
	OverpassEndpoint string
	// Token is an optional Bearer token for Fetch's Endpoint. It is never sent
	// to FetchOverpass, which may use a different service. Tokens require HTTPS;
	// redirects must stay on the request origin.
	Token string
}

func (c Client) Fetch(ctx context.Context, b Bounds) (Dataset, error) {
	if err := b.Validate(); err != nil {
		return Dataset{}, err
	}
	p := Projection{b.Center()}
	x, y := p.Project(Coordinate{b.North, b.East})
	if x > 750 || y > 750 {
		return Dataset{}, fmt.Errorf("city: live requests are limited to a 1.5 km neighborhood")
	}
	endpoint := c.Endpoint
	if endpoint == "" {
		if c.Token != "" {
			return Dataset{}, fmt.Errorf("city: bearer authentication requires an explicit endpoint")
		}
		endpoint = "https://api.openstreetmap.org/api/0.6/map.json"
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return Dataset{}, err
	}
	q := u.Query()
	q.Set("bbox", fmt.Sprintf("%.7f,%.7f,%.7f,%.7f", b.West, b.South, b.East, b.North))
	u.RawQuery = q.Encode()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Dataset{}, err
	}
	setUserAgent(req)
	req.Header.Set("Accept", "application/json")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 25 * time.Second}
	}
	resp, err := geohttp.Do(client, req, c.Token)
	if err != nil {
		return Dataset{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Dataset{}, fmt.Errorf("city: map request: %s", resp.Status)
	}
	return DecodeWithBounds(resp.Body, b)
}

// FetchOverpass explicitly downloads city ways and building relations with their
// referenced nodes. It supports larger neighborhoods than the editing Map API.
func (c Client) FetchOverpass(ctx context.Context, b Bounds) (Dataset, error) {
	if err := b.Validate(); err != nil {
		return Dataset{}, err
	}
	endpoint := c.OverpassEndpoint
	if endpoint == "" {
		endpoint = "https://overpass-api.de/api/interpreter"
	}
	box := fmt.Sprintf("%.7f,%.7f,%.7f,%.7f", b.South, b.West, b.North, b.East)
	query := fmt.Sprintf(`[out:json][timeout:60];(way["building"](%[1]s);way["building:part"](%[1]s);way["highway"](%[1]s);relation["building"](%[1]s);relation["building:part"](%[1]s););(._;>;);out body;`, box)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(url.Values{"data": {query}}.Encode()))
	if err != nil {
		return Dataset{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	setUserAgent(req)
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return Dataset{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Dataset{}, fmt.Errorf("city: Overpass request: %s", resp.Status)
	}
	return DecodeWithBounds(resp.Body, b)
}

// CompactJSON keeps city ways, building relations and their dependencies, with
// bounds embedded for Decode. Bounds describe the scene; geometry is not clipped.
// Edit metadata is dropped; source tags and relation roles are retained.
func CompactJSON(r io.Reader, bounds Bounds) ([]byte, error) {
	if err := bounds.Validate(); err != nil {
		return nil, err
	}
	doc, err := readDocument(r)
	if err != nil {
		return nil, err
	}
	keep := map[string]map[int64]bool{"node": {}, "way": {}, "relation": {}}
	for _, e := range doc.Elements {
		if (e.Type == "way" && e.Tags["highway"] != "") || ((e.Type == "way" || e.Type == "relation") && (buildingTag(e.Tags["building"]) || buildingTag(e.Tags["building:part"]))) {
			keep[e.Type][e.ID] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, e := range doc.Elements {
			if !keep[e.Type][e.ID] {
				continue
			}
			for _, id := range e.Nodes {
				if !keep["node"][id] {
					keep["node"][id] = true
					changed = true
				}
			}
			for _, m := range e.Members {
				if k, ok := keep[m.Type]; ok && !k[m.Ref] {
					k[m.Ref] = true
					changed = true
				}
			}
		}
	}
	out := osmDocument{Bounds: bounds, Elements: []osmElement{}}
	for _, e := range doc.Elements {
		if keep[e.Type][e.ID] {
			if e.Type == "node" {
				e.Tags = nil
			}
			out.Elements = append(out.Elements, e)
		}
	}
	return json.Marshal(out)
}

// NTCloudBaseURL is the public NTCloud geo service root.
const NTCloudBaseURL = "https://geo.nimbleterminal.com/v1/geo"

// NewNTCloudClient targets the cached NTCloud neighborhood route. baseURL is
// the service root ending in /v1/geo, or empty for NTCloudBaseURL. The client
// retains Fetch's small-neighborhood limit. It does not read environment variables.
func NewNTCloudClient(baseURL, token string) Client {
	if baseURL == "" {
		baseURL = NTCloudBaseURL
	}
	return Client{Endpoint: strings.TrimRight(baseURL, "/") + "/neighborhood", Token: token}
}

func setUserAgent(req *http.Request) {
	if runtime.GOOS != "js" {
		req.Header.Set("User-Agent", "ntmaps-city (https://github.com/NimbleTerminal/ntmaps)")
	}
}
