package pyramid

import (
	"testing"
	"testing/fstest"
)

// FuzzProvenance feeds arbitrary bytes to the provenance reader and to a
// check of files that are not there. Wrong input is an error, never a
// panic, and a record that parses must survive being written back.
func FuzzProvenance(f *testing.F) {
	f.Add([]byte(`{"version":1,"tool":"ntmaps/dev","plan":{"focus":{"lat":1,"lon":2,"min_zoom":0,"max_zoom":1}},"sources":[{"name":"a","role":"primary","supplied":{"tiles":5,"per_zoom":[{"zoom":0,"tiles":1},{"zoom":1,"tiles":4}]}}],"tiles":{"tiles":5,"per_zoom":[{"zoom":0,"tiles":1},{"zoom":1,"tiles":4}]},"outputs":[{"role":"archive","file":"a.pmtiles","bytes":3,"sha256":"039058c6f2c0cb492c533b0a4d14ef77cc0f78abccced5287d84a1a2011cfb81","format":"png","max_zoom":1,"tiles":5}]}`))
	f.Add([]byte(`{"version":1,"plan":{"boxes":[{"south":-1,"west":170,"north":1,"east":-170,"min_zoom":0,"max_zoom":2}],"max_tiles":9}}`))
	f.Add([]byte(`{"version":1,"plan":{"focus":{"max_zoom":24,"span":1024}},"outputs":[{"role":"archive","file":"../x"}]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`[`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<16 {
			return
		}
		p, err := ParseProvenance(data)
		if err == nil {
			again, err := p.Marshal()
			if err != nil {
				t.Fatalf("marshal a parsed record: %v", err)
			}
			if _, err := ParseProvenance(again); err != nil {
				t.Fatalf("a written record does not parse: %v", err)
			}
		}
		if err == nil && p.Plan.upper() > 4096 {
			return // a check lists every tile; keep each run cheap
		}
		fsys := fstest.MapFS{"p.json": {Data: data}, "a.pmtiles": {Data: []byte{1, 2, 3}}}
		_, _ = CheckFS(fsys, "p.json")
	})
}
