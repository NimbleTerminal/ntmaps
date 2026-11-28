package cityview

import (
	"bytes"
	_ "embed"
	"nimbleterminal.dev/ntmaps/city"
)

//go:embed neighborhood.json
var neighborhood []byte

//go:embed stamford.json
var stamford []byte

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
