---
title: "Turn a large picture into tiles"
weight: 30
---

# Turn a large picture into tiles

A picture of the whole Earth, or of a region, in plain latitude and longitude can be cut into a tile archive and a smaller whole-Earth overview. The recipe's worked example is NASA's Blue Marble, 21,600 by 10,800 pixels.

## 1. Bake the worked example

```sh
task build-cmds
sh recipes/earth/fetch.sh basic    # 37 MB: the Blue Marble picture and the simpler vector job's files
bin/ntmaps-pyramid bake  -no-cache -o recipes/earth/out recipes/earth/bluemarble.json
bin/ntmaps-pyramid check recipes/earth/out/bluemarble.provenance.json
```

It needs about 0.5 GB of memory while the picture is decoded.

## 2. Use your own picture

Copy `recipes/earth/bluemarble.json` and change its source. A picture is PNG, JPEG or TIFF.

One picture of the whole Earth needs only its path:

```text
"source": {"name": "mine", "kind": "raster",
  "pictures": [{"path": "world.jpg"}],
  "date": "2024", "attribution": "© Me", "terms": "all rights reserved"}
```

A picture of a region says which box it covers. Several pictures that tile together without overlapping are listed the same way, each with its box:

```text
"pictures": [
  {"path": "west.png", "south": -90, "west": -180, "north": 90, "east": 0},
  {"path": "east.png", "south": -90, "west": 0,    "north": 90, "east": 180}
]
```

Give the `attribution` and `terms` as the picture's publisher states them. Then set the plan to the area and zooms you want; [Pyramid jobs](../../reference/pyramid-jobs/) lists the members.

## 3. Budget the memory

Go decodes a whole picture into memory, so that is the cost.

| Picture | In use |
| --- | --- |
| 21,600 by 10,800 JPEG | about 0.5 GB |
| 21,600 by 21,600 PNG | about 2 GB |
| over 2^30 pixels | refused |

Only `keep` pictures (default 1) are held decoded at once, however many the source has. Decoding is the slow part, so raise `keep` if memory allows.

## What you get

Tiles are averaged where the picture is shrunk and interpolated where it is enlarged, and they wrap at the date line. The overview keeps the polar caps, which Web Mercator tiles cannot show.
