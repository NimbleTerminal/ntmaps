---
title: "Georeference a 3D capture"
weight: 60
---

# Georeference a 3D capture

A 3D capture (a scan, a photogrammetry model) arrives in its own arbitrary frame and scale. `ntmaps-georef` fits the transform that places it in a local east, north, up frame on the Earth, from three or more points known in both, and writes it as a small file other programs can read without importing ntmaps.

## 1. Install the command

```sh
go install nimbleterminal.dev/ntmaps/cmd/ntmaps-georef@latest
```

## 2. List control points

`points.txt` has one control point a line: `x y z` in the capture's frame, then the same point's latitude, longitude and height in meters above the WGS84 ellipsoid. Separate with spaces, tabs or commas; `#` starts a comment.

```text
# x      y      z       latitude     longitude   height
  1.20   0.00   3.40   48.8565784  2.3522414  38.90
 14.75   0.10   3.10   48.8566401  2.3524006  38.60
  6.02   9.80   3.30   48.8566764  2.3522315  38.80
  9.40   4.20  12.60   48.8566480  2.3523096  48.10
```

Use at least three points that are not in one line. More points, spread widely, give a better fit. Give latitude and longitude to seven decimal places: the sixth is already a tenth of a meter.

## 3. Fit

```sh
ntmaps-georef -pairs points.txt -origin 48.8566,2.3522,35 -o capture.georef.json
```

```text
scale        0.999996341
rotation     -0.000033674 0.000100237 0.258810940 0.965927992  (x y z w)
translation  1.9978 -3.0016 0.5017  (meters east, north, up)
point 1      residual 0.0017 m
point 2      residual 0.0024 m
point 3      residual 0.0008 m
point 4      residual 0.0022 m
residual RMS 0.0019 m over 4 points
wrote        capture.georef.json
```

The origin is yours to choose: any point near the capture. The command prints each point's residual and the overall RMS. `-max-rms` refuses a fit worse than a threshold, writing nothing.

| Problem | What you see |
| --- | --- |
| Fewer than three points, or all in one line | an error (`georef.ErrDegenerate`) |
| A mirrored capture | large residuals; a rotation cannot fit a mirror image |
| One mistyped point | one residual far larger than the rest |

## 4. Read the file

```json
{
  "version": 1,
  "origin": { "lat": 0.0, "lon": 0.0, "height": 0.0 },
  "frame": "enu",
  "scale": 1.0,
  "rotation": [0, 0, 0, 1],
  "translation": [0, 0, 0],
  "source": "control-points",
  "residual_rms_m": 0.0,
  "control_points": [
    { "local": [0, 0, 0], "geodetic": [0.0, 0.0, 0.0], "residual_m": 0.0 }
  ]
}
```

A capture point `p` maps to meters east, north and up of the origin as `scale * rotate(rotation, p) + translation`. `rotation` is a unit quaternion in x, y, z, w order. `origin` is WGS84 with height above the ellipsoid in meters.

To put a capture in the frame of a [district of buildings](../district/), use the same origin as the district's sidecar file.

In Go: `georef.Solve`, `Transform.Apply`, `Transform.Geodetic`, `georef.Read` and `Transform.Write`.
