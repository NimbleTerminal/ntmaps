package pyramid

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"path/filepath"
	"strings"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// Job is one bake: what to keep, where from, and how to store it.
type Job struct {
	Plan Plan

	// Source supplies every tile. A tile it cannot supply fails the bake
	// unless a fallback has it.
	Source Source

	// Fallbacks are tried in order, tile by tile, when Source fails. Only
	// sources listed here are ever used, and the provenance file names the
	// tiles each one supplied.
	Fallbacks []Source

	// Missing says what to do about a tile no declared source has. Empty
	// means MissingError.
	Missing Missing

	// Encode re-encodes tiles. Nil stores them as the source sent them.
	Encode *Encode

	// Overview adds a whole-Earth image beside the archive.
	Overview *Overview

	// Output is the archive's file name, with no directory. Empty means
	// the plan's name, or "tiles", with ".pmtiles".
	Output string

	Fetch Fetch

	// Progress is called as tiles land. Calls are serialized.
	Progress func(done, total int)
}

// Result is a finished bake, held in memory until WriteFiles.
type Result struct {
	Archive    []byte
	Overview   []byte // nil without a Job.Overview
	Provenance Provenance
}

func (j Job) validate() error {
	if err := j.Plan.Validate(); err != nil {
		return err
	}
	if err := j.Encode.validate(); err != nil {
		return err
	}
	if err := j.Missing.validate(); err != nil {
		return err
	}
	if err := j.Overview.validate(); err != nil {
		return err
	}
	if j.Output != "" && !plainName(j.Output) {
		return fmt.Errorf("%w: output %q must be a file name with no directory", ErrPlan, j.Output)
	}
	return nil
}

// plainName reports whether name is safe to join onto a directory.
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) &&
		!strings.ContainsRune(name, 0) && filepath.Base(name) == name
}

func (j Job) outputName() string {
	if j.Output != "" {
		return j.Output
	}
	stem := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '-'
	}, j.Plan.Name)
	if strings.Trim(stem, ".-") == "" {
		stem = "tiles"
	}
	return stem + ".pmtiles"
}

func (j Job) sources() []Source {
	return append([]Source{j.Source}, j.Fallbacks...)
}

// Summary reports what the job would fetch without fetching anything.
func (j Job) Summary() (Summary, error) {
	if err := j.validate(); err != nil {
		return Summary{}, err
	}
	return j.Plan.Summary()
}

func sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// Bake fetches the plan's tiles and builds the archive, the overview and
// the provenance record. The same job over the same source bytes gives the
// same bytes back.
func Bake(ctx context.Context, j Job) (*Result, error) {
	if err := j.validate(); err != nil {
		return nil, err
	}
	ids, err := j.Plan.Tiles()
	if err != nil {
		return nil, err
	}
	sources := j.sources()
	f, err := newFetcher(sources, j.Fetch)
	if err != nil {
		return nil, err
	}
	fills := make([]image.Image, len(sources))
	for i, s := range sources {
		fills[i] = image.NewUniform(s.Tiles.Info().Fill())
	}
	// The fill under a transparent tile is the primary source's: which
	// source a tile came from is not known until it has been fetched, and
	// one archive should have one background.
	var missing func(context.Context, tile.ID, error) (fetched, error)
	switch j.Missing {
	case MissingOverzoom:
		missing = func(ctx context.Context, id tile.ID, cause error) (fetched, error) {
			return f.overzoom(ctx, id, j.Encode, fills[0], cause)
		}
	case MissingSkip:
		missing = func(context.Context, tile.ID, error) (fetched, error) { return fetched{skipped: true}, nil }
	}
	got, err := f.all(ctx, ids, func(_ tile.ID, data []byte) ([]byte, error) {
		return j.Encode.apply(data, fills[0])
	}, missing, j.Progress)
	if err != nil {
		return nil, err
	}

	tiles := make(map[tile.ID][]byte, len(got))
	used := make([][]tile.ID, len(sources))
	var kind format
	var overzoomed []Overzoomed
	var skipped []string
	for _, id := range ids {
		t := got[id]
		if t.skipped {
			skipped = append(skipped, zxy(id))
			continue
		}
		if t.from != nil {
			overzoomed = append(overzoomed, Overzoomed{Tile: zxy(id), From: zxy(*t.from), Source: sources[t.source].Name})
		}
		tiles[id] = t.data
		used[t.source] = append(used[t.source], id)
		k, ok := sniff(t.data)
		if !ok {
			return nil, fmt.Errorf("pyramid: tile %d/%d/%d is not a JPEG, PNG or WebP image", id.Z, id.X, id.Y)
		}
		if kind.name == "" {
			kind = k
		} else if k.name != kind.name {
			return nil, fmt.Errorf("pyramid: tile %d/%d/%d is %s but earlier tiles are %s; set an encode format to store one kind", id.Z, id.X, id.Y, k.name, kind.name)
		}
	}

	if len(tiles) == 0 {
		return nil, fmt.Errorf("pyramid: no declared source has any of the plan's %d tiles", len(ids))
	}

	var credits []string
	for i, s := range sources {
		credit := s.Attribution
		if credit == "" {
			credit = s.Tiles.Info().Attribution
		}
		if len(used[i]) == 0 || credit == "" {
			continue
		}
		dup := false
		for _, c := range credits {
			dup = dup || c == credit
		}
		if !dup {
			credits = append(credits, credit)
		}
	}

	wo := pmtiles.WriteOptions{
		Name:        j.Plan.Name,
		Attribution: strings.Join(credits, " · "),
		TileType:    kind.kind,
	}
	if fo := j.Plan.Focus; fo != nil {
		wo.CenterLat, wo.CenterLon, wo.CenterZoom = fo.Lat, fo.Lon, uint8(fo.MaxZoom)
	}
	var archive bytes.Buffer
	if err := pmtiles.Write(&archive, tiles, wo); err != nil {
		return nil, err
	}
	hdr, err := pmtiles.ParseHeader(archive.Bytes())
	if err != nil {
		return nil, err
	}

	res := &Result{Archive: archive.Bytes()}
	p := Provenance{
		Version: ProvenanceVersion,
		Tool:    toolVersion(),
		Plan:    j.Plan,
		Encode:  j.Encode,
		Tiles:   summarize(ids),
	}
	if j.Missing != "" && j.Missing != MissingError {
		p.Missing = j.Missing
	}
	p.Overzoomed, p.Skipped = overzoomed, skipped
	if j.Encode != nil || len(overzoomed) > 0 {
		p.Encoder = kind.encoder
	}
	for i, s := range sources {
		rec := SourceRecord{Source: s, Role: "fallback", Supplied: summarize(used[i])}
		if i == 0 {
			rec.Role = "primary"
		} else {
			// Naming every tile a fallback supplied is what makes a
			// substitution visible afterwards.
			rec.TileIDs = make([]string, len(used[i]))
			for k, id := range used[i] {
				rec.TileIDs[k] = fmt.Sprintf("%d/%d/%d", id.Z, id.X, id.Y)
			}
		}
		p.Sources = append(p.Sources, rec)
	}
	name := j.outputName()
	p.Outputs = append(p.Outputs, Output{
		Role:        "archive",
		File:        name,
		Bytes:       int64(len(res.Archive)),
		SHA256:      sum(res.Archive),
		Format:      kind.name,
		MinZoom:     int(hdr.MinZoom),
		MaxZoom:     int(hdr.MaxZoom),
		Tiles:       int(hdr.AddressedTiles),
		UniqueTiles: int(hdr.TileContents),
	})
	if j.Overview != nil {
		data, err := j.Overview.render(ctx, f, j.Encode, fills[0])
		if err != nil {
			return nil, err
		}
		res.Overview = data
		k, _ := sniff(data)
		p.Overview = j.Overview
		p.Outputs = append(p.Outputs, Output{
			Role:   "overview",
			File:   strings.TrimSuffix(name, filepath.Ext(name)) + ".overview." + k.ext,
			Bytes:  int64(len(data)),
			SHA256: sum(data),
			Format: k.name,
			Width:  j.Overview.Width,
			Height: j.Overview.Height,
		})
	}
	res.Provenance = p
	return res, nil
}
