package geocode

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNTCloudSearchAndReverse(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("Accept") != "application/json" {
			t.Error("missing headers")
		}
		if r.URL.Query().Get("lang") != "en" {
			t.Error("lost endpoint query")
		}
		switch r.URL.Path {
		case "/v1/geo/search":
			if r.URL.Query().Get("q") != "Flatiron & NYC" || r.URL.Query().Get("limit") != "1" {
				t.Error("search query", r.URL.RawQuery)
			}
		case "/v1/geo/reverse":
			if r.URL.Query().Get("lat") != "40.7411" || r.URL.Query().Get("lon") != "-73.9897" {
				t.Error("reverse coordinates")
			}
		default:
			t.Error("path", r.URL.Path)
		}
		fmt.Fprint(w, `{"results":[{"lat":40.7411,"lon":-73.9897,"label":"Flatiron Building, Manhattan","name":"Flatiron Building"}],"meta":{"cached":true}}`)
	}))
	defer server.Close()
	n := &NTCloud{Endpoint: server.URL + "/v1/geo/search?lang=en", Token: "test-token", Client: server.Client()}
	// Multiple cached requests should not acquire Nominatim's one-second pacing.
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	for range 2 {
		got, err := n.Geocode(ctx, "Flatiron & NYC")
		if err != nil || got != (Result{40.7411, -73.9897, "Flatiron Building, Manhattan"}) {
			t.Fatalf("search %+v %v", got, err)
		}
	}
	got, err := n.Reverse(ctx, 40.7411, -73.9897)
	if err != nil || got.Lat != 40.7411 || requests != 3 {
		t.Fatalf("reverse %+v %v; requests %d", got, err, requests)
	}
}

func TestNTCloudResponseValidation(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantErr    bool
		notFound   bool
	}{
		{"short name", `{"results":[{"lat":0,"lon":0,"name":"Origin"}]}`, 200, false, false},
		{"empty", `{"results":[]}`, 200, true, true},
		{"missing latitude", `{"results":[{"lon":1}]}`, 200, true, false},
		{"null longitude", `{"results":[{"lat":1,"lon":null}]}`, 200, true, false},
		{"latitude range", `{"results":[{"lat":91,"lon":0}]}`, 200, true, false},
		{"longitude range", `{"results":[{"lat":0,"lon":181}]}`, 200, true, false},
		{"wrong schema", `[{"lat":"40","lon":"-74"}]`, 200, true, false},
		{"invalid", `{"results":`, 200, true, false},
		{"oversized", strings.Repeat(" ", maxBodyBytes+1), 200, true, false},
		{"unauthorized", `{"error":"unauthorized"}`, 401, true, false},
		{"rate limited", `{"error":"rate_limited"}`, 429, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("unexpected credentials")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			n := &NTCloud{Endpoint: server.URL, Client: server.Client()}
			got, err := n.Geocode(context.Background(), "query")
			if (err != nil) != tc.wantErr || errors.Is(err, ErrNotFound) != tc.notFound {
				t.Fatalf("%+v %v", got, err)
			}
			if !tc.wantErr && got.Name != "Origin" {
				t.Fatal("name fallback", got)
			}
		})
	}
}

func TestNTCloudCancellationAndReverseValidation(t *testing.T) {
	n := &NTCloud{Endpoint: "http://127.0.0.1:1/custom"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := n.Geocode(ctx, "query"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, lat := range []float64{math.NaN(), math.Inf(1), 91} {
		if _, err := n.Reverse(context.Background(), lat, 0); err == nil {
			t.Fatal("invalid latitude accepted")
		}
	}
	if _, err := n.Reverse(context.Background(), 0, 0); err == nil {
		t.Fatal("custom path guessed")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/custom-reverse" {
			t.Fatal("custom reverse ignored")
		}
		fmt.Fprint(w, `{"results":[{"lat":1,"lon":2,"name":"Place"}]}`)
	}))
	defer server.Close()
	n.ReverseEndpoint = server.URL + "/custom-reverse"
	n.Client = server.Client()
	if _, err := n.Reverse(context.Background(), 1, 2); err != nil {
		t.Fatal(err)
	}
}

func TestNTCloudReverseTokenOrigin(t *testing.T) {
	n := &NTCloud{Endpoint: "https://geo.example/search", ReverseEndpoint: "https://other.example/reverse", Token: "secret"}
	if _, err := n.Reverse(context.Background(), 0, 0); err == nil {
		t.Fatal("foreign reverse origin accepted")
	}
}
