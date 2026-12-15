#!/usr/bin/env python3
"""Sample one roof colour per Overture building from NAIP aerial imagery.

usage: naip-roofs.py --extract DIR --release R --bounds=W,S,E,N [--cache DIR]
                     [--workers N] [--force] [--keep-cache]
       naip-roofs.py --self-test

For every 1 degree cell touching the bounds that has an extract file
DIR/R/c_<lon>_<lat>.ndjson.gz, reads every type=building row of that file (the
extract put each in its cell; the bounds select cells, they do not clip
buildings), finds the newest NAIP image per quarter-quad in the Planetary
Computer STAC catalogue (anonymous), reads each image at about 1.2 m, and
writes DIR/R/roofs/c_<lon>_<lat>.ndjson.gz with one row per sampled building:
id, rgb, npix, ndvi, image, date. A cell with buildings but none sampled (no
imagery) gets no sidecar. See naip-roofs.md.
"""
import argparse
import concurrent.futures
import gzip
import json
import math
import os
import shutil
import sys
import tempfile
import time
import urllib.request

import numpy as np
import rasterio
import shapely
from pyproj import Transformer
from rasterio import features
from rasterio.enums import Resampling
from shapely.geometry import shape

STAC = "https://planetarycomputer.microsoft.com/api/stac/v1/search"
SAS = "https://planetarycomputer.microsoft.com/api/sas/v1/token/naip"
USER_AGENT = "naip-roof-sampler"
TARGET_GSD = 1.2  # metres per pixel the images are read at
SHRINK = 1.0  # metres the footprint is shrunk by before sampling
MIN_PIXELS = 4  # a row with fewer pixels is not trusted
MAX_NDVI = 0.3  # a row at or above this is vegetation, not a roof
BALANCE_MIN_ROWS = 50  # an image with fewer usable rows is left unscaled


def log(msg):
    print(msg, file=sys.stderr, flush=True)


def remove_quietly(path):
    try:
        os.remove(path)
    except FileNotFoundError:
        pass


# ---------------------------------------------------------------- colour ----

def srgb_to_linear_lut():
    v = np.arange(256) / 255.0
    return np.where(v <= 0.04045, v / 12.92, ((v + 0.055) / 1.055) ** 2.4).astype(np.float32)


LUT = srgb_to_linear_lut()


def linear_to_srgb8(v):
    v = np.clip(v, 0, 1)
    s = np.where(v <= 0.0031308, v * 12.92, 1.055 * np.power(v, 1 / 2.4) - 0.055)
    return np.round(s * 255).astype(np.uint8)


# ------------------------------------------------------------- catalogue ----

def http_json(url, body=None):
    req = urllib.request.Request(
        url,
        data=json.dumps(body).encode() if body else None,
        headers={"content-type": "application/json", "user-agent": USER_AGENT},
    )
    last = None
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                return json.load(r)
        except OSError as e:  # URLError, timeouts, connection resets
            last = e
            time.sleep(2 * (attempt + 1))
    raise last


def search_catalogue(bbox):
    """All NAIP items intersecting bbox (w, s, e, n)."""
    items, body, url = [], {"collections": ["naip"], "bbox": list(bbox), "limit": 250}, STAC
    while True:
        d = http_json(url, body)
        items += d["features"]
        nxt = [l for l in d.get("links", []) if l["rel"] == "next"]
        if not nxt:
            return items
        url, body = nxt[0]["href"], nxt[0].get("body")


def quad_key(item_id):
    # ct_m_4107360_se_18_060_20250704 -> m_4107360_se
    return "_".join(item_id.split("_")[1:4])


def item_date(item):
    return item["properties"]["datetime"][:10]


def newest_per_quad(items):
    """The newest item of each quarter-quad, sorted by quad key."""
    best = {}
    for f in items:
        k = quad_key(f["id"])
        if k not in best or item_date(f) > item_date(best[k]):
            best[k] = f
    return [best[k] for k in sorted(best)]


