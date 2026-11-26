package tiles3d

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"math"
	"testing/fstest"

	"nimbleterminal.dev/ntmaps/city"
)

// SampleOrigin is downtown Stamford, Connecticut (Stamford Transportation Center & I-95).
var SampleOrigin = city.Geodetic{Lat: 41.0465, Lon: -73.5418, Height: 0}

type boxSpec struct {
	minX, minY, minZ float32 // ENU meters: east, north, up
	maxX, maxY, maxZ float32
	color            [4]uint8
}

// SampleFS builds a deterministic, spec-valid OGC 3D Tiles 1.1 multi-LOD
// tileset of downtown Stamford, CT in WGS84 ECEF coordinates:
//   - tileset.json (root geometricError=80, refine="REPLACE", WGS84 region + ECEF transform)
//   - coarse.glb   (parent LOD 0 block massing)
//   - nw.glb, ne.glb, sw.glb, se.glb (4 quadrant leaf tiles with stepped towers, podiums, and I-95 viaduct)
func SampleFS() fs.FS {
	enu := city.ENU{Origin: SampleOrigin}
	transform := enu.Matrix()
	deg2rad := math.Pi / 180
	// ~320m × 320m neighborhood around Stamford Station.
	b, _ := city.Around(city.Coordinate{Lat: SampleOrigin.Lat, Lon: SampleOrigin.Lon}, 170)
	region := [6]float64{
		b.West * deg2rad,
		b.South * deg2rad,
		b.East * deg2rad,
		b.North * deg2rad,
		-5,
		125,
	}

	groundSlate := [4]uint8{44, 55, 64, 255}
	plazaStone := [4]uint8{84, 96, 106, 255}
	viaductDeck := [4]uint8{108, 118, 128, 255}
	stationSand := [4]uint8{212, 172, 122, 255}
	towerGlass := [4]uint8{102, 166, 206, 255}
	towerBrick := [4]uint8{198, 128, 98, 255}
	towerSteel := [4]uint8{154, 174, 190, 255}
	roofCopper := [4]uint8{96, 168, 148, 255}
	parkGreen := [4]uint8{62, 112, 82, 255}

	coarse := []boxSpec{
		// Full ground pad & I-95 corridor slab
		{-160, -160, -2, 160, 160, 0, groundSlate},
		{-160, -18, 0, 160, 18, 9, viaductDeck},
		// Coarse quadrant massing blocks
		{-130, 35, 0, -25, 130, 62, towerGlass},
		{25, 35, 0, 130, 125, 84, towerBrick},
		{-125, -130, 0, -20, -32, 34, stationSand},
		{25, -130, 0, 130, -35, 54, towerSteel},
	}

	nw := []boxSpec{
		{-160, 0, -2, 0, 160, 0, groundSlate},
		{-160, 0, 0, 0, 16, 9, viaductDeck},
		{-155, 15, 9, -5, 17, 11, plazaStone},
		// Stepped Stamford Plaza corporate complex (NW)
		{-135, 32, 0, -22, 135, 16, plazaStone},
		{-122, 44, 16, -68, 120, 56, towerGlass},
		{-114, 52, 56, -76, 112, 74, towerSteel},
		{-108, 58, 74, -82, 106, 80, roofCopper},
		{-58, 48, 16, -28, 118, 44, towerBrick},
		{-150, 138, 0, -15, 155, 1.2, parkGreen},
	}

	ne := []boxSpec{
		{0, 0, -2, 160, 160, 0, groundSlate},
		{0, 0, 0, 160, 16, 9, viaductDeck},
		{5, 15, 9, 155, 17, 11, plazaStone},
		// Landmark Landmark/Tresser Twin Towers (NE)
		{20, 30, 0, 140, 135, 14, plazaStone},
		{28, 38, 14, 74, 92, 78, towerBrick},
		{35, 45, 78, 67, 85, 98, towerGlass},
		{41, 51, 98, 61, 79, 106, roofCopper},
		{86, 52, 14, 132, 126, 64, towerGlass},
		{94, 60, 64, 124, 118, 76, towerSteel},
	}

	sw := []boxSpec{
		{-160, -160, -2, 0, 0, 0, groundSlate},
		{-160, -16, 0, 0, 0, 9, viaductDeck},
		{-155, -17, 9, -5, -15, 11, plazaStone},
		// Stamford Transportation Center concourse, bridge, & garage (SW)
		{-140, -95, 0, -15, -28, 14, stationSand},
		{-120, -82, 14, -35, -40, 26, towerSteel},
		{-95, -40, 10, -60, 0, 20, roofCopper}, // rail overbridge
		{-140, -148, 0, -30, -104, 32, plazaStone},
		{-132, -140, 32, -38, -112, 42, stationSand},
	}

	se := []boxSpec{
		{0, -160, -2, 160, 0, 0, groundSlate},
		{0, -16, 0, 160, 0, 9, viaductDeck},
		{5, -17, 9, 155, -15, 11, plazaStone},
		// South End / Harbor gateway towers & green courtyard (SE)
		{22, -142, 0, 142, -30, 12, plazaStone},
		{46, -118, 12, 118, -54, 13.5, parkGreen},
		{26, -138, 12, 62, -34, 58, towerSteel},
		{32, -130, 58, 56, -42, 68, roofCopper},
		{98, -138, 12, 138, -68, 72, towerGlass},
		{104, -132, 72, 132, -74, 84, roofCopper},
	}

	quadBox := func(cx, cy, maxZ float64) *[12]float64 {
		hz := (maxZ + 4) * 0.5
		cz := hz - 2
		return &[12]float64{cx, cy, cz, 80, 0, 0, 0, 80, 0, 0, 0, hz}
	}

	ts := Tileset{
		Asset: Asset{
			Version:   "1.1",
			Copyright: "New Lock City / Stamford 3D Tiles 1.1 Synthetic Fixture (CC0)",
		},
		GeometricError: 90,
		Root: Tile{
			BoundingVolume: BoundingVolume{Region: &region},
			GeometricError: 18,
			Refine:         "REPLACE",
			Transform:      &transform,
			Content:        &Content{URI: "coarse.glb"},
			Children: []Tile{
				{BoundingVolume: BoundingVolume{Box: quadBox(-80, 80, 82)}, GeometricError: 0, Content: &Content{URI: "nw.glb"}},
				{BoundingVolume: BoundingVolume{Box: quadBox(80, 80, 108)}, GeometricError: 0, Content: &Content{URI: "ne.glb"}},
				{BoundingVolume: BoundingVolume{Box: quadBox(-80, -80, 44)}, GeometricError: 0, Content: &Content{URI: "sw.glb"}},
				{BoundingVolume: BoundingVolume{Box: quadBox(80, -80, 86)}, GeometricError: 0, Content: &Content{URI: "se.glb"}},
			},
		},
	}
	tsJSON, _ := json.MarshalIndent(ts, "", "  ")

	return fstest.MapFS{
		"tileset.json": &fstest.MapFile{Data: tsJSON},
		"coarse.glb":   &fstest.MapFile{Data: encodeBoxesGLB(coarse)},
		"nw.glb":       &fstest.MapFile{Data: encodeBoxesGLB(nw)},
		"ne.glb":       &fstest.MapFile{Data: encodeBoxesGLB(ne)},
		"sw.glb":       &fstest.MapFile{Data: encodeBoxesGLB(sw)},
		"se.glb":       &fstest.MapFile{Data: encodeBoxesGLB(se)},
	}
}

