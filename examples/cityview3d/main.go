// cityview3d is an experimental neighborhood viewer backed by city.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"image/png"
	"os"
	"os/signal"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	chart "github.com/NimbleMarkets/ntcharts3d"
	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/city/vectortiles"
	"nimbleterminal.dev/ntmaps/examples/internal/cityview"
	"nimbleterminal.dev/ntmaps/examples/internal/demorun"
	"nimbleterminal.dev/ntmaps/tile"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
	picture "nimbleterminal.dev/ntpicture"
)

type model struct{ *cityview.Model }

func (m *model) View() tea.View { v := m.Model.View(); v.AltScreen = true; return v }
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := m.Model.Update(msg)
	return m, cmd
}

func resolveFlagOverrides(visitedNames ...string) (explicitCenter, explicitBounds bool) {
	for _, name := range visitedNames {
		switch name {
		case "lat", "lon":
			explicitCenter = true
			explicitBounds = true
		case "radius":
			explicitBounds = true
		}
	}
	return explicitCenter, explicitBounds
}

func loadVectorPMTiles(spec string, bounds city.Bounds, explicitCenter bool, radius float64) (city.Dataset, error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	var raw *pmtiles.RawArchive
	var err error
	lower := strings.ToLower(strings.TrimSpace(spec))
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		raw, err = pmtiles.OpenRawURL(spec, nil, demorun.UserAgent, pmtiles.Options{})
	} else {
		raw, err = pmtiles.OpenRaw(spec, pmtiles.Options{})
	}
	if err != nil {
		return city.Dataset{}, err
	}
	defer raw.Close()

	if !explicitCenter {
		h := raw.Header()
		hasExtent := h.CenterLat != 0 || h.CenterLon != 0 || h.MinLat != 0 || h.MaxLat != 0 || h.MinLon != 0 || h.MaxLon != 0
		cLat, cLon := h.CenterLat, h.CenterLon
		if cLat == 0 && cLon == 0 && (h.MinLat != 0 || h.MaxLat != 0 || h.MinLon != 0 || h.MaxLon != 0) {
			cLat = 0.5 * (h.MinLat + h.MaxLat)
			cLon = 0.5 * (h.MinLon + h.MaxLon)
		}
		if c := (city.Coordinate{Lat: cLat, Lon: cLon}); hasExtent && c.Valid() {
			if autoBounds, bErr := city.Around(c, radius); bErr == nil {
				bounds = autoBounds
			}
		}
	}
	d, err := vectortiles.Extract(ctx, raw, bounds, vectortiles.Options{})
	if err != nil {
		return city.Dataset{}, err
	}
	if d.Name == "" {
		d.Name = spec
	}
	return d, nil
}

