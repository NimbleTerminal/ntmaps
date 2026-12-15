package worldtiles

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/bits"
)

const (
	// subtreeTiles is how many tiles one subtree covers, (4^8 − 1)/3, and
	// so how many bits its tile and content availability have.
	subtreeTiles = (1<<(2*SubtreeLevels) - 1) / 3
	// subtreeChildren is how many tiles the level below a subtree has, and
	// so how many bits its child subtree availability has.
	subtreeChildren = 1 << (2 * SubtreeLevels)
)

// SubtreePath is the subtree file of the subtree of tileset kind rooted at
// t, relative to the dataset directory and with forward slashes: what that
// tileset's subtree URI template gives for t,
// "subtrees/<level>/<x>/<y>.subtree", after "meshes/" or "splats/" for a
// tileset of a Split dataset.
func SubtreePath(kind Kind, t Tile) string {
	return fmt.Sprintf("%ssubtrees/%d/%d/%d.subtree", kind.dir(), t.Level, t.X, t.Y)
}

// EncodeSubtree writes the binary subtree rooted at root (level 0 or 8)
// given the dataset's tiles: available holds the tiles that exist, and
// content those of them that have content.
//
// The subtree covers root's level and the SubtreeLevels − 1 below it. A
// tile there is available when it, or any tile below it, is in available
// or in content, and has content when it is in content. So a tile can be
// available with no content, at any level, the subtree's last and the last
// of the tree included: under replacement refinement such a tile replaces
// its parent with nothing. Tiles in either set that are not root or below
// it, or that map to false, change nothing. Child subtree availability
// marks the tiles one level below the subtree that are available by the
// same rule; for a subtree whose children would be past AvailableLevels it
// is constant 0. An availability with nothing set is {"constant": 0};
// anything else is a bitstream in the file's binary chunk, each bit at the
// level offset (4^l − 1)/3 plus the tile's Morton index relative to root (x
// in the even bits, y in the odd), least significant bit of each byte
// first. With no bitstreams the file has no buffer and an empty binary
// chunk.
func EncodeSubtree(root Tile, available, content map[Tile]bool) []byte {
	tiles := make([]byte, (subtreeTiles+7)/8)
	contents := make([]byte, (subtreeTiles+7)/8)
	var children []byte
	below := root.Level + SubtreeLevels
	if below < AvailableLevels {
		children = make([]byte, subtreeChildren/8)
	}
	inSubtree := func(t Tile, ok bool) bool {
		return ok && t.Level >= root.Level && t.Ancestor(root.Level) == root
	}
	// A tile that exists makes every tile above it exist, in this subtree
	// and, through its child subtree bit, in the one above.
	for _, set := range []map[Tile]bool{available, content} {
		for t, ok := range set {
			if !inSubtree(t, ok) {
				continue
			}
			for l := root.Level; l <= min(t.Level, below-1); l++ {
				setBit(tiles, subtreeIndex(root, t.Ancestor(l)))
			}
			if t.Level >= below && children != nil {
				setBit(children, mortonIndex(root, t.Ancestor(below)))
			}
		}
	}
	for t, ok := range content {
		if inSubtree(t, ok) && t.Level < below {
			setBit(contents, subtreeIndex(root, t))
		}
	}

	// Calls in a composite literal run left to right, so the buffer views
	// are tiles, contents, children.
	var e subtreeEncoder
	doc := subtreeJSON{
		TileAvailability:         e.availability(tiles),
		ContentAvailability:      []subtreeAvailability{e.availability(contents)},
		ChildSubtreeAvailability: e.availability(children),
	}
	if len(e.bin) > 0 {
		e.bin = pad(e.bin, 0)
		doc.Buffers = []subtreeBuffer{{ByteLength: len(e.bin)}}
		doc.BufferViews = e.views
	}
	js, err := json.Marshal(doc)
	if err != nil {
		panic(err) // the document is plain structs, ints and slices
	}
	js = pad(js, ' ')

	out := make([]byte, 24, 24+len(js)+len(e.bin))
	copy(out, "subt")
	binary.LittleEndian.PutUint32(out[4:], 1)
	binary.LittleEndian.PutUint64(out[8:], uint64(len(js)))
	binary.LittleEndian.PutUint64(out[16:], uint64(len(e.bin)))
	out = append(out, js...)
	return append(out, e.bin...)
}

// subtreeJSON is the JSON chunk of a subtree file. The one buffer has no
// uri: it is the file's binary chunk.
type subtreeJSON struct {
	Buffers                  []subtreeBuffer       `json:"buffers,omitempty"`
	BufferViews              []subtreeBufferView   `json:"bufferViews,omitempty"`
	TileAvailability         subtreeAvailability   `json:"tileAvailability"`
	ContentAvailability      []subtreeAvailability `json:"contentAvailability"`
	ChildSubtreeAvailability subtreeAvailability   `json:"childSubtreeAvailability"`
}

type subtreeBuffer struct {
	ByteLength int `json:"byteLength"`
}

type subtreeBufferView struct {
	Buffer     int `json:"buffer"`
	ByteOffset int `json:"byteOffset"`
	ByteLength int `json:"byteLength"`
}

// subtreeAvailability is either a bitstream, with its count of set bits,
// or a constant.
type subtreeAvailability struct {
	Bitstream      *int `json:"bitstream,omitempty"`
	AvailableCount *int `json:"availableCount,omitempty"`
	Constant       *int `json:"constant,omitempty"`
}

// subtreeEncoder gathers bitstreams into the binary chunk, one buffer view
// each, every view starting on an 8-byte boundary.
type subtreeEncoder struct {
	bin   []byte
	views []subtreeBufferView
}

// availability returns {"constant": 0} for bits with nothing set (or nil),
// and otherwise adds bits to the binary chunk and refers to them.
func (e *subtreeEncoder) availability(bits []byte) subtreeAvailability {
	n := popcount(bits)
	if n == 0 {
		zero := 0
		return subtreeAvailability{Constant: &zero}
	}
	e.bin = pad(e.bin, 0)
	view := len(e.views)
	e.views = append(e.views, subtreeBufferView{Buffer: 0, ByteOffset: len(e.bin), ByteLength: len(bits)})
	e.bin = append(e.bin, bits...)
	return subtreeAvailability{Bitstream: &view, AvailableCount: &n}
}

// subtreeIndex is t's bit in the tile and content availability of the
// subtree rooted at root: the tiles of the levels above t's, then t's
// Morton index within its level.
func subtreeIndex(root, t Tile) int {
	l := t.Level - root.Level
	return (1<<(2*l)-1)/3 + mortonIndex(root, t)
}

// mortonIndex interleaves the bits of t's x and y relative to root's
// corner at t's level, x in the even bits and y in the odd ones.
func mortonIndex(root, t Tile) int {
	l := t.Level - root.Level
	x, y := t.X-root.X<<l, t.Y-root.Y<<l
	m := 0
	for b := range l {
		m |= (x>>b&1)<<(2*b) | (y>>b&1)<<(2*b+1)
	}
	return m
}

func setBit(b []byte, i int) { b[i>>3] |= 1 << (i & 7) }

func popcount(b []byte) int {
	n := 0
	for _, v := range b {
		n += bits.OnesCount8(v)
	}
	return n
}

// pad extends b with fill to a multiple of 8 bytes.
func pad(b []byte, fill byte) []byte {
	return append(b, bytes.Repeat([]byte{fill}, -len(b)&7)...)
}
