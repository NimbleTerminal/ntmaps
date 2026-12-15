package city

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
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
// with full, unclipped way geometry. A valid top-level bounds object is required
// (south/west/north/east or OSM Map API minlat/minlon/maxlat/maxlon).
// Building multipolygon relations (outer/inner courtyard rings, single- or
// multi-way) and type=building part groups are decoded; incomplete or malformed
// relations are counted in SkippedRelations.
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
	for _, e := range doc.Elements {
		if e.Type == "node" {
			nodes[e.ID] = Coordinate{e.Lat, e.Lon}
		}
	}

	type decodedWay struct {
		points []Coordinate
		nodes  []int64
		tags   map[string]string
		valid  bool
	}
	ways := make(map[int64]decodedWay)
	for _, e := range doc.Elements {
		if e.Type != "way" {
			continue
		}
		points := e.Geometry
		if len(points) == 0 && len(e.Nodes) > 0 {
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
				break
			}
		}
		ways[e.ID] = decodedWay{points: points, nodes: e.Nodes, tags: e.Tags, valid: valid}
	}

	excluded := make(map[int64]bool)
	outlines := make(map[int64]bool) // ways that are the outline of a building with parts
	for _, e := range doc.Elements {
		if e.Type != "relation" || (!buildingTag(e.Tags["building"]) && !buildingTag(e.Tags["building:part"])) {
			continue
		}
		if e.Tags["type"] == "building" {
			// A type=building relation groups an outline with 3D building:part ways;
			// let member building:part ways decode directly, and mark the outline
			// way when parts are present: a scene draws the parts in its place,
			// and whoever wants one block per building has the outline.
			hasPart := false
			for _, m := range e.Members {
				if m.Type == "way" && m.Role == "part" {
					hasPart = true
					break
				}
			}
			if hasPart {
				for _, m := range e.Members {
					if m.Type == "way" && m.Role == "outline" {
						outlines[m.Ref] = true
					}
				}
			}
			continue
		}

		var outerSegs, innerSegs []waySegment
		complete := true
		for _, m := range e.Members {
			if m.Type != "way" {
				continue
			}
			role := m.Role
			if role != "" && role != "outer" && role != "inner" {
				continue
			}
			w, ok := ways[m.Ref]
			if !ok || !w.valid {
				complete = false
				continue
			}
			seg := waySegment{ref: m.Ref, points: w.points, nodes: w.nodes, tags: w.tags}
			if role == "inner" {
				innerSegs = append(innerSegs, seg)
			} else {
				outerSegs = append(outerSegs, seg)
			}
		}
		markRelationWays := func() {
			for _, seg := range outerSegs {
				excluded[seg.ref] = true
			}
			for _, seg := range innerSegs {
				if !buildingTag(seg.tags["building"]) && !buildingTag(seg.tags["building:part"]) {
					excluded[seg.ref] = true
				}
			}
		}
		if !complete || len(outerSegs) == 0 {
			d.SkippedRelations++
			markRelationWays()
			continue
		}
		outers, okOuter := stitchRings(outerSegs)
		inners, okInner := stitchRings(innerSegs)
		if !okOuter || !okInner || len(outers) == 0 || len(inners) > 32 {
			d.SkippedRelations++
			markRelationWays()
			continue
		}
		holesPerOuter := make([][][]Coordinate, len(outers))
		innersAssigned := true
		for _, inner := range inners {
			best := -1
			bestArea := math.Inf(1)
			for idx, outer := range outers {
				if ringContainsCoord(outer, inner[0]) {
					if a := math.Abs(coordRingArea(outer)); a < bestArea {
						best, bestArea = idx, a
					}
				}
			}
			if best < 0 {
				innersAssigned = false
				break
			}
			holesPerOuter[best] = append(holesPerOuter[best], inner)
		}
		if !innersAssigned {
			d.SkippedRelations++
			markRelationWays()
			continue
		}
		markRelationWays()
		part := buildingTag(e.Tags["building:part"])
		for idx, outer := range outers {
			totalPts := len(outer)
			for _, h := range holesPerOuter[idx] {
				totalPts += len(h)
			}
			if totalPts > 512 {
				d.SkippedRelations++
				continue
			}
			id := "relation/" + strconv.FormatInt(e.ID, 10)
			if len(outers) > 1 {
				id += "/" + strconv.Itoa(idx)
			}
			d.Buildings = append(d.Buildings, Building{
				ID:        id,
				Footprint: outer,
				Holes:     holesPerOuter[idx],
				Tags:      e.Tags,
				Part:      part,
			})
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
		w := ways[e.ID]
		points := w.points
		valid := w.valid
		if building {
			if excluded[e.ID] {
				continue
			}
			// Require topological closure when node references are supplied.
			closed := len(points) > 3 && points[0] == points[len(points)-1]
			if len(e.Nodes) > 0 {
				closed = closed && e.Nodes[0] == e.Nodes[len(e.Nodes)-1]
			}
			if !valid || !closed {
				d.SkippedWays++
			} else {
				d.Buildings = append(d.Buildings, Building{ID: "way/" + strconv.FormatInt(e.ID, 10), Footprint: points, Tags: e.Tags, Part: part && !outlines[e.ID], Outline: outlines[e.ID]})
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

type waySegment struct {
	ref    int64
	points []Coordinate
	nodes  []int64
	tags   map[string]string
}

func sameEndpoint(aPt Coordinate, aNode int64, bPt Coordinate, bNode int64) bool {
	if aNode != 0 && bNode != 0 {
		return aNode == bNode
	}
	return aPt == bPt
}

func stitchRings(segs []waySegment) ([][]Coordinate, bool) {
	if len(segs) == 0 {
		return nil, true
	}
	if len(segs) > 128 {
		return nil, false
	}
	used := make([]bool, len(segs))
	var rings [][]Coordinate
	for i := range segs {
		if used[i] {
			continue
		}
		used[i] = true
		pts := slices.Clone(segs[i].points)
		var firstNode, lastNode int64
		if len(segs[i].nodes) == len(pts) && len(pts) > 0 {
			firstNode = segs[i].nodes[0]
			lastNode = segs[i].nodes[len(pts)-1]
		}
		for !sameEndpoint(pts[0], firstNode, pts[len(pts)-1], lastNode) {
			matched := false
			for j := range segs {
				if used[j] || len(segs[j].points) < 2 {
					continue
				}
				var jFirst, jLast int64
				if len(segs[j].nodes) == len(segs[j].points) {
					jFirst = segs[j].nodes[0]
					jLast = segs[j].nodes[len(segs[j].nodes)-1]
				}
				switch {
				case sameEndpoint(pts[len(pts)-1], lastNode, segs[j].points[0], jFirst):
					pts = append(pts, segs[j].points[1:]...)
					lastNode = jLast
					used[j], matched = true, true
				case sameEndpoint(pts[len(pts)-1], lastNode, segs[j].points[len(segs[j].points)-1], jLast):
					for k := len(segs[j].points) - 2; k >= 0; k-- {
						pts = append(pts, segs[j].points[k])
					}
					lastNode = jFirst
					used[j], matched = true, true
				case sameEndpoint(pts[0], firstNode, segs[j].points[len(segs[j].points)-1], jLast):
					prefix := slices.Clone(segs[j].points[:len(segs[j].points)-1])
					pts = append(prefix, pts...)
					firstNode = jFirst
					used[j], matched = true, true
				case sameEndpoint(pts[0], firstNode, segs[j].points[0], jFirst):
					prefix := make([]Coordinate, 0, len(segs[j].points)-1+len(pts))
					for k := len(segs[j].points) - 1; k >= 1; k-- {
						prefix = append(prefix, segs[j].points[k])
					}
					pts = append(prefix, pts...)
					firstNode = jLast
					used[j], matched = true, true
				}
				if matched {
					break
				}
			}
			if !matched || len(pts) > 512 {
				return nil, false
			}
		}
		if pts[0] != pts[len(pts)-1] {
			pts[len(pts)-1] = pts[0]
		}
		if len(pts) < 4 || len(pts) > 512 {
			return nil, false
		}
		rings = append(rings, pts)
	}
	return rings, true
}

func coordRingArea(ring []Coordinate) float64 {
	area := 0.0
	for i := 0; i+1 < len(ring); i++ {
		a, b := ring[i], ring[i+1]
		area += a.Lon*b.Lat - a.Lat*b.Lon
	}
	return area * 0.5
}

func ringContainsCoord(ring []Coordinate, p Coordinate) bool {
	in := false
	for i := 0; i+1 < len(ring); i++ {
		a, b := ring[i], ring[i+1]
		if (a.Lat > p.Lat) != (b.Lat > p.Lat) &&
			p.Lon < (b.Lon-a.Lon)*(p.Lat-a.Lat)/(b.Lat-a.Lat)+a.Lon {
			in = !in
		}
	}
	return in
}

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
