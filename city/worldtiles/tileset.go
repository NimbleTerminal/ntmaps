package worldtiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nimbleterminal.dev/ntmaps/city/bake"
)

// FormatVersion is the lowest bake version this code writes: a dataset's
// tiles are in the content and layout of its bake version (Manifest
// BakeVersion). Bump it when tile content or layout changes. Version 3
// added the overview tiles at levels 0 to 7, built from squares that a
// version 2 dataset's cells did not keep. Version 4 made a tile with few
// buildings a leaf, declared the attributes of a splat primitive, and gave
// a dataset one of two layouts (Layout): one tileset whose tiles hold
// meshes and splats together, or a mesh tileset and a splat tileset under a
// root that names both. Version 5 made a mesh say which building each of its
// vertices is of, with a table of the buildings (FeatureClass). Version 6
// credits each tile with the sources of its buildings (CreditRule) and
// records the credit rule and each cell's sources in its manifest.
const FormatVersion = 6

// Layout is how a dataset's tiles are laid out in tilesets. Both layouts
// have the same tiles, levels, leaves, regions and geometric errors, and
// draw the same picture: a tile's mesh is the same bytes in both, and so is
// the SPZ payload of its splats. A dataset has one layout, which its
// manifests and its overview's record name.
type Layout string

const (
	// Single is one tileset (Tiles): a tile's glb holds the mesh of the
	// buildings that are meshes at its level and the splats of the rest,
	// together. A viewer swaps a tile's meshes and splats for its
	// children's in one step. It is the default.
	Single Layout = "single"
	// Split is two tilesets over the same tiles, Meshes and Splats, and a
	// root tileset that names both: a glb is a mesh or splats, never both,
	// and the splat glbs are shaped for CesiumJS, which takes a whole
	// tileset to be splats or not. The two trees load independently, so a
	// viewer can show a tile's splats gone before its mesh has come.
	Split Layout = "split"
)

// ParseLayout is the layout named s, "single" or "split".
func ParseLayout(s string) (Layout, error) {
	if l := Layout(s); l == Single || l == Split {
		return l, nil
	}
	return "", fmt.Errorf("worldtiles: layout %q: want %q or %q", s, Single, Split)
}

// Kinds are the layout's tilesets: Tiles for Single; Meshes, then Splats,
// for Split.
func (l Layout) Kinds() []Kind {
	if l == Split {
		return []Kind{Meshes, Splats}
	}
	return []Kind{Tiles}
}

// SplatKind is the layout's tileset that holds splats, and so the overview
// tiles: Tiles for Single, Splats for Split.
func (l Layout) SplatKind() Kind {
	if l == Split {
		return Splats
	}
	return Tiles
}

// orSingle is l, or Single for the zero value: everywhere a caller gives a
// layout, none given is the default one.
func (l Layout) orSingle() Layout {
	if l == "" {
		return Single
	}
	return l
}

// recorded is the layout a manifest file or an overview record on disk
// names. A file that names none was written before a dataset had a choice,
// and is Split. Only the readers of those files use it: a zero Layout
// handed in by a caller is Single (orSingle).
func (l Layout) recorded() Layout {
	if l == "" {
		return Split
	}
	return l
}

// Kind is one of a dataset's tilesets, and the directory it is in: the one
// tileset of a Single dataset, or one of the two of a Split dataset. Every
// one is an implicit quadtree over the same tiles, with the same root
// region, levels, subtree layout and geometric errors, refined by
// replacement: a viewer that gives the two of a Split dataset the same
// screen-space error hands over from splats to meshes at the same camera
// distance.
type Kind string

const (
	// Tiles is the one tileset of a Single dataset, in the dataset's own
	// directory: content at levels MinOverviewLevel to LeafLevel, a tile's
	// mesh and its splats in one glb.
	Tiles Kind = ""
	// Meshes is the tileset of quantised meshes of a Split dataset: content
	// at levels MinMeshLevel to LeafLevel, in the tiles where a building is
	// a mesh.
	Meshes Kind = "meshes"
	// Splats is the tileset of Gaussian splats of a Split dataset: content
	// at levels MinOverviewLevel to MaxSplatLevel, in the tiles where a
	// building is splats. A tile in which every building is a mesh, as in
	// every leaf, is there with no content, and so replaces its parent's
	// splats with nothing.
	Splats Kind = "splats"
)

