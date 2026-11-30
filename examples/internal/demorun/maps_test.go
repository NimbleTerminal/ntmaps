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
	t.Setenv("NTMAPS_GEO_TOKEN_ORIGIN", "https://flag.example")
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

func TestTokenOriginBinding(t *testing.T) {
	t.Setenv("NTCLOUD_TOKEN", "test-token")
	t.Setenv("NTMAPS_GEO_TOKEN_ORIGIN", "")
	for _, endpoint := range []string{"https://other.example/search", "http://geo.nimbleterminal.com/search", "https://geo.nimbleterminal.com:444/search", "https://user@geo.nimbleterminal.com/search", "https://geo.nimbleterminal.com.evil.example/search"} {
		if geoTokenFor(endpoint) != "" {
			t.Errorf("token exposed to %s", endpoint)
		}
	}
	if runtime.GOOS != "js" && geoTokenFor(city.NTCloudBaseURL) != "test-token" {
		t.Fatal("default trusted origin")
	}
	t.Setenv("NTMAPS_GEO_TOKEN_ORIGIN", "https://private.example")
	if runtime.GOOS != "js" && geoTokenFor("https://private.example:443/v1/geo") != "test-token" {
		t.Fatal("explicit origin")
	}
	if geoTokenFor(city.NTCloudBaseURL) != "" {
		t.Fatal("old origin still trusted")
	}
}

func TestUnauthenticatedNativeFallback(t *testing.T) {
	t.Setenv("NTMAPS_GEO_URL", "")
	t.Setenv("NTMAPS_GEOCODER_URL", "")
	t.Setenv("GLOSS_GEOCODER", "")
	t.Setenv("NTCLOUD_TOKEN", "")
	t.Setenv("NTMAPS_GEO_TOKEN_ORIGIN", "")
	previous := Geocoder
	t.Cleanup(func() { Geocoder = previous })

	ConfigureGeo("")
	c := NeighborhoodClient("")
	if runtime.GOOS == "js" {
		g, ok := Geocoder.(*geocode.NTCloud)
		if !ok || g.Endpoint != city.NTCloudBaseURL+"/search" || g.Token != "" {
			t.Fatalf("expected anonymous NTCloud geocoder on js, got %#v", Geocoder)
		}
		if c.Endpoint != city.NTCloudBaseURL+"/neighborhood" || c.Token != "" {
			t.Fatalf("expected anonymous NTCloud neighborhood client on js, got %+v", c)
		}
	} else {
		g, ok := Geocoder.(*geocode.Nominatim)
		if !ok || g.UserAgent != UserAgent {
			t.Fatalf("expected Nominatim fallback without NTCLOUD_TOKEN, got %#v", Geocoder)
		}
		if c.Endpoint != "" || c.Token != "" {
			t.Fatalf("expected direct OSM neighborhood client without NTCLOUD_TOKEN, got %+v", c)
		}
	}

	// Explicit custom service roots still target that server even without a token.
	ConfigureGeo("http://127.0.0.1:8080/v1/geo/")
	gLocal, ok := Geocoder.(*geocode.NTCloud)
	if !ok || gLocal.Endpoint != "http://127.0.0.1:8080/v1/geo/search" || gLocal.Token != "" {
		t.Fatalf("expected custom NTCloud geocoder, got %#v", Geocoder)
	}
	cLocal := NeighborhoodClient("http://127.0.0.1:8080/v1/geo/")
	if cLocal.Endpoint != "http://127.0.0.1:8080/v1/geo/neighborhood" || cLocal.Token != "" {
		t.Fatalf("expected custom NTCloud neighborhood client, got %+v", cLocal)
	}

	// Setting NTCLOUD_TOKEN restores authenticated NTCloud on native builds.
	t.Setenv("NTCLOUD_TOKEN", "native-secret")
	ConfigureGeo("")
	cAuth := NeighborhoodClient("")
	if runtime.GOOS != "js" {
		gAuth, ok := Geocoder.(*geocode.NTCloud)
		if !ok || gAuth.Endpoint != city.NTCloudBaseURL+"/search" || gAuth.Token != "native-secret" {
			t.Fatalf("expected authenticated NTCloud geocoder, got %#v", Geocoder)
		}
		if cAuth.Endpoint != city.NTCloudBaseURL+"/neighborhood" || cAuth.Token != "native-secret" {
			t.Fatalf("expected authenticated NTCloud neighborhood client, got %+v", cAuth)
		}
	}
}
