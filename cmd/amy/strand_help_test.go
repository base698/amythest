package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestStrandHelpIncludesAreaCreationAndSnapshotFlags(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "help"} {
		var out bytes.Buffer
		if err := runStrand([]string{arg}, &out); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"amy strand list", "amy strand new", "-revision", "-parent", "-project"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("amy strand %s missing %q", arg, want)
			}
		}
	}
}