func load(file string, live, stamford, heidelberg bool, bounds city.Bounds, explicitBounds bool, client city.Client) (city.Dataset, error) {
	if live {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		fmt.Fprintln(os.Stderr, "Loading one neighborhood…")
		d, err := client.Fetch(ctx, bounds)
		d.Name = "OpenStreetMap neighborhood"
		return d, err
	}
	if stamford {
		return cityview.BundledStamford()
	}
	if heidelberg {
		return cityview.BundledHeidelberg()
	}
	if file == "" {
		return cityview.Bundled()
	}
	f, e := os.Open(file)
	if e != nil {
		return city.Dataset{}, e
	}
	defer f.Close()
	raw, err := readSource(f)
	if err != nil {
		return city.Dataset{}, err
	}
	if !explicitBounds {
		var metadata struct {
			Bounds city.Bounds `json:"bounds"`
		}
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return city.Dataset{}, err
		}
		if metadata.Bounds.Validate() == nil {
			bounds = metadata.Bounds
		}
	}
	d, err := city.DecodeWithBounds(bytes.NewReader(raw), bounds)
	d.Name = file
	return d, err
}
func run() error {
	geoURL := flag.String("geo-url", demorun.GeoURL(), "NTCloud geo service root (ending in /v1/geo)")
	file := flag.String("file", "", "local OSM Map/Overpass JSON file (optional bounds object)")
	vectorPMTiles := flag.String("vector-pmtiles", "", "extract 3D buildings and roads from a local or HTTP-Range MVT vector .pmtiles archive")
	stamford := flag.Bool("stamford", false, "use the bundled Stamford, Connecticut neighborhood instead of Flatiron")
	heidelberg := flag.Bool("heidelberg", false, "use the bundled Heidelberg Castle & Altstadt hillside/roof showcase (enables bundled 3D terrain unless -dem none)")
	live := flag.Bool("osm", false, "download one small OSM neighborhood instead of using bundled data")
	lat := flag.Float64("lat", 40.7415, "live/file center latitude")
	lon := flag.Float64("lon", -73.989, "live/file center longitude")
	radius := flag.Float64("radius", 200, "live/file neighborhood radius in meters (25..500)")
	groundStyle := flag.String("ground", "", "drape ground imagery under 3D buildings: none, osm, light, dark, topo, satellite, or usgs; light and dark need a key in CARTO_API_KEY")
	archivePath := flag.String("pmtiles", "", "drape ground tiles from a local PMTiles archive")
	wmtsURL := flag.String("wmts", "", "drape ground tiles from a WMTS GetCapabilities URL or RESTful {TileMatrix}/{TileRow}/{TileCol} template")
	wmtsLayer := flag.String("wmts-layer", "", "optional WMTS layer identifier when -wmts points to GetCapabilities")
	ogcURL := flag.String("ogc-tiles", "", "drape ground tiles from an OGC API - Tiles TileSet/TileSets JSON URL or template")
	demSpec := flag.String("dem", "", "drape 3D terrain from a DEM source: none, terrarium, ntcloud, auto, a local .pmtiles file, or a tile/WMTS/OGC URL")
	demEncoding := flag.String("dem-encoding", "", "DEM pixel encoding: terrarium or mapbox (default auto/terrarium)")
	terrainGrid := flag.Int("terrain-grid", 32, "terrain mesh subdivisions per side when -dem is set (1..256)")
	renderer := flag.String("renderer", "gpu", "renderer: gpu or software")
	mediumFlag := flag.String("medium", "direct", "Kitty transport: direct or shm")
	snapshot := flag.String("snapshot", "", "save a 1280x720 PNG and exit without opening a terminal")
	export := flag.String("export", "", "write the built scene as a Wavefront OBJ file and exit without opening a terminal")
	exportGLB := flag.String("export-glb", "", "write the built scene as a binary glTF 2.0 (.glb) file and exit without opening a terminal")
	export3DTiles := flag.String("export-3dtiles", "", "bake the built scene into a multi-LOD OGC 3D Tiles 1.1 directory and exit without opening a terminal")
	flag.Parse()
	var visited []string
	flag.Visit(func(f *flag.Flag) {
		visited = append(visited, f.Name)
	})
	explicitCenter, explicitBounds := resolveFlagOverrides(visited...)
	sources := 0
	if *live {
		sources++
	}
	if *stamford {
		sources++
	}
	if *heidelberg {
		sources++
	}
	if *file != "" {
		sources++
	}
	if *vectorPMTiles != "" {
		sources++
	}
	if sources > 1 {
		return fmt.Errorf("choose at most one of -osm, -stamford, -heidelberg, -file, or -vector-pmtiles")
	}
	mode := chart.WebGPU
	if *renderer == "software" {
		mode = chart.Software
	} else if *renderer != "gpu" {
		return fmt.Errorf("renderer must be gpu or software")
	}
	medium := picture.KittyMediumDirect
	if *mediumFlag == "shm" {
		medium = picture.KittyMediumSharedMemory
	} else if *mediumFlag != "direct" {
		return fmt.Errorf("medium must be direct or shm")
	}
	bounds, err := city.Around(city.Coordinate{Lat: *lat, Lon: *lon}, *radius)
	if err != nil {
		return err
	}
	var d city.Dataset
	if *vectorPMTiles != "" {
		d, err = loadVectorPMTiles(*vectorPMTiles, bounds, explicitCenter, *radius)
	} else {
		d, err = load(*file, *live, *stamford, *heidelberg, bounds, explicitBounds, demorun.NeighborhoodClient(*geoURL))
	}
	if err != nil {
		return err
	}
	scene, err := city.Build(d, city.DefaultHeightPolicy())
	if err != nil {
		return err
	}
	if len(scene.Buildings) == 0 {
		return fmt.Errorf("no supported building footprints in this source")
	}
	effectiveDEM := *demSpec
	if *heidelberg && strings.TrimSpace(effectiveDEM) == "" {
		effectiveDEM = "bundled"
	}
	demSrc, demEnc, closeDEM, err := cityview.OpenDEMSource(effectiveDEM, *demEncoding, *geoURL)
	if err != nil {
		return err
	}
	defer closeDEM()
	if demSrc != nil {
		if *terrainGrid < 1 || *terrainGrid > 256 {
			return fmt.Errorf("terrain-grid must be between 1 and 256")
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		scene, err = cityview.BuildTerrainScene(ctx, d, scene, demSrc, demEnc, nil, *terrainGrid)
		cancel()
		if err != nil {
			return fmt.Errorf("terrain DEM: %w", err)
		}
	}
	if *export != "" || *exportGLB != "" || *export3DTiles != "" {
		if *export != "" {
			f, err := os.Create(*export)
			if err != nil {
				return err
			}
			err = cityview.WriteOBJ(f, d, scene)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "%s: %d buildings, %d road segments\n", *export, len(scene.Buildings), len(scene.Roads))
		}
		if *exportGLB != "" {
			f, err := os.Create(*exportGLB)
			if err != nil {
				return err
			}
			err = cityview.WriteGLB(f, d, scene)
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "%s: %d buildings, %d road segments (glTF 2.0 binary)\n", *exportGLB, len(scene.Buildings), len(scene.Roads))
		}
		if *export3DTiles != "" {
			var extraCredit string
			if demSrc != nil {
				extraCredit = demSrc.Info().Attribution
			}
			if err := cityview.Write3DTiles(*export3DTiles, d, scene, cityview.TilesetOptions{Copyright: extraCredit}); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "%s: baked OGC 3D Tiles 1.1 (%d buildings, %d road segments)\n", *export3DTiles, len(scene.Buildings), len(scene.Roads))
		}
		return nil
	}
	pane, err := cityview.New(d, scene, mode, medium)
	if err != nil {
		return err
	}
	m := &model{pane}
	defer m.Close()

	groundSrc, groundLabel, closeGround, err := openGroundSource(*groundStyle, *archivePath, *wmtsURL, *wmtsLayer, *ogcURL)
	if err != nil {
		return err
	}
	defer closeGround()
	if groundSrc != nil {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		drape, err := cityview.RenderGround(ctx, m.Bounds, cityview.GroundOptions{
			Source:    groundSrc,
			Label:     groundLabel,
			UserAgent: demorun.UserAgent,
		})
		cancel()
		if err != nil {
			return fmt.Errorf("ground imagery: %w", err)
		}
		m.SetGround(drape)
	}

	if *snapshot != "" {
		img, actual, err := m.Chart.Snapshot(1280, 720)
		if err != nil {
			return err
		}
		f, err := os.Create(*snapshot)
		if err != nil {
			return err
		}
		err = png.Encode(f, img)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		fmt.Fprintf(os.Stderr, "%s: %d buildings; renderer=%s (requested %s); %d skipped\n", *snapshot, len(scene.Buildings), actual, mode, m.Skipped)
		return nil
	}
	more := []key.Binding{demorun.Binding("a", "Move left"), demorun.Binding("d", "Move right"), demorun.Binding("e", "Rise"), demorun.Binding("f", "Lower"), demorun.Binding("0", "Reset")}
	if groundSrc != nil {
		more = append(more, demorun.Binding("m", "Ground"))
	}
	keys := demorun.Keys{Primary: []key.Binding{demorun.Binding("left", "Look left"), demorun.Binding("right", "Look right"), demorun.Binding("w", "Move forward"), demorun.Binding("s", "Move back"), demorun.Binding("t", "Renderer")}, More: more}
	return demorun.Run(m, "cityview3d", "Explore a 3D neighborhood", keys)
}

