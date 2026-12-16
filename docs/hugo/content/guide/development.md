---
title: "Development"
weight: 110
---

# Development

The repository uses [Task](https://taskfile.dev). `task list` prints every task.

## Checks

```sh
task test         # the tests of both modules
task ci           # formatting, dependencies, race tests, vet, native builds, the browser site and its smoke tests
task fuzz-smoke   # every fuzz target for ten seconds
```

`task ci` must pass before a change is committed. GitHub Pages deploys only after the same checks pass.

## Layout

| Where | What |
| --- | --- |
| the root module, `nimbleterminal.dev/ntmaps` | the widget and the `tile`, `geodata`, `geocode`, `city` and `georef` packages |
| `cmd/` | `ntmaps-pyramid`, `ntmaps-district`, [`ntmaps-buildings`](../../howto/world-buildings/), `ntmaps-georef` |
| `examples/` | a separate module for the demos, which owns the 3D and GPU dependencies |
| `recipes/` | ready-made jobs for the commands |
| `web/` | the browser gallery |
| `docs/hugo` | this guide |

Native tasks turn Go workspaces off. Browser builds use `wasm.work` to select the clipboard fork with browser support. Build them with `task build-wasm`.

After changing dependencies, run `task go-tidy` and `task notices`.

## The demos

```sh
task build              # the commands and every example, into bin/
task build-wasm-site    # the browser gallery, into web/
task serve-wasm-site    # serve it at http://localhost:8000/ntmaps/
task build-site         # the gallery with this guide at its /docs/, as Pages serves them
```

## Fuzzing

Fuzz targets (`FuzzXxx` functions in `fuzz_test.go` files) cover what arrives from outside: archives, GeoJSON and GPX files, style and job files, HTTP cache headers, and the geometry a program hands the widget. `go test` runs their seed inputs. `task fuzz-smoke` runs every target briefly the way the fuzzing fleet at [fuzz.nimbleterminal.com](https://fuzz.nimbleterminal.com) does, and `task fuzz TARGET=FuzzArchive FUZZTIME=5m` works one target harder. A failing input lands under `testdata/fuzz/`; commit it with the fix.

## This guide

The guide is a [Hugo](https://gohugo.io) site in `docs/hugo`, using the hugo-book theme (MIT) as a git submodule and the Open Sans fonts (SIL Open Font License, in `static/fonts`). It needs Hugo with a Sass compiler: either the extended build, which has one built in, or a current Hugo with [Dart Sass](https://gohugo.io/functions/css/sass/#dart-sass) installed (`brew install dart-sass`). Dart Sass prints deprecation warnings about the theme's `@import` rules; they are harmless.

```sh
git submodule update --init   # fetch the theme, once
task docs:hugo:serve          # serve the guide while editing it
task docs:hugo:build          # build it into docs/hugo/public
```

The guide's pictures are not copies: `hugo.toml` mounts the ones the examples and recipes already keep.

## Releases

On `main`, give the release a dated heading in `CHANGELOG.md`, such as
`## v0.7.0 (2026-12-15)`. Preview the GitHub Release body with
`python3 scripts/release-notes.py v0.7.0`, substituting the new version.
Commit the notes and push `main` before pushing the matching `vX.Y.Z` tag.

The tag push runs the full CI workflow on the tagged commit. Once it passes,
the Release workflow checks that the commit is on `main` and publishes the
matching changelog entry as a GitHub Release. A missing, duplicate, undated,
or empty entry stops publication. The Go module proxy serves the tag
independently. Pages publishes the guide and gallery from `main`.
