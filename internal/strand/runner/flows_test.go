package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/history"
)

func files(names ...string) (out []m) {
	for _, n := range names {
		out = append(out, m{"target": n, "title": n, "kind": "doc"})
	}
	return out
}

// Read "bead:target" for each input.
func list(inputs []Input) string {
	var out []string
	for _, in := range inputs {
		out = append(out, in.Source+":"+in.Target)
	}
	return strings.Join(out, " ")
}

// What an agent receives, for every way that Herdr records a selection.
func TestSelectedInputs(t *testing.T) {
	t.Parallel()
	pr := "https://github.com/o/r/pull/1"
	base := func(flows []m, imports m) []row {
		return []row{
			graph("top", "", m{"flows": flows}),
			member("early", "wg-top", m{"files": files("/early")}).as("closed"),
			member("a", "wg-top", m{"files": files("/a1", pr), "outputs": files("/a2", "/a1"), "imports": m{"early": nil}}, "early").as("closed"),
			member("b", "wg-top", m{"files": files("/b")}).as("closed"),
			graph("sub", "wg-top", m{"published": []string{"/s1", "/shared", "/root"}, "rootFiles": files("/root", "/root-draft")}),
			member("s", "wg-sub", m{"files": files("/s1", "/s2", "/shared")}).as("closed"),
			member("s-b", "wg-sub", m{"files": files("/shared")}).as("closed"),
			graph("below", "wg-sub", m{"published": []string{"/x"}}),
			member("x", "wg-below", m{"files": files("/x")}).as("closed"),
			member("task", "wg-top", m{"imports": imports, "files": files("/own")}, "a", "b"),
		}
	}
	flow := func(from string, targets any) []m {
		return []m{{"from": from, "to": "codex:task", "gate": "complete", "targets": targets}}
	}
	for _, c := range []struct {
		name    string
		flows   []m
		imports m
		want    string
	}{
		{"nothing is passed by default", nil, nil, ""},
		{"null takes one prerequisite's files", nil, m{"a": nil}, "a:/a1 a:" + pr + " a:/a2"},
		{"an empty list only waits", nil, m{"a": []string{}, "b": nil}, "b:/b"},
		{"named files", nil, m{"a": []string{"/a2"}, "b": []string{"/b"}}, "a:/a2 b:/b"},
		{"a detached file", nil, m{"a": []string{"/a2", "/old"}}, `error: "/old" matches 0`},
		{"another bead's file", nil, m{"b": []string{"/a1"}}, `error: "/a1" matches 0`},
		{"two steps back", nil, m{"early": nil}, "error: early isn't a direct prerequisite"},
		{"a workgraph passes what it published", flow("workgraph:sub", nil), nil, "wg-sub:/root s:/s1 s:/shared s-b:/shared"},
		{"one published file", flow("workgraph:sub", []string{"/s1"}), nil, "s:/s1"},
		{"an empty handoff only waits", flow("workgraph:sub", []string{}), nil, ""},
		{"an unpublished file", flow("workgraph:sub", []string{"/s2"}), nil, `error: "/s2" matches 0`},
		{"a nested workgraph's file", flow("workgraph:sub", []string{"/x"}), nil, `error: "/x" matches 0`},
		{"a session in the same workgraph", flow("codex:b", nil), m{"b": nil}, "b:/b"},
	} {
		l := newLab(t, base(c.flows, c.imports)...)
		v, err := l.runner().view(t.Context(), true)
		l.must(err)
		w, err := v.workgraph("task")
		l.must(err)
		inputs, err := v.inputs("task", &Order{Inputs: w.Imports})
		if want, fails := strings.CutPrefix(c.want, "error: "); fails {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: got %v", c.name, err)
			}
		} else if err != nil || list(inputs) != c.want {
			t.Errorf("%s: got %q %v", c.name, list(inputs), err)
		}
	}
}

// Herdr keeps the selection of a prerequisite that was removed.
func TestRemovedPrerequisite(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.must(l.project().write([]row{member("a", "", m{"files": files("/a")}).as("closed"), member("b", "", nil).as("closed"),
		l.queued("task", "", m{"imports": m{"a": nil, "b": []string{}}}, "b")}))
	r := l.runner()
	if out := l.sweep(r); len(out.Launched) != 1 || len(out.Launched[0].Inputs) != 0 {
		t.Fatalf("%+v", out)
	}
	l.settled(r, 1)
}

