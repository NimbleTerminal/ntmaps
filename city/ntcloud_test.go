package city

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNTCloudNeighborhood(t *testing.T) {
	b, _ := Around(Coordinate{40, -74}, 100)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/geo/neighborhood" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("endpoint/auth", r.URL.Path)
		}
		want := fmt.Sprintf("%.7f,%.7f,%.7f,%.7f", b.West, b.South, b.East, b.North)
		if r.URL.Query().Get("bbox") != want {
			t.Error("bbox order")
		}
		fmt.Fprint(w, `{"version":0.6,"generator":"ntcloud-geo","bounds":{"south":39,"west":-75,"north":41,"east":-73},"elements":[
  {"type":"node","id":1,"lat":40,"lon":-74},{"type":"node","id":2,"lat":40.0001,"lon":-74},
  {"type":"way","id":3,"nodes":[1,2],"tags":{"highway":"footway","footway":"crossing"}}]}`)
	}))
	defer server.Close()
	c := NewNTCloudClient(server.URL+"/v1/geo/", "test-token")
	c.HTTP = server.Client()
	d, err := c.Fetch(context.Background(), b)
	if err != nil || d.Bounds != b || len(d.Roads) != 1 || d.Roads[0].NodeIDs[1] != 2 {
		t.Fatalf("%+v %v", d, err)
	}
	if c := NewNTCloudClient("", ""); c.Endpoint != NTCloudBaseURL+"/neighborhood" {
		t.Fatal(c.Endpoint)
	}
}

func TestNeighborhoodTokenDoesNotReachOverpass(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("neighborhood token leaked to Overpass")
		}
		fmt.Fprint(w, `{"elements":[]}`)
	}))
	defer server.Close()
	c := NewNTCloudClient("", "test-token")
	c.OverpassEndpoint = server.URL
	c.HTTP = server.Client()
	b, _ := Around(Coordinate{}, 100)
	if _, err := c.FetchOverpass(context.Background(), b); err != nil {
		t.Fatal(err)
	}
}

func TestTokenRequiresExplicitNeighborhoodEndpoint(t *testing.T) {
	c := Client{Token: "secret"}
	b, _ := Around(Coordinate{}, 100)
	if _, err := c.Fetch(context.Background(), b); err == nil {
		t.Fatal("implicit OSM endpoint accepted token")
	}
}