// dir is the tileset's directory in the dataset, with a trailing slash, or
// nothing for the dataset's own.
func (k Kind) dir() string {
	if k == Tiles {
		return ""
	}
	return string(k) + "/"
}

// noun is what a tile of the tileset is called in an error.
func (k Kind) noun() string {
	switch k {
	case Meshes:
		return "mesh tile"
	case Splats:
		return "splat tile"
	}
	return "tile"
}

// ManifestTile is one tile of a baked cell, at any of levels 8 to 15 (the
// overview tiles above them are OverviewTiles): a tile that holds at least
// one building, and so a tile of every tileset of the dataset. Buildings is
// how many it shows, as meshes or as splats. Splats is how many splats it
// holds. Leaf says no tile is below it: every building in it is a mesh.
//
// The sizes are by layout. In a Single dataset Bytes is the size of the
// tile's one glb, 0 where it has none, and MeshBytes and SplatBytes are 0.
// In a Split dataset MeshBytes is the size of its glb in the mesh tileset
// and SplatBytes of its glb in the splat tileset, each 0 where it has none
// there, and Bytes is 0.
type ManifestTile struct {
	Level      int  `json:"level"`
	X          int  `json:"x"`
	Y          int  `json:"y"`
	Buildings  int  `json:"buildings"`
	Bytes      int  `json:"bytes"`
	MeshBytes  int  `json:"mesh_bytes"`
	SplatBytes int  `json:"splat_bytes"`
	Splats     int  `json:"splats"`
	Leaf       bool `json:"leaf"`
}

// Tile is the tile the entry is for.
func (t ManifestTile) Tile() Tile { return Tile{Level: t.Level, X: t.X, Y: t.Y} }

// GLBBytes is the size of the tile's glb in tileset kind, 0 if it has none.
func (t ManifestTile) GLBBytes(kind Kind) int {
	switch kind {
	case Meshes:
		return t.MeshBytes
	case Splats:
		return t.SplatBytes
	}
	return t.Bytes
}

// Manifest records one baked cell: the generator's resume state, and what
// WriteTileset builds the subtrees from. Tiles lists every tile of the
// cell that holds a building, down to the leaves. Layout is the dataset's,
// which says where the tiles' glbs are and which of a tile's sizes are set;
// the zero value is Single, as everywhere a caller gives a layout. A
// manifest file that names none was written before there was a choice and
// is read as one of a Split dataset (ReadManifests fills it in). A cell
// baked with scoped credits records its credit rule in Credit, and the
// sources of its buildings in Report.Sources; one baked with one fixed
// credit for every glb records it in Attribution. RoofsSHA256 is the hex
// SHA-256 over the roof colour sidecars the cell was baked with, in sorted
// name order, each as its base name, a zero byte and its bytes as stored;
// it is empty when there were none. In JSON, Cell is {"level": 8, "x": …,
// "y": …}; Report keeps CellReport's Go field names.
type Manifest struct {
	Release     string `json:"release"`
	BakeVersion int    `json:"bake_version"`
	Layout      Layout `json:"layout"`
	Attribution string `json:"attribution,omitempty"`
	// Credit is set for a cell baked with scoped credits.
	Credit      *ManifestCredit `json:"credit,omitempty"`
	RoofsSHA256 string          `json:"roofs_sha256"`
	// ExtractAbsent names the extract files the cell reads that did not
	// exist when it was baked and were taken to hold nothing, sorted. A
	// generator bakes the cell again once one of them exists.
	ExtractAbsent []string       `json:"extract_absent,omitempty"`
	Cell          Tile           `json:"cell"`
	Tiles         []ManifestTile `json:"tiles"`
	Report        CellReport     `json:"report"`
}

// ManifestCredit is the credit rule a cell was baked with, in scoped mode:
// Table is the CreditTableVersion of the credit table, and Extra the
// CreditRule's extra credit parts, in order.
type ManifestCredit struct {
	Table int      `json:"table"`
	Extra []string `json:"extra"`
}

