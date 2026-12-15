---
title: "The tile cache"
weight: 80
---

# The tile cache

Native programs keep tiles in memory and on disk. Browser builds keep them in memory and rely on the browser's HTTP cache.

## Settings

| `Config` field | Default | Meaning |
| --- | --- | --- |
| `TileCacheCap` | 256 tiles | the memory cache, per loader |
| `TileCacheDir` | under the user cache directory | where tiles are kept on disk |
| `TileCacheDiskCap` | 500 MiB | zero is the default; negative is unlimited |
| `TileCacheDefaultTTL` | seven days | freshness when the server gives none; negative always revalidates |
| `DisableDiskCache` | false | true turns off all disk access |

With your own loader, use `tile.Options{Dir: ..., DiskCap: ..., DefaultTTL: ...}`; an empty `Dir` turns off disk storage. Use a directory dedicated to tiles: pruning may remove files anywhere inside it.

## What it honors

- **Freshness.** `Cache-Control: max-age`, `Expires`, `Date` and `Age`. `s-maxage` is ignored.
- **Revalidation.** A stale entry is sent with its `ETag` and `Last-Modified`. A 304 refreshes it; a 200 replaces it.
- **Failures.** A network failure or a 5xx answer serves the stale tile, without extending its freshness.
- **`no-store`** prevents storage and removes an existing entry. **`no-cache`** stores but revalidates on every use.

## On disk

Each cache file holds a version marker, a line of metadata (at most 16 KiB) and at most 8 MiB of encoded picture. A file is replaced whole by an atomic rename, so a reader never sees metadata that belongs to other pixels. Source names become SHA-256 directory names.

Reading a file updates its modification time, and the least recently used files are pruned toward 90% of the cap. Several processes can share the directory; totals are approximate and may briefly exceed the cap while writers overlap.

## Sources and the cache

| A source that implements | Gets |
| --- | --- |
| `tile.DataSource` | the disk cache, with default freshness |
| `tile.MetadataSource` | cache headers and conditional requests |
| `tile.DiskCachePolicy` returning false | no disk cache; PMTiles archives do this already |

`tile.FirstOf` keeps each of its sources' own policy.
