package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/base698/amythest/internal/collector/collect"
	"github.com/base698/amythest/internal/collector/hub"
	"github.com/base698/amythest/internal/work"
)

func TestRoutedHerdrAndGitHistoryReachWorkAndSearch(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(date string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.org", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.org", "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("git: %v %s", e, out)
		}
	}
	git("", "init", "-b", "main")
	git("", "remote", "add", "origin", "git@github.com:example/demo.git")
	commit := func(date, title string) { git(date, "commit", "-m", title, "--allow-empty") }
	commit("2025-04-01T23:59:59-04:00", "older")
	commit("2025-04-02T23:59:59-04:00", "Unify navigation")
	dir := t.TempDir()
	config := filepath.Join(dir, "repositories.json")
	rules, _ := json.Marshal([]map[string]string{{"path": root, "project": "Demo", "branch": "main", "since": "2025-04-02T00:00:00-04:00"}})
	if e := os.WriteFile(config, rules, 0600); e != nil {
		t.Fatal(e)
	}
	repos, e := collect.ReadRepositories(config)
	if e != nil {
		t.Fatal(e)
	}
	if repos.ProjectFor(root+"-other") != "" || repos.ProjectFor(filepath.Join(root, "src")) != "Demo" {
		t.Fatal("misrouted domain")
	}
	q, e := hub.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	if e = q.PollRepository(repos[0]); e != nil {
		t.Fatal(e)
	}
	if len(q.Snapshot().Events) != 4 {
		t.Fatal("expected one commit, not older history")
	}
	q.Close()
	q, e = hub.Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	if e = q.PollRepository(repos[0]); e != nil || len(q.Snapshot().Events) != 4 {
		t.Fatal("replayed checkpoint", e)
	}
	commit("2025-04-03T00:00:00-04:00", "Daily focus")
	if e = q.PollRepository(repos[0]); e != nil {
		t.Fatal(e)
	}
	terms := fixture(t)
	terms[4].Cwd = root
	terms[4].Labels["where"] = "Platform / Review navigation"
	terms[4].Labels["workgraph.bead"] = "wg-123"
	panes := hcPanes(terms[4:5], providerSession, false, repos)
	if len(panes) != 1 || panes[0].Project != "Demo" || panes[0].Bead != "wg-123" {
		t.Fatal(panes)
	}
	if e = q.Inventory(panes, time.Now()); e != nil {
		t.Fatal(e)
	}
	panes[0].Status = "idle"
	panes[0].Bead = "wg-456"
	if e = q.Inventory(panes, time.Now()); e != nil {
		t.Fatal(e)
	}
	snap := q.Snapshot()
	if len(snap.Jobs) != 0 || len(snap.MediaPending) != 0 {
		t.Fatal("metadata-only capture scheduled file uploads")
	}
	server, e := work.Open(work.Config{DB: filepath.Join(dir, "work.db"), MediaDir: filepath.Join(dir, "media")})
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	if _, e = server.Stream("laptop", snap.Generation); e != nil {
		t.Fatal(e)
	}
	data, e := json.Marshal(snap.Events)
	if e != nil {
		t.Fatal(e)
	}
	batch := work.Batch{Generation: snap.Generation}
	if e = json.Unmarshal(data, &batch.Events); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		if _, e = server.Ingest("laptop", batch); e != nil {
			t.Fatal(e)
		}
	}
	for _, term := range []string{"Demo navigation", "wg-123", "Daily focus", "wg-456"} {
		hits, e := server.Search(work.SearchOptions{Query: term, Project: "Demo"})
		for _, hit := range hits {
			if hit.Kind == "commit" && len(hit.Body) != 40 {
				t.Fatal("search lost commit SHA", hit)
			}
			if hit.Kind == "herdr" && hit.Body != "wg-123" {
				t.Fatal("search lost bead ID", hit)
			}
		}
		if e != nil || len(hits) != map[string]int{"Demo navigation": 2, "wg-123": 1, "Daily focus": 1, "wg-456": 0}[term] {
			t.Fatalf("%s: %v %v", term, hits, e)
		}
	}
	day, e := server.SnapshotRange("", "", "2025-04-02T00:00:00-04:00", "2025-04-03T00:00:00-04:00")
	if e != nil || len(day.Artifacts) != 1 || day.Artifacts[0].Title != "Unify navigation" || day.Artifacts[0].Project != "Demo" || day.Artifacts[0].MediaHash != "" {
		t.Fatal(day.Artifacts, e)
	}
	all, e := server.Snapshot("", "Demo")
	if e != nil || len(all.Artifacts) != 2 || len(all.Slots) != 1 || len(all.Documents) != 1 || all.Documents[0].Body != "wg-123" || all.Documents[0].Project != "Demo" || all.Slots[0].Bead != "wg-456" || all.Slots[0].Binding != nil {
		t.Fatal(all, e)
	}
}
