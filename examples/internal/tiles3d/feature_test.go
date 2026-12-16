package tiles3d

import (
	"context"
	"testing"

	"nimbleterminal.dev/nt3d"
	nt3dtiles3d "nimbleterminal.dev/nt3d/tiles3d"
	nt3dtiles3dscene "nimbleterminal.dev/nt3d/tiles3d/scene"
)

// A building of a baked dataset, picked in the scene, says what the
// extract said of it, in either layout: nt3d reads the features and the
// table the bake wrote.
func TestPickBuilding(t *testing.T) {
	const id = "0e8abfe5-a7f3-4e8e-b6f0-db1fb0bb5b0c"
	const lat, lon = 41.0534, -73.5387
	for _, layout := range layouts {
		t.Run(string(layout), func(t *testing.T) {
			buildings := boxes("plain", lat, lon, 3, 12)
			b := &buildings[1]
			b.ID, b.Name, b.Class, b.OutlineSource, b.HeightSource = id, "Café Tower", "train_station", "OpenStreetMap", "USGS Lidar"
			dir := t.TempDir()
			bakeWorldTiles(t, layout, buildings, dir)

			for i, want := range []string{
				"unnamed building · 10.0 m",
				"Café Tower · train station · 10.0 m (USGS Lidar) · outline OpenStreetMap · " + id,
			} {
				scene, ts := openWorldTiles(t, dir, buildings[i].Lat, buildings[i].Lon)
				cam := nt3d.DefaultCamera()
				cam.Projection, cam.FOV = nt3d.Perspective, 45
				cam.Elevation, cam.Distance = 88, 200
				if err := ts.Settle(context.Background(), cam, 640, 480); err != nil {
					t.Fatal(err)
				}
				f, err := scene.StillFrame(cam, 640, 480)
				if err != nil {
					t.Fatal(err)
				}
				hit := scene.Pick(cam, f, 320, 240, 1)
				if hit == nil {
					t.Fatalf("building %d: nothing in the middle of the view", i)
				}
				tile, _ := hit.Data.(*nt3dtiles3dscene.Tile)
				picked, ok := tile.FeaturesAt(scene, hit).First("")
				if got := DescribeFeature(picked.Entity); !ok || got != want {
					t.Errorf("building %d: %q, want %q", i, got, want)
				}
			}
		})
	}
}

func TestDescribeFeature(t *testing.T) {
	for want, e := range map[string]*nt3dtiles3d.Entity{
		"":                                   nil,
		"unnamed building · 8.0 m (assumed)": {Class: "building", Properties: map[string]any{"height": 8.0, "height_from": "default"}},
		"A[2J · 9.0 m (from its floors)":     {Class: "building", Properties: map[string]any{"name": "A\x1b[2J", "height": 9.0, "height_from": "floors"}},
		"colour red · storeys 3":             {Class: "block", Properties: map[string]any{"storeys": 3, "colour": "red"}},
	} {
		if got := DescribeFeature(e); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
