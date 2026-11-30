package bake

import (
	"encoding/json"
	"errors"
	"strings"

	"nimbleterminal.dev/ntmaps/city"
)

// RiseAttribute is the glTF vertex attribute that is 0 at a building's
// base and 1 at its roof.
const RiseAttribute = "_RISE"

// DistrictMeta is what the caller says about a district's sources. It is
// written into the glb and the sidecar as given.
type DistrictMeta struct {
	Name string
	// Attribution goes into the glb's asset.copyright and the sidecar.
	Attribution string
	// Source describes where the footprints came from.
	Source string
	// VerticalDatum names the datum of the source's elevations, such as
	// "NAVD88". Heights in the model are always above the WGS84 ellipsoid.
	VerticalDatum string
}

// DistrictInfo is the sidecar written beside a district glb, and the
// scene's extras inside it: the frame, the datums, and what was built.
// Other programs read it to place things in the same frame.
type DistrictInfo struct {
	Version int    `json:"version"`
	Name    string `json:"name,omitempty"`

	// Frame is "enu": positions are meters east, north and up from Origin.
	Frame  string        `json:"frame"`
	Origin city.Geodetic `json:"origin"`
	Units  string        `json:"units"`

	// GLTFAxes says how the frame is laid onto glTF's axes.
	GLTFAxes GLTFAxes `json:"gltf_axes"`

	// HeightDatum is the datum of every height in the model and of
	// Origin.Height.
	HeightDatum string `json:"height_datum"`
	// SourceVerticalDatum is the datum the source's elevations were in.
	SourceVerticalDatum string `json:"source_vertical_datum,omitempty"`
	// GeoidOffsetMin and GeoidOffsetMax bound the offset, in meters, that
	// was added to source elevations to make them ellipsoidal. They are
	// equal when one number was used.
	GeoidOffsetMin float64 `json:"geoid_offset_min_m"`
	GeoidOffsetMax float64 `json:"geoid_offset_max_m"`

	Attribution string `json:"attribution,omitempty"`
	Source      string `json:"source,omitempty"`

	CellSize float64      `json:"cell_size_m"`
	Cells    []CellInfo   `json:"cells"`
	Bounds   DistrictBox  `json:"bounds_enu_m"`
	Vertex   VertexFields `json:"vertex_attributes"`

	Report city.DistrictReport `json:"report"`
}

// GLTFAxes names what each glTF axis points along.
type GLTFAxes struct {
	X string `json:"x"`
	Y string `json:"y"`
	Z string `json:"z"`
}

// CellInfo is one grid square: a node and mesh of the same name.
type CellInfo struct {
	Name      string `json:"name"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Buildings int    `json:"buildings"`
	Triangles int    `json:"triangles"`
}

// DistrictBox is the model's extent in the frame.
type DistrictBox struct {
	Min [3]float64 `json:"min"` // east, north, up
	Max [3]float64 `json:"max"`
}

// VertexFields describes the vertex attributes beyond position and normal.
type VertexFields struct {
	Color string `json:"COLOR_0"`
	Rise  string `json:"_RISE"`
}

// Info describes a district as its sidecar does.
func Info(d city.District, meta DistrictMeta) DistrictInfo {
	info := DistrictInfo{
		Version:             1,
		Name:                oneLine(meta.Name),
		Frame:               "enu",
		Origin:              d.Origin,
		Units:               "meters",
		GLTFAxes:            GLTFAxes{X: "east", Y: "up", Z: "south"},
		HeightDatum:         "WGS84 ellipsoid",
		SourceVerticalDatum: oneLine(meta.VerticalDatum),
		GeoidOffsetMin:      d.Report.GeoidMin,
		GeoidOffsetMax:      d.Report.GeoidMax,
		Attribution:         cleanCredit(meta.Attribution),
		Source:              oneLine(meta.Source),
		CellSize:            d.CellSize,
		Cells:               []CellInfo{},
		Bounds:              DistrictBox{Min: [3]float64{d.Min.X, d.Min.Y, d.Min.Z}, Max: [3]float64{d.Max.X, d.Max.Y, d.Max.Z}},
		Vertex: VertexFields{
			Color: "vertex color, linear RGB",
			Rise:  "0 at a building's base, 1 at its roof",
		},
		Report: d.Report,
	}
	for _, c := range d.Cells {
		info.Cells = append(info.Cells, CellInfo{Name: c.Name, X: c.X, Y: c.Y, Buildings: c.Buildings, Triangles: len(c.Mesh.Indices) / 3})
	}
	return info
}

// EncodeDistrict writes a district as one glb, a node and mesh per grid
// square, and returns it with its sidecar JSON. The sidecar's contents are
// also the glb scene's extras, and the attribution is its asset.copyright.
// Both outputs are deterministic.
//
// Positions are written as x = east, y = up, z = south, in meters from the
// origin, with heights above the WGS84 ellipsoid.
func EncodeDistrict(d city.District, meta DistrictMeta) (glb, sidecar []byte, err error) {
	if len(d.Cells) == 0 {
		return nil, nil, errors.New("bake: district has no buildings")
	}
	info := Info(d, meta)
	sidecar, err = json.MarshalIndent(info, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	sidecar = append(sidecar, '\n')
	// The extras are the same document, as a JSON object.
	var extras map[string]any
	if err := json.Unmarshal(sidecar, &extras); err != nil {
		return nil, nil, err
	}
	parts := make([]Part, 0, len(d.Cells))
	for _, c := range d.Cells {
		parts = append(parts, Part{Name: c.Name, Mesh: c.Mesh, Scalars: c.Rise, ScalarName: RiseAttribute})
	}
	name := info.Name
	if strings.TrimSpace(name) == "" {
		name = "district"
	}
	glb, err = EncodeParts(parts, "ntmaps city/bake district", info.Attribution, name, extras)
	return glb, sidecar, err
}
