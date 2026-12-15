---
title: "Rendering"
weight: 60
---

# Rendering

## Render modes

| Mode | What it does | Where it works |
| --- | --- | --- |
| `ntmaps.RenderGlyph` (default) | half-block characters in color | any modern terminal |
| `ntmaps.RenderKitty` | a full-resolution picture through the Kitty graphics protocol | Kitty, Ghostty, WezTerm |

`mv.SetRenderMode(mode)` returns a command that redraws in the new mode. Leaving Kitty mode deletes the uploaded picture, so no ghost stays in the terminal.

To start in Kitty mode wherever it is available, set `ntmaps.Config{PreferKitty: true}`. The map begins with glyphs and switches once the terminal answers that it supports the protocol. It never overrides a mode chosen with `SetRenderMode`.

## How pictures reach the terminal

| `Config.KittyMedium` | Use |
| --- | --- |
| direct (default) | works everywhere, including over SSH |
| `ntmaps.KittyMediumSharedMemory` | faster, for a terminal on the same machine or a browser bridge that supports it |

A shared-memory failure falls back to direct transmission. Call `mv.Close()` after the program exits to release pending shared-memory pictures.

```sh
go -C examples run ./explorer -medium shm
```

## Drawing is asynchronous

Both modes present asynchronously. Run the commands the map returns and keep forwarding messages until it finishes; `View` read straight after a setter may still show the previous frame. Presentations run one at a time: input that arrives while a frame is being sent is queued, and the newest picture is shown when it is done.

A draw paints the tiles already in memory, fetches the rest and repaints as they arrive, about ten times a second, with a Loading badge until the last one lands. Panning across tiles seen before fetches nothing. A program that captures the first frame should wait until no draw is in flight, or it may capture placeholder tiles.

## Sharper and closer

| Setting | Does | Cost |
| --- | --- | --- |
| `Config.Oversample: N` (a power of two) | draws the same area at N times the resolution per cell, using tiles `log2(N)` zooms deeper | N² times the tiles; no visible gain in glyph mode |
| `Config.OpticalZoom` / `mv.SetOpticalZoom(n)` | magnifies the picture already composed by `2^n`, with no fetch | pixelated at high `n` |

Oversampling never takes the tile zoom past the source's `MaxZoom`. Optical zoom is how to go past that ceiling. The two combine.

## Extreme shapes

A map is correct at any shape of widget, but in a very wide or very tall one (a status bar of 100 by 5 cells) it is hard to read. `Config.MaxAspectRatio: 3.0` lets the shape range up to 3:1 either way. Beyond that the map is drawn at the limit and centered, and the rest is filled with `Config.LetterboxColor` (opaque black by default; `color.Transparent` shows the terminal's background). The default `0` fills the widget at any shape.

## Caches behind a draw

| Cache | Holds | Tune with |
| --- | --- | --- |
| Tiles in memory | 256 tiles per loader | `Config.TileCacheCap` |
| Tiles on disk | 500 MiB, native only | [The tile cache](../caching/) |
| Composed views | 16 per map | `Config.RenderCacheCap` (`-1` disables) |

Pass one `Config.Loader` to several maps to share the tile caches. A newer draw cancels the fetches of the one it replaces, except for tiles both need.

In Kitty mode the map keeps a canvas twice the view's width and height when the surrounding tiles are already cached, so nearby pans reuse it. This fetches no extra tiles. Such canvases are capped at 16 million pixels.

## In a browser

The WebAssembly demos use Kitty shared-memory transport through [booba](https://nimbleterminal.dev/booba) and start in Kitty mode; `g` switches to glyphs.

Serve them over `https` or from `localhost`. On a plain `http` origin that is not localhost, Safari 26 and later runs WebAssembly interpreted, roughly twenty times slower, and hides WebGPU. To test from another device, put the site behind TLS instead of opening the LAN address.
