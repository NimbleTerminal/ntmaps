package worldtiles

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CreditTableVersion identifies the credit table below. Changing the table
// (a row, its credit text, or its order) means bumping it, so that a dataset
// baked with another table is recognised and not mixed with this one.
const CreditTableVersion = 1

// creditTable maps the Overture building source datasets
// (sources[].dataset) to their credit parts. The table follows the buildings
// attribution of Overture release 2026-11-18.0 and must be checked against
// docs.overturemaps.org/attribution for each new release. A row's index is
// its bit in Sources, so rows are only ever appended.
var creditTable = [...]struct{ dataset, credit string }{
	{"OpenStreetMap", "© OpenStreetMap contributors"},
	{"Microsoft ML Buildings", "Global ML Building Footprints, licensed by Microsoft under ODbL"},
	{"Google Open Buildings", "Google Open Buildings (CC BY 4.0)"},
	{"Esri Community Maps", "Esri Community Maps contributors (CC BY 4.0)"},
	{"USGS Lidar", "USGS 3D Elevation Program"},
	{"doi:10.5281/zenodo.8174931", "Qian Shi et al., A First High-quality Vector Data of Buildings in East Asian Countries Based on a Comprehensive Large-scale Mapping Framework (doi:10.5281/zenodo.8174931, CC BY 4.0)"},
	{"Instituto Geográfico Nacional (España)", "Work derived from BTN 2024 ign.es (CC BY 4.0)"},
	{"City of Vancouver", "Contains information licensed under the Open Government Licence – Vancouver from the City of Vancouver, BC, Canada"},
}

// Sources is a set of credit table rows: bit i stands for row i.
type Sources uint16

// The credit table rows, as Sources.
const (
	OSM Sources = 1 << iota
	Microsoft
	Google
	Esri
	USGS
	Shi
	IGN
	Vancouver
)

const (
	overtureCredit = "Overture Maps Foundation"
	odblCredit     = "Buildings: ODbL"
)

// ParseSources returns the set of the named Overture source datasets. A name
// that is not in the credit table is an error, so that a source is never
// silently left uncredited or credited with the wrong text.
func ParseSources(names []string) (Sources, error) {
	var s Sources
next:
	for _, n := range names {
		for i, row := range creditTable {
			if row.dataset == n {
				s |= 1 << i
				continue next
			}
		}
		return 0, fmt.Errorf("unknown building source %q (see docs.overturemaps.org/attribution; add it to the credit table in city/worldtiles/credits.go)", n)
	}
	return s, nil
}

// Names returns the datasets in the set, in table order.
func (s Sources) Names() []string {
	var names []string
	for i, row := range creditTable {
		if s&(1<<i) != 0 {
			names = append(names, row.dataset)
		}
	}
	return names
}

// MarshalJSON writes the set as a JSON array of dataset names in table order.
func (s Sources) MarshalJSON() ([]byte, error) {
	names := s.Names()
	if names == nil {
		names = []string{}
	}
	return json.Marshal(names)
}

// UnmarshalJSON reads a JSON array of dataset names, rejecting any name that
// is not in the credit table.
func (s *Sources) UnmarshalJSON(b []byte) error {
	var names []string
	if err := json.Unmarshal(b, &names); err != nil {
		return err
	}
	v, err := ParseSources(names)
	if err != nil {
		return err
	}
	*s = v
	return nil
}

// CreditRule builds the credit of a tile from the sources of its buildings.
type CreditRule struct {
	// Extra are credit parts added after the building credits, in the order
	// given. Each must pass CheckCreditPart.
	Extra []string
}

// Credit returns the credit of a tile whose buildings come from s: the
// OpenStreetMap part if present, "Overture Maps Foundation", the other
// sources' parts in table order, "Buildings: ODbL", then the extra credits,
// joined with "; ". The result depends only on s and r.
func (r CreditRule) Credit(s Sources) string {
	parts := make([]string, 0, len(creditTable)+2+len(r.Extra))
	if s&1 != 0 {
		parts = append(parts, creditTable[0].credit)
	}
	parts = append(parts, overtureCredit)
	for i := 1; i < len(creditTable); i++ {
		if s&(1<<i) != 0 {
			parts = append(parts, creditTable[i].credit)
		}
	}
	parts = append(parts, odblCredit)
	parts = append(parts, r.Extra...)
	return strings.Join(parts, "; ")
}

// CheckCreditPart reports whether part can be one credit part: non-empty,
// without leading or trailing white space, free of ";" (the separator), and
// printable on one line.
func CheckCreditPart(part string) error {
	if strings.TrimSpace(part) == "" {
		return fmt.Errorf("worldtiles: credit part %q is empty", part)
	}
	if strings.TrimSpace(part) != part {
		return fmt.Errorf("worldtiles: credit part %q has leading or trailing white space", part)
	}
	if strings.Contains(part, ";") {
		return fmt.Errorf("worldtiles: credit part %q contains %q, the separator between credit parts", part, ";")
	}
	if !utf8.ValidString(part) {
		return fmt.Errorf("worldtiles: credit part %q is not valid UTF-8", part)
	}
	for _, r := range part {
		if !unicode.IsPrint(r) {
			return fmt.Errorf("worldtiles: credit part %q contains a character that is not printable on one line (%U)", part, r)
		}
	}
	return nil
}
