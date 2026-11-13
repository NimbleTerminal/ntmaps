package demorun

import (
	"runtime"
	"testing"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/geocode"
)

func TestGeoConfiguration(t *testing.T) {
	t.Setenv("NTMAPS_GEO_URL", "https://geo.example/v1/geo")
	t.Setenv("NTMAPS_GEOCODER_URL", "")
	t.Setenv("GLOSS_GEOCODER", "")
	t.Setenv("NTCLOUD_TOKEN", "test-token")
	if GeoURL() != "https://geo.example/v1/geo" {
		t.Fatal(GeoURL())
	}
	previous := Geocoder
	t.Cleanup(func() { Geocoder = previous })
	ConfigureGeo("https://flag.example/v1/geo/")
	g := Geocoder.(*geocode.NTCloud)
	if g.Endpoint != "https://flag.example/v1/geo/search" {
		t.Fatal(g.Endpoint)
	}
	wantToken := "test-token"
	if runtime.GOOS == "js" {
		wantToken = ""
	}
	c := NeighborhoodClient("https://flag.example/v1/geo/")
	if c.Endpoint != "https://flag.example/v1/geo/neighborhood" || c.Token != wantToken || g.Token != wantToken {
		t.Fatal("credentials or endpoint configuration")
	}
	t.Setenv("GLOSS_GEOCODER", "https://gloss.example/search")
	ConfigureGeo(GeoURL())
	if Geocoder.(*geocode.NTCloud).Endpoint != "https://gloss.example/search" {
		t.Fatal("GLOSS_GEOCODER fallback")
	}
	t.Setenv("NTMAPS_GEOCODER_URL", "https://ntmaps.example/search")
	ConfigureGeo(GeoURL())
	if Geocoder.(*geocode.NTCloud).Endpoint != "https://ntmaps.example/search" {
		t.Fatal("NTMAPS_GEOCODER_URL precedence")
	}
	t.Setenv("NTMAPS_GEO_URL", "")
	if GeoURL() != city.NTCloudBaseURL {
		t.Fatal("service default")
	}
}