func openGroundSource(style, archivePath, wmtsURL, wmtsLayer, ogcURL string) (tile.Source, string, func(), error) {
	nop := func() {}
	explicit := 0
	if style != "" && style != "none" {
		explicit++
	}
	for _, v := range []string{archivePath, wmtsURL, ogcURL} {
		if v != "" {
			explicit++
		}
	}
	if explicit > 1 {
		return nil, "", nop, fmt.Errorf("choose at most one of -ground, -pmtiles, -wmts, or -ogc-tiles")
	}
	switch {
	case archivePath != "":
		a, err := pmtiles.Open(archivePath, pmtiles.Options{})
		if err != nil {
			return nil, "", nop, err
		}
		return a, "PMTiles", func() { _ = a.Close() }, nil
	case wmtsURL != "":
		token := demorun.GeoTokenFor(wmtsURL)
		direct := tile.WMTS{
			URL:       wmtsURL,
			Layer:     wmtsLayer,
			Token:     token,
			UserAgent: demorun.UserAgent,
		}
		if strings.Contains(strings.ToLower(wmtsURL), "{tilematrix}") && direct.Valid() {
			return tile.FirstOf(direct, demorun.OpenStreetMap()), "WMTS", nop, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		src, err := tile.OpenWMTS(ctx, wmtsURL, tile.WMTSOptions{
			Layer:     wmtsLayer,
			Token:     token,
			UserAgent: demorun.UserAgent,
		})
		if err != nil {
			return nil, "", nop, err
		}
		return tile.FirstOf(src, demorun.OpenStreetMap()), "WMTS", nop, nil
	case ogcURL != "":
		token := demorun.GeoTokenFor(ogcURL)
		direct := tile.OGCTiles{
			URL:       ogcURL,
			Token:     token,
			UserAgent: demorun.UserAgent,
		}
		if direct.Valid() {
			return tile.FirstOf(direct, demorun.OpenStreetMap()), "OGC Tiles", nop, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		src, err := tile.OpenOGCTiles(ctx, ogcURL, tile.OGCTilesOptions{
			Token:     token,
			UserAgent: demorun.UserAgent,
		})
		if err != nil {
			return nil, "", nop, err
		}
		return tile.FirstOf(src, demorun.OpenStreetMap()), "OGC Tiles", nop, nil
	}
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "", "none":
		return nil, "", nop, nil
	case "osm":
		return demorun.OpenStreetMap(), "OSM", nop, nil
	case "light":
		if err := demorun.CheckCartoKey(); err != nil {
			return nil, "", nop, err
		}
		return demorun.CartoLight(), "Light", nop, nil
	case "dark":
		if err := demorun.CheckCartoKey(); err != nil {
			return nil, "", nop, err
		}
		return demorun.CartoDark(), "Dark", nop, nil
	case "topo":
		p := tile.OpenTopoMap()
		p.UserAgent = demorun.UserAgent
		return p, "Topo", nop, nil
	case "satellite":
		p := tile.ArcGISWorldImagery()
		p.UserAgent = demorun.UserAgent
		return p, "Satellite", nop, nil
	case "usgs":
		fallback := tile.ArcGISWorldImagery()
		fallback.UserAgent = demorun.UserAgent
		return tile.FirstOf(tile.WMTS{
			Name:        "usgs-imagery-wmts",
			URL:         "https://basemap.nationalmap.gov/arcgis/rest/services/USGSImageryOnly/MapServer/WMTS/tile/1.0.0/USGSImageryOnly/default/GoogleMapsCompatible/{TileMatrix}/{TileRow}/{TileCol}",
			Layer:       "USGSImageryOnly",
			Attribution: "USGS The National Map (3DEP / NAIP, Public Domain)",
			MaxZoom:     16,
			UserAgent:   demorun.UserAgent,
		}, fallback), "USGS WMTS", nop, nil
	default:
		return nil, "", nop, fmt.Errorf("ground must be none, osm, light, dark, topo, satellite, or usgs")
	}
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, strings.TrimSpace(err.Error()))
		os.Exit(1)
	}
}