// Where reviews are enforced, a file in Herdr is only a claim. Nothing but the
// manifest that a review covered can be passed on.
func TestReviewedInputs(t *testing.T) {
	t.Parallel()
	manifest := func(bead string, inputs []string, names ...string) *gates.Task {
		m := artifact.Manifest{Version: artifact.Version, Bead: bead, Inputs: inputs}
		for i, name := range names {
			p := artifact.Pointer{Path: name, OID: fmt.Sprintf("sha256:%064d", i), Author: "test"}
			if name == "report.html" {
				p.Assets = []string{"plot.png"}
			}
			m.Artifacts = append(m.Artifacts, p)
		}
		return &gates.Task{Manifest: &m}
	}
	l := newLab(t,
		graph("top", "", m{"flows": []m{{"from": "workgraph:sub", "to": "codex:task", "gate": "complete"}}}),
		member("a", "wg-top", m{"files": files("/local")}).as("closed"),
		graph("sub", "wg-top", m{"published": []string{"/s"}}),
		member("s", "wg-sub", m{"files": files("/s", "/draft")}).as("closed"),
		member("s-b", "wg-sub", m{"files": files("/draft")}).as("closed"),
		member("task", "wg-top", nil, "a"))
	for _, c := range []struct {
		name   string
		tasks  map[string]*gates.Task
		inputs map[string][]string
		want   string
	}{
		{"assets follow their report", map[string]*gates.Task{
			"a": manifest("a", []string{"report.html"}, "report.html", "plot.png", "secret.txt"), "s": manifest("s", []string{"result"}, "result", "log")},
			map[string][]string{"a": nil}, "a:report.html a:plot.png s:result"},
		{"a named file", map[string]*gates.Task{
			"a": manifest("a", []string{"report.html"}, "report.html", "plot.png", "secret.txt"), "s": manifest("s", []string{}, "result")},
			map[string][]string{"a": {"plot.png"}}, "a:plot.png"},
		{"the workgraph's own result", map[string]*gates.Task{"wg-sub": manifest("wg-sub", []string{"summary"}, "summary"), "s": manifest("s", []string{"result"}, "result")},
			nil, "wg-sub:summary"},
		{"a file that skipped review", map[string]*gates.Task{"s": manifest("s", []string{"result"}, "result")},
			map[string][]string{"a": {"/local"}}, `error: "/local" matches 0`},
		{"all files, none reviewed", map[string]*gates.Task{"s": manifest("s", []string{"result"}, "result")},
			map[string][]string{"a": nil}, "error: a has selected files that were never published"},
		{"a published file without a manifest", map[string]*gates.Task{"s-b": manifest("s-b", []string{"result"}, "result")},
			nil, "error: s has selected files that were never published"},
	} {
		v, err := l.runner().view(t.Context(), true)
		l.must(err)
		v.tasks = c.tasks
		inputs, err := v.inputs("task", &Order{Inputs: c.inputs})
		if want, fails := strings.CutPrefix(c.want, "error: "); fails {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: got %v", c.name, err)
			}
		} else if err != nil || list(inputs) != c.want {
			t.Errorf("%s: got %q %v", c.name, list(inputs), err)
		}
	}
	// Two results with one name can't be told apart.
	v, err := l.runner().view(t.Context(), true)
	l.must(err)
	v.tasks = map[string]*gates.Task{"s": manifest("s", []string{}, "result"), "s-b": manifest("s-b", []string{}, "result")}
	if _, err := v.results([]string{"s", "s-b"}, []string{"result"}, nil); err == nil || !strings.Contains(err.Error(), "matches 2") {
		t.Fatal(err)
	}
}

// The agent gets copies, pinned when it launches. Files nobody selected are
// neither named nor present.
func TestDeliveredFiles(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	// Absolute paths in the run record may contain /private/var on macOS.
	const withheld = "unselected-content-537eb4"
	good, secret, pr := l.file("good.txt", "v1"), l.file("secret.txt", withheld), "https://github.com/o/r/pull/1"
	l.must(l.project().write([]row{
		member("a", "", m{"files": files(good, secret, pr)}).as("closed"),
		l.queued("task", "", m{"imports": m{"a": []string{good, pr}}}, "a"),
	}))
	r := l.runner()
	l.sweep(r)
	run := l.settled(r, 1)[0]
	agent := l.agents()[0]
	if list(agent.Inputs) != "a:"+good+" a:"+pr || !slices.Equal(agent.Contents, []string{"v1", ""}) || run.Inputs[0] != agent.Inputs[0] {
		t.Fatalf("%+v", agent)
	}
	l.file("good.txt", "v2")
	var found []string
	l.must(filepath.WalkDir(r.Dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			raw, _ := os.ReadFile(path)
			if strings.Contains(string(raw), "secret.txt") || strings.Contains(string(raw), withheld) {
				t.Errorf("%s mentions an unselected file", path)
			}
			if strings.Contains(path, "/files/") {
				found = append(found, string(raw))
			}
		}
		return err
	}))
	if !slices.Equal(found, []string{"v1"}) {
		t.Fatal(found)
	}

	link := filepath.Join(filepath.Dir(good), "link")
	l.must(os.Symlink(good, link))
	for _, in := range []Input{{Source: "a", Target: link}, {Source: "a", Target: filepath.Dir(good)}, {Source: "a", Target: "/gone"},
		{Source: "a", Target: "../up"}, {Source: "../a", Target: good}} {
		if _, err := r.deliver(t.Context(), t.TempDir(), []Input{in}); err == nil {
			t.Errorf("delivered %+v", in)
		}
	}
	// A file that is gone still has the bytes that were pinned earlier.
	l.must(os.Remove(good))
	old := run.Inputs[0]
	old.Path = ""
	if out, err := r.deliver(t.Context(), t.TempDir(), []Input{old}); err != nil || out[0].OID != old.OID {
		t.Fatal(out, err)
	}
	if _, err := r.run(RunRef{strand.BeadRef{Project: "lab", Bead: "task"}, "other"}); !errors.Is(err, history.ErrUnknown) {
		t.Fatal(err)
	}
}