class NaipFetcher:
    """Reads items at about 1.2 m into a local GeoTIFF cache, in a thread pool."""

    def __init__(self, cache, workers):
        self.cache = cache
        os.makedirs(cache, exist_ok=True)
        self.pool = concurrent.futures.ThreadPoolExecutor(max_workers=workers)
        self.futures = {}

    def _submit(self, item):
        if item["id"] not in self.futures:
            self.futures[item["id"]] = self.pool.submit(self._fetch, item)
        return self.futures[item["id"]]

    def prefetch(self, items):
        for it in items:
            self._submit(it)

    def path(self, item):
        return self._submit(item).result()

    def evict(self, items):
        """Deletes the cached images of items, once any read of them still in
        flight has ended, so that a later cell reads them again."""
        for it in items:
            fut = self.futures.pop(it["id"], None)
            if fut is not None and not fut.cancel():
                try:
                    fut.result()
                except Exception:  # a failed read wrote nothing to delete
                    pass
            remove_quietly(self.local(it))

    def close(self):
        self.pool.shutdown(wait=True, cancel_futures=True)

    def local(self, item):
        return os.path.join(self.cache, item["id"] + ".tif")

    def _fetch(self, item):
        local = self.local(item)
        if os.path.exists(local):
            return local
        href = item["assets"]["image"]["href"] + "?" + http_json(SAS)["token"]
        with rasterio.Env(GDAL_DISABLE_READDIR_ON_OPEN="EMPTY_DIR", CPL_VSIL_CURL_ALLOWED_EXTENSIONS=".tif"):
            with rasterio.open(href) as ds:
                f = max(1, round(TARGET_GSD / abs(ds.transform.a)))
                h, w = ds.height // f, ds.width // f
                if ds.count >= 4:
                    data = ds.read([1, 2, 3, 4], out_shape=(4, h, w), resampling=Resampling.average)
                else:
                    # A three-band image has no near infrared. Red stands in
                    # for it, so the vegetation index is 0 and no roof is
                    # rejected as under trees.
                    data = ds.read([1, 2, 3, 1], out_shape=(4, h, w), resampling=Resampling.average)
                tr = ds.transform * rasterio.Affine.scale(ds.width / w, ds.height / h)
                prof = dict(driver="GTiff", height=h, width=w, count=4, dtype="uint8", crs=ds.crs,
                            transform=tr, compress="deflate", tiled=True)
        write_tif(local, data, prof)
        return local


def write_tif(path, data, prof):
    """Writes a GeoTIFF through a temporary name, removed if the write fails."""
    tmp = f"{path}.{os.getpid()}.tmp"
    try:
        with rasterio.open(tmp, "w", **prof) as out:
            out.write(data)
        os.replace(tmp, path)
    except BaseException:
        remove_quietly(tmp)
        raise


# -------------------------------------------------------------- extract ----

def cells_for_bounds(bounds):
    """Integer (lon, lat) of every 1 degree cell the bounds overlap."""
    w, s, e, n = bounds
    return [(lon, lat)
            for lon in range(math.floor(w), max(math.ceil(e) - 1, math.floor(w)) + 1)
            for lat in range(math.floor(s), max(math.ceil(n) - 1, math.floor(s)) + 1)]


def load_buildings(path):
    """(ids, geometries) of every type=building row of a cell's extract file.
    The extract put each row in its cell, so none is left out here, not even
    one whose own bbox centre falls a fraction of a metre over the cell's edge."""
    ids, geoms = [], []
    with gzip.open(path, "rt") as fh:
        for line in fh:
            if '"building"' not in line:  # cheap pre-filter; building_part has no such token
                continue
            r = json.loads(line)
            if r.get("type") != "building":
                continue
            ids.append(r["id"])
            geoms.append(shape(r["geometry"]))
    arr = np.empty(len(geoms), dtype=object)
    arr[:] = geoms
    return ids, arr


# ------------------------------------------------------------- sampling ----