// check reports a manifest whose layout is not one, whose cell is not a
// level-8 cell, or whose tiles are not a cell's: a tile outside the cell or
// outside levels 8 to 15, or listed twice; a negative count or size; splats
// outside levels 8 to 14; a leaf outside levels 12 to 15, a leaf with
// splats, or a level-15 tile that is not a leaf; and a tile whose parent is
// not listed, or is a leaf. And by layout. In a Split dataset: a size for
// the one glb of a Single tile; a mesh outside levels 12 to 15; splats
// without a splat glb or a splat glb without splats. In a Single dataset: a
// size for either glb of a Split tile; splats without a glb; a glb with no
// splats at levels 8 to 11, where there are no meshes.
//
// A tile with buildings and no glb is not refused, in either layout: it is
// what a tile is whose buildings the mesher could not build, and it
// replaces its parent with nothing.
func (m Manifest) check() error {
	layout := m.Layout.orSingle()
	if layout != Single && layout != Split {
		return fmt.Errorf("manifest for %s: layout %q is not %q or %q", tileName(m.Cell), m.Layout, Single, Split)
	}
	if m.Cell.Level != BakeLevel || !m.Cell.Valid() {
		return fmt.Errorf("manifest cell %s is not a level-%d cell", tileName(m.Cell), BakeLevel)
	}
	leaf := make(map[Tile]bool, len(m.Tiles))
	for _, mt := range m.Tiles {
		t := mt.Tile()
		bad := func(format string, a ...any) error {
			return fmt.Errorf("manifest for %s: tile %s %s", tileName(m.Cell), tileName(t), fmt.Sprintf(format, a...))
		}
		if t.Level < MinContentLevel || t.Level > LeafLevel {
			return bad("is not at a content level (%d to %d)", MinContentLevel, LeafLevel)
		}
		if t.Ancestor(BakeLevel) != m.Cell {
			return bad("is outside the cell")
		}
		if _, dup := leaf[t]; dup {
			return bad("is listed twice")
		}
		leaf[t] = mt.Leaf
		switch {
		case mt.Buildings < 0 || mt.Bytes < 0 || mt.MeshBytes < 0 || mt.SplatBytes < 0 || mt.Splats < 0:
			return bad("has a negative count or size")
		case layout == Split && mt.Bytes != 0:
			return bad("has the size of one glb for meshes and splats, which a %s dataset's tiles alone have", Single)
		case layout == Single && (mt.MeshBytes != 0 || mt.SplatBytes != 0):
			return bad("has the size of a mesh glb or a splat glb, which a %s dataset's tiles alone have", Split)
		case mt.MeshBytes > 0 && t.Level < MinMeshLevel:
			return bad("has a mesh, which levels %d to %d alone have", MinMeshLevel, LeafLevel)
		case (mt.SplatBytes > 0 || mt.Splats > 0) && t.Level > MaxSplatLevel:
			return bad("has splats, which levels %d to %d alone have", MinOverviewLevel, MaxSplatLevel)
		case layout == Split && (mt.SplatBytes > 0) != (mt.Splats > 0):
			return bad("has %d splats in a splat glb of %d bytes", mt.Splats, mt.SplatBytes)
		case layout == Single && mt.Splats > 0 && mt.Bytes == 0:
			return bad("has %d splats and no glb", mt.Splats)
		case layout == Single && mt.Bytes > 0 && mt.Splats == 0 && t.Level < MinMeshLevel:
			return bad("has a glb with no splats, and levels %d to %d alone have meshes", MinMeshLevel, LeafLevel)
		case mt.Leaf && t.Level < MinMeshLevel:
			return bad("is a leaf, which levels %d to %d alone have", MinMeshLevel, LeafLevel)
		case mt.Leaf && mt.Splats > 0:
			return bad("is a leaf with splats: every building in a leaf is a mesh")
		case !mt.Leaf && t.Level == LeafLevel:
			return bad("is at level %d and not a leaf", LeafLevel)
		}
	}
	for _, mt := range m.Tiles {
		t := mt.Tile()
		if t.Level == BakeLevel {
			continue
		}
		parentLeaf, listed := leaf[t.Ancestor(t.Level-1)]
		if !listed {
			return fmt.Errorf("manifest for %s: tile %s is listed and its parent is not", tileName(m.Cell), tileName(t))
		}
		if parentLeaf {
			return fmt.Errorf("manifest for %s: tile %s is below a leaf", tileName(m.Cell), tileName(t))
		}
	}
	return nil
}

