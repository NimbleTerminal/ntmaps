package city

import (
	"image/color"
	"math"
)

// PolygonContains reports XY containment, including the boundary. Z is ignored.
// Rings may be open or closed; fewer than three vertices never contain a point.
func PolygonContains(ring []Vec3, p Vec3) bool {
	if len(ring) < 3 || !finite(p.X) || !finite(p.Y) {
		return false
	}
	return contains(ring, p)
}

// InsideBuilding reports XY footprint containment or clearance within margin
// meters of a wall. Z is ignored, including for raised building parts. Negative
// margins are treated as zero; nonfinite inputs return false.
func (s Scene) InsideBuilding(p Vec3, margin float64) bool {
	if !finite(p.X) || !finite(p.Y) || !finite(margin) {
		return false
	}
	margin = max(0, margin)
	for _, b := range s.Buildings {
		if p.X < b.Min.X-margin || p.X > b.Max.X+margin || p.Y < b.Min.Y-margin || p.Y > b.Max.Y+margin {
			continue
		}
		if containsWithHoles(b.Footprint, b.Holes, p) {
			return true
		}
		nearWall := func(ring []Vec3) bool {
			for i, a := range ring {
				c := ring[(i+1)%len(ring)]
				dx, dy := c.X-a.X, c.Y-a.Y
				t := 0.0
				if l := dx*dx + dy*dy; l > 0 {
					t = max(0, min(1, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/l))
				}
				if math.Hypot(p.X-a.X-t*dx, p.Y-a.Y-t*dy) <= margin {
					return true
				}
			}
			return false
		}
		if nearWall(b.Footprint) {
			return true
		}
		for _, hole := range b.Holes {
			if nearWall(hole) {
				return true
			}
		}
	}
	return false
}

// Way is a clipped, projected two-point road segment in meters. NodeIDs
// parallels Points: zero means a synthetic clip endpoint or absent source ID.
// Synthetic sidewalks have no OSM node IDs. Tags retain original OSM semantics.
type Way struct {
	ID, Name, Highway string
	OneWay            bool
	Width             float64
	Points            []Vec3
	NodeIDs           []int64
	Tags              map[string]string
	Synthetic         bool
}

func (s *Scene) addWay(w Way, synthesize bool) {
	switch w.Highway {
	case "footway":
		if w.Tags["footway"] == "crossing" {
			s.Crosswalks = append(s.Crosswalks, w)
		} else if w.Tags["footway"] == "sidewalk" {
			s.Sidewalks = append(s.Sidewalks, w)
		} else {
			s.Footways = append(s.Footways, w)
		}
	case "crossing":
		s.Crosswalks = append(s.Crosswalks, w)
	case "pedestrian":
		s.Plazas = append(s.Plazas, w)
	case "living_street":
		s.Footways = append(s.Footways, w)
		s.Driveable = append(s.Driveable, w)
	case "path", "steps":
		s.Footways = append(s.Footways, w)
	case "motorway", "motorway_link", "trunk", "trunk_link", "primary", "primary_link", "secondary", "secondary_link", "tertiary", "tertiary_link", "unclassified", "residential", "service", "road":
		s.Driveable = append(s.Driveable, w)
		if synthesize {
			for _, side := range SynthesizeSidewalks([]Way{w}) {
				s.Sidewalks = append(s.Sidewalks, side)
			}
		}
	}
}

// SynthesizeSidewalks returns approximate two-meter-wide paths along both sides
// of road segments. Missing road width defaults to six meters. Offsets do not
// join corners, resolve collisions, or imply legal pedestrian access.
func SynthesizeSidewalks(roads []Way) []Way {
	var out []Way
	for _, r := range roads {
		width := r.Width
		if !finite(width) || width <= 0 {
			width = 6
		}
		for i := 1; i < len(r.Points); i++ {
			a, b := r.Points[i-1], r.Points[i]
			dx, dy := b.X-a.X, b.Y-a.Y
			l := math.Hypot(dx, dy)
			if !finite(l) || l <= 0 {
				continue
			}
			for _, sign := range []float64{-1, 1} {
				offset := sign * (width/2 + 1)
				x, y := -dy/l*offset, dx/l*offset
				out = append(out, Way{ID: r.ID, Name: r.Name, Highway: "footway", Width: 2, Points: []Vec3{{a.X + x, a.Y + y, a.Z}, {b.X + x, b.Y + y, b.Z}}, NodeIDs: []int64{0, 0}, Tags: map[string]string{"highway": "footway", "footway": "sidewalk"}, Synthetic: true})
			}
		}
	}
	return out
}

// BuildRibbonMesh emits independent, upward-facing quads for each consecutive
// pair in segments. Width is meters and zLift is added to endpoint Z. Invalid
// widths, lifts and nonfinite/zero-length segments produce no geometry.
// Corners have butt caps; this is a display mesh, not a joined road surface.
func BuildRibbonMesh(segments [][]Vec3, width, zLift float64, c color.RGBA) Mesh {
	var m Mesh
	if !finite(width) || width <= 0 || !finite(zLift) {
		return m
	}
	for _, line := range segments {
		for i := 1; i < len(line); i++ {
			a, b := line[i-1], line[i]
			dx, dy := b.X-a.X, b.Y-a.Y
			l := math.Hypot(dx, dy)
			if !finite(l) || l <= 0 || !finite(a.Z+zLift) || !finite(b.Z+zLift) {
				continue
			}
			x, y := -dy/l*width/2, dx/l*width/2
			offset := uint32(len(m.Vertices))
			for _, p := range []Vec3{{a.X - x, a.Y - y, a.Z + zLift}, {b.X - x, b.Y - y, b.Z + zLift}, {b.X + x, b.Y + y, b.Z + zLift}, {a.X + x, a.Y + y, a.Z + zLift}} {
				m.Vertices = append(m.Vertices, Vertex{Position: p, Normal: Vec3{Z: 1}, Color: c})
			}
			m.Indices = append(m.Indices, offset, offset+1, offset+2, offset, offset+2, offset+3)
		}
	}
	return m
}
