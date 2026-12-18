package worldtiles

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCreditTable(t *testing.T) {
	if len(creditTable) != 8 {
		t.Fatalf("credit table has %d rows, want 8", len(creditTable))
	}
	for i, row := range creditTable {
		s, err := ParseSources([]string{row.dataset})
		if err != nil {
			t.Fatalf("row %d %q: %v", i, row.dataset, err)
		}
		if s != Sources(1)<<i {
			t.Errorf("row %d %q parses to %#b, want bit %d", i, row.dataset, s, i)
		}
		if names := s.Names(); len(names) != 1 || names[0] != row.dataset {
			t.Errorf("row %d names %q, want [%q]", i, names, row.dataset)
		}
		if err := CheckCreditPart(row.credit); err != nil {
			t.Errorf("row %d credit part: %v", i, err)
		}
	}
	if s, err := ParseSources(nil); err != nil || s != 0 {
		t.Errorf("ParseSources(nil) = %v, %v; want 0, nil", s, err)
	}
	_, err := ParseSources([]string{"Survey"})
	if err == nil || !strings.Contains(err.Error(), `"Survey"`) || !strings.Contains(err.Error(), "docs.overturemaps.org/attribution") {
		t.Errorf("ParseSources(Survey) error = %v", err)
	}
}

func TestCreditText(t *testing.T) {
	got := CreditRule{Extra: []string{"Roof colours: USDA NAIP"}}.Credit(OSM | Microsoft)
	want := "© OpenStreetMap contributors; Overture Maps Foundation; Global ML Building Footprints, licensed by Microsoft under ODbL; Buildings: ODbL; Roof colours: USDA NAIP"
	if got != want {
		t.Errorf("OSM|Microsoft = %q, want %q", got, want)
	}
	got = CreditRule{}.Credit(Google)
	want = "Overture Maps Foundation; Google Open Buildings (CC BY 4.0); Buildings: ODbL"
	if got != want {
		t.Errorf("Google = %q, want %q", got, want)
	}
	lower48 := OSM | Microsoft | Google | Esri | USGS | Vancouver
	got = CreditRule{Extra: []string{"Roof colours: USDA NAIP", "Elevation: © Mapterhorn (mapterhorn.com/attribution)"}}.Credit(lower48)
	want = "© OpenStreetMap contributors; Overture Maps Foundation; Global ML Building Footprints, licensed by Microsoft under ODbL; Google Open Buildings (CC BY 4.0); Esri Community Maps contributors (CC BY 4.0); USGS 3D Elevation Program; Contains information licensed under the Open Government Licence – Vancouver from the City of Vancouver, BC, Canada; Buildings: ODbL; Roof colours: USDA NAIP; Elevation: © Mapterhorn (mapterhorn.com/attribution)"
	if got != want {
		t.Errorf("lower 48 = %q, want %q", got, want)
	}
	if got := (CreditRule{}).Credit(0); got != "Overture Maps Foundation; Buildings: ODbL" {
		t.Errorf("empty set = %q", got)
	}
}

// TestCreditAllSources pins every row of the table: the dataset names and
// the credit with all eight sources, both written out literally.
func TestCreditAllSources(t *testing.T) {
	wantDatasets := []string{
		"OpenStreetMap",
		"Microsoft ML Buildings",
		"Google Open Buildings",
		"Esri Community Maps",
		"USGS Lidar",
		"doi:10.5281/zenodo.8174931",
		"Instituto Geográfico Nacional (España)",
		"City of Vancouver",
	}
	if len(creditTable) != len(wantDatasets) {
		t.Fatalf("credit table has %d rows, want %d", len(creditTable), len(wantDatasets))
	}
	for i, want := range wantDatasets {
		if creditTable[i].dataset != want {
			t.Errorf("row %d dataset %q, want %q", i, creditTable[i].dataset, want)
		}
	}
	all := OSM | Microsoft | Google | Esri | USGS | Shi | IGN | Vancouver
	if all != 1<<8-1 {
		t.Fatalf("the eight bits are %#b", all)
	}
	got := CreditRule{}.Credit(all)
	want := "© OpenStreetMap contributors; Overture Maps Foundation; " +
		"Global ML Building Footprints, licensed by Microsoft under ODbL; " +
		"Google Open Buildings (CC BY 4.0); " +
		"Esri Community Maps contributors (CC BY 4.0); " +
		"USGS 3D Elevation Program; " +
		"Qian Shi et al., A First High-quality Vector Data of Buildings in East Asian Countries Based on a Comprehensive Large-scale Mapping Framework (doi:10.5281/zenodo.8174931, CC BY 4.0); " +
		"Work derived from BTN 2024 ign.es (CC BY 4.0); " +
		"Contains information licensed under the Open Government Licence – Vancouver from the City of Vancouver, BC, Canada; " +
		"Buildings: ODbL"
	if got != want {
		t.Errorf("all eight sources:\n got %q\nwant %q", got, want)
	}
}

func TestSourcesJSON(t *testing.T) {
	b, err := json.Marshal(OSM | Vancouver)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `["OpenStreetMap","City of Vancouver"]` {
		t.Errorf("marshal = %s", b)
	}
	var s Sources
	if err := json.Unmarshal(b, &s); err != nil || s != OSM|Vancouver {
		t.Errorf("unmarshal = %v, %v", s, err)
	}
	if b, _ := json.Marshal(Sources(0)); string(b) != `[]` {
		t.Errorf("marshal empty = %s", b)
	}
	if err := json.Unmarshal([]byte(`["OpenStreetMap","Survey"]`), &s); err == nil || !strings.Contains(err.Error(), "Survey") {
		t.Errorf("unknown name error = %v", err)
	}
}

func TestCheckCreditPart(t *testing.T) {
	for _, bad := range []string{"a; b", "  ", "", "a\nb", "a\x1bb", "a\xffb", " a", "a ", "\ta", "a\u00a0", "\u2003a"} {
		if err := CheckCreditPart(bad); err == nil {
			t.Errorf("CheckCreditPart(%q) = nil, want error", bad)
		}
	}
	if err := CheckCreditPart("Roof colours: USDA NAIP"); err != nil {
		t.Errorf("good part: %v", err)
	}
}
