package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

// No checkout, credentials, user config, or Beads routing from the caller.
// bd init creates its own repository inside the temporary directory.
func fixture(t *testing.T) (string, func(...string) []byte) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires bd 1.4")
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("bd unavailable")
	}
	repo, home := t.TempDir(), t.TempDir()
	native := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), bd, append([]string{"--sandbox", "--json"}, args...)...)
		cmd.Dir = repo
		cmd.Env = []string{
			"HOME=" + home, "XDG_CONFIG_HOME=" + home, "DOLT_ROOT_PATH=" + home,
			"TMPDIR=" + os.TempDir(), "PATH=" + os.Getenv("PATH"),
			"GIT_CEILING_DIRECTORIES=" + filepath.Dir(repo), "GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
			"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1",
			"BD_NON_INTERACTIVE=1", "DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1",
			"DOLT_DISABLE_EVENT_FLUSH=1", "DO_NOT_TRACK=1",
		}
		cmd.WaitDelay = 5 * time.Second
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		data, err := cmd.Output()
		if err != nil {
			t.Fatalf("bd %v: %v\n%s%s", args, err, stderr.String(), data)
		}
		return data
	}
	var info struct{ Version string }
	if err := json.Unmarshal(native("version"), &info); err != nil || !strings.HasPrefix(info.Version, "1.4.") {
		t.Skip("requires bd 1.4")
	}
	native("init", "--prefix=wg", "--non-interactive", "--skip-hooks", "--skip-agents")
	return repo, native
}

func TestLocalRoundTrip(t *testing.T) {
	repo, bd := fixture(t)
	bd("create", "--id=wg-first", "--title=Prerequisite")
	bd("create", "--id=wg-managed", "--type=epic", "--title=Managed", `--metadata={"workgraph":{"id":"alias"}}`)
	call := func(want error, dst any, args ...string) {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"--repo", repo, "--json"}, args...), &out)
		if !errors.Is(err, want) {
			t.Fatalf("%v: got %v (%s), want %v", args, err, out.String(), want)
		}
		if err != nil {
			if out.Len() != 0 || !json.Valid([]byte(err.Error())) {
				t.Fatalf("expected JSON error only, got %q, %v", out.String(), err)
			}
		} else if err := json.Unmarshal(out.Bytes(), dst); err != nil {
			t.Fatalf("%v: %s: %v", args, out.String(), err)
		}
	}
	var view store.Snapshot
	call(nil, &view, "graph")
	if view.ProjectID == "" || view.Revision == "" || len(view.Nodes) != 2 || view.Metadata != nil {
		t.Fatalf("unexpected read: %+v", view)
	}
	project := view.ProjectID
	edit := func(want error, args ...string) string {
		t.Helper()
		var r receipt
		call(want, &r, append([]string{"--project", project, "--if-revision", view.Revision}, args...)...)
		if want == nil {
			if r.Project != project || r.Operation != args[0] || !strings.HasPrefix(r.ID, "wg-") {
				t.Fatalf("bad receipt: %+v", r)
			}
			call(nil, &view, "revision")
		}
		return r.ID
	}
	start := view.Revision
	root := edit(nil, "create", "--type", "epic", "--title", "Root")
	call(store.ErrStale, nil, "create", "Stale", "--project", project, "--if-revision", start)
	call(store.ErrProject, nil, "create", "Wrong", "--project", "different", "--if-revision", view.Revision)
	edit(errHeld, "create", "Managed child", "--parent", "wg-managed")
	task := edit(nil, "create", "Test", "--description", "Old", "--priority", "3")
	edit(nil, "nest", task, root)
	edit(nil, "update", task, "--description=", "--priority", "0", "--acceptance", "Checked", "--title", "Updated")
	edit(nil, "link", task, "wg-first", "--type", "blocks")
	var status struct {
		Revision string
		Nodes    []struct {
			ID        string
			Readiness strand.Readiness
		}
	}
	call(nil, &status, "status", root)
	if status.Revision != view.Revision || len(status.Nodes) != 1 || status.Nodes[0].ID != task || !status.Nodes[0].Readiness.Blocked {
		t.Fatalf("status: %+v", status)
	}
	edit(errHeld, "close", task)
	edit(nil, "close", "wg-first")
	var ready store.Snapshot
	call(nil, &ready, "ready", root)
	if ready.Revision != view.Revision || len(ready.Nodes) != 1 || ready.Nodes[0].ID != task {
		t.Fatalf("ready: %+v", ready)
	}
	edit(nil, "close", task)
	verify := func(want string) {
		t.Helper()
		var rows []strand.Node
		if err := json.Unmarshal(bd("--readonly", "list", "--all", "--limit", "0"), &rows); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(rows, func(n strand.Node) bool { return n.ID == task })
		if len(rows) != 4 || i == -1 {
			t.Fatalf("unexpected bd list: %+v", rows)
		}
		n := rows[i]
		if n.Title != "Updated" || n.Priority != 0 || n.Description != "" || n.Acceptance != "Checked" ||
			n.Parent != root || n.Status != want || !slices.Contains(n.Dependencies, strand.Dependency{Target: "wg-first", Type: "blocks"}) {
			t.Fatalf("bd did not see %s: %+v", want, n)
		}
	}
	verify("closed")
	edit(nil, "reopen", task)
	verify("open")

	// Interrupt only the edge transaction of a real create. Subsequent
	// invocations must see the pending journal and recover the same bead.
	proxy := t.TempDir()
	path := os.Getenv("PATH")
	script := "#!/bin/sh\ncase \" $* \" in *' batch '*) exit 72;; esac\nPATH=${PATH#*:}; exec bd \"$@\"\n"
	if err := os.WriteFile(filepath.Join(proxy, "bd"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", proxy+string(os.PathListSeparator)+path)
	edit(store.ErrPending, "create", "Interrupted", "--parent", root)
	t.Setenv("PATH", path)
	call(store.ErrPending, nil, "graph")
	call(store.ErrProject, nil, "recover", "--project", "different")
	var r receipt
	call(nil, &r, "recover", "--project", project)
	var graph store.Snapshot
	call(nil, &graph, "query", root)
	if r.Recovery != "applied" || len(graph.Nodes) != 3 || graph.Nodes[1].ID != r.ID || graph.Nodes[1].Parent != root {
		t.Fatalf("recovery: %+v, graph: %+v", r, graph)
	}
	call(nil, &r, "recover", "--project", project)
	if r.Recovery != "none" {
		t.Fatalf("unexpected replay: %+v", r)
	}
}
