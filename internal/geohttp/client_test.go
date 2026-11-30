package geohttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCredentialTransportAndRedirects(t *testing.T) {
	calls := 0
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; t.Error("redirect reached foreign origin") }))
	defer target.Close()
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing token")
		}
		if r.URL.Path == "/same" {
			http.Redirect(w, r, "/ok", http.StatusFound)
			return
		}
		if r.URL.Path == "/foreign" {
			http.Redirect(w, r, target.URL+"/?q=private", http.StatusFound)
			return
		}
		io.WriteString(w, "ok")
	}))
	defer source.Close()
	client := source.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return nil }
	for _, path := range []string{"/same", "/foreign"} {
		req, _ := http.NewRequest("GET", source.URL+path, nil)
		resp, err := Do(client, req, "secret")
		if path == "/same" && err != nil {
			t.Fatal(err)
		}
		if path == "/foreign" && err == nil {
			t.Fatal("cross-origin redirect allowed")
		}
		if resp != nil {
			resp.Body.Close()
		}
	}
	if calls != 0 {
		t.Fatal("foreign request sent")
	}
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("plaintext credential request sent") }))
	defer plain.Close()
	req, _ := http.NewRequest("GET", plain.URL, nil)
	if _, err := Do(plain.Client(), req, "secret"); err == nil {
		t.Fatal("HTTP token accepted")
	}
}

func TestTransportErrorsRedactLocationAndPreserveCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://example.com/?q=private-address", nil)
	_, err := Do(http.DefaultClient, req, "")
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "private-address") {
		t.Fatal(err)
	}
}
