package worldtiles

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	testTileBits  = 21845 // (4^8 − 1) / 3 tiles in a subtree
	testChildBits = 65536 // 4^8 child subtrees
)

// subtreeFile is a binary subtree read back by readSubtree.
type subtreeFile struct {
	Buffers []struct {
		URI        *string `json:"uri"`
		ByteLength int     `json:"byteLength"`
	} `json:"buffers"`
	BufferViews []struct {
		Buffer     int `json:"buffer"`
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
	} `json:"bufferViews"`
	TileAvailability         json.RawMessage `json:"tileAvailability"`
	ContentAvailability      json.RawMessage `json:"contentAvailability"`
	ChildSubtreeAvailability json.RawMessage `json:"childSubtreeAvailability"`

	bin []byte
}

// readSubtree checks the binary layout of a subtree file (header, padding,
// one internal buffer, aligned buffer views) and decodes its JSON.
func readSubtree(t *testing.T, b []byte) subtreeFile {
	t.Helper()
	if len(b) < 24 || string(b[:4]) != "subt" {
		t.Fatalf("not a subtree: %q", b[:min(len(b), 8)])
	}
	if v := binary.LittleEndian.Uint32(b[4:]); v != 1 {
		t.Fatalf("version %d, want 1", v)
	}
	jsonLen, binLen := binary.LittleEndian.Uint64(b[8:]), binary.LittleEndian.Uint64(b[16:])
	if 24+jsonLen+binLen != uint64(len(b)) {
		t.Fatalf("header says %d + %d bytes after it, file has %d", jsonLen, binLen, len(b)-24)
	}
	if len(b)%8 != 0 || jsonLen%8 != 0 || binLen%8 != 0 {
		t.Fatalf("lengths not 8-byte aligned: file %d, json %d, binary %d", len(b), jsonLen, binLen)
	}
	doc := b[24 : 24+jsonLen]
	trimmed := bytes.TrimRight(doc, " ")
	if len(trimmed) == 0 || trimmed[len(trimmed)-1] != '}' || len(doc)-len(trimmed) > 7 {
		t.Fatalf("json chunk not padded with fewer than 8 spaces: %q", doc)
	}
	var s subtreeFile
	if err := json.Unmarshal(doc, &s); err != nil {
		t.Fatal(err)
	}
	s.bin = b[24+jsonLen:]
	if binLen == 0 {
		if len(s.Buffers) != 0 || len(s.BufferViews) != 0 {
			t.Fatalf("no binary chunk but %d buffers and %d buffer views", len(s.Buffers), len(s.BufferViews))
		}
		return s
	}
	if len(s.Buffers) != 1 || s.Buffers[0].URI != nil || s.Buffers[0].ByteLength != int(binLen) {
		t.Fatalf("buffers %s, want one internal buffer of %d bytes", doc, binLen)
	}
	for i, v := range s.BufferViews {
		if v.Buffer != 0 || v.ByteOffset%8 != 0 || v.ByteOffset+v.ByteLength > int(binLen) {
			t.Fatalf("buffer view %d: %+v in a %d byte buffer", i, v, binLen)
		}
	}
	return s
}

