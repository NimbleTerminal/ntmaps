// Package bake writes a built city.Scene as a binary glTF 2.0 model (.glb)
// or an OGC 3D Tiles 1.1 tileset, with the colors and street ribbons the
// city viewer draws.
package bake

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing/fstest"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/geoid"
)

// TilesetOptions configures OGC 3D Tiles 1.1 baking from a built city.Scene.
type TilesetOptions struct {
	// IncludeGround bakes the scene's ground quad or 3D terrain mesh directly
	// into the tile GLBs. Leave false (the default) when streaming over a
	// viewer that supplies its own draped raster/DEM ground (such as tiles3dview).
	IncludeGround bool
	// Copyright appends additional attribution (for example DEM terrain credit)
	// after Dataset.Attribution in tileset.json's asset.copyright.
	Copyright string
}

// Part is one named mesh of a model: a node in the glb.
type Part struct {
	Name string
	Mesh city.Mesh

	// Scalars, when it has one value per vertex, is written as the
	// float vertex attribute ScalarName, which glTF requires to begin
	// with an underscore.
	Scalars    []float32
	ScalarName string
}

type gltfAsset struct {
	Version   string `json:"version"`
	Generator string `json:"generator"`
	Copyright string `json:"copyright,omitempty"`
}

type gltfScene struct {
	Name   string         `json:"name,omitempty"`
	Nodes  []int          `json:"nodes"`
	Extras map[string]any `json:"extras,omitempty"`
}

type gltfNode struct {
	Name string `json:"name"`
	Mesh int    `json:"mesh"`
}

type gltfPBR struct {
	MetallicFactor  float64 `json:"metallicFactor"`
	RoughnessFactor float64 `json:"roughnessFactor"`
}

type gltfMaterial struct {
	Name                 string  `json:"name"`
	PBRMetallicRoughness gltfPBR `json:"pbrMetallicRoughness"`
}

type gltfPrimitive struct {
	Attributes map[string]int `json:"attributes"`
	Indices    int            `json:"indices"`
	Material   int            `json:"material"`
}

type gltfMesh struct {
	Name       string          `json:"name"`
	Primitives []gltfPrimitive `json:"primitives"`
}

type gltfBuffer struct {
	ByteLength int `json:"byteLength"`
}

type gltfBufferView struct {
	Buffer     int `json:"buffer"`
	ByteOffset int `json:"byteOffset"`
	ByteLength int `json:"byteLength"`
	Target     int `json:"target"`
}

type gltfAccessor struct {
	BufferView    int         `json:"bufferView"`
	ComponentType int         `json:"componentType"`
	Count         int         `json:"count"`
	Type          string      `json:"type"`
	Normalized    bool        `json:"normalized,omitempty"`
	Min           *[3]float32 `json:"min,omitempty"`
	Max           *[3]float32 `json:"max,omitempty"`
}

type gltfDocument struct {
	Asset       gltfAsset        `json:"asset"`
	Scene       int              `json:"scene"`
	Scenes      []gltfScene      `json:"scenes"`
	Nodes       []gltfNode       `json:"nodes"`
	Materials   []gltfMaterial   `json:"materials"`
	Meshes      []gltfMesh       `json:"meshes"`
	Buffers     []gltfBuffer     `json:"buffers"`
	BufferViews []gltfBufferView `json:"bufferViews"`
	Accessors   []gltfAccessor   `json:"accessors"`
}

