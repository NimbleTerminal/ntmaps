package cityview

import (
	"bytes"
	_ "embed"

	"nimbleterminal.dev/ntmaps/city"
	"nimbleterminal.dev/ntmaps/tile/pmtiles"
)

//go:embed neighborhood.json
var neighborhood []byte

//go:embed stamford.json
var stamford []byte

//go:embed heidelberg.json
var heidelberg []byte

//go:embed terrain.pmtiles
var terrainArchive []byte

func Bundled() (city.Dataset, error) {
	d, err := city.Decode(bytes.NewReader(neighborhood))
	d.Name = "Flatiron, Manhattan (bundled OSM sample)"
	return d, err
}

func BundledStamford() (city.Dataset, error) {
	d, err := city.Decode(bytes.NewReader(stamford))
	d.Name = "Stamford, Connecticut (bundled OSM sample)"
	return d, err
}

func BundledHeidelberg() (city.Dataset, error) {
	d, err := city.Decode(bytes.NewReader(heidelberg))
	d.Name = "Heidelberg Castle & Altstadt (bundled OSM sample)"
	return d, err
}

func BundledTerrain() (*pmtiles.Archive, error) {
	return pmtiles.New(bytes.NewReader(terrainArchive), pmtiles.Options{Name: "bundled-terrarium"})
}