def group_median(lab, vals, n, count):
    """Per-label median (upper median for even counts) of vals; 0 where count is 0."""
    order = np.lexsort((vals, lab))
    sl, sv = lab[order], vals[order]
    if len(sv) == 0:
        return np.zeros(n)
    lo = np.searchsorted(sl, np.arange(n), "left")
    mid = np.minimum(lo + count // 2, len(sv) - 1)
    return np.where(count > 0, sv[mid], 0)


def sample_raster(path, geoms):
    """Sample footprints (lon/lat shapely geometries) from a 4-band RGBN GeoTIFF.

    Returns (lin, npix, ndvi): per-channel median in linear light (n, 3), pixel
    count, mean NDVI. Footprints are shrunk SHRINK metres (kept whole if that
    empties them); pixels that are zero in all four bands (no data) are skipped.
    """
    n = len(geoms)
    with rasterio.open(path) as ds:
        data, tr, crs = ds.read(), ds.transform, ds.crs
    proj = Transformer.from_crs("EPSG:4326", crs, always_xy=True)
    g = shapely.transform(geoms, lambda c: np.column_stack(proj.transform(c[:, 0], c[:, 1])))
    g = np.where(shapely.is_valid(g), g, shapely.make_valid(g))
    inner = shapely.buffer(g, -SHRINK)
    g = np.where(shapely.is_empty(inner), g, inner)
    shapes = [(geom, i + 1) for i, geom in enumerate(g) if not geom.is_empty]
    if not shapes:
        return np.zeros((n, 3)), np.zeros(n, dtype=np.int32), np.zeros(n)
    label = features.rasterize(shapes, out_shape=data.shape[1:], transform=tr, fill=0, dtype="int32")
    mask = (label > 0) & (data[:4] != 0).any(axis=0)
    lab = label[mask] - 1
    count = np.bincount(lab, minlength=n)
    lin = np.stack([group_median(lab, LUT[data[b][mask]], n, count) for b in range(3)], axis=1)
    red, nir = data[0][mask].astype(np.float32), data[3][mask].astype(np.float32)
    nd = (nir - red) / np.maximum(nir + red, 1)
    ndvi = np.bincount(lab, weights=nd, minlength=n) / np.maximum(count, 1)
    return lin, count.astype(np.int32), ndvi


class Samples:
    """Sampled buildings: ids, linear-light colour, pixel count, NDVI, and the
    index into `images` ((item id, date)) each was sampled from. `read` is
    every item handed to the fetcher, sampled from or not."""

    def __init__(self, ids, lin, npix, ndvi, image, images, read=()):
        self.ids, self.lin, self.npix, self.ndvi, self.image, self.images = ids, lin, npix, ndvi, image, images
        self.read = list(read)


def sample_buildings(ids, geoms, items, fetcher):
    """Sample each building from the first image (in `items` order) whose bbox
    holds its bbox centre and that has pixels under it."""
    n = len(ids)
    cent = shapely.centroid(shapely.envelope(geoms))
    cx, cy = shapely.get_x(cent), shapely.get_y(cent)
    usable = []
    for it in items:
        qb = it["bbox"]
        inside = (cx >= qb[0]) & (cx < qb[2]) & (cy >= qb[1]) & (cy < qb[3])
        if inside.any():
            usable.append((it, inside))
    fetcher.prefetch([it for it, _ in usable])
    done = np.zeros(n, dtype=bool)
    lin, npix, ndvi = np.zeros((n, 3)), np.zeros(n, dtype=np.int32), np.zeros(n)
    image = np.full(n, -1, dtype=np.int32)
    images = []
    for it, inside in usable:
        sel = np.where(inside & ~done)[0]
        if len(sel) == 0:
            continue
        s_lin, s_npix, s_ndvi = sample_raster(fetcher.path(it), geoms[sel])
        ok = s_npix > 0
        idx = sel[ok]
        log(f"{it['id']}: {len(sel)} candidates, {ok.sum()} sampled")
        if len(idx) == 0:
            continue
        images.append((it["id"], item_date(it)))
        lin[idx], npix[idx], ndvi[idx] = s_lin[ok], s_npix[ok], s_ndvi[ok]
        image[idx] = len(images) - 1
        done[idx] = True
    k = np.where(done)[0]
    return Samples([ids[i] for i in k], lin[k], npix[k], ndvi[k], image[k], images, [it for it, _ in usable])


def balance(s, min_rows=BALANCE_MIN_ROWS, logf=log):
    """Scale each image's rows per channel in linear light so that the image's
    median roof colour (rows with npix >= MIN_PIXELS and ndvi < MAX_NDVI) equals
    the median of the images' medians. Images with fewer than min_rows such rows
    are left unscaled and do not contribute to the target."""
    roof = (s.npix >= MIN_PIXELS) & (s.ndvi < MAX_NDVI)
    meds = {}
    for k, (iid, _) in enumerate(s.images):
        sel = (s.image == k) & roof
        if sel.sum() >= min_rows:
            meds[k] = np.median(s.lin[sel], axis=0)
    if not meds:
        for k, (iid, _) in enumerate(s.images):
            logf(f"balance {iid}: {int(((s.image == k) & roof).sum())} roof rows < {min_rows}, unscaled")
        return
    target = np.median(np.stack(list(meds.values())), axis=0)
    for k, (iid, _) in enumerate(s.images):
        rows = int(((s.image == k) & roof).sum())
        if k not in meds:
            logf(f"balance {iid}: {rows} roof rows < {min_rows}, unscaled")
            continue
        factor = np.where(meds[k] > 0, target / np.where(meds[k] > 0, meds[k], 1), 1.0)
        m = s.image == k
        s.lin[m] = np.clip(s.lin[m] * factor, 0, 1)
        logf(f"balance {iid}: {rows} roof rows, factors r={factor[0]:.3f} g={factor[1]:.3f} b={factor[2]:.3f}")


def sidecar_rows(s):
    rgb = linear_to_srgb8(s.lin)
    rows = []
    for i in range(len(s.ids)):
        iid, date = s.images[s.image[i]]
        rows.append({"id": s.ids[i], "rgb": [int(v) for v in rgb[i]], "npix": int(s.npix[i]),
                     "ndvi": round(float(s.ndvi[i]), 3), "image": iid, "date": date})
    rows.sort(key=lambda r: r["id"])
    return rows


def write_sidecar(rows, path):
    """Writes the rows through a temporary name, removed if the write fails."""
    os.makedirs(os.path.dirname(path), exist_ok=True)
    tmp = f"{path}.{os.getpid()}.tmp"
    try:
        with open(tmp, "wb") as raw:
            with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as gz:
                for r in rows:
                    gz.write((json.dumps(r, separators=(",", ":")) + "\n").encode())
        os.replace(tmp, path)
    except BaseException:
        remove_quietly(tmp)
        raise


# ------------------------------------------------------------- driver ----

# What became of a cell, in the order the closing summary lists them.
OUTCOMES = ("written", "skipped", "no extract", "no buildings", "no imagery", "failed")


def process_cell(extract, release, cell, search, fetcher, force=False, keep_cache=False, logf=log):
    """Samples every building of the cell's extract file and writes its
    sidecar. Returns (outcome, status): the outcome is one of OUTCOMES. A cell
    with buildings but none sampled gets no sidecar (an existing one is left
    alone): the area is outside NAIP, or the catalogue answered with nothing.
    Once the sidecar is written, the images read for it leave the cache unless
    keep_cache."""
    lon, lat = cell
    name = f"c_{lon}_{lat}.ndjson.gz"
    src = os.path.join(extract, release, name)
    out = os.path.join(extract, release, "roofs", name)
    if not os.path.exists(src):
        return "no extract", "no extract file"
    if os.path.exists(out) and not force:
        return "skipped", "exists, skipped"
    ids, geoms = load_buildings(src)
    if not ids:
        return "no buildings", "no buildings"
    cent = shapely.centroid(shapely.envelope(geoms))
    cx, cy = shapely.get_x(cent), shapely.get_y(cent)
    pad = 1e-4
    box = (float(cx.min()) - pad, float(cy.min()) - pad, float(cx.max()) + pad, float(cy.max()) + pad)
    items = newest_per_quad(search(box))
    logf(f"cell {lon},{lat}: {len(ids)} buildings, {len(items)} quarter-quads")
    samples = sample_buildings(ids, geoms, items, fetcher)
    if not samples.ids:
        logf(f"warning: cell {lon},{lat}: none of its {len(ids)} buildings sampled from {len(items)} quarter-quads "
             "(outside NAIP, or the catalogue answered with nothing); no sidecar written")
        return "no imagery", f"no imagery for {len(ids)} buildings, no sidecar written"
    balance(samples, logf=logf)
    rows = sidecar_rows(samples)
    write_sidecar(rows, out)
    if not keep_cache:
        fetcher.evict(samples.read)
    return "written", f"wrote {len(rows)} of {len(ids)} buildings"


def summary(counts):
    """The closing line of a run, counting the cells by outcome."""
    return (f"done: {sum(counts.values())} cells: {counts['written']} written, "
            f"{counts['skipped']} skipped (sidecar exists), {counts['no extract']} without an extract file, "
            f"{counts['no buildings']} without buildings, "
            f"{counts['no imagery']} with no imagery (no sidecar written), {counts['failed']} failed")


def run(extract, release, bounds, search, fetcher, force=False, keep_cache=False, logf=log):
    """Processes every cell the bounds touch, whole. Returns the count of
    cells by outcome (OUTCOMES), which the closing log line gives too."""
    counts = dict.fromkeys(OUTCOMES, 0)
    for cell in cells_for_bounds(bounds):
        try:
            outcome, status = process_cell(extract, release, cell, search, fetcher, force, keep_cache, logf)
        except Exception as e:  # keep going; report at the end
            outcome, status = "failed", f"FAILED: {type(e).__name__}: {e}"
        counts[outcome] += 1
        logf(f"c_{cell[0]}_{cell[1]}: {status}")
    logf(summary(counts))
    return counts


# ------------------------------------------------------------ self-test ----

def check(cond, msg):
    if not cond:
        raise AssertionError(msg)


def self_test():
    from rasterio.transform import from_origin
    from shapely.geometry import box as sbox, mapping

    crs = "EPSG:32618"
    to_utm = Transformer.from_crs("EPSG:4326", crs, always_xy=True)
    to_ll = Transformer.from_crs(crs, "EPSG:4326", always_xy=True)
    e0, n0 = to_utm.transform(-73.5, 41.05)  # a point inside cell c_-74_41

    def ll_poly(x, y, size=8.0):
        poly = sbox(e0 + x, n0 + y, e0 + x + size, n0 + y + size)
        return shapely.transform(poly, lambda c: np.column_stack(to_ll.transform(c[:, 0], c[:, 1])))

    # Colours as (r, g, b, nir) bytes. Each image has its own offset.
    colours = {
        "A": {"grey": (150, 148, 140, 120), "brick": (160, 90, 70, 100), "veg": (60, 120, 50, 200)},
        "B": {"grey": (120, 130, 150, 110), "brick": (128, 81, 77, 90), "veg": (50, 100, 45, 190)},
        "C": {"grey": (100, 100, 100, 90)},
    }
    # image -> (origin x, origin y, columns, rows, nodata columns from the east edge)
    layout = {"A": (0.0, 0.0, 120, 120, 12), "B": (129.6, 0.0, 120, 120, 0), "C": (0.0, 200.0, 120, 120, 0)}
    ids_of = {"A": "ct_m_4107360_se_18_060_20220704", "B": "ct_m_4107360_sw_18_060_20230611",
              "C": "ct_m_4107361_se_18_060_20240801"}
    old_a = "ct_m_4107360_se_18_060_20180702"

    # Buildings: (id, class, image, polygon). 31 grey, 28 brick, 3 vegetation per
    # image plus the bar on the overlap (brick, in B); C has 10 grey.
    blds = []

    def add(img, kinds, x0, y0):
        for j, kind in enumerate(kinds):
            blds.append((f"{img}{j:03d}", kind, img, ll_poly(x0 + 12 * (j % 10), y0 + 12 * (j // 10))))

    kinds = ["grey"] * 31 + ["brick"] * 28 + ["veg"] * 3
    add("A", kinds, 4, 4)
    add("B", kinds, 150, 4)
    add("C", ["grey"] * 10, 4, 204)
    blds.append(("X000", "brick", "B", ll_poly(132, 124)))  # in A's no-data strip, so B's
    blds.append(("Z000", "grey", None, ll_poly(0, 500)))  # no imagery at all

    with tempfile.TemporaryDirectory() as tmp:
        # Rasters, painted from the same footprints.
        tifs, items = {}, []
        for img, (ox, oy, cols, rows, nodata) in layout.items():
            arr = np.full((4, rows, cols), 10, dtype=np.uint8)  # background
            tr = from_origin(e0 + ox, n0 + oy + rows * TARGET_GSD, TARGET_GSD, TARGET_GSD)
            for kind, rgbn in colours[img].items():
                polys = []
                for _, k, im, g in blds:
                    if im == img and k == kind:
                        polys.append(shapely.transform(g, lambda c: np.column_stack(to_utm.transform(c[:, 0], c[:, 1]))))
                if polys:
                    m = features.rasterize([(p, 1) for p in polys], out_shape=(rows, cols), transform=tr, fill=0,
                                           dtype="uint8").astype(bool)
                    for b in range(4):
                        arr[b][m] = rgbn[b]
            if nodata:
                arr[:, :, cols - nodata:] = 0
            path = os.path.join(tmp, ids_of[img] + ".tif")
            with rasterio.open(path, "w", driver="GTiff", height=rows, width=cols, count=4, dtype="uint8",
                               crs=crs, transform=tr) as ds:
                ds.write(arr)
            tifs[ids_of[img]] = path
            west, south, east, north = Transformer.from_crs(crs, "EPSG:4326", always_xy=True).transform_bounds(
                e0 + ox, n0 + oy, e0 + ox + cols * TARGET_GSD, n0 + oy + rows * TARGET_GSD)
            items.append({"id": ids_of[img], "bbox": [west, south, east, north],
                          "properties": {"datetime": ids_of[img][-8:-4] + "-" + ids_of[img][-4:-2] + "-" +
                                         ids_of[img][-2:] + "T00:00:00Z"}})
        # An older image of A's quarter-quad that must never be read.
        items.append({**items[0], "id": old_a, "properties": {"datetime": "2018-07-02T00:00:00Z"}})

        class Fetcher:
            def prefetch(self, its):
                pass

            def path(self, it):
                check(it["id"] in tifs, f"read {it['id']}, which is not the newest of its quad")
                return tifs[it["id"]]

        # --- catalogue helpers
        newest = newest_per_quad(items)
        check([i["id"] for i in newest] == sorted(ids_of.values(), key=quad_key),
              f"newest_per_quad: {[i['id'] for i in newest]}")

        # --- sampling, unbalanced
        sample_ids = [b[0] for b in blds]
        geoms = np.empty(len(blds), dtype=object)
        geoms[:] = [b[3] for b in blds]
        s = sample_buildings(sample_ids, geoms, newest, Fetcher())
        check(len(s.ids) == len(blds) - 1, f"sampled {len(s.ids)} of {len(blds)}; expected all but Z000")
        check("Z000" not in s.ids, "Z000 has no imagery and must not be sampled")
        row = {i: k for k, i in enumerate(s.ids)}
        want = {b[0]: (b[1], b[2]) for b in blds}

        def srgb_of(i):
            return linear_to_srgb8(s.lin[row[i]][None, :])[0]

        for i, (kind, img) in want.items():
            if img is None:
                continue
            k = row[i]
            got_img = s.images[s.image[k]][0]
            check(got_img == ids_of[img], f"{i} sampled from {got_img}, want {ids_of[img]}")
            rgbn = colours[img][kind]
            check(all(abs(int(a) - b) <= 1 for a, b in zip(srgb_of(i), rgbn[:3])), f"{i}: rgb {srgb_of(i)} want {rgbn[:3]}")
            check(14 <= s.npix[k] <= 36, f"{i}: npix {s.npix[k]}")
            nd = (rgbn[3] - rgbn[0]) / (rgbn[3] + rgbn[0])
            check(abs(s.ndvi[k] - nd) < 0.01, f"{i}: ndvi {s.ndvi[k]} want {nd}")
        check(s.images[s.image[row["X000"]]][0] == ids_of["B"], "X000 must fall through A's no-data strip to B")

        # --- balancing
        lin = {img: LUT[np.array(colours[img]["grey"][:3])].astype(np.float64) for img in "ABC"}
        target = (lin["A"] + lin["B"]) / 2  # median of the two eligible image medians
        logged = []
        balance(s, logf=logged.append)
        check(len(logged) == 3, f"expected one log line per image, got {logged}")
        check(sum("unscaled" in l for l in logged) == 1 and "unscaled" in logged[-1], f"log lines: {logged}")
        check(all("factors" in l for l in logged[:2]), f"log lines: {logged}")
        want_grey = linear_to_srgb8(target[None, :])[0]
        for i, (kind, img) in want.items():
            if kind == "grey" and img in ("A", "B"):
                check(all(abs(int(a) - int(b)) <= 1 for a, b in zip(srgb_of(i), want_grey)),
                      f"{i}: balanced {srgb_of(i)} want {want_grey}")
        # A brick row is scaled by the same factors as A's grey.
        brick_lin = LUT[np.array(colours["A"]["brick"][:3])].astype(np.float64) * target / lin["A"]
        want_brick = linear_to_srgb8(np.clip(brick_lin, 0, 1)[None, :])[0]
        check(all(abs(int(a) - int(b)) <= 1 for a, b in zip(srgb_of("A031"), want_brick)),
              f"A031 brick: {srgb_of('A031')} want {want_brick}")
        # C had too few rows: untouched.
        check(all(abs(int(a) - b) <= 1 for a, b in zip(srgb_of("C000"), colours["C"]["grey"][:3])),
              f"C000 must stay unscaled: {srgb_of('C000')}")

        # --- cell files, whole cells, the cache, skip/force, empty extracts, no imagery
        ext, rel = os.path.join(tmp, "extract"), "2026-01-01.0"
        os.makedirs(os.path.join(ext, rel))
        with gzip.open(os.path.join(ext, rel, "c_-74_41.ndjson.gz"), "wt") as fh:
            for i, kind, img, g in blds:
                fh.write(json.dumps({"id": i, "type": "building", "height": 5.0, "geometry": mapping(g)}) + "\n")
                fh.write(json.dumps({"id": "part-" + i, "type": "building_part", "geometry": mapping(g)}) + "\n")
        open(os.path.join(ext, rel, "c_-76_41.ndjson.gz"), "wb").close()  # zero bytes
        with gzip.open(os.path.join(ext, rel, "c_-75_41.ndjson.gz"), "wt"):
            pass  # empty gzip

        ids_all, _ = load_buildings(os.path.join(ext, rel, "c_-74_41.ndjson.gz"))
        check(len(ids_all) == len(blds), f"load_buildings read {len(ids_all)}; building_part rows must be skipped")
        # A building the extract put in a cell stays in it, though its own bbox
        # centre is about 0.4 m west of the cell's west edge, lon -74.
        edge_ll = sbox(-74.00006, 41.05, -73.99995, 41.05008)
        check(edge_ll.envelope.centroid.x < -74, "the edge building's centre must be west of lon -74")
        edge = os.path.join(tmp, "edge.ndjson.gz")
        with gzip.open(edge, "wt") as fh:
            fh.write(json.dumps({"id": "E000", "type": "building", "geometry": mapping(edge_ll)}) + "\n")
        edge_ids, _ = load_buildings(edge)
        check(edge_ids == ["E000"], f"load_buildings read {edge_ids} from the edge cell file; want E000")
        check(cells_for_bounds((-76, 41, -73, 42)) == [(-76, 41), (-75, 41), (-74, 41)], "cells_for_bounds")
        check(cells_for_bounds((-73.5, 41.5, -73.5, 41.5)) == [(-74, 41)], "cells_for_bounds on a point")

        calls = []

        def search(box):
            calls.append(box)
            return items

        class CacheFetcher(NaipFetcher):
            """NaipFetcher whose reads copy the synthetic rasters into its cache."""

            def _fetch(self, item):
                check(item["id"] in tifs, f"read {item['id']}, which is not the newest of its quad")
                local = self.local(item)
                if not os.path.exists(local):
                    shutil.copyfile(tifs[item["id"]], local)
                return local

        cache = os.path.join(tmp, "cache")
        fetcher = CacheFetcher(cache, 2)
        try:
            # Bounds select whole cells: these touch three cells and lie east of
            # every building of c_-74_41, all of which are sampled.
            bounds = (-75.9, 41.04, -73.55, 41.045)
            logged = []
            counts = run(ext, rel, bounds, search, fetcher, logf=logged.append)
            check(counts == {"written": 1, "skipped": 0, "no extract": 0, "no buildings": 2, "no imagery": 0,
                             "failed": 0}, f"cells by outcome: {counts}; log: {logged}")
            check(logged[-1] == "done: 3 cells: 1 written, 0 skipped (sidecar exists), 0 without an extract file, "
                                "2 without buildings, 0 with no imagery (no sidecar written), 0 failed",
                  f"summary: {logged[-1]}")
            roofs = os.path.join(ext, rel, "roofs")
            check(os.listdir(roofs) == ["c_-74_41.ndjson.gz"], f"sidecars written: {os.listdir(roofs)}")
            check(len(calls) == 1, f"catalogue searched {len(calls)} times")
            with gzip.open(os.path.join(roofs, "c_-74_41.ndjson.gz"), "rt") as fh:
                rows = [json.loads(l) for l in fh]
            check(len(rows) == len(blds) - 1, f"{len(rows)} rows")
            check([r["id"] for r in rows] == sorted(r["id"] for r in rows), "rows must be sorted by id")
            check(all(set(r) == {"id", "rgb", "npix", "ndvi", "image", "date"} for r in rows), f"keys: {rows[0]}")
            check(all(len(r["rgb"]) == 3 and all(isinstance(v, int) and 0 <= v <= 255 for v in r["rgb"])
                      for r in rows), "rgb must be three ints in 0..255")
            r0 = next(r for r in rows if r["id"] == "A000")
            check(r0["image"] == ids_of["A"] and r0["date"] == "2022-07-04", f"A000: {r0}")
            check(not any(f.endswith(".tmp") for f in os.listdir(roofs)), "temporary file left behind")
            # The images the cell read left the cache with its sidecar written.
            check(os.listdir(cache) == [], f"cache after the cell: {os.listdir(cache)}")

            counts = run(ext, rel, bounds, search, fetcher, logf=logged.append)
            check(len(calls) == 1 and counts["skipped"] == 1, f"existing sidecar must be skipped: {counts}")
            # --force resamples, reading the images again; --keep-cache keeps them.
            counts = run(ext, rel, bounds, search, fetcher, force=True, keep_cache=True, logf=logged.append)
            check(len(calls) == 2 and counts["written"] == 1, f"--force must resample: {counts}")
            want_cache = sorted(i + ".tif" for i in ids_of.values())
            check(sorted(os.listdir(cache)) == want_cache, f"cache with --keep-cache: {os.listdir(cache)}")

            # No imagery: an empty catalogue answer writes no sidecar, warns
            # naming the cell, and is counted in the summary, not as a failure.
            os.remove(os.path.join(roofs, "c_-74_41.ndjson.gz"))
            logged = []
            counts = run(ext, rel, bounds, lambda box: [], fetcher, logf=logged.append)
            check(counts["no imagery"] == 1 and counts["failed"] == 0 and counts["written"] == 0,
                  f"cells by outcome: {counts}")
            check(os.listdir(roofs) == [], f"sidecars after no imagery: {os.listdir(roofs)}")
            check(any(l.startswith("warning: cell -74,41:") and "no sidecar written" in l for l in logged),
                  f"no warning naming the cell: {logged}")
            check(logged[-1].startswith("done: 3 cells: ") and ", 1 with no imagery (no sidecar written)," in logged[-1],
                  f"summary: {logged[-1]}")
        finally:
            fetcher.close()

        # A failed write leaves no temporary file behind.
        bad_dir = os.path.join(tmp, "bad")
        try:
            write_sidecar([{"id": "x", "rgb": {1, 2, 3}}], os.path.join(bad_dir, "c_0_0.ndjson.gz"))  # a set is not JSON
        except TypeError:
            pass
        else:
            check(False, "write_sidecar wrote a row that is not JSON")
        check(os.listdir(bad_dir) == [], f"failed sidecar write left {os.listdir(bad_dir)}")
        prof = dict(driver="GTiff", height=2, width=2, count=4, dtype="uint8", crs=crs,
                    transform=from_origin(e0, n0, TARGET_GSD, TARGET_GSD))
        try:
            write_tif(os.path.join(bad_dir, "x.tif"), np.zeros((3, 2, 2), dtype=np.uint8), prof)  # 3 bands of 4
        except Exception:
            pass
        else:
            check(False, "write_tif wrote 3 bands into a 4-band image")
        check(os.listdir(bad_dir) == [], f"failed image write left {os.listdir(bad_dir)}")

    print("self-test ok")


def parse_bounds(text):
    v = [float(x) for x in text.split(",")]
    if len(v) != 4 or v[0] >= v[2] or v[1] >= v[3]:
        raise argparse.ArgumentTypeError("bounds must be W,S,E,N with W<E and S<N")
    return tuple(v)


def main():
    ap = argparse.ArgumentParser(description="Sample one roof colour per Overture building from NAIP imagery.")
    ap.add_argument("--extract", help="extract directory holding <release>/c_<lon>_<lat>.ndjson.gz")
    ap.add_argument("--release", help="Overture release directory name, e.g. 2026-11-18.0")
    ap.add_argument("--bounds", type=parse_bounds,
                    help="W,S,E,N in degrees: every 1 degree cell it touches is sampled whole; "
                         "write a negative west with '=', as --bounds=-75,40,-73,42")
    ap.add_argument("--cache", default=os.path.expanduser("~/.cache/naip-roofs"),
                    help="directory for downsampled image cache (default %(default)s)")
    ap.add_argument("--workers", type=int, default=4, help="parallel image reads (default %(default)s)")
    ap.add_argument("--force", action="store_true", help="rewrite sidecars that already exist")
    ap.add_argument("--keep-cache", action="store_true",
                    help="keep a cell's images in the cache after its sidecar is written (default: delete them)")
    ap.add_argument("--self-test", action="store_true", help="run the offline self-test and exit")
    a = ap.parse_args()
    if a.self_test:
        try:
            self_test()
        except AssertionError as e:
            print(f"self-test FAILED: {e}", file=sys.stderr)
            return 1
        return 0
    if not (a.extract and a.release and a.bounds):
        ap.error("--extract, --release and --bounds are required")
    fetcher = NaipFetcher(a.cache, max(1, a.workers))
    try:
        # A cell with no imagery is not a failure: areas outside NAIP are normal.
        counts = run(a.extract, a.release, a.bounds, search_catalogue, fetcher, a.force, a.keep_cache)
        return 1 if counts["failed"] else 0
    finally:
        fetcher.close()


if __name__ == "__main__":
    sys.exit(main())