// WriteGLB writes a built scene as a binary glTF 2.0 (.glb) model with named
// "ground", "buildings", and "roads" nodes, architectural facade/roof vertex
// colors (with ground-contact ambient occlusion), analytical normals, and
// OpenStreetMap attribution in asset.copyright. Output is deterministic.
func WriteGLB(w io.Writer, d city.Dataset, scene city.Scene) error {
	data, err := EncodeGLB(d, scene)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// EncodeGLB encodes a built scene into deterministic binary glTF 2.0 (.glb) bytes.
func EncodeGLB(d city.Dataset, scene city.Scene) ([]byte, error) {
	var parts []Part
	ground := buildSceneGroundMesh(scene)
	if len(ground.Indices) > 0 {
		parts = append(parts, Part{Name: "ground", Mesh: ground})
	}
	buildings := buildShadedBuildingsMesh(scene.Buildings, ColorsArchitectural)
	if len(buildings.Indices) > 0 {
		parts = append(parts, Part{Name: "buildings", Mesh: buildings})
	}
	roads := StreetRibbonMesh(scene)
	if len(roads.Indices) > 0 {
		parts = append(parts, Part{Name: "roads", Mesh: roads})
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("bake: scene has no geometry to encode")
	}

	b := d.Bounds
	extras := map[string]any{
		"bounds": map[string]float64{
			"south": b.South,
			"west":  b.West,
			"north": b.North,
			"east":  b.East,
		},
		"datum": scene.Datum,
	}
	if name := oneLine(d.Name); name != "" {
		extras["name"] = name
	}
	credit := cleanCredit(d.Attribution)
	return EncodeParts(parts, "ntmaps city/bake", credit, oneLine(d.Name), extras)
}

func buildSceneGroundMesh(scene city.Scene) city.Mesh {
	if scene.HasTerrain() {
		tm := scene.Terrain
		out := city.Mesh{
			Vertices: make([]city.Vertex, len(tm.Vertices)),
			Indices:  append([]uint32(nil), tm.Indices...),
		}
		for i, v := range tm.Vertices {
			out.Vertices[i] = city.Vertex{
				Position: v.Position,
				Normal:   v.Normal,
				Color:    GroundColor,
			}
		}
		return out
	}
	up := city.Vec3{Z: 1}
	out := city.Mesh{
		Vertices: make([]city.Vertex, 4),
		Indices:  []uint32{0, 1, 2, 0, 2, 3},
	}
	for i, p := range scene.Ground {
		out.Vertices[i] = city.Vertex{Position: p, Normal: up, Color: GroundColor}
	}
	return out
}

func appendShadedBuilding(dst *city.Mesh, b city.Volume, colorMode ColorMode) {
	wallTop, wallBottom, roof := BuildingColors(b, colorMode)
	spanZ := max(0.1, b.Height.Top-b.Height.Base)
	off := uint32(len(dst.Vertices))
	for _, v := range b.Mesh.Vertices {
		var c color.RGBA
		switch {
		case v.Normal.Z > 0.01:
			c = roof
		case v.Normal.Z < -0.5:
			c = wallBottom
		default:
			t := max(0, min(1, (v.Position.Z-b.Height.Base)/spanZ))
			c = MixRGB(wallBottom, wallTop, t)
		}
		dst.Vertices = append(dst.Vertices, city.Vertex{
			Position: v.Position,
			Normal:   v.Normal,
			Color:    c,
		})
	}
	for _, idx := range b.Mesh.Indices {
		dst.Indices = append(dst.Indices, off+idx)
	}
}

func buildShadedBuildingsMesh(vols []city.Volume, colorMode ColorMode) city.Mesh {
	var out city.Mesh
	for _, b := range vols {
		appendShadedBuilding(&out, b, colorMode)
	}
	return out
}

func sRGBToLinearByte(u uint8) uint8 {
	c := float64(u) / 255.0
	var lin float64
	if c <= 0.04045 {
		lin = c / 12.92
	} else {
		lin = math.Pow((c+0.055)/1.055, 2.4)
	}
	return uint8(math.Round(min(1, max(0, lin)) * 255))
}

// linearVertexColor is a vertex color as written to COLOR_0: RGB from sRGB
// to linear, alpha as is, and an alpha of 0 (an unset color) opaque.
func linearVertexColor(c color.RGBA) [4]byte {
	alpha := c.A
	if alpha == 0 {
		alpha = 255
	}
	return [4]byte{sRGBToLinearByte(c.R), sRGBToLinearByte(c.G), sRGBToLinearByte(c.B), alpha}
}

// architecturalMaterial is the one material every baked mesh uses; color
// comes from COLOR_0.
var architecturalMaterial = gltfMaterial{
	Name: "architectural",
	PBRMetallicRoughness: gltfPBR{
		MetallicFactor:  0.06,
		RoughnessFactor: 0.82,
	},
}

// EncodeParts writes meshes as one binary glTF 2.0 model, a node each.
// Mesh positions are east, north, up (Z up); glTF is Y up, so they are
// written as x = east, y = up, z = -north (south). Vertex colors are
// converted from sRGB to linear. extras goes on the scene.
func EncodeParts(parts []Part, generator, copyright, sceneName string, extras map[string]any) ([]byte, error) {
	doc := gltfDocument{
		Asset: gltfAsset{
			Version:   "2.0",
			Generator: generator,
			Copyright: copyright,
		},
		Scene:     0,
		Materials: []gltfMaterial{architecturalMaterial},
	}

	var binBuf bytes.Buffer
	padBin4 := func() {
		for binBuf.Len()%4 != 0 {
			binBuf.WriteByte(0)
		}
	}

	var nodeIndices []int
	for _, part := range parts {
		vCount := len(part.Mesh.Vertices)
		iCount := len(part.Mesh.Indices)
		if vCount == 0 || iCount < 3 {
			continue
		}

		// Map ENU Z-up (x=east, y=north, z=up) -> glTF Y-up (x=east, y=up, z=-north).
		posOff := binBuf.Len()
		var minP, maxP [3]float32
		for idx, v := range part.Mesh.Vertices {
			gx := float32(v.Position.X)
			gy := float32(v.Position.Z)
			gz := float32(-v.Position.Y)
			if idx == 0 {
				minP = [3]float32{gx, gy, gz}
				maxP = minP
			} else {
				minP[0], maxP[0] = min(minP[0], gx), max(maxP[0], gx)
				minP[1], maxP[1] = min(minP[1], gy), max(maxP[1], gy)
				minP[2], maxP[2] = min(minP[2], gz), max(maxP[2], gz)
			}
			_ = binary.Write(&binBuf, binary.LittleEndian, [3]float32{gx, gy, gz})
		}
		posLen := binBuf.Len() - posOff
		padBin4()

		normOff := binBuf.Len()
		for _, v := range part.Mesh.Vertices {
			nx, ny, nz := v.Normal.X, v.Normal.Z, -v.Normal.Y
			nl := math.Sqrt(nx*nx + ny*ny + nz*nz)
			var gn [3]float32
			if nl > 1e-9 {
				gn = [3]float32{float32(nx / nl), float32(ny / nl), float32(nz / nl)}
			} else {
				gn = [3]float32{0, 1, 0}
			}
			_ = binary.Write(&binBuf, binary.LittleEndian, gn)
		}
		normLen := binBuf.Len() - normOff
		padBin4()

		colOff := binBuf.Len()
		for _, v := range part.Mesh.Vertices {
			c := linearVertexColor(v.Color)
			binBuf.Write(c[:])
		}
		colLen := binBuf.Len() - colOff
		padBin4()

		scalarOff, scalarLen := 0, 0
		hasScalars := len(part.Scalars) == vCount && part.ScalarName != ""
		if hasScalars {
			scalarOff = binBuf.Len()
			_ = binary.Write(&binBuf, binary.LittleEndian, part.Scalars)
			scalarLen = binBuf.Len() - scalarOff
			padBin4()
		}

		idxOff := binBuf.Len()
		idxCompType := 5123 // UNSIGNED_SHORT
		if vCount > 65534 {
			idxCompType = 5125 // UNSIGNED_INT
			for _, ix := range part.Mesh.Indices {
				_ = binary.Write(&binBuf, binary.LittleEndian, ix)
			}
		} else {
			for _, ix := range part.Mesh.Indices {
				_ = binary.Write(&binBuf, binary.LittleEndian, uint16(ix))
			}
		}
		idxLen := binBuf.Len() - idxOff
		padBin4()

		bvBase := len(doc.BufferViews)
		doc.BufferViews = append(doc.BufferViews,
			gltfBufferView{Buffer: 0, ByteOffset: posOff, ByteLength: posLen, Target: 34962},
			gltfBufferView{Buffer: 0, ByteOffset: normOff, ByteLength: normLen, Target: 34962},
			gltfBufferView{Buffer: 0, ByteOffset: colOff, ByteLength: colLen, Target: 34962},
			gltfBufferView{Buffer: 0, ByteOffset: idxOff, ByteLength: idxLen, Target: 34963},
		)

		accBase := len(doc.Accessors)
		minCopy, maxCopy := minP, maxP
		doc.Accessors = append(doc.Accessors,
			gltfAccessor{BufferView: bvBase, ComponentType: 5126, Count: vCount, Type: "VEC3", Min: &minCopy, Max: &maxCopy},
			gltfAccessor{BufferView: bvBase + 1, ComponentType: 5126, Count: vCount, Type: "VEC3"},
			gltfAccessor{BufferView: bvBase + 2, ComponentType: 5121, Normalized: true, Count: vCount, Type: "VEC4"},
			gltfAccessor{BufferView: bvBase + 3, ComponentType: idxCompType, Count: iCount, Type: "SCALAR"},
		)

		attributes := map[string]int{
			"POSITION": accBase,
			"NORMAL":   accBase + 1,
			"COLOR_0":  accBase + 2,
		}
		if hasScalars {
			attributes[part.ScalarName] = len(doc.Accessors)
			doc.BufferViews = append(doc.BufferViews, gltfBufferView{Buffer: 0, ByteOffset: scalarOff, ByteLength: scalarLen, Target: 34962})
			doc.Accessors = append(doc.Accessors, gltfAccessor{BufferView: len(doc.BufferViews) - 1, ComponentType: 5126, Count: vCount, Type: "SCALAR"})
		}

		meshIdx := len(doc.Meshes)
		doc.Meshes = append(doc.Meshes, gltfMesh{
			Name: part.Name,
			Primitives: []gltfPrimitive{
				{
					Attributes: attributes,
					Indices:    accBase + 3,
					Material:   0,
				},
			},
		})
		nodeIdx := len(doc.Nodes)
		doc.Nodes = append(doc.Nodes, gltfNode{Name: part.Name, Mesh: meshIdx})
		nodeIndices = append(nodeIndices, nodeIdx)
	}

	if len(nodeIndices) == 0 {
		return nil, fmt.Errorf("bake: no non-empty meshes to write")
	}
	doc.Scenes = []gltfScene{{Name: sceneName, Nodes: nodeIndices, Extras: extras}}
	doc.Buffers = []gltfBuffer{{ByteLength: binBuf.Len()}}

	return encodeGLBContainer(doc, binBuf.Bytes())
}

// encodeGLBContainer writes a glTF document and its binary buffer as a glb:
// a JSON chunk padded with spaces and a BIN chunk padded with zeros, each to
// a multiple of 4 bytes.
func encodeGLBContainer(doc any, bin []byte) ([]byte, error) {
	jsonBytes, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	for len(jsonBytes)%4 != 0 {
		jsonBytes = append(jsonBytes, ' ')
	}
	binPad := (4 - len(bin)%4) % 4

	totalLen := 12 + 8 + len(jsonBytes) + 8 + len(bin) + binPad
	var glb bytes.Buffer
	glb.Grow(totalLen)
	_ = binary.Write(&glb, binary.LittleEndian, uint32(0x46546C67)) // "glTF"
	_ = binary.Write(&glb, binary.LittleEndian, uint32(2))          // version 2
	_ = binary.Write(&glb, binary.LittleEndian, uint32(totalLen))
	_ = binary.Write(&glb, binary.LittleEndian, uint32(len(jsonBytes)))
	_ = binary.Write(&glb, binary.LittleEndian, uint32(0x4E4F534A)) // "JSON"
	glb.Write(jsonBytes)
	_ = binary.Write(&glb, binary.LittleEndian, uint32(len(bin)+binPad))
	_ = binary.Write(&glb, binary.LittleEndian, uint32(0x004E4942)) // "BIN\0"
	glb.Write(bin)
	glb.Write(make([]byte, binPad))
	return glb.Bytes(), nil
}

type tilesetAssetJSON struct {
	Version   string `json:"version"`
	Copyright string `json:"copyright,omitempty"`
}

type tilesetBVJSON struct {
	Region *[6]float64  `json:"region,omitempty"`
	Box    *[12]float64 `json:"box,omitempty"`
}

type tilesetContentJSON struct {
	URI string `json:"uri"`
}

type tilesetTileJSON struct {
	BoundingVolume tilesetBVJSON       `json:"boundingVolume"`
	GeometricError float64             `json:"geometricError"`
	Refine         string              `json:"refine,omitempty"`
	Transform      *[16]float64        `json:"transform,omitempty"`
	Content        *tilesetContentJSON `json:"content,omitempty"`
	Children       []tilesetTileJSON   `json:"children,omitempty"`
}

type tilesetDocJSON struct {
	Asset          tilesetAssetJSON `json:"asset"`
	GeometricError float64          `json:"geometricError"`
	Root           tilesetTileJSON  `json:"root"`
}

// Bake3DTiles compiles a built city.Scene into a deterministic, multi-LOD
// OGC 3D Tiles 1.1 filesystem in WGS84 ECEF coordinates:
//   - tileset.json (root WGS84 region + ENU-to-ECEF transform, refine="REPLACE")
//   - coarse.glb   (simplified OBB building massing prisms + arterial road ribbons)
//   - nw.glb, ne.glb, sw.glb, se.glb (quadrant leaf tiles with full S3DB roofs,
//     courtyards, width-scaled street/sidewalk/crosswalk ribbons, and tight boxes)
//
// Heights are ellipsoidal, as 3D Tiles requires: the scene's Datum, its
// ground's elevation above mean sea level at its origin (0 for a flat
// scene, which so stands at sea level), plus the EGM96 geoid's height
// there. The root's transform and its region's heights both carry it.
func Bake3DTiles(d city.Dataset, scene city.Scene, opts TilesetOptions) (fs.FS, error) {
	if len(scene.Buildings) == 0 && len(scene.Roads) == 0 {
		return nil, fmt.Errorf("bake: scene has no buildings or roads to bake")
	}

	originCoord := scene.Projection.Origin
	if originCoord == (city.Coordinate{}) && d.Bounds.Validate() == nil {
		originCoord = d.Bounds.Center()
	}
	// The scene's datum is above mean sea level, the tileset's heights
	// above the ellipsoid.
	originHeight := scene.Datum + geoid.Height(originCoord.Lat, originCoord.Lon)
	enu := city.ENU{
		Origin: city.Geodetic{
			Lat:    originCoord.Lat,
			Lon:    originCoord.Lon,
			Height: originHeight,
		},
	}
	transform := enu.Matrix()

	midX := 0.5 * (scene.Min.X + scene.Max.X)
	midY := 0.5 * (scene.Min.Y + scene.Max.Y)
	quadIndex := func(x, y float64) int {
		switch {
		case x < midX && y >= midY:
			return 0 // nw
		case x >= midX && y >= midY:
			return 1 // ne
		case x < midX && y < midY:
			return 2 // sw
		default:
			return 3 // se
		}
	}
	quadURIs := [4]string{"nw.glb", "ne.glb", "sw.glb", "se.glb"}
	var quadMeshes [4]city.Mesh

	for _, b := range scene.Buildings {
		cx := 0.5 * (b.Min.X + b.Max.X)
		cy := 0.5 * (b.Min.Y + b.Max.Y)
		q := quadIndex(cx, cy)
		appendShadedBuilding(&quadMeshes[q], b, ColorsArchitectural)
	}

	partitionTriangles := func(src city.Mesh) {
		for i := 0; i+2 < len(src.Indices); i += 3 {
			va := src.Vertices[src.Indices[i]]
			vb := src.Vertices[src.Indices[i+1]]
			vc := src.Vertices[src.Indices[i+2]]
			cx := (va.Position.X + vb.Position.X + vc.Position.X) / 3.0
			cy := (va.Position.Y + vb.Position.Y + vc.Position.Y) / 3.0
			q := quadIndex(cx, cy)
			off := uint32(len(quadMeshes[q].Vertices))
			quadMeshes[q].Vertices = append(quadMeshes[q].Vertices, va, vb, vc)
			quadMeshes[q].Indices = append(quadMeshes[q].Indices, off, off+1, off+2)
		}
	}
	partitionTriangles(StreetRibbonMesh(scene))
	if opts.IncludeGround {
		partitionTriangles(buildSceneGroundMesh(scene))
	}

	coarseMesh := buildCoarseLODMesh(scene, opts.IncludeGround)
	if len(coarseMesh.Indices) == 0 {
		// Ultra-tiny scene fallback: merge leaf meshes into coarse.glb.
		for q := range quadMeshes {
			off := uint32(len(coarseMesh.Vertices))
			coarseMesh.Vertices = append(coarseMesh.Vertices, quadMeshes[q].Vertices...)
			for _, ix := range quadMeshes[q].Indices {
				coarseMesh.Indices = append(coarseMesh.Indices, off+ix)
			}
		}
	}

	credit := cleanCredit(d.Attribution)
	if extra := cleanCredit(opts.Copyright); extra != "" && !strings.Contains(strings.ToLower(credit), strings.ToLower(extra)) {
		if credit != "" {
			credit += " · " + extra
		} else {
			credit = extra
		}
	}

	coarseGLB, err := EncodeParts([]Part{{Name: "coarse", Mesh: coarseMesh}}, "ntmaps cityview3d -export-3dtiles", credit, "coarse", nil)
	if err != nil {
		return nil, err
	}

	files := fstest.MapFS{
		"coarse.glb": &fstest.MapFile{Data: coarseGLB},
	}

	minZ, maxZ := math.Inf(1), math.Inf(-1)
	includeBoundsZ := func(m city.Mesh) {
		for _, v := range m.Vertices {
			minZ = min(minZ, v.Position.Z)
			maxZ = max(maxZ, v.Position.Z)
		}
	}
	includeBoundsZ(coarseMesh)

	var children []tilesetTileJSON
	for q, uri := range quadURIs {
		qm := quadMeshes[q]
		if len(qm.Vertices) == 0 || len(qm.Indices) < 3 {
			continue
		}
		includeBoundsZ(qm)
		box := meshOBBBox(qm)
		qGLB, qErr := EncodeParts([]Part{{Name: strings.TrimSuffix(uri, ".glb"), Mesh: qm}}, "ntmaps cityview3d -export-3dtiles", credit, uri, nil)
		if qErr != nil {
			return nil, qErr
		}
		files[uri] = &fstest.MapFile{Data: qGLB}
		children = append(children, tilesetTileJSON{
			BoundingVolume: tilesetBVJSON{Box: &box},
			GeometricError: 0,
			Content:        &tilesetContentJSON{URI: uri},
		})
	}
	if !finite64(minZ) || !finite64(maxZ) {
		minZ, maxZ = scene.Min.Z, scene.Max.Z
	}

	gb := SceneGroundBounds(scene, d.Bounds)
	if gb.Validate() != nil {
		gb = d.Bounds
	}
	const deg2rad = math.Pi / 180.0
	region := [6]float64{
		gb.West * deg2rad,
		gb.South * deg2rad,
		gb.East * deg2rad,
		gb.North * deg2rad,
		originHeight + minZ - 0.5,
		originHeight + maxZ + 0.5,
	}

	spanXY := max(120.0, max(scene.Max.X-scene.Min.X, scene.Max.Y-scene.Min.Y))
	outerErr := math.Round(spanXY * 0.30)
	rootErr := max(10.0, math.Round(spanXY*0.055))

	doc := tilesetDocJSON{
		Asset: tilesetAssetJSON{
			Version:   "1.1",
			Copyright: credit,
		},
		GeometricError: outerErr,
		Root: tilesetTileJSON{
			BoundingVolume: tilesetBVJSON{Region: &region},
			GeometricError: rootErr,
			Refine:         "REPLACE",
			Transform:      &transform,
			Content:        &tilesetContentJSON{URI: "coarse.glb"},
			Children:       children,
		},
	}
	tsJSON, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	tsJSON = append(tsJSON, '\n')
	files["tileset.json"] = &fstest.MapFile{Data: tsJSON}
	return files, nil
}

// Write3DTiles bakes scene via Bake3DTiles and writes tileset.json plus its
// .glb content files into dir.
func Write3DTiles(dir string, d city.Dataset, scene city.Scene, opts TilesetOptions) error {
	baked, err := Bake3DTiles(d, scene, opts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Clean up any stale tile files from a prior bake in the same directory.
	for _, known := range []string{"tileset.json", "coarse.glb", "nw.glb", "ne.glb", "sw.glb", "se.glb"} {
		if _, err := fs.Stat(baked, known); err != nil {
			_ = os.Remove(filepath.Join(dir, known))
		}
	}

	var names []string
	err = fs.WalkDir(baked, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		names = append(names, name)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		data, rErr := fs.ReadFile(baked, name)
		if rErr != nil {
			return rErr
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if wErr := os.WriteFile(target, data, 0o644); wErr != nil {
			return wErr
		}
	}
	return nil
}

func buildCoarseLODMesh(scene city.Scene, includeGround bool) city.Mesh {
	var out city.Mesh

	emitQuad := func(p [4]city.Vec3, n city.Vec3, c color.RGBA) {
		base := uint32(len(out.Vertices))
		for _, cp := range p {
			out.Vertices = append(out.Vertices, city.Vertex{Position: cp, Normal: n, Color: c})
		}
		out.Indices = append(out.Indices, base, base+1, base+2, base, base+2, base+3)
	}

	for _, b := range scene.Buildings {
		if len(b.Footprint) < 3 || b.Height.Top <= b.Height.Base+0.2 {
			continue
		}
		wallTop, wallBottom, roof := BuildingColors(b, ColorsArchitectural)
		wallMid := MixRGB(wallTop, wallBottom, 0.65)
		ux, uy, cx, cy, halfU, halfV := orientedFootprintBox(b.Footprint)
		if halfU <= 0.2 || halfV <= 0.2 {
			continue
		}
		vx, vy := -uy, ux
		corners := [4]city.Vec3{
			{X: cx - halfU*ux - halfV*vx, Y: cy - halfU*uy - halfV*vy},
			{X: cx + halfU*ux - halfV*vx, Y: cy + halfU*uy - halfV*vy},
			{X: cx + halfU*ux + halfV*vx, Y: cy + halfU*uy + halfV*vy},
			{X: cx - halfU*ux + halfV*vx, Y: cy - halfU*uy + halfV*vy},
		}
		z0, z1 := b.Height.Base, b.Height.Top
		// Roof quad (+Z)
		emitQuad([4]city.Vec3{
			{X: corners[0].X, Y: corners[0].Y, Z: z1},
			{X: corners[1].X, Y: corners[1].Y, Z: z1},
			{X: corners[2].X, Y: corners[2].Y, Z: z1},
			{X: corners[3].X, Y: corners[3].Y, Z: z1},
		}, city.Vec3{Z: 1}, roof)
		// 4 vertical walls
		for i := 0; i < 4; i++ {
			a := corners[i]
			next := corners[(i+1)%4]
			dx, dy := next.X-a.X, next.Y-a.Y
			l := math.Hypot(dx, dy)
			if l <= 1e-6 {
				continue
			}
			wn := city.Vec3{X: dy / l, Y: -dx / l, Z: 0}
			base := uint32(len(out.Vertices))
			out.Vertices = append(out.Vertices,
				city.Vertex{Position: city.Vec3{X: a.X, Y: a.Y, Z: z0}, Normal: wn, Color: wallBottom},
				city.Vertex{Position: city.Vec3{X: next.X, Y: next.Y, Z: z0}, Normal: wn, Color: wallBottom},
				city.Vertex{Position: city.Vec3{X: next.X, Y: next.Y, Z: z1}, Normal: wn, Color: wallMid},
				city.Vertex{Position: city.Vec3{X: a.X, Y: a.Y, Z: z1}, Normal: wn, Color: wallMid},
			)
			out.Indices = append(out.Indices, base, base+1, base+2, base, base+2, base+3)
		}
	}

	// Include major arterial streets in coarse LOD so neighborhood layout reads from afar.
	includeAllDriveable := len(scene.Driveable) <= 32
	hasTerrain := scene.HasTerrain()
	zLift := 0.02
	if hasTerrain {
		zLift = 0.16
	}
	for _, w := range scene.Driveable {
		if !includeAllDriveable {
			switch w.Highway {
			case "motorway", "trunk", "primary", "secondary", "tertiary", "residential":
			default:
				continue
			}
		}
		halfW := 0.5 * resolveWayWidth(w, 0)
		for i := 1; i < len(w.Points); i++ {
			p0, p1 := w.Points[i-1], w.Points[i]
			dx, dy := p1.X-p0.X, p1.Y-p0.Y
			l := math.Hypot(dx, dy)
			if l <= 1e-6 {
				continue
			}
			ox, oy := -dy/l*halfW, dx/l*halfW
			quad := [4]city.Vec3{
				{X: p0.X - ox, Y: p0.Y - oy, Z: zLift},
				{X: p1.X - ox, Y: p1.Y - oy, Z: zLift},
				{X: p1.X + ox, Y: p1.Y + oy, Z: zLift},
				{X: p0.X + ox, Y: p0.Y + oy, Z: zLift},
			}
			if hasTerrain {
				for k := range quad {
					quad[k].Z = scene.GroundElevation(quad[k].X, quad[k].Y) + zLift
				}
			}
			emitQuad(quad, city.Vec3{Z: 1}, DriveableColor)
		}
	}

	if includeGround {
		gm := buildSceneGroundMesh(scene)
		off := uint32(len(out.Vertices))
		out.Vertices = append(out.Vertices, gm.Vertices...)
		for _, ix := range gm.Indices {
			out.Indices = append(out.Indices, off+ix)
		}
	}
	return out
}

func orientedFootprintBox(ring []city.Vec3) (ux, uy, cx, cy, halfU, halfV float64) {
	bestArea := math.Inf(1)
	ux, uy = 1, 0
	for i, a := range ring {
		b := ring[(i+1)%len(ring)]
		dx, dy := b.X-a.X, b.Y-a.Y
		l := math.Hypot(dx, dy)
		if l <= 1e-9 {
			continue
		}
		ex, ey := dx/l, dy/l
		nx, ny := -ey, ex
		uMin, uMax := math.Inf(1), math.Inf(-1)
		vMin, vMax := math.Inf(1), math.Inf(-1)
		for _, p := range ring {
			u := p.X*ex + p.Y*ey
			v := p.X*nx + p.Y*ny
			uMin, uMax = min(uMin, u), max(uMax, u)
			vMin, vMax = min(vMin, v), max(vMax, v)
		}
		area := (uMax - uMin) * (vMax - vMin)
		if area < bestArea {
			bestArea = area
			ux, uy = ex, ey
			mu, mv := 0.5*(uMin+uMax), 0.5*(vMin+vMax)
			cx = mu*ex + mv*nx
			cy = mu*ey + mv*ny
			halfU = 0.5 * (uMax - uMin)
			halfV = 0.5 * (vMax - vMin)
		}
	}
	return ux, uy, cx, cy, halfU, halfV
}

func meshOBBBox(m city.Mesh) [12]float64 {
	minX, maxX := m.Vertices[0].Position.X, m.Vertices[0].Position.X
	minY, maxY := m.Vertices[0].Position.Y, m.Vertices[0].Position.Y
	minZ, maxZ := m.Vertices[0].Position.Z, m.Vertices[0].Position.Z
	for _, v := range m.Vertices[1:] {
		minX, maxX = min(minX, v.Position.X), max(maxX, v.Position.X)
		minY, maxY = min(minY, v.Position.Y), max(maxY, v.Position.Y)
		minZ, maxZ = min(minZ, v.Position.Z), max(maxZ, v.Position.Z)
	}
	cx := 0.5 * (minX + maxX)
	cy := 0.5 * (minY + maxY)
	cz := 0.5 * (minZ + maxZ)
	hx := max(0.5, 0.5*(maxX-minX))
	hy := max(0.5, 0.5*(maxY-minY))
	hz := max(0.5, 0.5*(maxZ-minZ))
	return [12]float64{cx, cy, cz, hx, 0, 0, 0, hy, 0, 0, 0, hz}
}

func cleanCredit(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = oneLine(s)
	if len(s) > 400 {
		s = s[:400]
	}
	return s
}

func finite64(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// GroundColor is the color of the ground under a baked scene.
var GroundColor = color.RGBA{46, 57, 63, 255}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// RoadColor is the color of a road with no more specific class.
var RoadColor = color.RGBA{99, 119, 130, 255}

// SceneGroundBounds returns the geographic bounds of scene.Ground, or
// fallback when they are not a valid box.
func SceneGroundBounds(scene city.Scene, fallback city.Bounds) city.Bounds {
	sw := scene.Projection.Unproject(scene.Ground[0].X, scene.Ground[0].Y)
	ne := scene.Projection.Unproject(scene.Ground[2].X, scene.Ground[2].Y)
	b := city.Bounds{South: sw.Lat, West: sw.Lon, North: ne.Lat, East: ne.Lon}
	if b.Validate() == nil {
		return b
	}
	return fallback
}
