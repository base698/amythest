package artifact

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	abcHash  = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	abcOID   = "sha256:" + abcHash
	emptyOID = "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

func sample() Manifest {
	return Manifest{
		Version: Version, Graph: "g", Bead: "task",
		Artifacts: []Pointer{
			{Path: "review/index.html", OID: abcOID, Size: 3, Author: "Ada", Assets: []string{"img/plot.png"}},
			{Path: "review/img/plot.png", OID: emptyOID, Size: 0, Author: "Bo"},
		},
		Inputs: []string{"review/index.html"},
		Stores: map[string]string{"origin": "https://objects.invalid/example", "backup": "s3://bucket/strand"},
	}
}

func roundTrip(t *testing.T, m Manifest) Manifest {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Manifest
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(m, decoded) {
		t.Fatalf("round trip: got %+v, want %+v", decoded, m)
	}
	return decoded
}

func TestManifestRoundTripAndSelection(t *testing.T) {
	m := sample()
	m.Artifacts[1].Assets = []string{"caption.txt"}
	for _, name := range []string{"review/img/caption.txt", "review/readme.txt", "draft.md"} {
		m.Artifacts = append(m.Artifacts, Pointer{Path: name, OID: abcOID, Size: 3, Author: "Ada"})
	}
	m.Artifacts[3].Assets = []string{"img/plot.png"}
	m.Inputs = []string{"review/readme.txt", "review/index.html"}
	decoded := roundTrip(t, m)
	got, err := decoded.Selected()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, p := range got {
		paths = append(paths, p.Path)
	}
	want := []string{"review/readme.txt", "review/index.html", "review/img/plot.png", "review/img/caption.txt"}
	if !slices.Equal(paths, want) {
		t.Fatalf("selected %v, want %v", paths, want)
	}
	got[0].Assets[0] = "other.png"
	if decoded.Artifacts[3].Assets[0] != "img/plot.png" {
		t.Fatal("selection shares mutable assets with manifest")
	}
	m.Inputs = []string{}
	if got, err := roundTrip(t, m).Selected(); err != nil || len(got) != 0 {
		t.Fatalf("empty selection gave %v, %v", got, err)
	}
	roundTrip(t, Manifest{Version: Version, Artifacts: []Pointer{}, Inputs: []string{}})
}

func TestInvalidManifest(t *testing.T) {
	for name, mutate := range map[string]func(*Manifest){
		"version":           func(m *Manifest) { m.Version++ },
		"blank graph":       func(m *Manifest) { m.Graph = " " },
		"invalid bead":      func(m *Manifest) { m.Bead = "a\nb" },
		"omitted inputs":    func(m *Manifest) { m.Inputs = nil },
		"omitted artifacts": func(m *Manifest) { m.Artifacts = nil },
		"missing oid":       func(m *Manifest) { m.Artifacts[0].OID = "" },
		"uppercase":         func(m *Manifest) { m.Artifacts[0].OID = strings.ToUpper(abcOID) },
		"bad hex":           func(m *Manifest) { m.Artifacts[0].OID = abcOID[:70] + "g" },
		"short":             func(m *Manifest) { m.Artifacts[0].OID = abcOID[:70] },
		"negative size":     func(m *Manifest) { m.Artifacts[1].Size = -1 },
		"blank author":      func(m *Manifest) { m.Artifacts[0].Author = "  " },
		"duplicate pointer": func(m *Manifest) { m.Artifacts = append(m.Artifacts, m.Artifacts[1]) },
		"duplicate path": func(m *Manifest) {
			m.Artifacts = append(m.Artifacts, Pointer{Path: m.Artifacts[1].Path, OID: abcOID, Size: 3, Author: "Bo"})
		},
		"size conflict": func(m *Manifest) { m.Artifacts[1].OID = abcOID },
		"file as directory": func(m *Manifest) {
			m.Artifacts = append(m.Artifacts, Pointer{Path: "review", OID: abcOID, Size: 3, Author: "Ada"})
		},
		"missing asset":    func(m *Manifest) { m.Artifacts[0].Assets = []string{"missing"} },
		"duplicate asset":  func(m *Manifest) { m.Artifacts[0].Assets = []string{"img/plot.png", "img/plot.png"} },
		"self asset":       func(m *Manifest) { m.Artifacts[0].Assets = []string{"index.html"} },
		"missing input":    func(m *Manifest) { m.Inputs = []string{"missing"} },
		"duplicate input":  func(m *Manifest) { m.Inputs = append(m.Inputs, m.Inputs[0]) },
		"remote name":      func(m *Manifest) { m.Stores[""] = "s3://bucket" },
		"ambiguous remote": func(m *Manifest) { m.Stores["ORIGIN"] = "s3://bucket" },
		"relative store":   func(m *Manifest) { m.Stores["origin"] = "../data" },
		"credentials":      func(m *Manifest) { m.Stores["origin"] = "https://user:secret@host.invalid" },
		"query":            func(m *Manifest) { m.Stores["origin"] = "https://host.invalid/?key=secret" },
	} {
		t.Run(name, func(t *testing.T) {
			m := sample()
			mutate(&m)
			if err := m.Validate(); err == nil {
				t.Fatal("accepted invalid manifest")
			}
			if _, err := json.Marshal(m); err == nil {
				t.Fatal("encoded invalid manifest")
			}
			if _, err := m.Selected(); err == nil {
				t.Fatal("selected invalid manifest")
			}
		})
	}
}

func TestInvalidWireData(t *testing.T) {
	data, err := json.Marshal(sample())
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{`"size":0,`, ``},
		{`"size":0`, `"size":null`},
		{`"size":0`, `"size":0.5`},
		{`"size":0`, `"size":9223372036854775808`},
		{`"size":0`, `"size":1,"size":0`},
		{`"path":`, `"Path":"other","path":`},
		{`"inputs":`, `"inputs":[],"inputs":`},
		{`"author":`, `"target":"/tmp","author":`},
		{`"version":`, `"extra":true,"version":`},
		{"Ada", "\xff"},
	} {
		corrupt := strings.Replace(string(data), change[0], change[1], 1)
		m := sample()
		if err := json.Unmarshal([]byte(corrupt), &m); err == nil {
			t.Errorf("accepted replacement %q", change)
		}
		if !reflect.DeepEqual(m, sample()) {
			t.Fatal("failed decode changed existing manifest")
		}
	}
}