// bits returns the n-bit bitstream of one availability object, or nil for
// {"constant": 0}. A bitstream must carry availableCount and have a bit set.
func (s subtreeFile) bits(t *testing.T, raw json.RawMessage, n int) []byte {
	t.Helper()
	var a struct {
		Bitstream      *int `json:"bitstream"`
		AvailableCount *int `json:"availableCount"`
		Constant       *int `json:"constant"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatalf("availability %s: %v", raw, err)
	}
	switch {
	case a.Constant != nil && a.Bitstream == nil:
		if *a.Constant != 0 {
			t.Fatalf("availability %s, want constant 0", raw)
		}
		return nil
	case a.Bitstream != nil && a.Constant == nil:
		if *a.Bitstream < 0 || *a.Bitstream >= len(s.BufferViews) {
			t.Fatalf("availability %s names one of %d buffer views", raw, len(s.BufferViews))
		}
		v := s.BufferViews[*a.Bitstream]
		if v.ByteLength != (n+7)/8 {
			t.Fatalf("bitstream of %d bits has %d bytes", n, v.ByteLength)
		}
		b := s.bin[v.ByteOffset : v.ByteOffset+v.ByteLength]
		count := len(setBits(b))
		if count == 0 {
			t.Fatalf("availability %s is a bitstream with nothing set", raw)
		}
		if a.AvailableCount == nil || *a.AvailableCount != count {
			t.Fatalf("availability %s, popcount %d", raw, count)
		}
		if last := setBits(b)[count-1]; last >= n {
			t.Fatalf("bit %d set past the %d bits", last, n)
		}
		return b
	}
	t.Fatalf("availability %s is neither a bitstream nor a constant", raw)
	return nil
}

// contentBits returns the bitstream of the one content's availability.
func (s subtreeFile) contentBits(t *testing.T) []byte {
	t.Helper()
	var list []json.RawMessage
	if err := json.Unmarshal(s.ContentAvailability, &list); err != nil || len(list) != 1 {
		t.Fatalf("contentAvailability %s, want an array of one", s.ContentAvailability)
	}
	return s.bits(t, list[0], testTileBits)
}

// setBits lists the indices of the set bits, least significant bit of each
// byte first.
func setBits(b []byte) []int {
	var out []int
	for i := range len(b) * 8 {
		if b[i>>3]>>(i&7)&1 == 1 {
			out = append(out, i)
		}
	}
	return out
}

// morton is t's Morton index among the tiles at its level below root: the
// bits of the local x in even positions and of the local y in odd ones.
func morton(root, t Tile) int {
	l := t.Level - root.Level
	x, y := t.X-root.X<<l, t.Y-root.Y<<l
	m := 0
	for b := range l {
		m |= (x>>b&1)<<(2*b) | (y>>b&1)<<(2*b+1)
	}
	return m
}

// subtreeBit is t's bit in a subtree rooted at root.
func subtreeBit(root, t Tile) int {
	l := t.Level - root.Level
	return (1<<(2*l)-1)/3 + morton(root, t)
}

func sortedInts(v ...int) []int {
	slices.Sort(v)
	return v
}

// decodeSubtree reads a subtree file back into the tiles it marks
// available, those it marks as having content, and the child subtrees it
// marks, undoing the level offset and the Morton order bit by bit.
func decodeSubtree(t *testing.T, root Tile, b []byte) (tiles, content, children map[Tile]bool) {
	t.Helper()
	s := readSubtree(t, b)
	at := func(level, index int) Tile {
		tile := Tile{Level: root.Level + level, X: root.X << level, Y: root.Y << level}
		for bit := range level {
			tile.X |= index >> (2 * bit) & 1 << bit
			tile.Y |= index >> (2*bit + 1) & 1 << bit
		}
		return tile
	}
	inSubtree := func(bits []byte) map[Tile]bool {
		out := map[Tile]bool{}
		for _, i := range setBits(bits) {
			level := 0
			for (1<<(2*(level+1))-1)/3 <= i {
				level++
			}
			out[at(level, i-(1<<(2*level)-1)/3)] = true
		}
		return out
	}
	tiles = inSubtree(s.bits(t, s.TileAvailability, testTileBits))
	content = inSubtree(s.contentBits(t))
	children = map[Tile]bool{}
	for _, i := range setBits(s.bits(t, s.ChildSubtreeAvailability, testChildBits)) {
		children[at(SubtreeLevels, i)] = true
	}
	return tiles, content, children
}

// readTree reads tileset kind of the dataset in dir as a client does, from
// its root subtree down through the child subtrees it names, and returns
// every tile it marks available and every tile it marks as having content.
// It fails on a content tile that is not available, an available tile whose
// parent is not, and a subtree file no subtree names.
func readTree(t *testing.T, dir string, kind Kind) (tiles, content map[Tile]bool) {
	t.Helper()
	tiles, content = map[Tile]bool{}, map[Tile]bool{}
	read := []string{}
	var walk func(root Tile)
	walk = func(root Tile) {
		p := SubtreePath(kind, root)
		read = append(read, p)
		ts, cs, children := decodeSubtree(t, root, readFile(t, filepath.Join(dir, filepath.FromSlash(p))))
		maps.Copy(tiles, ts)
		maps.Copy(content, cs)
		if root.Level > 0 && !ts[root] {
			t.Errorf("%s: child subtree %s is named and its root tile is not available", kind, tileName(root))
		}
		for child := range children {
			if !ts[child.Ancestor(child.Level-1)] {
				t.Errorf("%s: child subtree %s is under a tile that is not available", kind, tileName(child))
			}
			walk(child)
		}
	}
	walk(Tile{})
	for tile := range content {
		if !tiles[tile] {
			t.Errorf("%s: tile %s has content and is not available", kind, tileName(tile))
		}
	}
	for tile := range tiles {
		if tile.Level > 0 && !tiles[tile.Ancestor(tile.Level-1)] {
			t.Errorf("%s: tile %s is available and its parent is not", kind, tileName(tile))
		}
	}
	slices.Sort(read)
	var files []string
	for _, name := range listSubtrees(t, dir) {
		if strings.HasPrefix(name, kind.dir()+"subtrees/") {
			files = append(files, name)
		}
	}
	if !slices.Equal(read, files) {
		t.Errorf("%s: subtree files %v, the subtrees name %v", kind, files, read)
	}
	return tiles, content
}

// names lists a set's tiles as "<level>/<x>/<y>", in level, x, y order.
func names(set map[Tile]bool) []string {
	var out []string
	for _, tile := range slices.SortedFunc(maps.Keys(set), compareTiles) {
		if set[tile] {
			out = append(out, tileName(tile))
		}
	}
	return out
}

func TestSubtreeBits(t *testing.T) {
	c := TileAt(15, 41.0534, -73.5387)
	big := TileAt(13, 41.0534, -73.5387)
	content := map[Tile]bool{c: true, big: true}
	root8 := c.Ancestor(8)

	s := readSubtree(t, EncodeSubtree(root8, nil, content))
	tiles := s.bits(t, s.TileAvailability, testTileBits)
	if len(tiles) != 2731 {
		t.Fatalf("tile availability %d bytes, want 2731", len(tiles))
	}
	if subtreeBit(root8, root8) != 0 {
		t.Fatal("subtree root is not bit 0")
	}
	for _, want := range []Tile{root8, c.Ancestor(12), big, c} {
		if i := subtreeBit(root8, want); tiles[i>>3]>>(i&7)&1 != 1 {
			t.Errorf("tile %v (bit %d) not available", want, i)
		}
	}
	// big is c's level-13 ancestor, so the available tiles are c and its
	// ancestors down from the subtree root.
	var wantTiles []int
	for l := 8; l <= 15; l++ {
		wantTiles = append(wantTiles, subtreeBit(root8, c.Ancestor(l)))
	}
	if got := setBits(tiles); !slices.Equal(got, sortedInts(wantTiles...)) {
		t.Errorf("available tiles %v, want %v", got, sortedInts(wantTiles...))
	}
	if got, want := setBits(s.contentBits(t)), sortedInts(subtreeBit(root8, big), subtreeBit(root8, c)); !slices.Equal(got, want) {
		t.Errorf("content bits %v, want %v", got, want)
	}
	if got := string(s.ChildSubtreeAvailability); got != `{"constant":0}` {
		t.Errorf("level-8 childSubtreeAvailability %s", got)
	}

	r := readSubtree(t, EncodeSubtree(Tile{}, nil, content))
	wantTiles = wantTiles[:0]
	for l := 0; l <= 7; l++ {
		wantTiles = append(wantTiles, subtreeBit(Tile{}, c.Ancestor(l)))
	}
	if got := setBits(r.bits(t, r.TileAvailability, testTileBits)); !slices.Equal(got, sortedInts(wantTiles...)) {
		t.Errorf("root subtree available tiles %v, want %v", got, sortedInts(wantTiles...))
	}
	if got := string(r.ContentAvailability); got != `[{"constant":0}]` {
		t.Errorf("root subtree contentAvailability %s", got)
	}
	children := r.bits(t, r.ChildSubtreeAvailability, testChildBits)
	if len(children) != 8192 {
		t.Fatalf("child subtree availability %d bytes, want 8192", len(children))
	}
	if got := setBits(children); !slices.Equal(got, []int{morton(Tile{}, root8)}) {
		t.Errorf("child subtrees %v, want [%d]", got, morton(Tile{}, root8))
	}
}

// A tile can be available and have no content, which is how a tile of the
// splat tileset in which every building is a mesh replaces its parent's
// splats with nothing: at the last level of a subtree and of the tree, in
// the middle of one, and across a child subtree, where the tile below the
// root subtree has no content anywhere under it.
func TestSubtreeAvailableWithoutContent(t *testing.T) {
	leaf := TileAt(15, 41.0534, -73.5387)
	cell := leaf.Ancestor(8)
	mid := leaf.Ancestor(12)
	// A second branch that ends at level 13, with no content at its end.
	short := Tile{Level: 13, X: mid.X<<1 | 1, Y: mid.Y << 1}
	if short == leaf.Ancestor(13) {
		short.X ^= 1
	}
	available := map[Tile]bool{leaf: true, short: true}
	content := map[Tile]bool{mid: true, leaf.Ancestor(14): true}

	tiles, has, children := decodeSubtree(t, cell, EncodeSubtree(cell, available, content))
	var want []string
	for l := 8; l <= 15; l++ {
		want = append(want, tileName(leaf.Ancestor(l)))
	}
	want = append(want, tileName(short))
	slices.Sort(want)
	got := names(tiles)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("available tiles %v, want %v", got, want)
	}
	if got, want := names(has), []string{tileName(mid), tileName(leaf.Ancestor(14))}; !slices.Equal(got, want) {
		t.Errorf("content tiles %v, want %v", got, want)
	}
	if tiles[leaf] != true || has[leaf] || has[short] || len(children) != 0 {
		t.Errorf("the leaves: level 15 available %v with content %v, level 13 with content %v; child subtrees %v", tiles[leaf], has[leaf], has[short], names(children))
	}

	// The root subtree: the cell is a child subtree, and every tile above it
	// is available, though nothing in the root subtree has content.
	tiles, has, children = decodeSubtree(t, Tile{}, EncodeSubtree(Tile{}, map[Tile]bool{cell: true}, nil))
	if len(tiles) != 8 || len(has) != 0 || !slices.Equal(names(children), []string{tileName(cell)}) {
		t.Errorf("root subtree: %d available tiles, content %v, child subtrees %v; want the cell's 8 ancestors, none and the cell", len(tiles), names(has), names(children))
	}
	for l := range 8 {
		if !tiles[cell.Ancestor(l)] {
			t.Errorf("root subtree: the cell's ancestor at level %d is not available", l)
		}
	}
	// A tile at the last level of the root subtree, available on its own.
	l7 := cell.Ancestor(7)
	tiles, has, children = decodeSubtree(t, Tile{}, EncodeSubtree(Tile{}, map[Tile]bool{l7: true}, map[Tile]bool{l7.Ancestor(5): true}))
	if !tiles[l7] || len(tiles) != 8 || !slices.Equal(names(has), []string{tileName(l7.Ancestor(5))}) || len(children) != 0 {
		t.Errorf("root subtree: tiles %v, content %v, child subtrees %v", names(tiles), names(has), names(children))
	}
	// Tiles that map to false, or lie outside the subtree, change nothing.
	if got, want := EncodeSubtree(cell, map[Tile]bool{leaf: true, short: false, {Level: 7, X: 1, Y: 1}: true}, nil), EncodeSubtree(cell, map[Tile]bool{leaf: true}, nil); !bytes.Equal(got, want) {
		t.Error("a tile mapped to false, or outside the subtree, changed it")
	}
}

// TestSubtreeMortonOrder checks bit positions worked out by hand from the
// 3D Tiles 1.1 implicit tiling rules: level offset (4^l − 1)/3 plus the
// Morton index, x in the even bits and y in the odd bits.
func TestSubtreeMortonOrder(t *testing.T) {
	// (2, 1, 2): its level-1 ancestor (1, 0, 1) has Morton 0b10, bit 1+2;
	// it has x 0b01 and y 0b10, Morton 0b1001, bit 5+9.
	s := readSubtree(t, EncodeSubtree(Tile{}, nil, map[Tile]bool{{Level: 2, X: 1, Y: 2}: true}))
	if got := setBits(s.bits(t, s.TileAvailability, testTileBits)); !slices.Equal(got, []int{0, 3, 14}) {
		t.Errorf("tiles %v, want [0 3 14]", got)
	}
	if got := setBits(s.contentBits(t)); !slices.Equal(got, []int{14}) {
		t.Errorf("content %v, want [14]", got)
	}

	// Level-8 tiles (8, 1, 0), (8, 0, 1) and (8, 255, 255) are child
	// subtrees 1, 2 and 65535. Their ancestors are (l, 0, 0), the first bit
	// of each level, and (l, 2^l−1, 2^l−1), the last.
	s = readSubtree(t, EncodeSubtree(Tile{}, map[Tile]bool{{Level: 12, X: 0, Y: 16}: true}, map[Tile]bool{
		{Level: 12, X: 16, Y: 0}:        true,
		{Level: 15, X: 32767, Y: 32767}: true,
		{Level: 13, X: 5, Y: 5}:         false, // not content
	}))
	want := []int{0, 1, 4, 5, 20, 21, 84, 85, 340, 341, 1364, 1365, 5460, 5461, 21844}
	if got := setBits(s.bits(t, s.TileAvailability, testTileBits)); !slices.Equal(got, want) {
		t.Errorf("tiles %v, want %v", got, want)
	}
	if got := string(s.ContentAvailability); got != `[{"constant":0}]` {
		t.Errorf("contentAvailability %s", got)
	}
	if got := setBits(s.bits(t, s.ChildSubtreeAvailability, testChildBits)); !slices.Equal(got, []int{1, 2, 65535}) {
		t.Errorf("child subtrees %v, want [1 2 65535]", got)
	}

	// Relative to a level-8 root (8, 10, 20): (9, 21, 40) is local x 1,
	// y 0, bit 1+1; (9, 20, 41) is local y 1, bit 1+2. A tile outside the
	// subtree changes nothing.
	root := Tile{Level: 8, X: 10, Y: 20}
	s = readSubtree(t, EncodeSubtree(root, nil, map[Tile]bool{
		{Level: 9, X: 21, Y: 40}:  true,
		{Level: 9, X: 20, Y: 41}:  true,
		{Level: 12, X: 0, Y: 0}:   true,
		{Level: 7, X: 5, Y: 10}:   true, // root's parent
		{Level: 15, X: 1, Y: 128}: true,
	}))
	if got := setBits(s.bits(t, s.TileAvailability, testTileBits)); !slices.Equal(got, []int{0, 2, 3}) {
		t.Errorf("level-8 tiles %v, want [0 2 3]", got)
	}
	if got := setBits(s.contentBits(t)); !slices.Equal(got, []int{2, 3}) {
		t.Errorf("level-8 content %v, want [2 3]", got)
	}
}

// listSubtrees returns the .subtree files under dir, relative to dir with
// forward slashes, sorted.
func listSubtrees(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for name := range snapshot(t, dir) {
		if strings.HasSuffix(name, ".subtree") {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// snapshot reads every file under dir, keyed by its slash path relative to
// dir.
func snapshot(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// expandTemplate fills a 3D Tiles implicit URI template.
func expandTemplate(template string, tile Tile) string {
	return strings.NewReplacer("{level}", strconv.Itoa(tile.Level), "{x}", strconv.Itoa(tile.X), "{y}", strconv.Itoa(tile.Y)).Replace(template)
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The three tileset.json files, whole, as WriteTileset writes them for the
// meta of TestWriteTilesetFiles. The two tilesets differ in the glTF
// extensions they declare and in nothing else.
const (
	wantRootTileset = `{
  "asset": {
    "version": "1.1",
    "copyright": "© test contributors",
    "generator": "worldtiles test"
  },
  "geometricError": 409600,
  "root": {
    "boundingVolume": {
      "region": [
        -3.141592653589793,
        -1.5707963267948966,
        3.141592653589793,
        1.5707963267948966,
        -500,
        9000
      ]
    },
    "geometricError": 409600,
    "refine": "ADD",
    "children": [
      {
        "boundingVolume": {
          "region": [
            -3.141592653589793,
            -1.5707963267948966,
            3.141592653589793,
            1.5707963267948966,
            -500,
            9000
          ]
        },
        "geometricError": 409600,
        "content": {
          "uri": "meshes/tileset.json"
        }
      },
      {
        "boundingVolume": {
          "region": [
            -3.141592653589793,
            -1.5707963267948966,
            3.141592653589793,
            1.5707963267948966,
            -500,
            9000
          ]
        },
        "geometricError": 409600,
        "content": {
          "uri": "splats/tileset.json"
        }
      }
    ]
  }
}
`
	wantKindTileset = `{
  "asset": {
    "version": "1.1",
    "copyright": "© test contributors",
    "generator": "worldtiles test"
  },
  "extensionsUsed": [
    "3DTILES_content_gltf"
  ],
  "extensions": {
    "3DTILES_content_gltf": {
      "extensionsUsed": [
        EXTENSIONS
      ],
      "extensionsRequired": [
        EXTENSIONS
      ]
    }
  },
  "geometricError": 409600,
  "root": {
    "boundingVolume": {
      "region": [
        -3.141592653589793,
        -1.5707963267948966,
        3.141592653589793,
        1.5707963267948966,
        -500,
        9000
      ]
    },
    "geometricError": 409600,
    "refine": "REPLACE",
    "content": {
      "uri": "content/{level}/{x}/{y}.glb"
    },
    "implicitTiling": {
      "subdivisionScheme": "QUADTREE",
      "subtreeLevels": 8,
      "availableLevels": 16,
      "subtrees": {
        "uri": "subtrees/{level}/{x}/{y}.subtree"
      }
    }
  }
}
`
)

// wantTileset is the tileset.json of tileset kind.
func wantTileset(kind Kind) string {
	extensions := `"KHR_mesh_quantization"`
	used := extensions + ",\n        \"EXT_mesh_features\",\n        \"EXT_structural_metadata\""
	if kind == Splats {
		extensions = "\"KHR_gaussian_splatting\",\n        \"KHR_gaussian_splatting_compression_spz_2\""
		used = extensions
	}
	return strings.Replace(strings.Replace(wantKindTileset, "EXTENSIONS", used, 1), "EXTENSIONS", extensions, 1)
}

// A dataset is three tileset.json files: one for each tileset, which
// declares the glTF extensions its glbs require through
// 3DTILES_content_gltf (listed as used and, this being 3D Tiles 1.1, not as
// required), and the root, which names the two as external tilesets under
// a tile with no content and refines by addition. With nothing baked, each
// tileset has a root subtree that marks nothing.
func TestWriteTilesetFiles(t *testing.T) {
	dir := t.TempDir()
	meta := TilesetMeta{Copyright: "© test contributors", Generator: "worldtiles test"}
	if err := WriteTileset(dir, Split, nil, nil, meta); err != nil {
		t.Fatal(err)
	}
	if got := string(readFile(t, filepath.Join(dir, "tileset.json"))); got != wantRootTileset {
		t.Errorf("tileset.json:\n%s\nwant:\n%s", got, wantRootTileset)
	}
	for _, kind := range []Kind{Meshes, Splats} {
		if got, want := string(readFile(t, filepath.Join(dir, filepath.FromSlash(TilesetPath(kind))))), wantTileset(kind); got != want {
			t.Errorf("%s:\n%s\nwant:\n%s", TilesetPath(kind), got, want)
		}
		if strings.Contains(wantTileset(kind), "extensionsRequired\": [\n    \"3DTILES") {
			t.Fatal("the expectation lists 3DTILES_content_gltf as required")
		}
		b := readFile(t, filepath.Join(dir, filepath.FromSlash(SubtreePath(kind, Tile{}))))
		s := readSubtree(t, b)
		if len(s.bin) != 0 || string(s.TileAvailability) != `{"constant":0}` || string(s.ContentAvailability) != `[{"constant":0}]` || string(s.ChildSubtreeAvailability) != `{"constant":0}` {
			t.Errorf("%s: empty root subtree %s", kind, b[24:])
		}
		if !bytes.Equal(b, EncodeSubtree(Tile{}, nil, nil)) {
			t.Errorf("%s: root subtree file differs from EncodeSubtree(Tile{}, nil, nil)", kind)
		}
	}
	if got, want := slices.Sorted(maps.Keys(snapshot(t, dir))), []string{"meshes/subtrees/0/0/0.subtree", "meshes/tileset.json", "splats/subtrees/0/0/0.subtree", "splats/tileset.json", "tileset.json"}; !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}

	// The templates of a tileset resolve, from its own directory, to the
	// paths the package writes.
	tile := Tile{Level: 13, X: 2421, Y: 5879}
	if got, want := "meshes/"+expandTemplate("content/{level}/{x}/{y}.glb", tile), ContentPath(Meshes, tile); got != want || want != "meshes/content/13/2421/5879.glb" {
		t.Errorf("content template gives %q, ContentPath %q", got, want)
	}
	if got, want := "splats/"+expandTemplate("subtrees/{level}/{x}/{y}.subtree", tile), SubtreePath(Splats, tile); got != want || want != "splats/subtrees/13/2421/5879.subtree" {
		t.Errorf("subtree template gives %q, SubtreePath %q", got, want)
	}
	if TilesetPath(Meshes) != "meshes/tileset.json" || TilesetPath(Splats) != "splats/tileset.json" {
		t.Errorf("TilesetPath %q, %q", TilesetPath(Meshes), TilesetPath(Splats))
	}
	if FormatVersion != 6 {
		t.Errorf("FormatVersion = %d, want 6: a tile credits the sources of its buildings", FormatVersion)
	}
}

// testManifest is a manifest for the cell holding the leaves, which must
// share a level-8 ancestor: each leaf, at levels 12 to 15, with the tiles
// above it down from the cell. A tile above a leaf has splats, and from
// level 13 a mesh too, as a tile with a big building among small ones has;
// a leaf has a mesh alone.
func testManifest(leaves ...Tile) Manifest {
	m := Manifest{Release: "2026-11-18.0", BakeVersion: FormatVersion, Layout: Split, Attribution: "© test contributors", Cell: leaves[0].Ancestor(BakeLevel)}
	seen := map[Tile]bool{}
	for _, leaf := range leaves {
		for level := BakeLevel; level <= leaf.Level; level++ {
			t := leaf.Ancestor(level)
			if seen[t] {
				continue
			}
			seen[t] = true
			mt := ManifestTile{Level: t.Level, X: t.X, Y: t.Y, Buildings: 1 + len(m.Tiles)}
			switch {
			case t == leaf:
				mt.Leaf, mt.MeshBytes = true, 2000+level
			case level > MinMeshLevel:
				mt.MeshBytes, mt.SplatBytes, mt.Splats = 2000+level, 1000+level, 5
			default:
				mt.SplatBytes, mt.Splats = 1000+level, 5
			}
			m.Tiles = append(m.Tiles, mt)
		}
	}
	slices.SortFunc(m.Tiles, func(a, b ManifestTile) int { return compareTiles(a.Tile(), b.Tile()) })
	return m
}

// wantTrees are the tiles a dataset of the manifests and the overview has:
// the available ones, the same in both tilesets, and each tileset's
// content tiles.
func wantTrees(manifests []Manifest, overview []OverviewTile) (tiles, meshes, splats map[Tile]bool) {
	tiles, meshes, splats = map[Tile]bool{}, map[Tile]bool{}, map[Tile]bool{}
	above := func(t Tile) {
		for level := range t.Level + 1 {
			tiles[t.Ancestor(level)] = true
		}
	}
	for _, m := range manifests {
		for _, mt := range m.Tiles {
			above(mt.Tile())
			if mt.MeshBytes > 0 {
				meshes[mt.Tile()] = true
			}
			if mt.SplatBytes > 0 {
				splats[mt.Tile()] = true
			}
		}
	}
	for _, ot := range overview {
		above(ot.Tile())
		splats[ot.Tile()] = true
	}
	return tiles, meshes, splats
}

// checkTrees reads both tilesets of the dataset in dir back through their
// subtrees and checks them against the manifests and the overview: the
// same available tiles in both, mesh content where a manifest has mesh
// bytes and nowhere else, splat content where it has splat bytes or the
// overview has a tile and nowhere else.
func checkTrees(t *testing.T, dir string, manifests []Manifest, overview []OverviewTile) {
	t.Helper()
	tiles, meshes, splats := wantTrees(manifests, overview)
	for kind, want := range map[Kind]map[Tile]bool{Meshes: meshes, Splats: splats} {
		gotTiles, gotContent := readTree(t, dir, kind)
		if !slices.Equal(names(gotTiles), names(tiles)) {
			t.Errorf("%s: available tiles %v, want %v", kind, names(gotTiles), names(tiles))
		}
		if !slices.Equal(names(gotContent), names(want)) {
			t.Errorf("%s: content tiles %v, want %v", kind, names(gotContent), names(want))
		}
		for tile := range gotContent {
			lo, hi := MinMeshLevel, LeafLevel
			if kind == Splats {
				lo, hi = MinOverviewLevel, MaxSplatLevel
			}
			if tile.Level < lo || tile.Level > hi {
				t.Errorf("%s: content tile %s is outside levels %d to %d", kind, tileName(tile), lo, hi)
			}
		}
	}
}

// A cell's tiles are in both tilesets, read back through the subtrees of
// each: the same tiles available in both, down to the leaves and no
// further; mesh content at levels 12 to 15 and splat content at 8 to 14; a
// leaf, and any tile whose buildings are all meshes, available in the splat
// tileset with no content; and every content tile's ancestors available.
func TestWriteTilesetTrees(t *testing.T) {
	deep := TileAt(15, 41.0534, -73.5387)
	// A leaf at level 13, in the same level-12 tile as deep.
	early := deep.Ancestor(13)
	early.X ^= 1
	// A tile at level 12 with a mesh and no splats, over a level-13 leaf:
	// every building in it is a mesh, and it is not a leaf.
	solid := deep.Ancestor(11)
	solid = Tile{Level: 12, X: solid.X<<1 | 1 ^ deep.Ancestor(12).X&1, Y: solid.Y << 1}
	if solid == deep.Ancestor(12) {
		t.Fatal("the test's tiles coincide")
	}
	m := testManifest(deep, early, Tile{Level: 13, X: solid.X << 1, Y: solid.Y << 1})
	for i, mt := range m.Tiles {
		if mt.Tile() == solid {
			m.Tiles[i].MeshBytes, m.Tiles[i].SplatBytes, m.Tiles[i].Splats = 4000, 0, 0
		}
	}
	cell := m.Cell
	dir := t.TempDir()
	if err := WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	ms, err := ReadManifests(dir)
	if err != nil || len(ms) != 1 || !reflect.DeepEqual(ms[0], m) {
		t.Fatalf("manifests %+v, err %v; want the one written", ms, err)
	}
	if err := WriteTileset(dir, Split, ms, overviewOf(cell), TilesetMeta{}); err != nil {
		t.Fatal(err)
	}
	checkTrees(t, dir, ms, overviewOf(cell))

	tiles, splats := readTree(t, dir, Splats)
	_, meshes := readTree(t, dir, Meshes)
	for _, c := range []struct {
		name          string
		tile          Tile
		mesh, splatsC bool
	}{
		{"the cell's own tile", cell, false, true},
		{"a level-12 tile with small buildings", deep.Ancestor(12), false, true},
		{"a level-14 tile with a big building", deep.Ancestor(14), true, true},
		{"the level-15 leaf", deep, true, false},
		{"the level-13 leaf", early, true, false},
		{"a level-12 tile of meshes alone", solid, true, false},
		{"an overview tile", cell.Ancestor(5), false, true},
	} {
		if !tiles[c.tile] || meshes[c.tile] != c.mesh || splats[c.tile] != c.splatsC {
			t.Errorf("%s, %s: available %v, mesh content %v, splat content %v; want available, %v and %v",
				c.name, tileName(c.tile), tiles[c.tile], meshes[c.tile], splats[c.tile], c.mesh, c.splatsC)
		}
	}
	// Nothing is below a leaf.
	for tile := range tiles {
		if tile.Level > early.Level && tile.Ancestor(early.Level) == early {
			t.Errorf("tile %s is below the leaf %s", tileName(tile), tileName(early))
		}
	}
	if got, want := listSubtrees(t, dir), []string{SubtreePath(Meshes, Tile{}), SubtreePath(Meshes, cell), SubtreePath(Splats, Tile{}), SubtreePath(Splats, cell)}; !slices.Equal(got, want) {
		t.Errorf("subtree files %v, want %v", got, want)
	}
}

func TestWriteTilesetMerges(t *testing.T) {
	stamford := []Tile{TileAt(13, 41.0534, -73.5387), TileAt(15, 41.06, -73.6)}
	london := []Tile{TileAt(14, 51.5074, -0.1278)}
	a, b := testManifest(stamford...), testManifest(london...)
	if a.Cell == b.Cell {
		t.Fatal("test cells coincide")
	}
	meta := TilesetMeta{Copyright: "c", Generator: "g"}

	dir := t.TempDir()
	for _, m := range []Manifest{b, a} {
		if err := WriteManifest(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	manifests, err := ReadManifests(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteTileset(dir, Split, manifests, nil, meta); err != nil {
		t.Fatal(err)
	}
	subtreesOf := func(cells ...Tile) []string {
		var out []string
		for _, kind := range []Kind{Meshes, Splats} {
			out = append(out, SubtreePath(kind, Tile{}))
			for _, cell := range cells {
				out = append(out, SubtreePath(kind, cell))
			}
		}
		slices.Sort(out)
		return out
	}
	if got, want := listSubtrees(t, dir), subtreesOf(a.Cell, b.Cell); !slices.Equal(got, want) {
		t.Fatalf("subtree files %v, want %v", got, want)
	}
	checkTrees(t, dir, manifests, nil)

	// The output does not depend on the order of the manifests.
	first := snapshot(t, dir)
	if err := WriteTileset(dir, Split, []Manifest{b, a}, nil, meta); err != nil {
		t.Fatal(err)
	}
	if second := snapshot(t, dir); !reflect.DeepEqual(first, second) {
		t.Errorf("output changed with manifest order: %v then %v", slices.Sorted(maps.Keys(first)), slices.Sorted(maps.Keys(second)))
	}

	// Dropping a cell removes its subtree file from both tilesets, and
	// nothing that is not a subtree file.
	var others []string
	for _, kind := range []Kind{Meshes, Splats} {
		other := filepath.Join(dir, string(kind), "subtrees", "8", "README.txt")
		if err := os.WriteFile(other, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		others = append(others, other)
	}
	if err := WriteTileset(dir, Split, []Manifest{a}, nil, meta); err != nil {
		t.Fatal(err)
	}
	if got, want := listSubtrees(t, dir), subtreesOf(a.Cell); !slices.Equal(got, want) {
		t.Errorf("after dropping a cell, subtree files %v, want %v", got, want)
	}
	for _, other := range others {
		if _, err := os.Stat(other); err != nil {
			t.Errorf("non-subtree file removed: %v", err)
		}
		os.Remove(other)
	}
	checkTrees(t, dir, []Manifest{a}, nil)

	// A cell baked with no tiles gets no subtree.
	empty := Manifest{Release: a.Release, BakeVersion: FormatVersion, Layout: Split, Cell: Tile{Level: 8, X: 3, Y: 3}}
	if err := WriteTileset(dir, Split, []Manifest{a, empty}, nil, meta); err != nil {
		t.Fatal(err)
	}
	if got, want := listSubtrees(t, dir), subtreesOf(a.Cell); !slices.Equal(got, want) {
		t.Errorf("with an empty cell, subtree files %v, want %v", got, want)
	}
}

func TestWriteTilesetRejectsBadManifests(t *testing.T) {
	c := TileAt(15, 41.0534, -73.5387)
	cell := c.Ancestor(BakeLevel)
	// change returns the test manifest for c with f applied to its tiles.
	change := func(f func(tiles []ManifestTile) []ManifestTile) Manifest {
		m := testManifest(c)
		m.Tiles = f(m.Tiles)
		return m
	}
	// at changes the tile at a level.
	at := func(level int, f func(mt *ManifestTile)) Manifest {
		return change(func(tiles []ManifestTile) []ManifestTile {
			f(&tiles[level-BakeLevel])
			return tiles
		})
	}
	for _, tc := range []struct {
		name string
		m    Manifest
	}{
		{"tile outside its cell", Manifest{Cell: cell, Tiles: []ManifestTile{{Level: 14, X: 0, Y: 0}}}},
		{"level 7", Manifest{Cell: cell, Tiles: []ManifestTile{{Level: 7, X: c.X >> 8, Y: c.Y >> 8}}}},
		{"level 16", Manifest{Cell: cell, Tiles: []ManifestTile{{Level: 16, X: 2 * c.X, Y: 2 * c.Y}}}},
		{"cell not level 8", Manifest{Cell: c.Ancestor(7), Tiles: []ManifestTile{{Level: 15, X: c.X, Y: c.Y}}}},
		{"cell off the grid", Manifest{Cell: Tile{Level: 8, X: 256, Y: 0}}},
		{"a tile listed twice", change(func(tiles []ManifestTile) []ManifestTile { return append(tiles, tiles[2]) })},
		{"a mesh at level 11", at(11, func(mt *ManifestTile) { mt.MeshBytes = 10 })},
		{"splats at level 15", at(15, func(mt *ManifestTile) { mt.SplatBytes, mt.Splats = 10, 1 })},
		{"a leaf with splats", at(14, func(mt *ManifestTile) { mt.Leaf = true })},
		{"a leaf at level 11", at(11, func(mt *ManifestTile) { mt.Leaf, mt.SplatBytes, mt.Splats = true, 0, 0 })},
		{"a level-15 tile that is not a leaf", at(15, func(mt *ManifestTile) { mt.Leaf = false })},
		{"splats in no glb", at(9, func(mt *ManifestTile) { mt.SplatBytes = 0 })},
		{"a splat glb of no splats", at(9, func(mt *ManifestTile) { mt.Splats = 0 })},
		{"a negative size", at(13, func(mt *ManifestTile) { mt.MeshBytes = -1 })},
		{"a tile whose parent is not listed", change(func(tiles []ManifestTile) []ManifestTile { return slices.Delete(tiles, 3, 4) })},
		{"a tile below a leaf", at(13, func(mt *ManifestTile) { mt.Leaf, mt.SplatBytes, mt.Splats = true, 0, 0 })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			err := WriteTileset(dir, Split, []Manifest{testManifest(TileAt(15, 51.5, -0.12)), tc.m}, nil, TilesetMeta{})
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.HasPrefix(err.Error(), "worldtiles: write tileset: ") {
				t.Errorf("error %q", err)
			}
			if files := snapshot(t, dir); len(files) != 0 {
				t.Errorf("wrote %v", slices.Sorted(maps.Keys(files)))
			}
			if err := WriteManifest(dir, tc.m); err == nil {
				t.Error("WriteManifest accepted it")
			}
		})
	}
	// What a bake writes is accepted: a leaf at each level from 12, a tile
	// with no content at all, and a cell with a building and nothing drawn.
	for _, m := range []Manifest{
		testManifest(c), testManifest(c.Ancestor(12)), testManifest(c.Ancestor(13), Tile{Level: 14, X: c.X>>1 ^ 2, Y: c.Y >> 1}),
		at(10, func(mt *ManifestTile) { mt.SplatBytes, mt.Splats = 0, 0 }),
		{Cell: cell, Tiles: []ManifestTile{{Level: 8, X: cell.X, Y: cell.Y, Buildings: 1}}},
	} {
		if err := WriteManifest(t.TempDir(), m); err != nil {
			t.Errorf("a bake's manifest is refused: %v", err)
		}
	}
}

func TestManifestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if got, err := ReadManifests(dir); err != nil || len(got) != 0 {
		t.Fatalf("no state dir: %v, %v", got, err)
	}

	a := testManifest(TileAt(15, 41.0534, -73.5387))
	a.Report = CellReport{Buildings: 3, Footprints: 4, DroppedInvalid: 1, GroundDefaults: 2, ByRule: [3]int{1, 1, 1}}
	a.RoofsSHA256 = "f1bb4bd588672954e017d50327dc161b82b57e2a882d61120e3226047c86ad84"
	// b is of a dataset baked with scoped credits: it records the credit
	// rule, its cell's sources and no attribution.
	b := testManifest(TileAt(14, 51.5074, -0.1278))
	b.Attribution = ""
	b.Credit = &ManifestCredit{Table: CreditTableVersion, Extra: []string{"Roof colours: USDA NAIP"}}
	b.Report.Sources = OSM | Google
	polar := Manifest{Release: a.Release, BakeVersion: FormatVersion, Layout: Split, Attribution: "© other contributors", Cell: Tile{Level: 8, X: 0, Y: 255}, Report: CellReport{SkippedPolar: true}}
	want := []Manifest{a, b, polar}
	slices.SortFunc(want, func(m, n Manifest) int { return compareTiles(m.Cell, n.Cell) })
	for _, m := range []Manifest{polar, b, a} {
		if err := WriteManifest(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := ManifestPath(dir, a.Cell), filepath.Join(dir, "state", "cells", "8-"+strconv.Itoa(a.Cell.X)+"-"+strconv.Itoa(a.Cell.Y)+".json"); got != want {
		t.Errorf("ManifestPath %q, want %q", got, want)
	}

	data := readFile(t, ManifestPath(dir, a.Cell))
	if !bytes.HasSuffix(data, []byte("}\n")) || !bytes.Contains(data, []byte("\n  \"release\": ")) {
		t.Errorf("manifest not indented two spaces with a trailing newline:\n%s", data)
	}
	var top map[string]json.RawMessage
	var tiles []map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(top["tiles"], &tiles); err != nil || len(tiles) != 8 {
		t.Fatalf("tiles %s: %v", top["tiles"], err)
	}
	if got := slices.Sorted(maps.Keys(top)); !slices.Equal(got, []string{"attribution", "bake_version", "cell", "layout", "release", "report", "roofs_sha256", "tiles"}) {
		t.Errorf("manifest keys %v", got)
	}
	if string(top["layout"]) != `"split"` {
		t.Errorf("layout %s", top["layout"])
	}
	// What a tile holds in each tileset, and whether it is a leaf; every
	// key is written, a zero too.
	for _, tile := range tiles {
		if got := slices.Sorted(maps.Keys(tile)); !slices.Equal(got, []string{"buildings", "bytes", "leaf", "level", "mesh_bytes", "splat_bytes", "splats", "x", "y"}) {
			t.Errorf("manifest tile keys %v", got)
		}
	}
	if string(tiles[7]["leaf"]) != "true" || string(tiles[7]["splat_bytes"]) != "0" || string(tiles[0]["leaf"]) != "false" || string(tiles[0]["mesh_bytes"]) != "0" || string(tiles[0]["bytes"]) != "0" {
		t.Errorf("manifest tiles %s", top["tiles"])
	}
	var cell map[string]int
	if err := json.Unmarshal(top["cell"], &cell); err != nil || !reflect.DeepEqual(cell, map[string]int{"level": 8, "x": a.Cell.X, "y": a.Cell.Y}) {
		t.Errorf("cell %s, want the keys level, x and y: %v", top["cell"], err)
	}
	var attribution string
	if err := json.Unmarshal(top["attribution"], &attribution); err != nil || attribution != "© test contributors" {
		t.Errorf("attribution %s: %v", top["attribution"], err)
	}
	top = nil
	if err := json.Unmarshal(readFile(t, ManifestPath(dir, b.Cell)), &top); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(top)); !slices.Equal(got, []string{"bake_version", "cell", "credit", "layout", "release", "report", "roofs_sha256", "tiles"}) {
		t.Errorf("scoped manifest keys %v", got)
	}
	if got := string(top["credit"]); got != `{
    "table": 1,
    "extra": [
      "Roof colours: USDA NAIP"
    ]
  }` {
		t.Errorf("scoped manifest credit %s", got)
	}
	if mt := a.Tiles[5]; mt.GLBBytes(Meshes) != mt.MeshBytes || mt.GLBBytes(Splats) != mt.SplatBytes || mt.MeshBytes == mt.SplatBytes {
		t.Errorf("ManifestTile.GLBBytes: %d and %d of %+v", mt.GLBBytes(Meshes), mt.GLBBytes(Splats), mt)
	}

	// Leftover temp files and anything else not ending in .json are ignored.
	stray := filepath.Join(dir, "state", "cells", ".8-1-2.json-123456")
	if err := os.WriteFile(stray, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadManifests(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read back\n%+v\nwant\n%+v", got, want)
	}

	bad := filepath.Join(dir, "state", "cells", "8-9-9.json")
	if err := os.WriteFile(bad, []byte(`{"release": `), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadManifests(dir); err == nil || !strings.Contains(err.Error(), bad) || !strings.HasPrefix(err.Error(), "worldtiles: read manifests: ") {
		t.Errorf("unparseable manifest: error %v, want one naming %s", err, bad)
	}
}

// overviewOf lists the overview tiles above the cells: their ancestors at
// levels 7 to 0.
func overviewOf(cells ...Tile) []OverviewTile {
	seen := map[Tile]bool{}
	var out []OverviewTile
	for _, cell := range cells {
		for level := MinContentLevel - 1; level >= MinOverviewLevel; level-- {
			if a := cell.Ancestor(level); !seen[a] {
				seen[a] = true
				out = append(out, OverviewTile{Level: a.Level, X: a.X, Y: a.Y, Bytes: 500, Splats: 3})
			}
		}
	}
	return out
}

// A dataset with one baked cell and its overview has content in the splat
// tileset's root subtree at the cell's ancestors at levels 7 to 0
// and nowhere else, and none in the mesh tileset's; in both, every tile
// from the root down to the cell is available.
func TestWriteTilesetOverview(t *testing.T) {
	c := TileAt(15, 41.0534, -73.5387)
	cell := c.Ancestor(BakeLevel)
	dir := t.TempDir()
	ms := []Manifest{testManifest(c)}
	if err := WriteTileset(dir, Split, ms, overviewOf(cell), TilesetMeta{}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []Kind{Meshes, Splats} {
		root := readSubtree(t, readFile(t, filepath.Join(dir, filepath.FromSlash(SubtreePath(kind, Tile{})))))
		var wantContent, wantTiles []int
		for level := 0; level < BakeLevel; level++ {
			bit := subtreeBit(Tile{}, cell.Ancestor(level))
			wantTiles = append(wantTiles, bit)
			if level >= MinOverviewLevel && kind == Splats {
				wantContent = append(wantContent, bit)
			}
		}
		if kind == Meshes && string(root.ContentAvailability) != `[{"constant":0}]` {
			t.Errorf("meshes: root contentAvailability %s, want none: the overview is splats", root.ContentAvailability)
		}
		if got := setBits(root.contentBits(t)); !slices.Equal(got, sortedInts(wantContent...)) {
			t.Errorf("%s: root content bits %v, want %v", kind, got, wantContent)
		}
		if got := setBits(root.bits(t, root.TileAvailability, testTileBits)); !slices.Equal(got, sortedInts(wantTiles...)) {
			t.Errorf("%s: root tile bits %v, want the cell's ancestors at levels 0 to 7, %v", kind, got, wantTiles)
		}
		if got := setBits(root.bits(t, root.ChildSubtreeAvailability, testChildBits)); !slices.Equal(got, []int{morton(Tile{}, cell)}) {
			t.Errorf("%s: root child subtree bits %v, want the cell's", kind, got)
		}
	}
	checkTrees(t, dir, ms, overviewOf(cell))

	// Two cells far apart: every content tile has all its ancestors.
	other := Tile{Level: 8, X: 3, Y: 100}
	overview := overviewOf(cell, other)
	ms = []Manifest{testManifest(c), testManifest(Tile{Level: 12, X: other.X << 4, Y: other.Y << 4})}
	if err := WriteTileset(dir, Split, ms, overview, TilesetMeta{}); err != nil {
		t.Fatal(err)
	}
	checkTrees(t, dir, ms, overview)
	// The order of the overview tiles changes nothing.
	first := snapshot(t, dir)
	slices.Reverse(overview)
	slices.Reverse(ms)
	if err := WriteTileset(dir, Split, ms, overview, TilesetMeta{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot(t, dir), first) {
		t.Error("the overview tiles' order changes the output")
	}

	// An overview with no cell under it (its cells' tiles all removed)
	// still makes a valid tileset: its tiles are leaves.
	lone := overviewOf(other)
	if err := WriteTileset(dir, Split, nil, lone, TilesetMeta{}); err != nil {
		t.Fatal(err)
	}
	root := readSubtree(t, readFile(t, filepath.Join(dir, filepath.FromSlash(SubtreePath(Splats, Tile{})))))
	if got := setBits(root.contentBits(t)); len(got) != BakeLevel || string(root.ChildSubtreeAvailability) != `{"constant":0}` {
		t.Errorf("overview alone: content bits %v, child subtrees %s", got, root.ChildSubtreeAvailability)
	}
	checkTrees(t, dir, nil, lone)
}

func TestWriteTilesetRejectsBadOverview(t *testing.T) {
	c := TileAt(15, 41.0534, -73.5387)
	cell := c.Ancestor(BakeLevel)
	for name, bad := range map[string]OverviewTile{
		"a cell's level":   {Level: 8, X: cell.X, Y: cell.Y},
		"above the root":   {Level: -1},
		"outside the grid": {Level: 7, X: 128, Y: 0},
		"negative":         {Level: 5, X: -1, Y: 0},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			err := WriteTileset(dir, Split, []Manifest{testManifest(c)}, []OverviewTile{bad}, TilesetMeta{})
			if err == nil || !strings.HasPrefix(err.Error(), "worldtiles: write tileset: overview tile ") {
				t.Errorf("err = %v", err)
			}
			if files := snapshot(t, dir); len(files) != 0 {
				t.Errorf("files written: %v", slices.Sorted(maps.Keys(files)))
			}
		})
	}
}
