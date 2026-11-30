package cityview

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	chart "github.com/NimbleMarkets/ntcharts3d"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile"
	picture "nimbleterminal.dev/ntpicture"
)

type syntheticSource struct{}

func (syntheticSource) Info() tile.Info {
	return tile.Info{
		Name:        "synthetic-ortho",
		Attribution: "CT ECO Synthetic Ortho",
		TileSize:    256,
		MaxZoom:     18,
	}
}

func (syntheticSource) Tile(_ context.Context, id tile.ID) (image.Image, error) {
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	c := color.RGBA{R: uint8(40 + (id.X*53)%180), G: uint8(60 + (id.Y*71)%160), B: 140, A: 255}
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img, nil
}

func TestRenderGroundUVAlignmentAndToggle(t *testing.T) {
	d, s := fixture(t)
	m, err := New(d, s, chart.Software, picture.KittyMediumDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetSize(110, 32)

	snap := func() []byte {
		t.Helper()
		img, mode, err := m.Chart.Snapshot(320, 200)
		if err != nil || mode != chart.Software {
			t.Fatalf("snapshot: mode=%v err=%v", mode, err)
		}
		return bytes.Clone(img.(*image.RGBA).Pix)
	}

	flatPixels := snap()

	drape, err := RenderGround(context.Background(), d.Bounds, GroundOptions{
		Source: syntheticSource{},
		Loader: tile.NewLoader(tile.Options{}),
		Label:  "Ortho",
	})
	if err != nil {
		t.Fatal(err)
	}
	if drape.Zoom != 18 {
		t.Fatalf("expected neighborhood drape at zoom 18, got %d", drape.Zoom)
	}
	// Ground[0]=SW, Ground[1]=SE, Ground[2]=NE, Ground[3]=NW; V=0 is north/top.
	if !(drape.UV[0].U > 0 && drape.UV[0].U < drape.UV[1].U && drape.UV[1].U < 1) {
		t.Fatalf("unexpected east-west UVs: %+v", drape.UV)
	}
	if !(drape.UV[2].V > 0 && drape.UV[2].V < drape.UV[0].V && drape.UV[0].V < 1) {
		t.Fatalf("unexpected north-south UVs: %+v", drape.UV)
	}

	m.SetGround(drape)
	if !m.GroundShowing() {
		t.Fatal("expected ground drape to be visible after SetGround")
	}
	drapedPixels := snap()
	if bytes.Equal(flatPixels, drapedPixels) {
		t.Fatal("ground drape did not change rendered scene")
	}
	view := m.View().Content
	if !strings.Contains(view, "Ortho z18 ground") || !strings.Contains(view, "CT ECO Synthetic Ortho") {
		t.Fatalf("HUD missing ground label or attribution:\n%s", view)
	}

	// 'm' hides the drape and restores the exact flat ground + road lines.
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if m.GroundShowing() {
		t.Fatal("'m' did not hide ground drape")
	}
	toggledOff := snap()
	if !bytes.Equal(flatPixels, toggledOff) {
		t.Fatal("hiding ground drape did not restore exact flat ground scene")
	}
	if !strings.Contains(m.View().Content, "flat ground (m drapes)") {
		t.Fatal("HUD did not indicate hidden drape state")
	}

	// Pressing 'm' again restores the exact draped rendering.
	m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	if !m.GroundShowing() || !bytes.Equal(drapedPixels, snap()) {
		t.Fatal("'m' did not restore draped scene")
	}

	// 'p' toggles between architectural facade colors and height-provenance colors.
	if m.ColorMode() != ColorsArchitectural {
		t.Fatal("expected architectural colors by default")
	}
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if m.ColorMode() != ColorsProvenance {
		t.Fatal("'p' did not switch to provenance colors")
	}
	provPixels := snap()
	if bytes.Equal(drapedPixels, provPixels) {
		t.Fatal("color mode toggle did not change rendered building facades")
	}
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	if m.ColorMode() != ColorsArchitectural || !bytes.Equal(drapedPixels, snap()) {
		t.Fatal("second 'p' did not restore architectural colors")
	}
}

func TestBuildingColorsHonorTagsAndVerticalAO(t *testing.T) {
	_, s := fixture(t)
	b := s.Buildings[0]
	b.Tags = map[string]string{"building:colour": "#cc4422", "roof:material": "copper"}
	top, bottom, roof := buildingColors(b, ColorsArchitectural)
	if !(bottom.R < top.R && bottom.G < top.G && bottom.B < top.B) {
		t.Fatalf("expected darkened ground-contact AO at wall base: bottom=%+v top=%+v", bottom, top)
	}
	if roof == top {
		t.Fatalf("expected copper roof tone distinct from brick wall: roof=%+v top=%+v", roof, top)
	}
}

func TestTerrainGroundDrapeAndReplaceScene(t *testing.T) {
	d, err := BundledStamford()
	if err != nil {
		t.Fatal(err)
	}
	flatScene, err := city.Build(d, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	proj := flatScene.Projection
	terrainScene, err := city.BuildWithOptions(d, city.DefaultHeightPolicy(), city.BuildOptions{
		TerrainGrid: 16,
		Elevation: func(c city.Coordinate) (float64, bool) {
			x, y := proj.Project(c)
			return 18.0 + 0.08*x + 0.06*y, true
		},
	})
	if err != nil || !terrainScene.HasTerrain() {
		t.Fatalf("build terrain scene: hasTerrain=%v err=%v", terrainScene.HasTerrain(), err)
	}

	m, err := New(d, flatScene, chart.Software, picture.KittyMediumDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.SetSize(110, 32)

	drape, err := RenderGround(context.Background(), m.Bounds, GroundOptions{
		Source: syntheticSource{},
		Loader: tile.NewLoader(tile.Options{}),
		Label:  "Ortho",
	})
	if err != nil {
		t.Fatal(err)
	}
	m.SetGround(drape)
	flatImg, _, err := m.Chart.Snapshot(320, 200)
	if err != nil {
		t.Fatal(err)
	}
	flatPix := bytes.Clone(flatImg.(*image.RGBA).Pix)

	m.ReplaceScene(d, terrainScene)
	if !m.GroundShowing() || !strings.Contains(m.View().Content, "Ortho z18 + terrain") {
		t.Fatalf("expected draped terrain HUD after ReplaceScene:\n%s", m.View().Content)
	}
	terrainImg, _, err := m.Chart.Snapshot(320, 200)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(flatPix, terrainImg.(*image.RGBA).Pix) {
		t.Fatal("3D terrain heightfield did not alter draped scene snapshot")
	}
}

func TestBundledRoofSuiteAndTerrainDrapedStreetRibbons(t *testing.T) {
	flatiron, err := Bundled()
	if err != nil {
		t.Fatal(err)
	}
	flatironScene, err := city.Build(flatiron, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	domes := 0
	for _, b := range flatironScene.Buildings {
		if b.Height.RoofShape == city.RoofDome {
			domes++
		}
	}
	if domes < 2 {
		t.Fatalf("expected Met Life Clock Tower dome cupolas in Flatiron, got %d", domes)
	}

	heidelberg, err := BundledHeidelberg()
	if err != nil {
		t.Fatal(err)
	}
	baseHeid, err := city.Build(heidelberg, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	demSrc, err := BundledTerrain()
	if err != nil {
		t.Fatal(err)
	}
	defer demSrc.Close()
	heidScene, err := BuildTerrainScene(context.Background(), heidelberg, baseHeid, demSrc, tile.DEMTerrarium, tile.NewLoader(tile.Options{}), 32)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[city.RoofShape]int{}
	for _, b := range heidelbergRoofVolumes(heidScene) {
		counts[b.Height.RoofShape]++
	}
	for _, want := range []city.RoofShape{city.RoofGabled, city.RoofHipped, city.RoofMansard, city.RoofGambrel, city.RoofDome} {
		if counts[want] == 0 {
			t.Fatalf("Heidelberg scene missing extruded %q roof volumes: %+v", want, counts)
		}
	}

	ribbons := buildStreetRibbonMesh(heidScene)
	if len(ribbons.Indices) < 300 || len(ribbons.Indices)%3 != 0 {
		t.Fatalf("unexpected street ribbon mesh: %d verts, %d indices", len(ribbons.Vertices), len(ribbons.Indices))
	}
	for i, v := range ribbons.Vertices {
		groundZ := heidScene.GroundElevation(v.Position.X, v.Position.Y)
		if v.Position.Z <= groundZ {
			t.Fatalf("street ribbon vertex %d sits at or below terrain elevation: z=%g ground=%g", i, v.Position.Z, groundZ)
		}
	}

	// Verify width scaling: a primary road emits a wider quad than a footway.
	b, _ := city.Around(city.Coordinate{Lat: 40.7415, Lon: -73.989}, 120)
	proj := city.Projection{Origin: b.Center()}
	synth := city.Dataset{
		Bounds: b,
		Roads: []city.Road{
			{ID: "way/1", Highway: "primary", Points: []city.Coordinate{proj.Unproject(-30, 0), proj.Unproject(30, 0)}, NodeIDs: []int64{1, 2}},
			{ID: "way/2", Highway: "footway", Points: []city.Coordinate{proj.Unproject(30, -20), proj.Unproject(30, 20)}, NodeIDs: []int64{3, 2}},
		},
	}
	synthScene, err := city.Build(synth, city.DefaultHeightPolicy())
	if err != nil {
		t.Fatal(err)
	}
	rm := buildStreetRibbonMesh(synthScene)
	maxPrimaryHalfW := 0.0
	maxFootwayHalfW := 0.0
	for _, v := range rm.Vertices {
		if v.Color == driveableColor {
			if ay := v.Position.Y; ay > maxPrimaryHalfW {
				maxPrimaryHalfW = ay
			}
		} else if v.Color == footwayColor {
			dx := v.Position.X - 30.0
			if dx < 0 {
				dx = -dx
			}
			if dx > maxFootwayHalfW {
				maxFootwayHalfW = dx
			}
		}
	}
	if !(maxPrimaryHalfW > 4.0 && maxFootwayHalfW < 1.2) {
		t.Fatalf("expected width-scaled ribbons (primary halfW ~4.5m, footway halfW ~0.9m), got primary=%g footway=%g", maxPrimaryHalfW, maxFootwayHalfW)
	}
}

func heidelbergRoofVolumes(s city.Scene) []city.Volume { return s.Buildings }
