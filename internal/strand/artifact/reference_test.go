package artifact

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

func TestReferenceRoundTrip(t *testing.T) {
	// Only record metadata goes back to workgraph. The bundle can move
	// independently of the original absolute paths and vault layout.
	for _, tc := range []struct{ kind, record string }{
		{"vault index", `{"sha256":"` + abcHash + `","stat":[7,18446744073709551615,3,1700000000123456789,1700000000123456790]}`},
		{"materialized input", `{"target":"/fixture/vault/files/original/a.mp4","title":"test","originalTarget":"/original/a.mp4","savedTarget":"/fixture/vault/objects/` + abcHash + `/a.mp4","size":3,"oid":"` + abcOID + `","extra":{"id":9007199254740993}}`},
		{"media", `{"target":"/original/a.mp4","title":"Scene α","graphs":["g","child"],"size":3,"oid":"` + abcOID + `","restored":"` + abcHash + `/a.mp4"}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			p, origin, err := ImportReference([]byte(tc.record), "video/a.mp4", "Ada")
			if err != nil {
				t.Fatal(err)
			}
			if p.OID != abcOID || p.Size != 3 || p.Path != "video/a.mp4" || p.Author != "Ada" {
				t.Fatalf("bad pin %+v", p)
			}
			m := Manifest{Version: Version, Graph: "g", Artifacts: []Pointer{p}, Inputs: []string{p.Path}}
			portable := roundTrip(t, m)
			data, err := json.Marshal(portable)
			if err != nil {
				t.Fatal(err)
			}
			for _, local := range []string{"/fixture", "/original", "restored", "stat", "target", "extra"} {
				if bytes.Contains(data, []byte(local)) {
					t.Fatalf("leaked %s in %s", local, data)
				}
			}
			got, err := origin.Export(portable.Artifacts[0])
			if err != nil {
				t.Fatal(err)
			}
			var a, b map[string]json.RawMessage
			if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(tc.record), &b) != nil || !reflect.DeepEqual(a, b) {
				t.Fatalf("got %s, want %s", got, tc.record)
			}
			p.OID = emptyOID
			if _, err := origin.Export(p); err == nil {
				t.Fatal("export attached stale metadata to changed bytes")
			}
		})
	}
}

func TestRejectCorruptReferences(t *testing.T) {
	for _, record := range []string{
		`{"sha256":"abc","stat":[0,1,3,4,5]}`,
		`{"sha256":"` + abcHash + `","stat":[0,1,3]}`,
		`{"sha256":"` + abcHash + `","stat":[0,1,-3,4,5]}`,
		`{"sha256":"` + abcHash + `","stat":[0,1,null,4,5]}`,
		`{"sha256":"` + abcHash + `","stat":[0,1,3,4,5],"oid":"` + abcOID + `"}`,
		`{"target":"/fixture/a.mp4","title":"unavailable","graphs":["g"]}`,
		`{"target":"/fixture/a.mp4","oid":"` + abcOID + `"}`,
		`{"target":"/fixture/a.mp4","oid":"` + abcOID + `","size":null}`,
		`{"target":"/fixture/a.mp4","oid":"` + abcOID + `","size":-1}`,
		`{"target":"/fixture/a.mp4","oid":"` + abcOID + `","size":1,"size":3}`,
		`{"target":"/fixture/a.mp4","oid":"` + abcHash + `","size":3}`,
		`{"oid":"` + abcOID + `","size":3}`,
	} {
		if _, _, err := ImportReference([]byte(record), "video/a.mp4", "Ada"); err == nil {
			t.Errorf("accepted %s", record)
		}
	}
}
