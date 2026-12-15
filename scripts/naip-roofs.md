# naip-roofs.py

Samples one roof colour per Overture building from public NAIP aerial imagery and writes a per-cell sidecar that the Go baker reads to colour roofs and walls.

## Requirements

Python 3.10+ with `numpy`, `rasterio`, `pyproj`, `shapely` (2.x). Nothing else; the catalogue is queried anonymously over HTTPS with the generic user agent `naip-roof-sampler`, and no identifying information is sent. Run it on a machine with a fast connection: each NAIP image is read at about 1.2 m from cloud-optimised GeoTIFFs and cached locally.

## Usage

```
python3 scripts/naip-roofs.py --extract DIR --release R --bounds=W,S,E,N [--cache DIR] [--workers N] [--force] [--keep-cache]
python3 scripts/naip-roofs.py --self-test
```

- `--extract DIR --release R`: the Overture extract, laid out as `DIR/R/c_<lon>_<lat>.ndjson.gz`, one JSON row per feature with `id`, `type` and a GeoJSON `geometry`. Every `type == "building"` row of a cell's file is sampled: the extract assigned it to that cell, so it is kept even when its own bounding-box centre lies a fraction of a metre over the cell's edge.
- `--bounds=W,S,E,N`: degrees. The bounds select cells, they do not clip buildings: every 1 degree cell touching the bounds that has an extract file is sampled whole, so a box smaller than a cell still writes a complete sidecar. Write the flag with `=`: argparse reads a negative west bound after a space (`--bounds -74,41,-73,42`) as another option and fails, so pass `--bounds=-74,41,-73,42`.
- `--cache DIR`: where downsampled images are kept while a cell is sampled (default `~/.cache/naip-roofs`). Once a cell's sidecar is written, the images read for it are deleted, so the cache holds about one cell's images at a time; a neighbouring cell that shares an image at its edge reads it again. A cell that fails, or has no imagery, leaves its images for the next run.
- `--keep-cache`: keep every image in the cache after its cell's sidecar is written, to resample without reading them again.
- `--workers N`: images read in parallel (default 4). Each in-flight image holds a few hundred MB.
- `--force`: rewrite sidecars that already exist. Without it an existing sidecar is skipped.
- `--self-test`: builds a synthetic two-image raster (plus a small third image) with a known colour offset in a temporary directory, runs catalogue selection, sampling, balancing and cell writing with no network (whole cells from a sub-cell box, the cache emptied after a cell or kept with `--keep-cache`, an empty catalogue answer, failed writes), prints `self-test ok` or exits non-zero.

Exit status is non-zero if any cell failed (for example the catalogue was unreachable). A failed cell writes nothing, and no temporary file is left behind.

A cell with buildings of which none could be sampled (outside NAIP coverage, or the catalogue answered with nothing) is not a failure, since areas outside NAIP are normal: it writes no sidecar, so the next run samples it again, and logs `warning: cell <lon>,<lat>: ... no sidecar written`. The run ends with a summary line counting the cells by outcome, which shows such cells:

```
done: 3 cells: 1 written, 0 skipped (sidecar exists), 0 without an extract file, 1 without buildings, 1 with no imagery (no sidecar written), 0 failed
```

## Output

`DIR/R/roofs/c_<lon>_<lat>.ndjson.gz`, gzip-compressed NDJSON, written through a temporary name and renamed, rows sorted by `id`. An extract file that is empty (zero bytes or an empty gzip), or has no building rows, produces no sidecar. A cell with buildings but no imagery over any of them produces no sidecar either, and an existing one is left as it is.

Each row has exactly these keys:

| key | value |
| :-- | :-- |
| `id` | Overture building id (string) |
| `rgb` | `[r, g, b]` integers 0-255, sRGB, after colour balance |
| `npix` | number of pixels sampled under the footprint |
| `ndvi` | mean NDVI over those pixels, 3 decimals |
| `image` | NAIP catalogue item id the colour came from |
| `date` | acquisition date, `YYYY-MM-DD` |

Every sampled building is written. The baker applies the filtering itself (`npix >= 4`, `ndvi < 0.3`).

## Sampling

- The newest catalogue item for each quarter-quad (`m_<quad>_<corner>`) is used. A building is assigned to the first image, in quad-key order, whose bounding box holds the building's bounding-box centre and that has pixels under it.
- Each image is read at about 1.2 m (box-averaged from the native resolution) and cached.
- The footprint is projected to the image CRS and shrunk by 1 m (kept whole if that empties it) to stay off walls and shadows.
- Pixels that are zero in all four bands (no data) are ignored, so buildings in the empty corner of a rotated image fall through to the next image.
- The colour is the per-channel median of the pixels in linear light, converted back to sRGB. NDVI is `(NIR - R) / (NIR + R)`, averaged over the pixels.
- A three-band image (no near infrared) is still sampled: its NDVI is written as 0, so none of its roofs is rejected as vegetation.

## Colour balance

Images from different dates and flights differ in exposure and white point, which shows as visible seams between quarter-quads. After sampling a cell:

1. For each image, take its rows with `npix >= 4` and `ndvi < 0.3` and compute the median roof colour per channel in linear light.
2. The target is the per-channel median of those image medians, each image weighted equally.
3. Every row of an image (including vegetation rows) is multiplied per channel by target divided by that image's median, clamped to 0-1 in linear light, then converted to sRGB.
4. An image with fewer than 50 such rows is left unscaled and does not contribute to the target.

One line is logged per image with its factors (`balance <image>: N roof rows, factors r=.. g=.. b=..`). Balancing is per cell, so two runs over neighbouring cells can pick slightly different targets across a cell border.

## Known limits

- Tall buildings lean in the image. NAIP is orthorectified to the ground, not to roofs, so a tower's roof is displaced away from its footprint and the sampled pixels can be street, neighbouring roofs or facade. The baker ignores colours for buildings 50 m and taller.
- Tree canopy overhanging a roof is mixed into the sample. The NDVI filter catches heavy cover only.
- Shadows and dark roofs read low; small buildings (a few pixels at 1.2 m) are noisy, hence the `npix` threshold.
- Roof colour is not wall colour; the baker derives walls from the roof colour.
- Imagery covers the United States only, and its age varies by state (`date` records it).
- The balance rule assumes most roofs are similar across an image; a cell dominated by one unusual roof type will be pulled towards it.
