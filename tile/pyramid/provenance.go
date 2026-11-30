package pyramid

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// ProvenanceVersion is the provenance file format this package writes.
const ProvenanceVersion = 1

// maxProvenanceBytes bounds the provenance file a check will read.
const maxProvenanceBytes = 64 << 20

// ErrCheck is wrapped by every error that an archive and its provenance
// file disagree, or that the provenance file itself is unusable.
var ErrCheck = errors.New("pyramid: check failed")

// Provenance is the record written beside an archive: what was asked for,
// where every tile came from, and the hash of each file produced. It has
// no timestamp, so that baking twice gives the same file; a source's Date
// is where the caller says when its data is from.
type Provenance struct {
	Version int     `json:"version"`
	Tool    string  `json:"tool"`
	Plan    Plan    `json:"plan"`
	Encode  *Encode `json:"encode,omitempty"`
	// Encoder names the encoder and version that wrote re-encoded and
	// overzoomed tiles. The same job gives the same bytes only with the
	// same encoder.
	Encoder  string         `json:"encoder,omitempty"`
	Overview *Overview      `json:"overview,omitempty"`
	Sources  []SourceRecord `json:"sources"`
	// Tiles is what the plan selects. The archive holds all of them but
	// those listed in Skipped.
	Tiles Summary `json:"tiles"`
	// Missing is the policy for tiles no source had, when not "error";
	// Overzoomed and Skipped list the tiles it applied to.
	Missing    Missing      `json:"missing,omitempty"`
	Overzoomed []Overzoomed `json:"overzoomed,omitempty"`
	Skipped    []string     `json:"skipped,omitempty"`
	Outputs    []Output     `json:"outputs"`
}

// SourceRecord is a source as the caller described it and what it
// supplied. Role is "primary" or "fallback". TileIDs names, as z/x/y,
// every tile a fallback supplied; the primary supplied all the others.
type SourceRecord struct {
	Source
	Role     string   `json:"role"`
	Supplied Summary  `json:"supplied"`
	TileIDs  []string `json:"tile_ids,omitempty"`
}