// encodeBoxesGLB builds a minimal binary glTF 2.0 (.glb) mesh of axis-aligned
// boxes. Input coordinates are ENU Z-up (east, north, up); positions and
// normals are written in glTF's Y-up frame (x=east, y=up, z=-north) so the
// single spec Y-up -> Z-up rotation lands directly in ENU meters.
func encodeBoxesGLB(boxes []boxSpec) []byte {
	type vert struct {
		px, py, pz float32
		nx, ny, nz float32
		r, g, b, a uint8
	}
	var verts []vert
	var indices []uint16

	emitQuad := func(p [4][3]float32, n [3]float32, c [4]uint8) {
		base := uint16(len(verts))
		// Map Z-up (x, y, z) -> glTF Y-up (x, z, -y).
		gn := [3]float32{n[0], n[2], -n[1]}
		for _, v := range p {
			verts = append(verts, vert{
				px: v[0], py: v[2], pz: -v[1],
				nx: gn[0], ny: gn[1], nz: gn[2],
				r: c[0], g: c[1], b: c[2], a: c[3],
			})
		}
		indices = append(indices, base, base+1, base+2, base, base+2, base+3)
	}

	for _, bx := range boxes {
		x0, y0, z0 := bx.minX, bx.minY, bx.minZ
		x1, y1, z1 := bx.maxX, bx.maxY, bx.maxZ
		// +Z roof
		emitQuad([4][3]float32{{x0, y0, z1}, {x1, y0, z1}, {x1, y1, z1}, {x0, y1, z1}}, [3]float32{0, 0, 1}, bx.color)
		// -Z base
		emitQuad([4][3]float32{{x0, y1, z0}, {x1, y1, z0}, {x1, y0, z0}, {x0, y0, z0}}, [3]float32{0, 0, -1}, bx.color)
		// -Y south wall
		emitQuad([4][3]float32{{x0, y0, z0}, {x1, y0, z0}, {x1, y0, z1}, {x0, y0, z1}}, [3]float32{0, -1, 0}, bx.color)
		// +Y north wall
		emitQuad([4][3]float32{{x1, y1, z0}, {x0, y1, z0}, {x0, y1, z1}, {x1, y1, z1}}, [3]float32{0, 1, 0}, bx.color)
		// +X east wall
		emitQuad([4][3]float32{{x1, y0, z0}, {x1, y1, z0}, {x1, y1, z1}, {x1, y0, z1}}, [3]float32{1, 0, 0}, bx.color)
		// -X west wall
		emitQuad([4][3]float32{{x0, y1, z0}, {x0, y0, z0}, {x0, y0, z1}, {x0, y1, z1}}, [3]float32{-1, 0, 0}, bx.color)
	}

	minP := [3]float32{verts[0].px, verts[0].py, verts[0].pz}
	maxP := minP
	for _, v := range verts {
		minP[0], maxP[0] = min(minP[0], v.px), max(maxP[0], v.px)
		minP[1], maxP[1] = min(minP[1], v.py), max(maxP[1], v.py)
		minP[2], maxP[2] = min(minP[2], v.pz), max(maxP[2], v.pz)
	}

	var binBuf bytes.Buffer
	for _, v := range verts {
		_ = binary.Write(&binBuf, binary.LittleEndian, [3]float32{v.px, v.py, v.pz})
	}
	posLen := binBuf.Len()
	normOff := posLen
	for _, v := range verts {
		_ = binary.Write(&binBuf, binary.LittleEndian, [3]float32{v.nx, v.ny, v.nz})
	}
	normLen := binBuf.Len() - normOff
	colOff := binBuf.Len()
	for _, v := range verts {
		// glTF VEC4 UNSIGNED_BYTE normalized vertex colors (linear; approximate sRGB^2.2).
		lin := func(u uint8) uint8 {
			f := math.Pow(float64(u)/255.0, 2.2)
			return uint8(math.Round(min(1, max(0, f)) * 255))
		}
		binBuf.Write([]byte{lin(v.r), lin(v.g), lin(v.b), v.a})
	}
	colLen := binBuf.Len() - colOff
	idxOff := binBuf.Len()
	for _, idx := range indices {
		_ = binary.Write(&binBuf, binary.LittleEndian, idx)
	}
	idxLen := binBuf.Len() - idxOff
	for binBuf.Len()%4 != 0 {
		binBuf.WriteByte(0)
	}

	doc := map[string]any{
		"asset": map[string]any{"version": "2.0", "generator": "ntmaps-tiles3d-sample"},
		"scene": 0,
		"scenes": []any{
			map[string]any{"nodes": []int{0}},
		},
		"nodes": []any{
			map[string]any{"mesh": 0, "name": "tile"},
		},
		"materials": []any{
			map[string]any{
				"pbrMetallicRoughness": map[string]any{
					"metallicFactor":  0.08,
					"roughnessFactor": 0.78,
				},
			},
		},
		"meshes": []any{
			map[string]any{
				"primitives": []any{
					map[string]any{
						"attributes": map[string]any{
							"POSITION": 0,
							"NORMAL":   1,
							"COLOR_0":  2,
						},
						"indices":  3,
						"material": 0,
					},
				},
			},
		},
		"buffers": []any{
			map[string]any{"byteLength": binBuf.Len()},
		},
		"bufferViews": []any{
			map[string]any{"buffer": 0, "byteOffset": 0, "byteLength": posLen, "target": 34962},
			map[string]any{"buffer": 0, "byteOffset": normOff, "byteLength": normLen, "target": 34962},
			map[string]any{"buffer": 0, "byteOffset": colOff, "byteLength": colLen, "target": 34962},
			map[string]any{"buffer": 0, "byteOffset": idxOff, "byteLength": idxLen, "target": 34963},
		},
		"accessors": []any{
			map[string]any{"bufferView": 0, "componentType": 5126, "count": len(verts), "type": "VEC3", "min": minP, "max": maxP},
			map[string]any{"bufferView": 1, "componentType": 5126, "count": len(verts), "type": "VEC3"},
			map[string]any{"bufferView": 2, "componentType": 5121, "normalized": true, "count": len(verts), "type": "VEC4"},
			map[string]any{"bufferView": 3, "componentType": 5123, "count": len(indices), "type": "SCALAR"},
		},
	}
	jsonBytes, _ := json.Marshal(doc)
	for len(jsonBytes)%4 != 0 {
		jsonBytes = append(jsonBytes, ' ')
	}

	totalLen := 12 + 8 + len(jsonBytes) + 8 + binBuf.Len()
	var glb bytes.Buffer
	glb.Grow(totalLen)
	_ = binary.Write(&glb, binary.LittleEndian, uint32(0x46546C67)) // "glTF"
	_ = binary.Write(&glb, binary.LittleEndian, uint32(2))          // version 2
	_ = binary.Write(&glb, binary.LittleEndian, uint32(totalLen))
	_ = binary.Write(&glb, binary.LittleEndian, uint32(len(jsonBytes)))
	_ = binary.Write(&glb, binary.LittleEndian, uint32(0x4E4F534A)) // "JSON"
	glb.Write(jsonBytes)
	_ = binary.Write(&glb, binary.LittleEndian, uint32(binBuf.Len()))
	_ = binary.Write(&glb, binary.LittleEndian, uint32(0x004E4942)) // "BIN\0"
	glb.Write(binBuf.Bytes())
	return glb.Bytes()
}
