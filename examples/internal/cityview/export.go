package cityview

import (
	"bufio"
	"fmt"
	"image/color"
	"io"
	"strconv"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
)

// WriteOBJ writes a built scene as Wavefront OBJ for use outside ntmaps: one
// object per building (named "building <id>"), a "ground" quad (or terrain
// mesh) and a width-scaled "roads" ribbon mesh. Coordinates are east/north/up
// meters about the bounds' center, rounded to centimeters; vertices carry the
// viewer's colors through the common r g b extension. No normals are written,
// since every face is flat. The output depends only on the dataset, so a bake
// can be reproduced exactly.
func WriteOBJ(w io.Writer, d city.Dataset, scene city.Scene) error {
	out := bufio.NewWriter(w)
	b := d.Bounds
	fmt.Fprintf(out, "# %s\n", oneLine(d.Name))
	fmt.Fprintf(out, "# Data %s\n", oneLine(d.Attribution))
	fmt.Fprintf(out, "# Bounds: south %s west %s north %s east %s\n", degrees(b.South), degrees(b.West), degrees(b.North), degrees(b.East))
	fmt.Fprintf(out, "# Units: meters, +X east, +Y north, +Z up; origin at the bounds' center on the ground\n")
	fmt.Fprintf(out, "# Written by ntmaps cityview3d -export\n")

	index := map[string]int{}
	vertex := func(p city.Vec3, c color.RGBA) int {
		line := fmt.Sprintf("v %s %s %s %s %s %s", centimeters(p.X), centimeters(p.Y), centimeters(p.Z), channel(c.R), channel(c.G), channel(c.B))
		i, ok := index[line]
		if !ok {
			i = len(index) + 1
			index[line] = i
			fmt.Fprintln(out, line)
		}
		return i
	}

	fmt.Fprintln(out, "o ground")
	if scene.HasTerrain() {
		tm := scene.Terrain
		corners := make([]int, len(tm.Vertices))
		for i, v := range tm.Vertices {
			corners[i] = vertex(v.Position, groundColor)
		}
		for i := 0; i+2 < len(tm.Indices); i += 3 {
			a, b, c := corners[tm.Indices[i]], corners[tm.Indices[i+1]], corners[tm.Indices[i+2]]
			if a == b || b == c || a == c {
				continue
			}
			fmt.Fprintf(out, "f %d %d %d\n", a, b, c)
		}
	} else {
		var ground [4]int
		for i, p := range scene.Ground {
			ground[i] = vertex(p, groundColor)
		}
		fmt.Fprintf(out, "f %d %d %d %d\n", ground[0], ground[1], ground[2], ground[3])
	}

	for _, building := range scene.Buildings {
		fmt.Fprintf(out, "o building %s\n", oneLine(building.ID))
		m := building.Mesh
		corners := make([]int, len(m.Vertices))
		for i, v := range m.Vertices {
			corners[i] = vertex(v.Position, v.Color)
		}
		for i := 0; i+2 < len(m.Indices); i += 3 {
			a, b, c := corners[m.Indices[i]], corners[m.Indices[i+1]], corners[m.Indices[i+2]]
			if a == b || b == c || a == c {
				continue // Collapsed by rounding to centimeters.
			}
			fmt.Fprintf(out, "f %d %d %d\n", a, b, c)
		}
	}

	ribbons := buildStreetRibbonMesh(scene)
	if len(ribbons.Indices) > 0 {
		fmt.Fprintln(out, "o roads")
		corners := make([]int, len(ribbons.Vertices))
		for i, v := range ribbons.Vertices {
			corners[i] = vertex(v.Position, v.Color)
		}
		for i := 0; i+2 < len(ribbons.Indices); i += 3 {
			a, b, c := corners[ribbons.Indices[i]], corners[ribbons.Indices[i+1]], corners[ribbons.Indices[i+2]]
			if a == b || b == c || a == c {
				continue
			}
			fmt.Fprintf(out, "f %d %d %d\n", a, b, c)
		}
	}
	return out.Flush()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func degrees(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }

func centimeters(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	if s == "-0.00" {
		return "0.00"
	}
	return s
}

func channel(v uint8) string { return strconv.FormatFloat(float64(v)/255, 'f', 4, 64) }