// ManifestPath is where WriteManifest keeps cell's manifest:
// <dir>/state/cells/8-<x>-<y>.json.
func ManifestPath(dir string, cell Tile) string {
	return filepath.Join(dir, "state", "cells", fmt.Sprintf("%d-%d-%d.json", cell.Level, cell.X, cell.Y))
}

// WriteManifest writes m to ManifestPath through a temporary file and a
// rename, making directories as needed. A manifest WriteTileset would
// refuse is an error, and nothing is written. A manifest whose Layout is the
// zero value is written as one of a Single dataset.
func WriteManifest(dir string, m Manifest) error {
	if err := m.check(); err != nil {
		return fmt.Errorf("worldtiles: write manifest: %w", err)
	}
	m.Layout = m.Layout.orSingle()
	data, err := marshalIndent(m)
	if err == nil {
		err = writeFileAtomic(ManifestPath(dir, m.Cell), data)
	}
	if err != nil {
		return fmt.Errorf("worldtiles: write manifest: %w", err)
	}
	return nil
}

// ReadManifests reads every manifest in <dir>/state/cells, sorted by cell
// (level, x, y). Files whose names do not end in .json, such as leftover
// temporary files, are skipped. A missing directory holds no manifests; a
// manifest that does not parse is an error naming its file. A manifest file
// that names no layout was written before there were two, and is read as
// one of a Split dataset; this is the only place, with ReadOverview, where
// no layout means Split.
func ReadManifests(dir string) ([]Manifest, error) {
	cells := filepath.Join(dir, "state", "cells")
	entries, err := os.ReadDir(cells)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("worldtiles: read manifests: %w", err)
	}
	var out []Manifest
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(cells, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("worldtiles: read manifests: %w", err)
		}
		var m Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("worldtiles: read manifests: %s: %w", path, err)
		}
		m.Layout = m.Layout.recorded()
		out = append(out, m)
	}
	slices.SortStableFunc(out, func(a, b Manifest) int { return compareTiles(a.Cell, b.Cell) })
	return out, nil
}

// ContentPath is the glb of tile t in tileset kind, relative to the dataset
// directory and with forward slashes: what that tileset's content URI
// template gives for t, "content/<level>/<x>/<y>.glb", after "meshes/" or
// "splats/" for a tileset of a Split dataset. The layout is the kind's: use
// Tiles, or Layout.Kinds, for a Single dataset.
func ContentPath(kind Kind, t Tile) string {
	return fmt.Sprintf("%scontent/%d/%d/%d.glb", kind.dir(), t.Level, t.X, t.Y)
}

// TilesetPath is the tileset.json of tileset kind, relative to the dataset
// directory and with forward slashes: "tileset.json" for Tiles, and
// "<kind>/tileset.json" for a tileset of a Split dataset, whose root
// tileset, which names both, is "tileset.json".
func TilesetPath(kind Kind) string { return kind.dir() + "tileset.json" }

// TilesetMeta is what a tileset.json's asset says about the data: its
// attribution and the program that wrote it.
type TilesetMeta struct{ Copyright, Generator string }

type tilesetAsset struct {
	Version   string `json:"version"`
	Copyright string `json:"copyright,omitempty"`
	Generator string `json:"generator,omitempty"`
}

type tilesetVolume struct {
	Region [6]float64 `json:"region"`
}

type tilesetContent struct {
	URI string `json:"uri"`
}

