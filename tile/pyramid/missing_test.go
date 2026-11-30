package pyramid

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
	"testing/fstest"

	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

// A service that stops at zoom 2, asked for a pyramid to zoom 3 or 4.
func stopsAt(z int) func(int, int, int, int) int {
	return func(zoom, _, _, _ int) int {
		if zoom > z {
			return 404
		}
		return 0
	}
}

func TestMissingTilesFailByDefault(t *testing.T) {
	srv := newServer(t)
	srv.handle = stopsAt(2)
	if _, err := Bake(context.Background(), focusJob(srv.source("primary"))); !errors.Is(err, tile.ErrNotFound) {
		t.Fatalf("got %v, want not found", err)
	}
	j := focusJob(srv.source("primary"))
	j.Missing = "guess"
	if _, err := Bake(context.Background(), j); !errors.Is(err, ErrPlan) {
		t.Fatalf("policy \"guess\": %v", err)
	}
}

func TestOverzoom(t *testing.T) {
	srv := newServer(t)
	srv.handle = stopsAt(2)
	j := focusJob(srv.source("primary"))
	j.Plan.Focus.MaxZoom = 4
	j.Missing = MissingOverzoom
	res, err := Bake(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	p := res.Provenance
	if p.Missing != MissingOverzoom || len(p.Overzoomed) != 32 || len(p.Skipped) != 0 || p.Sources[0].Supplied.Tiles != 53 {
		t.Fatalf("provenance: missing %q, %d overzoomed, %d supplied", p.Missing, len(p.Overzoomed), p.Sources[0].Supplied.Tiles)
	}
	// Zoom 3 comes from zoom 2, and zoom 4 from zoom 2 as well, two up.
	for _, o := range p.Overzoomed {
		if !strings.HasPrefix(o.From, "2/") || o.Source != "primary" || !(strings.HasPrefix(o.Tile, "3/") || strings.HasPrefix(o.Tile, "4/")) {
			t.Fatalf("overzoomed %+v", o)
		}
	}
	a, err := pmtiles.New(bytes.NewReader(res.Archive), pmtiles.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if h := a.Header(); h.MaxZoom != 4 || h.AddressedTiles != 53 {
		t.Errorf("header %+v", h)
	}
	// An enlarged tile shows its parent's color.
	var first tile.ID
	if _, err := fmtSscan(p.Overzoomed[0].Tile, &first); err != nil {
		t.Fatal(err)
	}
	child, err := a.Tile(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := a.Tile(context.Background(), tile.ID{Z: 2, X: first.X >> 1, Y: first.Y >> 1})
	if err != nil {
		t.Fatal(err)
	}
	cr, cg, cb, _ := child.At(8, 8).RGBA()
	pr, pg, pb, _ := parent.At(8, 8).RGBA()
	if cr != pr || cg != pg || cb != pb || child.Bounds() != parent.Bounds() {
		t.Errorf("child %v %v %v, parent %v %v %v", cr, cg, cb, pr, pg, pb)
	}
	again, err := Bake(context.Background(), j)
	if err != nil || !bytes.Equal(res.Archive, again.Archive) {
		t.Errorf("two overzoomed bakes differ: %v", err)
	}
	prov, _ := p.Marshal()
	if _, err := CheckFS(fstest.MapFS{"p.json": {Data: prov}, "test-city.pmtiles": {Data: res.Archive}}, "p.json"); err != nil {
		t.Errorf("check: %v", err)
	}

	// With a JPEG encode the enlarged tiles are JPEG too.
	j.Encode = &Encode{Format: "jpeg"}
	res, err = Bake(context.Background(), j)
	if err != nil || res.Provenance.Outputs[0].Format != "jpeg" {
		t.Fatalf("jpeg overzoom: %v", err)
	}

	// Overzoom does not paper over a server that fails, or one with
	// nothing at all.
	down := newServer(t)
	down.handle = func(z, _, _, _ int) int {
		if z > 2 {
			return 500
		}
		return 0
	}
	j = focusJob(down.source("down"))
	j.Missing = MissingOverzoom
	j.Fetch.Retries = -1
	var he *tile.HTTPError
	if _, err := Bake(context.Background(), j); !errors.As(err, &he) || he.StatusCode != 500 {
		t.Errorf("a failing server: %v", err)
	}
	empty := newServer(t)
	empty.handle = stopsAt(-1)
	j = focusJob(empty.source("empty"))
	j.Missing = MissingOverzoom
	if _, err := Bake(context.Background(), j); !errors.Is(err, tile.ErrNotFound) {
		t.Errorf("an empty server: %v", err)
	}
}

func TestSkip(t *testing.T) {
	srv := newServer(t)
	srv.handle = stopsAt(2)
	j := focusJob(srv.source("primary"))
	j.Missing = MissingSkip
	res, err := Bake(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	p := res.Provenance
	if len(p.Skipped) != 16 || !strings.HasPrefix(p.Skipped[0], "3/") || p.Tiles.Tiles != 37 || p.Outputs[0].Tiles != 21 || p.Outputs[0].MaxZoom != 2 {
		t.Fatalf("provenance %+v", p)
	}
	prov, _ := p.Marshal()
	files := func(prov []byte) fstest.MapFS {
		return fstest.MapFS{"p.json": {Data: prov}, "test-city.pmtiles": {Data: res.Archive}}
	}
	if _, err := CheckFS(files(prov), "p.json"); err != nil {
		t.Fatalf("check: %v", err)
	}
	// A record that hides a skipped tile, or skips one never planned,
	// fails the check.
	hidden := bytes.Replace(prov, []byte(`"`+p.Skipped[0]+`",`), nil, 1)
	if _, err := CheckFS(files(hidden), "p.json"); !errors.Is(err, ErrCheck) {
		t.Errorf("a hidden skip: %v", err)
	}
	stray := bytes.Replace(prov, []byte(`"`+p.Skipped[0]+`"`), []byte(`"9/9/9"`), 1)
	if _, err := CheckFS(files(stray), "p.json"); !errors.Is(err, ErrCheck) {
		t.Errorf("a stray skip: %v", err)
	}
	bad := bytes.Replace(prov, []byte(`"missing": "skip"`), []byte(`"missing": "shrug"`), 1)
	if _, err := CheckFS(files(bad), "p.json"); !errors.Is(err, ErrCheck) {
		t.Errorf("an unknown policy: %v", err)
	}

	empty := newServer(t)
	empty.handle = stopsAt(-1)
	j = focusJob(empty.source("empty"))
	j.Missing = MissingSkip
	if _, err := Bake(context.Background(), j); err == nil {
		t.Error("baked an archive of nothing")
	}
}

func TestEnlarge(t *testing.T) {
	// Four flat quadrants, 8 pixels each.
	src := image.NewRGBA(image.Rect(0, 0, 16, 16))
	colors := [4]color.RGBA{{200, 0, 0, 255}, {0, 200, 0, 255}, {0, 0, 200, 255}, {200, 200, 0, 255}}
	for y := range 16 {
		for x := range 16 {
			src.SetRGBA(x, y, colors[(y/8)*2+x/8])
		}
	}
	from := tile.ID{Z: 5, X: 3, Y: 7}
	for q, c := range colors {
		out := enlarge(src, from, tile.ID{Z: 6, X: 6 + q%2, Y: 14 + q/2})
		if out.Bounds().Dx() != 16 {
			t.Fatalf("size %v", out.Bounds())
		}
		// The middle is the quadrant's color; the edge toward the
		// neighbor blends into it, which is what joins the tiles.
		if got := out.RGBAAt(8, 8); got != c {
			t.Errorf("quadrant %d middle: %v, want %v", q, got, c)
		}
	}
	a := enlarge(src, from, tile.ID{Z: 6, X: 6, Y: 14})
	b := enlarge(src, from, tile.ID{Z: 6, X: 7, Y: 14})
	l, r := a.RGBAAt(15, 4), b.RGBAAt(0, 4)
	if d := int(l.R) - int(r.R); d < 80 || d > 120 || l.R == 200 || r.R == 0 {
		t.Errorf("across the shared edge: %v then %v, want a blend", l, r)
	}
	// Two levels: one sixteenth of the ancestor.
	deep := enlarge(src, from, tile.ID{Z: 7, X: 12, Y: 28})
	if got := deep.RGBAAt(8, 8); got != colors[0] {
		t.Errorf("two levels up: %v", got)
	}
}

func fmtSscan(s string, id *tile.ID) (int, error) {
	return fmt.Sscanf(s, "%d/%d/%d", &id.Z, &id.X, &id.Y)
}
