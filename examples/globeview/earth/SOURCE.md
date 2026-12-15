# Pictures for the globe

Three pictures of the whole Earth, each 1,024 by 512 pixels in plain latitude
and longitude: 180° W at the left edge, 90° N at the top. `../earth.go` embeds
them. They are the only baked map output in this module.

| File | What | Bytes | SHA-256 |
| --- | --- | --- | --- |
| `toon-dusk.png` | the surface, dusk palette | 216,937 | `843bbc3094128da19441b478bf6c01235d6a967e28cd886ba67a6964957428a5` |
| `toon-day.png` | the surface, day palette | 260,549 | `0ec8ee2bd0cee6fc1f9fecefa6b01d6ce3a9451a270172e5866fc87df0cd0853` |
| `toon-lights.png` | city lights on a transparent background | 40,248 | `f72a03542a9d205681d5286e9e90b9632506f3d94f25e4ae27a1a207e1962ef4` |

- **Source.** [Natural Earth](https://www.naturalearthdata.com) vectors at
  1:110m, 1:50m and 1:10m, retrieved on 2026-11-30. Public domain. Made with
  Natural Earth.
- **How they were made.** They are the `overview` output of the `toon-dusk`,
  `toon-day` and `toon-lights` jobs in [`recipes/earth`](../../../recipes/earth)
  of this repository, with `overview` set to 1,024 by 512 and nothing else
  changed, baked by `ntmaps-pyramid` at commit `75ad2e0`. That recipe's README
  describes the styles and has the script that downloads the inputs.