// tilesetJSON is the tileset.json of a tileset (Kind): one implicit
// quadtree whose root is the whole globe. Its refinement is REPLACE: each
// tile is a complete picture of its area in its tileset, so a tile is
// swapped for its children once they are loaded. Nothing in it names the
// levels with content: the content template serves every level, and the
// subtrees say which tiles have any.
//
// It declares the glTF extensions its glbs use and require through
// 3DTILES_content_gltf (contentExtensions), which is how CesiumJS learns,
// for the whole tileset, that every glb in it is splats. That extension is
// listed in
// extensionsUsed and not in extensionsRequired: glTF content is core in 3D
// Tiles 1.1, where the extension's own text says it must be listed as used
// when its object is present and never as required.
type tilesetJSON struct {
	Asset          tilesetAsset `json:"asset"`
	ExtensionsUsed []string     `json:"extensionsUsed"`
	Extensions     struct {
		ContentGLTF struct {
			ExtensionsUsed     []string `json:"extensionsUsed"`
			ExtensionsRequired []string `json:"extensionsRequired"`
		} `json:"3DTILES_content_gltf"`
	} `json:"extensions"`
	GeometricError float64 `json:"geometricError"`
	Root           struct {
		BoundingVolume tilesetVolume  `json:"boundingVolume"`
		GeometricError float64        `json:"geometricError"`
		Refine         string         `json:"refine"`
		Content        tilesetContent `json:"content"`
		ImplicitTiling struct {
			SubdivisionScheme string         `json:"subdivisionScheme"`
			SubtreeLevels     int            `json:"subtreeLevels"`
			AvailableLevels   int            `json:"availableLevels"`
			Subtrees          tilesetContent `json:"subtrees"`
		} `json:"implicitTiling"`
	} `json:"root"`
}

// rootTilesetJSON is a Split dataset's root tileset.json: a tile with no
// content over the whole globe whose two children are the mesh tileset and
// the splat tileset, each as an external tileset with the root's region and
// geometric error. It is the one URL for a client that draws both kinds.
//
// Its refinement is ADD. The children are not finer pictures that replace
// one another or the root: they are two halves of one picture, and both
// are drawn. The root has no content, so ADD and REPLACE select the same
// tiles here, and each external tileset refines by its own REPLACE; ADD is
// the one that says what is meant, and does not make a client wait for one
// child before it shows the other.
//
// It declares no glTF extensions: its own tiles have no glTF content, and
// each external tileset declares its own. A client that takes that
// declaration from the tileset it was pointed at, as CesiumJS 1.148 does to
// tell splats from meshes, cannot draw both through this file and is given
// the two tilesets instead.
type rootTilesetJSON struct {
	Asset          tilesetAsset `json:"asset"`
	GeometricError float64      `json:"geometricError"`
	Root           struct {
		BoundingVolume tilesetVolume      `json:"boundingVolume"`
		GeometricError float64            `json:"geometricError"`
		Refine         string             `json:"refine"`
		Children       []rootTilesetChild `json:"children"`
	} `json:"root"`
}

type rootTilesetChild struct {
	BoundingVolume tilesetVolume  `json:"boundingVolume"`
	GeometricError float64        `json:"geometricError"`
	Content        tilesetContent `json:"content"`
}

// contentExtensions are the glTF extensions the glbs of tileset kind use
// and those they require, for its 3DTILES_content_gltf.
//
// A mesh tileset's glbs all use and require KHR_mesh_quantization, and a
// splat tileset's the two splat extensions. The glbs of a Single dataset
// differ: one with a mesh requires KHR_mesh_quantization and only uses the
// splat extensions, if it has splats, and one of splats alone, as every
// tile at levels 0 to 11 is, requires the splat extensions and does not
// use KHR_mesh_quantization. The declaration is of the tileset, not of a tile:
// what its content may use, and what a client must support to load all of
// its content. So both lists are the union over the glbs, all three
// extensions, though no one glb requires all three: a client without
// KHR_mesh_quantization cannot draw the tiles with a mesh, and one without
// the splat extensions cannot draw any tile at levels 0 to 11, and each
// learns so here before it fetches a tile. A client that goes on regardless finds the
// narrower truth in each glb's own lists, where a mixed tile requires the
// mesh's extension alone, and can draw that tile's mesh.
//
// A mesh's features (bake.FeatureExtensions) are used and never required.
func contentExtensions(kind Kind) (used, required []string) {
	switch kind {
	case Meshes:
		required = bake.QuantizedTileExtensions()
	case Splats:
		required = bake.SplatTileExtensions()
		return required, required
	default:
		required = bake.TileExtensions()
	}
	return slices.Concat(required, bake.FeatureExtensions()), required
}