// Output is one file a bake produced. Role is "archive" or "overview".
type Output struct {
	Role   string `json:"role"`
	File   string `json:"file"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Format string `json:"format"`

	// For the archive.
	MinZoom     int `json:"min_zoom,omitempty"`
	MaxZoom     int `json:"max_zoom,omitempty"`
	Tiles       int `json:"tiles,omitempty"`
	UniqueTiles int `json:"unique_tiles,omitempty"`

	// For the overview.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
}

func toolVersion() string {
	if f := strings.Fields(tile.DefaultUserAgent()); len(f) > 0 {
		return f[0]
	}
	return "ntmaps"
}

// Marshal encodes the record as the provenance file's bytes.
func (p Provenance) Marshal() ([]byte, error) {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// ParseProvenance decodes and validates a provenance file.
func ParseProvenance(data []byte) (Provenance, error) {
	var p Provenance
	if len(data) > maxProvenanceBytes {
		return p, fmt.Errorf("%w: provenance is over %d bytes", ErrCheck, maxProvenanceBytes)
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return Provenance{}, fmt.Errorf("%w: provenance: %v", ErrCheck, err)
	}
	if p.Version != ProvenanceVersion {
		return Provenance{}, fmt.Errorf("%w: provenance version %d, this reads %d", ErrCheck, p.Version, ProvenanceVersion)
	}
	if err := p.Plan.Validate(); err != nil {
		return Provenance{}, fmt.Errorf("%w: %v", ErrCheck, err)
	}
	if err := p.Missing.validate(); err != nil {
		return Provenance{}, fmt.Errorf("%w: %v", ErrCheck, err)
	}
	archives := 0
	names := map[string]bool{}
	for _, o := range p.Outputs {
		if !plainName(o.File) || names[o.File] {
			return Provenance{}, fmt.Errorf("%w: output file %q must be a distinct plain file name", ErrCheck, o.File)
		}
		names[o.File] = true
		if o.Bytes < 0 || len(o.SHA256) != 64 {
			return Provenance{}, fmt.Errorf("%w: output %q has no usable size and hash", ErrCheck, o.File)
		}
		switch o.Role {
		case "archive":
			archives++
		case "overview":
		default:
			return Provenance{}, fmt.Errorf("%w: output %q has unknown role %q", ErrCheck, o.File, o.Role)
		}
	}
	if archives != 1 {
		return Provenance{}, fmt.Errorf("%w: provenance names %d archives, want 1", ErrCheck, archives)
	}
	return p, nil
}

// ProvenanceName is the provenance file's name for an archive's name.
func ProvenanceName(archive string) string {
	return strings.TrimSuffix(archive, filepath.Ext(archive)) + ".provenance.json"
}

// WriteFiles writes the archive, the overview when there is one, and the
// provenance file into dir, and returns the provenance file's path.
func (r *Result) WriteFiles(dir string) (string, error) {
	prov, err := r.Provenance.Marshal()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	provPath := ""
	for _, o := range r.Provenance.Outputs {
		if !plainName(o.File) {
			return "", fmt.Errorf("pyramid: output file %q is not a plain file name", o.File)
		}
		data := r.Archive
		if o.Role == "overview" {
			data = r.Overview
		} else {
			provPath = filepath.Join(dir, ProvenanceName(o.File))
		}
		if err := os.WriteFile(filepath.Join(dir, o.File), data, 0o644); err != nil {
			return "", err
		}
	}
	if provPath == "" {
		return "", errors.New("pyramid: result has no archive")
	}
	return provPath, os.WriteFile(provPath, prov, 0o644)
}

// Check verifies the files beside a provenance file against it, reading
// nothing but those files: each output's size and SHA-256, that the plan
// selects exactly the tiles the record counts, and that the archive holds
// every one of them in the recorded format.
func Check(provenancePath string) (Provenance, error) {
	return CheckFS(os.DirFS(filepath.Dir(provenancePath)), filepath.Base(provenancePath))
}

func readBounded(fsys fs.FS, name string, limit int64) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return data, nil
}

// CheckFS is Check over any file system, with the provenance file and its
// outputs in the root.
func CheckFS(fsys fs.FS, provenanceName string) (Provenance, error) {
	raw, err := readBounded(fsys, provenanceName, maxProvenanceBytes)
	if err != nil {
		return Provenance{}, fmt.Errorf("%w: %v", ErrCheck, err)
	}
	p, err := ParseProvenance(raw)
	if err != nil {
		return Provenance{}, err
	}
	ids, err := p.Plan.Tiles()
	if err != nil {
		return Provenance{}, fmt.Errorf("%w: %v", ErrCheck, err)
	}
	if want := summarize(ids); !sameSummary(want, p.Tiles) {
		return Provenance{}, fmt.Errorf("%w: the plan selects %d tiles but the record counts %d", ErrCheck, want.Tiles, p.Tiles.Tiles)
	}
	if len(p.Skipped) > 0 {
		// Skipped tiles are planned but, by the record, not in the
		// archive: check the rest.
		gone := make(map[string]bool, len(p.Skipped))
		for _, s := range p.Skipped {
			gone[s] = true
		}
		kept := ids[:0:0]
		for _, id := range ids {
			if !gone[zxy(id)] {
				kept = append(kept, id)
			}
		}
		if len(kept)+len(gone) != len(ids) {
			return Provenance{}, fmt.Errorf("%w: the record skips tiles that are not in the plan, or lists one twice", ErrCheck)
		}
		ids = kept
	}
	supplied := 0
	for _, s := range p.Sources {
		supplied += s.Supplied.Tiles
	}
	if supplied != len(ids) {
		return Provenance{}, fmt.Errorf("%w: sources supplied %d tiles of %d", ErrCheck, supplied, len(ids))
	}
	for _, o := range p.Outputs {
		// The declared size bounds the read, so a swapped-in huge file
		// fails before it is loaded.
		data, err := readBounded(fsys, o.File, o.Bytes)
		if err != nil {
			return Provenance{}, fmt.Errorf("%w: %v", ErrCheck, err)
		}
		if int64(len(data)) != o.Bytes {
			return Provenance{}, fmt.Errorf("%w: %s is %d bytes, the record says %d", ErrCheck, o.File, len(data), o.Bytes)
		}
		if got := sum(data); got != o.SHA256 {
			return Provenance{}, fmt.Errorf("%w: %s has SHA-256 %s, the record says %s", ErrCheck, o.File, got, o.SHA256)
		}
		switch o.Role {
		case "archive":
			err = checkArchive(data, o, ids)
		case "overview":
			err = checkOverview(data, o)
		}
		if err != nil {
			return Provenance{}, fmt.Errorf("%w: %s: %v", ErrCheck, o.File, err)
		}
	}
	return p, nil
}

func sameSummary(a, b Summary) bool {
	if a.Tiles != b.Tiles || len(a.PerZoom) != len(b.PerZoom) {
		return false
	}
	for i := range a.PerZoom {
		if a.PerZoom[i] != b.PerZoom[i] {
			return false
		}
	}
	return true
}

func checkArchive(data []byte, o Output, ids []tile.ID) error {
	a, err := pmtiles.NewRaw(bytes.NewReader(data), pmtiles.Options{})
	if err != nil {
		return err
	}
	h := a.Header()
	if int(h.MinZoom) != o.MinZoom || int(h.MaxZoom) != o.MaxZoom {
		return fmt.Errorf("zooms %d..%d, the record says %d..%d", h.MinZoom, h.MaxZoom, o.MinZoom, o.MaxZoom)
	}
	if h.AddressedTiles != uint64(len(ids)) || o.Tiles != len(ids) {
		return fmt.Errorf("holds %d tiles, the record says %d and the plan selects %d", h.AddressedTiles, o.Tiles, len(ids))
	}
	for _, id := range ids {
		t, err := a.ReadTileRaw(context.Background(), id)
		if err != nil {
			return fmt.Errorf("tile %d/%d/%d: %v", id.Z, id.X, id.Y, err)
		}
		if k, ok := sniff(t); !ok || k.name != o.Format {
			return fmt.Errorf("tile %d/%d/%d is not %s", id.Z, id.X, id.Y, o.Format)
		}
	}
	return nil
}

func checkOverview(data []byte, o Output) error {
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if c.Width != o.Width || c.Height != o.Height {
		return fmt.Errorf("is %d by %d, the record says %d by %d", c.Width, c.Height, o.Width, o.Height)
	}
	return nil
}
