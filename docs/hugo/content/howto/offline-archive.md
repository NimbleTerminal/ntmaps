---
title: "Bake an offline tile archive"
weight: 10
---

# Bake an offline tile archive

`ntmaps-pyramid` bakes a [PMTiles](https://github.com/protomaps/PMTiles) archive from a tile service, so a program can show that map with no network. It also writes a provenance file that a later `check` verifies offline.

> **You are responsible for the terms of the service you point this at.** Many public tile servers forbid bulk downloads; OpenStreetMap Foundation servers do. The defaults are gentle (two requests at a time, two a second), but gentle is not the same as permitted. The tool carries the attribution and terms text you give it into its outputs. It does not read or judge them.

## 1. Install the command

```sh
go install -tags nodynamic nimbleterminal.dev/ntmaps/cmd/ntmaps-pyramid@latest
```

In a checkout, `task build-cmds` builds `bin/ntmaps-pyramid` the same way. The `nodynamic` tag makes WebP output identical on every machine.

## 2. Write a job

A job is one JSON file. This one keeps a block of tiles around one point from zoom 9 to 17, from a WMTS service you have permission to copy:

```json
{
  "plan": {
    "name": "city",
    "focus": {"lat": 48.8566, "lon": 2.3522, "min_zoom": 9, "max_zoom": 17, "span": 4}
  },
  "source": {"name": "ortho", "kind": "wmts", "url": "https://example.com/WMTSCapabilities.xml",
             "layer": "ortho", "date": "2024", "attribution": "© Example Survey", "terms": "CC BY 4.0"},
  "missing": "overzoom",
  "encode": {"format": "jpeg", "quality": 85}
}
```

- **`focus`** keeps a `span` by `span` block of tiles around the point at every zoom: all that a camera falling toward the point sees. To keep a plain area, use `boxes`.
- **`missing`** says what to do when the service has no tile: `"overzoom"` enlarges the nearest shallower tile it does have.
- **`attribution`** and **`terms`** are yours to state. They travel into the archive and the provenance file.

[Pyramid jobs](../../reference/pyramid-jobs/) lists every member and every kind of source.

## 3. Plan, bake, check

```sh
ntmaps-pyramid plan  job.json                 # tile count per zoom and a size estimate; fetches nothing
ntmaps-pyramid bake  -o out job.json          # archive and provenance file
ntmaps-pyramid check out/city.provenance.json # offline: hashes, and every planned tile present
```

Run `plan` first: it tells you how much you are about to ask a server for. A bake is resumable. Tiles are fetched through the disk cache with retries, so a second run asks the server only for what is missing.

| File in `out/` | Holds |
| --- | --- |
| `city.pmtiles` | the tiles |
| `city.provenance.json` | the job, each source's name, date, attribution and terms, which source supplied each tile, and the hashes of the outputs |
| `city.overview.jpg` or `.png` | a whole-Earth picture, when the job asks for an `overview` |

## 4. Use it

```sh
./bin/ntmaps-mapview -pmtiles out/city.pmtiles
```

```go
src, err := pmtiles.Open("out/city.pmtiles", pmtiles.Options{})   // nimbleterminal.dev/ntmaps/tile/pmtiles
mv.SetTileSource(src)
```

To fall back to an online source outside the archive's area, use `tile.FirstOf(src, online)`.

## What to expect

- **Same job, same bytes.** With one Go toolchain, the same job over the same source bytes gives byte-identical files. The provenance file has no timestamp for that reason.
- **No silent substitution.** Only sources listed under `fallbacks` are ever tried in place of the source, and the provenance file names every tile each one supplied.
- **A server that fails is not a missing tile.** After its retries, a server error or a timeout fails the bake.
- **A size limit.** A plan holds at most 100,000 tiles by default, because the archive is assembled in memory.
