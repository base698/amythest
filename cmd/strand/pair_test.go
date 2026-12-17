package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/review"
)

func TestPairCLI(t *testing.T) {
	folder := t.TempDir()
	catalog := filepath.Join(folder, "catalog.json")
	if err := os.WriteFile(catalog, []byte(`{
		"graphs":{"a":{"project_id":"a","nodes":[{"id":"g","issue_type":"epic"},{"id":"i","parent":"g"}]}},
		"spaces":[{"space":{"machine":"desk","id":"s"},"online":true},{"space":{"machine":"second","id":"s"},"online":true}]
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(folder, "private")
	args := []string{"--json", "pair", "--dir", dir, "--machine", "desk", "--space", "s"}
	var out bytes.Buffer
	actor := review.Actor{}
	do := func(op, rev string, offline bool, extra ...string) error {
		all := append([]string{}, args...)
		all = append(all, op)
		if !offline {
			all = append(all, "--catalog", catalog)
		}
		if rev != "" {
			all = append(all, "--project", "a", "--graph", "g", "--if-revision", rev)
		}
		out.Reset()
		return runPair(append(all, extra...), strings.NewReader("notes\n"), &out, actor)
	}
	var v pairing.View
	read := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		v = pairing.View{}
		if err = json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
	}
	read(do("list", "", false))
	if v.Revision != "0" || len(v.Graphs) != 1 {
		t.Fatal(v)
	}
	read(do("select", v.Revision, false, "--bead", "i"))
	if err := do("pin", "0", false); !errors.Is(err, pairing.ErrStale) {
		t.Fatal(err)
	}
	read(do("pin", v.Revision, false))
	read(do("prefer", v.Revision, false))
	if !v.Graphs[0].Pinned || !v.Graphs[0].Launch {
		t.Fatal(v)
	}
	read(do("save", v.Revision, true, "--bead", "i"))
	read(do("list", "", false))
	if v.Current.Draft != "notes\n" {
		t.Fatal(v)
	}
	once := []string{"--bead", "i", "--once-space", "s", "--once-machine", "second"}
	if err := do("plan", v.Revision, false, once...); !errors.Is(err, review.ErrHumanRequired) {
		t.Fatal(err)
	}
	if err := do("plan", v.Revision, false, append(once, "--verified-human")...); err == nil {
		t.Fatal("self-authorized override")
	}
	actor = review.Actor{ID: "owner", VerifiedHuman: true}
	for _, test := range []struct {
		args []string
		want string
	}{{once, "second"}, {[]string{"--bead", "i"}, "desk"}} {
		if err := do("plan", v.Revision, false, test.args...); err != nil {
			t.Fatal(err)
		}
		var p pairing.Preview
		if err := json.Unmarshal(out.Bytes(), &p); err != nil || p.Route.Space.Machine != test.want {
			t.Fatal(p, err)
		}
	}
	for _, bad := range [][]string{{"--graph", "override"}, {"--once-space", "s"}, {"--bead", "i"}, {"--here"}, {"--machine", "new"}} {
		if err := do("unpair", v.Revision, true, bad...); err == nil {
			t.Fatal(bad)
		}
	}
	read(do("unpair", v.Revision, true))
	if v.Current != nil || len(v.Graphs) != 0 {
		t.Fatal(v)
	}
	read(do("select", v.Revision, false))
	if v.Current.Bead.Bead != "i" || v.Current.Draft != "notes\n" || v.Graphs[0].Pinned || v.Graphs[0].Launch {
		t.Fatal(v)
	}
}

func TestPairCatalogRejectsFalseIdentity(t *testing.T) {
	file := filepath.Join(t.TempDir(), "world")
	for _, bad := range []string{
		`{"graphs":{"a":{"project_id":"b","nodes":[]}},"spaces":[]}`,
		`{"graphs":{},"spaces":[{"space":{"machine":"m","id":"s"}},{"space":{"machine":"m","id":"s"}}]}`,
		`{"graphs":{"a":{"project_id":"a","nodes":[{"id":"same"},{"id":"same"}]}},"spaces":[]}`,
		`{"graphs":{},"spaces":[],"verified_human":true}`,
	} {
		if err := os.WriteFile(file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := pairWorld(file); err == nil {
			t.Fatal(bad)
		}
	}
}
