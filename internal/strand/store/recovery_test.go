package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
)

// A proxy can stop a sequence exactly at a command boundary. Successful
// commands still run against the real embedded bd fixture.
func intercept(t *testing.T, s *Store, script string) *Store {
	t.Helper()
	p := filepath.Join(t.TempDir(), "bd")
	body := fmt.Sprintf("#!/bin/sh\nset -eu\nreal=%q\n%s\nexec \"$real\" \"$@\"\n", s.bd, script)
	if err := os.WriteFile(p, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	proxy := *s
	proxy.bd = p
	return &proxy
}

func TestInterrupted(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := generate(t, "wg")
	s := f.open()
	v := read(t, s)
	if len(v.Nodes) != 0 || v.ProjectID == "" {
		t.Fatal(v)
	}
	root, err := s.Create(ctx, v.Revision, NewIssue{Title: "Root", Controller: &Controller{GraphID: "root"}})
	if err != nil {
		t.Fatal(err)
	}
	v = read(t, s)

	// Intent was synced, but the first command never reached bd.
	stopped := intercept(t, s, `if test -e .beads/strand-pending.lock; then exit 71; fi`)
	if err = stopped.Update(ctx, v.Revision, root, Edit{Title: ptr("never")}); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if _, err = s.Read(ctx); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if err = s.Update(ctx, v.Revision, root, Edit{Title: ptr("overwrite")}); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	result, err := f.open().Recover(ctx)
	if err != nil || result.Ref != root || result.Applied {
		t.Fatal(result, err)
	}
	if read(t, s).Revision != v.Revision {
		t.Fatal("replayed before-state")
	}

	// A new issue is durable, and the native edge transaction hasn't run.
	between := intercept(t, s, `case " $* " in *" batch "*) exit 72;; esac`)
	child, err := between.Create(ctx, v.Revision, NewIssue{Title: "Child", Parent: &root})
	if !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	if strings.Contains(f.run("--readonly", "show", child.Bead), `"parent":`) {
		t.Fatal("expected interrupted create")
	}
	// Keep a copy at the interruption point for the conflicting recovery case.
	conflict := f.copy()
	cold := f.open()
	result, err = cold.Recover(ctx)
	if err != nil || !result.Applied || result.Ref != child {
		t.Fatal(result, err)
	}
	if again, err := cold.Recover(ctx); err != nil || again != (Recovery{}) {
		t.Fatal(again, err)
	}
	v = read(t, cold)
	if len(v.Nodes) != 2 || node(t, v, child.Bead).Parent != root.Bead {
		t.Fatal("missing edge or duplicate create")
	}
	conflict.run("update", child.Bead, "--title=external")
	if _, err = conflict.open().Recover(ctx); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if got := conflict.run("--readonly", "show", child.Bead); !strings.Contains(got, "external") || strings.Contains(got, `"parent":`) {
		t.Fatal(got)
	}
	if _, err = conflict.open().Read(ctx); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}

	// bd completed the field update but read-back was unavailable.
	lost := intercept(t, s, `case " $* " in *" list "*) if test -e .beads/strand-pending.lock; then exit 73; fi;; esac`)
	if err = lost.Update(ctx, v.Revision, child, Edit{Title: ptr("after")}); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	result, err = f.open().Recover(ctx)
	if err != nil || !result.Applied || result.Ref != child {
		t.Fatal(result, err)
	}
	if got := node(t, read(t, s), child.Bead); got.Title != "after" || got.Parent != root.Bead {
		t.Fatal(got)
	}
}

func TestInterleavedWriters(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := generate(t, "wg")
	f.run("create", "--id=wg-a", "--title=Original")
	s := f.open()
	v := read(t, s)
	r := ref(t, v, "wg-a")
	// Write outside Strand after its second list but before bd update.
	racing := intercept(t, s, `case " $* " in *" update "*)
	"$real" --sandbox --json update wg-a --title=won >/dev/null
	;; esac`)
	if err := racing.Update(ctx, v.Revision, r, Edit{Title: ptr("lost")}); !errors.Is(err, ErrStale) {
		t.Fatalf("native revision guard: %v", err)
	}
	v = read(t, s)
	if node(t, v, r.Bead).Title != "won" {
		t.Fatal("stale write won")
	}

	// Two independent handles, one revision. Exactly one may succeed.
	results := make(chan error, 2)
	for i, handle := range []*Store{s, f.open()} {
		go func() { results <- handle.Claim(ctx, v.Revision, r, fmt.Sprintf("worker-%d", i), nil) }()
	}
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, ErrStale) || b == nil && errors.Is(a, ErrStale)) {
		t.Fatalf("writers: %v / %v", a, b)
	}
	if n := node(t, read(t, s), r.Bead); n.Status != "in_progress" || !strings.HasPrefix(n.Assignee, "worker-") || n.Title != "won" {
		t.Fatalf("claim read-back: %+v", n)
	}
}

func TestReadRetriesAndIsolation(t *testing.T) {
	ctx := t.Context()
	f := generate(t, "gt")
	f.run("create", "--id=gt-card", "--title=Before")
	for _, k := range []string{"BEADS_DIR", "BEADS_DB", "BEADS_DOLT_PASSWORD", "BEADS_HTTP_TOKEN", "GT_ROOT", "GIT_DIR", "SSH_AUTH_SOCK", "GITHUB_TOKEN"} {
		t.Setenv(k, "do-not-forward")
	}
	s := f.open()
	racing := intercept(t, s, `
if env | grep -q do-not-forward; then exit 78; fi
test "$HOME" = "$DOLT_ROOT_PATH"
case " $* " in *" ready "*)
	if test ! -f changed; then
		"$real" --sandbox --json update gt-card --status=closed >/dev/null
		touch changed
	fi
	;; esac`)
	v := read(t, racing)
	n := node(t, v, "gt-card")
	if n.Status != "closed" || *n.BDReady || v.Revision != read(t, s).Revision {
		t.Fatal(n)
	}
	if _, err := v.Ref("card"); err == nil {
		t.Fatal("short ref")
	}
	if err := s.Update(ctx, v.Revision, strand.BeadRef{Project: v.ProjectID, Bead: "card"}, Edit{Title: ptr("partial")}); err == nil {
		t.Fatal("partial ID accepted")
	}
	if err := os.WriteFile(s.path("redirect"), []byte("elsewhere"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Read(ctx); !errors.Is(err, ErrProject) {
		t.Fatal(err)
	}
}
