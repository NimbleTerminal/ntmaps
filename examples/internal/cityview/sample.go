package cityview

import (
	"bytes"
	_ "embed"
	"nimbleterminal.dev/ntmaps/city"
)

//go:embed neighborhood.json
var neighborhood []byte

func Bundled() (city.Dataset, error) {
	d, err := city.Decode(bytes.NewReader(neighborhood))
	d.Name = "Flatiron, Manhattan (bundled OSM sample)"
	return d, err
}
