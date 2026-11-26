// Package geohttp keeps location requests and credentials on their configured origin.
package geohttp

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// SameOrigin compares HTTP origins, including effective ports. Userinfo is forbidden.
func SameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || a.User != nil || b.User != nil || a.Hostname() == "" || b.Hostname() == "" {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

// Do requires HTTPS for bearer tokens, rejects origin-changing redirects, and
// removes request URLs from transport errors. It never mutates the caller's client.
func Do(client *http.Client, req *http.Request, token string) (*http.Response, error) {
	if req.URL.User != nil {
		return nil, errors.New("geo: endpoint userinfo is forbidden")
	}
	if token != "" {
		if req.URL.Scheme != "https" {
			return nil, errors.New("geo: bearer authentication requires HTTPS")
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	safe := *client
	original := client.CheckRedirect
	safe.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !SameOrigin(req.URL, next.URL) {
			return errors.New("geo: cross-origin redirect refused")
		}
		if original != nil {
			return original(next, via)
		}
		if len(via) >= 10 {
			return errors.New("geo: too many redirects")
		}
		return nil
	}
	resp, err := safe.Do(req)
	if err != nil {
		// Preserve cancellation/timeout semantics without exposing query parameters.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = &url.Error{Op: ue.Op, URL: "[redacted]", Err: ue.Err}
		}
	}
	return resp, err
}
