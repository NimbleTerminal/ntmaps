---
title: "Geocoding"
weight: 50
---

# Geocoding

`SetLocation("a place name")` moves the map to a place by name, using `Config.Geocoder`. Nil means no geocoder: the command returns `MapCoordinates{Err: ...}` saying none is configured. No service is contacted by default.

## Choosing a geocoder

| Geocoder | Service |
| --- | --- |
| `&geocode.Nominatim{Endpoint: ..., UserAgent: ...}` | a Nominatim server, yours or the public one |
| `&geocode.NTCloud{}` | the NTCloud service at `https://geo.nimbleterminal.com/v1/geo/search` |
| your own `geocode.Geocoder` | anything else |

### Nominatim

Choosing public Nominatim is your program's decision, subject to its [usage policy](https://operations.osmfoundation.org/policies/nominatim/):

- at most one request a second **across all users of an application**;
- searches a person triggers only, with no autocomplete or systematic queries;
- a service that can be switched without a software update.

Nominatim's built-in pacing is per instance. It cannot enforce the limit across separate processes or users. Set its `UserAgent` separately from the map's.

### NTCloud

`geocode.NTCloud` implements `Geocoder` without local pacing and adds `Reverse(ctx, lat, lng)`.

| Field | Sets |
| --- | --- |
| `Endpoint` | a full search URL |
| `ReverseEndpoint` | a custom reverse route |
| `Token` | optional Bearer authentication, over HTTPS |
| `Client` | HTTP configuration |

Requests reject redirects to another origin, and authenticated reverse requests must use the configured search origin. Empty results return `geocode.ErrNotFound`; malformed coordinates and oversized responses fail.

## Privacy

Search text, reverse coordinates and neighborhood bounds are sent to the chosen service in URL query parameters and may reach its upstream provider. Avoid private input unless you control the service and how long it keeps requests. Whoever runs the service must enforce upstream budgets and usage policies; the adapter does not guarantee pacing or caching on the server.

## What the examples do

The interactive examples and browser demos use OpenStreetMap raster tiles with look-ahead fetching off.

- **Geocoding.** Browser builds, and native runs with a token, use NTCloud. Native runs without `NTCLOUD_TOKEN` fall back to public Nominatim.
- **Service root.** `-geo-url` or `NTMAPS_GEO_URL` (ending in `/v1/geo`); the default is `https://geo.nimbleterminal.com/v1/geo`. `NTMAPS_GEOCODER_URL` overrides the search URL alone.
- **Tokens.** Native examples read an optional `NTCLOUD_TOKEN` and send it only to `https://geo.nimbleterminal.com`. To authenticate to another service, also set `NTMAPS_GEO_TOKEN_ORIGIN=https://your-host[:port]`; a URL override alone never forwards a credential. Browser builds read no tokens from the environment.

Library clients take explicit fields and read none of these environment variables.