// WriteTileset rewrites the tileset.json files of a dataset of the given
// layout and every subtree file of its tilesets (Layout.Kinds) from the
// manifests and the overview tiles (BuildOverview's, as ReadOverview
// returns them; nil for a dataset with no overview), removing subtree files
// that no longer apply. With no manifests and no overview it writes
// tilesets whose root subtrees mark nothing available.
//
// The tilesets of a dataset have the same tiles: a tile is available when a
// manifest lists it, or a tile below it, or, in the root subtree, when an
// overview tile is at or below it. A tile has content in a tileset when it
// has a glb there (ManifestTile.GLBBytes), or is an overview tile and the
// tileset is the one with splats (Layout.SplatKind); the rest are available
// with no content. In a Single dataset that is every tile with anything to
// draw.
//
// For each tileset it writes a subtree for each level-8 cell with tiles,
// then the root subtree, levels 0 to 7, which marks the cells with tiles as
// child subtrees, then removes the .subtree files under the tileset's
// subtrees directory it did not write (leaving anything else there), and
// then writes its tileset.json. A Single dataset's one tileset.json is the
// dataset's. For a Split dataset those are meshes/tileset.json and
// splats/tileset.json, and it writes last the root tileset.json that names
// both. Each file goes through a temporary name and a rename, and
// directories are made as needed. The output depends only on the tiles the
// manifests and the overview list, not on their order. A manifest of
// another layout, or whose cell is not a level-8 cell or whose tiles are
// not a cell's (Manifest.check: a mesh outside levels 12 to 15, splats
// outside 8 to 14, a tile below a leaf or without its parent, and the
// like), or an overview tile outside levels 0 to 7, is an error, and
// nothing is written. Each tileset.json's asset carries meta's copyright
// and, beside it as in a glTF asset, its generator.
func WriteTileset(dir string, layout Layout, manifests []Manifest, overview []OverviewTile, meta TilesetMeta) error {
	layout = layout.orSingle()
	if layout != Single && layout != Split {
		return fmt.Errorf("worldtiles: write tileset: layout %q is not %q or %q", layout, Single, Split)
	}
	if err := checkOverview(overview); err != nil {
		return fmt.Errorf("worldtiles: write tileset: %w", err)
	}
	byCell := map[Tile][]ManifestTile{}
	for _, m := range manifests {
		if err := m.check(); err != nil {
			return fmt.Errorf("worldtiles: write tileset: %w", err)
		}
		if got := m.Layout.orSingle(); got != layout {
			return fmt.Errorf("worldtiles: write tileset: manifest for %s is of a %s dataset, not a %s one", tileName(m.Cell), got, layout)
		}
		if len(m.Tiles) > 0 {
			byCell[m.Cell] = append(byCell[m.Cell], m.Tiles...)
		}
	}
	cells := slices.SortedFunc(maps.Keys(byCell), compareTiles)

	asset := tilesetAsset{Version: "1.1", Copyright: meta.Copyright, Generator: meta.Generator}
	region := tilesetVolume{Region: [6]float64{-math.Pi, -math.Pi / 2, math.Pi, math.Pi / 2, RootMinHeight, RootMaxHeight}}
	for _, kind := range layout.Kinds() {
		written := map[string]bool{}
		writeSubtree := func(root Tile, available, content map[Tile]bool) error {
			p := SubtreePath(kind, root)
			written[p] = true
			return writeFileAtomic(filepath.Join(dir, filepath.FromSlash(p)), EncodeSubtree(root, available, content))
		}
		// Each cell's subtree is encoded from that cell's tiles alone. The
		// root subtree knows of the cells only which have tiles (and so
		// which of their ancestors are available); its own tiles are the
		// overview's, which are content in the tileset with splats alone.
		rootAvailable, rootContent := map[Tile]bool{}, map[Tile]bool{}
		for _, ot := range overview {
			rootAvailable[ot.Tile()] = true
			if kind == layout.SplatKind() {
				rootContent[ot.Tile()] = true
			}
		}
		for _, cell := range cells {
			available, content := map[Tile]bool{}, map[Tile]bool{}
			for _, mt := range byCell[cell] {
				available[mt.Tile()] = true
				if mt.GLBBytes(kind) > 0 {
					content[mt.Tile()] = true
				}
			}
			rootAvailable[cell] = true
			if err := writeSubtree(cell, available, content); err != nil {
				return fmt.Errorf("worldtiles: write tileset: %w", err)
			}
		}
		if err := writeSubtree(Tile{}, rootAvailable, rootContent); err != nil {
			return fmt.Errorf("worldtiles: write tileset: %w", err)
		}
		if err := removeStaleSubtrees(dir, kind, written); err != nil {
			return fmt.Errorf("worldtiles: write tileset: %w", err)
		}

		var ts tilesetJSON
		ts.Asset = asset
		ts.ExtensionsUsed = []string{"3DTILES_content_gltf"}
		ts.Extensions.ContentGLTF.ExtensionsUsed, ts.Extensions.ContentGLTF.ExtensionsRequired = contentExtensions(kind)
		ts.GeometricError = RootGeometricError
		ts.Root.BoundingVolume = region
		ts.Root.GeometricError = RootGeometricError
		ts.Root.Refine = "REPLACE"
		ts.Root.Content.URI = "content/{level}/{x}/{y}.glb"
		ts.Root.ImplicitTiling.SubdivisionScheme = "QUADTREE"
		ts.Root.ImplicitTiling.SubtreeLevels = SubtreeLevels
		ts.Root.ImplicitTiling.AvailableLevels = AvailableLevels
		ts.Root.ImplicitTiling.Subtrees.URI = "subtrees/{level}/{x}/{y}.subtree"
		data, err := marshalIndent(ts)
		if err == nil {
			err = writeFileAtomic(filepath.Join(dir, filepath.FromSlash(TilesetPath(kind))), data)
		}
		if err != nil {
			return fmt.Errorf("worldtiles: write tileset: %w", err)
		}
	}
	if layout != Split {
		return nil
	}

	var root rootTilesetJSON
	root.Asset = asset
	root.GeometricError = RootGeometricError
	root.Root.BoundingVolume = region
	root.Root.GeometricError = RootGeometricError
	root.Root.Refine = "ADD"
	for _, kind := range layout.Kinds() {
		root.Root.Children = append(root.Root.Children, rootTilesetChild{BoundingVolume: region, GeometricError: RootGeometricError, Content: tilesetContent{URI: TilesetPath(kind)}})
	}
	data, err := marshalIndent(root)
	if err == nil {
		err = writeFileAtomic(filepath.Join(dir, "tileset.json"), data)
	}
	if err != nil {
		return fmt.Errorf("worldtiles: write tileset: %w", err)
	}
	return nil
}

// removeStaleSubtrees deletes the .subtree files under the subtrees
// directory of tileset kind (<dir>/subtrees, or <dir>/<kind>/subtrees)
// whose slash paths relative to dir are not in keep.
func removeStaleSubtrees(dir string, kind Kind, keep map[string]bool) error {
	return filepath.WalkDir(filepath.Join(dir, string(kind), "subtrees"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".subtree") {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || keep[filepath.ToSlash(rel)] {
			return err
		}
		return os.Remove(path)
	})
}

// marshalIndent is v as JSON indented two spaces, with a trailing newline.
func marshalIndent(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	return b.Bytes(), err
}

// writeFileAtomic writes data to path through a temporary file in the same
// directory and a rename, making the directory as needed, so a reader sees
// the old file or the new one and never part of one. The temporary name is
// "." + the file's name + "-" + digits, so it never ends in the file's
// extension.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // fails harmlessly once renamed
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0o644)
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	return err
}
