package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
)

func TestServerHelp(t *testing.T) {
	for _, args := range [][]string{{"server", "--help"}, {"server", "new", "-h"}} {
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), "amy strand new") {
			t.Fatalf("help %v: %v, %s", args, err, out.String())
		}
	}
}

func TestRunnerDispatch(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{{"--help"}, {"runner", "--help"}} {
		out.Reset()
		if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), runnerUsage) {
			t.Fatalf("help %v: %v, %s", args, err, out.String())
		}
	}
	args := []string{"runner", "sweep", "--dir", t.TempDir()}
	if err := run(t.Context(), args, &out); err == nil {
		t.Fatal("sweep accepted an unconfigured project")
	}
}

func TestPairDispatch(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{{"--help"}, {"pair", "--help"}} {
		out.Reset()
		if err := run(t.Context(), args, &out); err != nil || !strings.Contains(out.String(), pairUsage) {
			t.Fatalf("help %v: %v, %s", args, err, out.String())
		}
	}
	out.Reset()
	dir := filepath.Join(t.TempDir(), "private")
	args := []string{"--json", "pair", "list", "--machine", "desk", "--space", "studio", "--dir", dir}
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatal(err)
	}
	var result struct{ Revision string }
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Revision != "0" {
		t.Fatalf("unexpected initial picker state: %v, %s", err, out.String())
	}
}

func TestInspect(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".beads"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".beads/metadata.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	// A native candidate still needs a handoff check, and another open issue
	// must stay out of the result set if the database left it out of bd ready.
	script := `#!/bin/sh
case "$4" in
  list) echo '[{"id":"outer","issue_type":"epic","metadata":{"workgraph":{"id":"outer","flows":[{"from":"workgraph:x","to":"workgraph:plan","gate":"approval"}]}}},{"id":"wg-plan","parent":"outer","title":"Plan","issue_type":"epic","metadata":{"workgraph":{"id":"plan","flows":[{"from":"workgraph:design","to":"claude:1","gate":"approval"}]}}},{"id":"wg-child","issue_type":"task","title":"Work","status":"open","parent":"wg-plan","metadata":{"workgraph":{"member":{"id":"claude:1","provider":"Claude"}}}},{"id":"wg-other","issue_type":"task","status":"open","parent":"wg-plan"}]' ;;
  ready) echo '[{"id":"wg-plan"},{"id":"wg-child"}]' ;;
  *) exit 1 ;;
esac`
	if err := os.WriteFile(filepath.Join(dir, "bd"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--repo", dir, "ready", "plan", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var g strand.Graph
	if err := json.Unmarshal(out.Bytes(), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 1 || g.Nodes[0].ID != "wg-child" || !*g.Nodes[0].BDReady || len(g.Nodes[0].Handoffs) != 1 || len(g.Nodes[0].HandoffWarnings) != 1 {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := run(t.Context(), []string{"ready", "--repo", dir, "wg-child"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "handoff warning (unresolved entry on wg-plan)") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := run(t.Context(), []string{"show", "--repo", dir, "wg-child"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Native bd ready: true", "Check handoff from workgraph:design (approval)", "Member: claude:1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s in %s", want, out.String())
		}
	}
}

func TestSnapshotOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "issues.jsonl")
	if err := os.WriteFile(path, []byte(`{"id":"x","issue_type":"epic"}
{"id":"a","parent":"x","issue_type":"task","status":"closed","title":"Finished"}
{"id":"b","issue_type":"task","status":"open","title":"Independent"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), []string{"tasks", "x", "--snapshot", path}, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "a  task  [closed]  Finished\n" {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"ready", "--snapshot", path}, {"graph"}, {"show", "--snapshot", path}, {"graph", "--repo", "a", "--snapshot", path}, {"tasks", "--snapshot", path, "unknown"}} {
		if err := run(t.Context(), args, &out); err == nil {
			t.Errorf("unexpected success %v", args)
		}
	}
}

func TestStatusChecksWholeGraphAndDoesNotApprove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "issues.jsonl")
	input := `{"id":"root","issue_type":"epic","status":"open","metadata":{"workgraph":{"id":"r","flows":[{"from":"workgraph:other","to":"workgraph:team","entry":"b","gate":"approval"}]}}}
{"id":"s","issue_type":"epic","parent":"root","status":"open","metadata":{"workgraph":{"id":"other"}}}
{"id":"a","issue_type":"task","parent":"s","status":"closed"}
{"id":"team","issue_type":"epic","parent":"root","status":"open","metadata":{"workgraph":{"id":"team"}}}
{"id":"b","issue_type":"task","parent":"team","title":"Ship","status":"open","dependencies":[{"depends_on_id":"a","type":"blocks"}]}`
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"status", "team", "--snapshot", path}
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[ready, blocked]") || !strings.Contains(out.String(), "handoff workgraph:other") || strings.Contains(out.String(), "prerequisite a") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := run(t.Context(), append(args, "--json"), &out); err != nil {
		t.Fatal(err)
	}
	var g struct {
		Nodes []struct {
			ID        string
			Readiness strand.Readiness
		}
	}
	if err := json.Unmarshal(out.Bytes(), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 1 || g.Nodes[0].ID != "b" || !g.Nodes[0].Readiness.Blocked || g.Nodes[0].Readiness.Claimable {
		t.Fatal(out.String())
	}
}
