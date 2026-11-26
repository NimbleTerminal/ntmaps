package tiles3d

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"testing"
	"testing/fstest"

	"nimbleterminal.dev/nt3d"
	"nimbleterminal.dev/ntmaps/city"
)

func TestSampleTilesetLODRefinementAndHoleFreeReplace(t *testing.T) {
	ctx := context.Background()
	scene := nt3d.NewScene()
	mgr, err := Open(ctx, scene, FSFetcher{FS: SampleFS()}, "tileset.json", Options{Origin: &SampleOrigin, MaxSSE: 16})
	if err != nil {
		t.Fatal(err)
	}

	// Far camera: SSE is below threshold, so only the coarse root LOD is selected.
	farCam := nt3d.DefaultCamera()
	farCam.Projection = nt3d.Perspective
	farCam.Alpha, farCam.Beta, farCam.Distance = 40, -60, 2800
	if err := mgr.LoadSync(ctx, farCam, 720); err != nil {
		t.Fatal(err)
	}
	coarseStats := mgr.Stats()
	if coarseStats.SelectedTiles != 1 || coarseStats.LoadedTiles != 1 || coarseStats.TrianglesDrawn == 0 {
		t.Fatalf("expected 1 coarse root tile selected, got %+v", coarseStats)
	}

	// Move camera close: children need loading, so Select must keep the loaded
	// coarse parent visible (no holes!) until the 4 leaf children arrive.
	nearCam := farCam
	nearCam.Distance = 260
	toLoad := mgr.Select(nearCam, 720)
	if len(toLoad) != 4 {
		t.Fatalf("expected 4 quadrant children queued, got %v", toLoad)
	}
	midStats := mgr.Stats()
	if midStats.SelectedTiles != 1 || midStats.TrianglesDrawn != coarseStats.TrianglesDrawn {
		t.Fatalf("REPLACE dropped parent before children loaded: %+v", midStats)
	}

	// Finish loading children: selection switches atomically to the 4 detailed leaf tiles.
	for _, id := range toLoad {
		if err := mgr.Apply(mgr.FetchTile(ctx, id)); err != nil {
			t.Fatal(err)
		}
	}
	mgr.Select(nearCam, 720)
	fineStats := mgr.Stats()
	if fineStats.SelectedTiles != 4 || fineStats.TrianglesDrawn <= coarseStats.TrianglesDrawn {
		t.Fatalf("expected 4 refined leaf tiles with more triangles than %d, got %+v", coarseStats.TrianglesDrawn, fineStats)
	}
}

func TestPrecisionAt10KmFromRenderingOrigin(t *testing.T) {
	// Place a tile 10 km NE of Stamford Station with its own local ENU tangent transform,
	// and check sub-millimeter placement relative to Camera.Origin at 10 km.
	tileGeo := city.Geodetic{Lat: 41.1365, Lon: -73.4228, Height: 100}
	tileENU := city.ENU{Origin: tileGeo}
	tileTransform := tileENU.Matrix()
	box := [12]float64{0, 0, 5, 10, 0, 0, 0, 10, 0, 0, 0, 5}
	ts := Tileset{
		Asset:          Asset{Version: "1.1"},
		GeometricError: 10,
		Root: Tile{
			BoundingVolume: BoundingVolume{Box: &box},
			GeometricError: 0,
			Transform:      &tileTransform,
			Content:        &Content{URI: "far.glb"},
		},
	}
	tsBytes, _ := json.Marshal(ts)
	memFS := fstest.MapFS{
		"tileset.json": &fstest.MapFile{Data: tsBytes},
		"far.glb":      &fstest.MapFile{Data: encodeBoxesGLB([]boxSpec{{-5, -5, 0, 5, 5, 10, [4]uint8{200, 100, 80, 255}}})},
	}

	scene := nt3d.NewScene()
	mgr, err := Open(context.Background(), scene, FSFetcher{FS: memFS}, "tileset.json", Options{Origin: &SampleOrigin})
	if err != nil {
		t.Fatal(err)
	}
	wantENU := (city.ENU{Origin: SampleOrigin}).Project(tileGeo)
	cam := nt3d.DefaultCamera()
	cam.Origin = [3]float64{wantENU.X, wantENU.Y, wantENU.Z}
	cam.Distance = 40
	if err := mgr.LoadSync(context.Background(), cam, 720); err != nil {
		t.Fatal(err)
	}
	nid, ok := scene.Find("tile-1-0")
	if !ok {
		t.Fatal("missing loaded tile node")
	}
	gotPos, ok := scene.NodeWorldPosition(nid)
	if !ok {
		t.Fatal("missing NodeWorldPosition")
	}
	errMeters := math.Sqrt((gotPos[0]-wantENU.X)*(gotPos[0]-wantENU.X) +
		(gotPos[1]-wantENU.Y)*(gotPos[1]-wantENU.Y) +
		(gotPos[2]-wantENU.Z)*(gotPos[2]-wantENU.Z))
	if errMeters > 1e-6 {
		t.Fatalf("10 km placement drift %g m exceeds sub-millimeter budget (got %v, want %+v)", errMeters, gotPos, wantENU)
	}
}

func TestUnwrapB3DMWithRTCCenter(t *testing.T) {
	glb := encodeBoxesGLB([]boxSpec{{0, 0, 0, 2, 2, 2, [4]uint8{255, 255, 255, 255}}})
	ftJSON := []byte(`{"BATCH_LENGTH":1,"RTC_CENTER":[1364789.125,-4619824.75,4166319.125]}`)
	for len(ftJSON)%8 != 0 {
		ftJSON = append(ftJSON, ' ')
	}
	total := 28 + len(ftJSON) + len(glb)
	buf := make([]byte, 28, total)
	copy(buf[:4], "b3dm")
	binary.LittleEndian.PutUint32(buf[4:8], 1)
	binary.LittleEndian.PutUint32(buf[8:12], uint32(total))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(ftJSON)))
	buf = append(buf, ftJSON...)
	buf = append(buf, glb...)

	gotGLB, rtc, err := UnwrapB3DM(buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotGLB) != len(glb) || rtc[0] != 1364789.125 || rtc[1] != -4619824.75 {
		t.Fatalf("unexpected b3dm unwrap: len=%d rtc=%v", len(gotGLB), rtc)
	}
}

func FuzzTilesetJSON(f *testing.F) {
	raw, _ := FSFetcher{FS: SampleFS()}.Fetch(context.Background(), "tileset.json")
	f.Add(raw)
	f.Add([]byte(`{"asset":{"version":"1.1"},"geometricError":10,"root":{"boundingVolume":{"sphere":[0,0,0,10]},"geometricError":0}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		ts, err := ParseTileset(data)
		if err != nil {
			return
		}
		_ = ts.Asset.Attribution()
	})
}

func FuzzUnwrapB3DM(f *testing.F) {
	f.Add([]byte("b3dm\x01\x00\x00\x00\x1c\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		_, _, _ = UnwrapB3DM(data)
	})
}
