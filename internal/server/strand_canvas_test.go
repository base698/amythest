package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

func canvasFixture(t *testing.T) editFixture {
	t.Helper()
	f := newEditFixture(t)
	dir := t.TempDir()
	t.Setenv("KANBAN_ROOT", filepath.Join(dir, "kanban"))
	t.Setenv("AMYTHEST_STRAND_HISTORY", "")
	f.server.cfg.DataDir = dir
	f.server.cfg.Vault = dir
	f.server.cfg.AuthPublicURL = "https://fixture.invalid/notes"
	var err error
	f.server.canvases, err = canvas.New(filepath.Join(dir, "canvases"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func mountCanvasFixture(t *testing.T, f editFixture, src strandapi.EditSource) string {
	t.Helper()
	config, _ := json.Marshal(map[string]strandapi.EditSource{"fixture": src})
	t.Setenv("AMYTHEST_STRAND_EDITS", string(config))
	views, _ := json.Marshal(map[string]string{"fixture": f.view})
	f.server.mux = http.NewServeMux()
	f.server.strand().MountViews(string(views))
	f.server.mountCanvas()
	f.server.handler = f.server.privateGuard(f.server.mux)
	return strandapi.CanvasPath + "?project=fixture&project_id=" + url.QueryEscape(src.ProjectID) + "&bead=wg-a"
}

func strandCanvasCall(t *testing.T, f editFixture, path, body string, want int, customize ...func(*http.Request)) []byte {
	t.Helper()
	method := http.MethodGet
	if body != "" {
		method = http.MethodPost
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.AddCookie(f.cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", f.csrf)
	for _, fn := range customize {
		fn(req)
	}
	w := httptest.NewRecorder()
	f.server.handler.ServeHTTP(w, req)
	if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("%s %s got %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	for _, private := range []string{f.csrf, f.cookie.Value, f.view, "private message", "private-board", "gate_key_hex", "reviewer"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("leaked private data on %s", path)
		}
	}
	return w.Body.Bytes()
}

func TestStrandCanvasGuards(t *testing.T) {
	f := canvasFixture(t)
	src := editSource(t.TempDir(), "correct")
	path := mountCanvasFixture(t, f, src)
	call := func(body string, want int, customize ...func(*http.Request)) {
		t.Helper()
		strandCanvasCall(t, f, path, body, want, customize...)
	}
	for _, body := range []string{"", "{}"} {
		call(body, 401, func(r *http.Request) { r.Header.Del("Cookie") })
		call(body, 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") })
		call(body, 403, func(r *http.Request) { r.AddCookie(f.cookie) })
		call(body, 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
		call(body, 403, func(r *http.Request) { r.URL.RawQuery = strings.Replace(r.URL.RawQuery, "correct", "different", 1) })
		call(body, 400, func(r *http.Request) { r.URL.RawQuery += "&bead=wg-b" })
		call(body, 400, func(r *http.Request) { r.URL.RawQuery += "&card=wg-a" })
	}
	call("{}", 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	call("{}", 403, func(r *http.Request) { r.Header.Add("X-CSRF-Token", f.csrf) })
	call("{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	for _, fields := range []string{`"id":"abcdefghijkl"`, `"id":"abcdefghijkl","rev":null`, `"id":"abcdefghijkl","rev":-1`,
		`"id":"abcdefghijkl","rev":1,"confirmed":true`, `"id":"abcdefghijkl","rev":1,"rev":2`, `"id":"../file","rev":1`,
		`"id":"abcdefghijkl","Rev":1`, `"id":"abcdefghijkl","rev":1,"oid":"untrusted"`} {
		call(`{"revision":"1","action":"share",`+fields+`}`, 400)
	}
	src.Grants[access.User("writer")] = []access.Capability{access.Read}
	mountCanvasFixture(t, f, src)
	call("{}", 403)
	src.Grants[access.User("writer")] = []access.Capability{access.Edit}
	mountCanvasFixture(t, f, src)
	call("", 403)
	call("{}", 403)
	if err := f.server.kanbanAuth.RevokeSession(f.cookie.Value); err != nil {
		t.Fatal(err)
	}
	call("", 401)
}

func TestStrandCanvasMigration(t *testing.T) {
	f := canvasFixture(t)
	root := os.Getenv("KANBAN_ROOT")
	save := func(name, stem string, cards ...board.Card) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(board.Board{Name: name, Version: 3, Cards: cards, Workspace: "Repaired"})
		if err := os.WriteFile(filepath.Join(root, name, stem+".yaml"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	card := board.Card{ID: "k_123", Audit: []board.AuditEntry{
		{Action: "moved_board", FromBoard: "first", ToBoard: "middle"},
		{Action: "moved_archived_board", FromBoard: "middle", ToBoard: "now"},
	}}
	save("now", "board")
	save("now", "done", card)
	draw := canvas.Meta{ID: "abcdefghijkl", Board: "first", Card: card.ID, Workspace: "Old"}
	n := &strand.Node{ID: card.ID}
	g := strand.Graph{ProjectID: "verified", Nodes: []*strand.Node{n}}
	resolve := func() strandapi.CanvasCard {
		return f.server.strand().ResolveCanvasCard(t.Context(), nil, "", access.Proof{}, g, n)
	}
	if resolve().Contains(draw) {
		t.Fatal("matched on bead ID alone")
	}
	n.ID = "wg-a"
	n.ExternalRef = "amythest:card:k_123"
	if !resolve().Contains(draw) {
		t.Fatal("lost moved card")
	}
	n.Parent = "other"
	n.Workgraph = &strand.Workgraph{Space: "different"}
	n.ExternalRef = f.server.cfg.AuthPublicURL + "/kanban/first#card-k_123"
	if !resolve().Contains(draw) {
		t.Fatal("lost canonical prior-board URL")
	}
	if resolve().Contains(canvas.Meta{Board: "outside", Card: card.ID}) {
		t.Fatal("unrelated board")
	}
	n.ExternalRef = f.server.cfg.AuthPublicURL + "/kanban/outside#card-k_123"
	if resolve().Contains(draw) {
		t.Fatal("unrelated URL")
	}
	n.ExternalRef = "amythest:card:k_123"
	g.Nodes = append(g.Nodes, &strand.Node{ID: "other", ExternalRef: n.ExternalRef})
	if resolve().Contains(draw) {
		t.Fatal("ambiguous reference")
	}
	g.Nodes = g.Nodes[:1]
	save("another", "board", card)
	if resolve().Contains(draw) {
		t.Fatal("duplicate archived card")
	}
	if _, err := os.Stat(filepath.Join(root, "now", "board.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("migrated fixture on read")
	}
}

func TestStrandCanvasPins(t *testing.T) {
	f := canvasFixture(t)
	ctx := t.Context()
	c := f.server.canvases
	meta, err := c.Create("Sketch", canvas.Placement{Workspace: "A"})
	if err != nil {
		t.Fatal(err)
	}
	l := strandapi.CanvasLink{BeadRef: strand.BeadRef{Project: "one", Bead: "wg-a"}, ID: meta.ID}
	old := strandapi.CanvasObject("report.txt", "author", []byte("report"))
	m := artifact.Manifest{Version: 1, Bead: l.Bead, Graph: "demo", Artifacts: []artifact.Pointer{old}, Inputs: []string{old.Path}}
	objects, err := storage.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err = l.Attach(ctx, objects, objects, m, "writer", 0, nil)
	if err != nil || len(m.Inputs) != 1 {
		t.Fatalf("link: %v", err)
	}
	if _, _, err := strandapi.CanvasIndex(strand.BeadRef{Project: "two", Bead: l.Bead}, m); err == nil {
		t.Fatal("wrong project")
	}
	for i := int64(1); i <= 2; i++ {
		meta, err = c.ApplyOps(l.ID, canvas.Ops{Upsert: []map[string]any{{"id": "text", "type": "text", "text": fmt.Sprint(i)}}})
		if err != nil {
			t.Fatal(err)
		}
		previous := meta
		previous.Rev--
		if _, err := strandapi.CanvasScene(c, previous); !errors.Is(err, store.ErrStale) {
			t.Fatal("stale save")
		}
		raw, err := strandapi.CanvasScene(c, meta)
		if err != nil {
			t.Fatal(err)
		}
		m, err = l.Attach(ctx, objects, objects, m, "writer", meta.Rev, raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = l.Attach(ctx, objects, objects, m, "writer", meta.Rev, raw); !errors.Is(err, store.ErrStale) {
			t.Fatal("duplicate revision")
		}
	}
	linked, pins, err := strandapi.CanvasIndex(l.BeadRef, m)
	if err != nil || !linked[l.ID] || len(pins) != 2 || pins[0].Selected || !pins[1].Selected || pins[0].OID == pins[1].OID ||
		m.Graph != "demo" || !slices.Equal(m.Inputs, []string{old.Path, l.ScenePath(2)}) || m.Artifacts[0].OID != old.OID {
		t.Fatalf("manifest: %+v %v", m, err)
	}
	// A decision on exactly the first scene cannot authorize the second.
	rule := review.Rule{Scope: review.Bead, Target: l.Bead, At: review.Complete}
	state := gates.New(l.Project, []review.Rule{rule})
	a := gates.Authority{Verifier: f.server.kanbanAuth, Grants: func(string) map[access.Identity][]access.Capability {
		return map[access.Identity][]access.Capability{access.User("reviewer"): {access.Review}}
	}}
	graph := strand.Graph{ProjectID: l.Project, Nodes: []*strand.Node{{ID: l.Bead, Status: "open", Type: "task", Workgraph: &strand.Workgraph{}}}}
	task := func(manifest artifact.Manifest) *gates.Task {
		t.Helper()
		manifest.Graph = ""
		state.Published[l.Bead] = manifest
		engine, err := gates.Build(graph, nil, state, a)
		if err != nil {
			t.Fatal(err)
		}
		return engine.Tasks[l.Bead]
	}
	before := m
	before.Artifacts = before.Artifacts[:3]
	before.Inputs = []string{old.Path, l.ScenePath(1)}
	first := task(before)
	state.Records = []gates.Record{{By: access.User("reviewer"), Decision: gates.Decision{Gate: first.Pending[0], Seen: first.Version, Verdict: strand.VerdictApproved}}}
	if len(task(before).Pending) != 0 || len(task(m).Pending) != 1 {
		t.Fatal("approval replay across scenes")
	}
}

// A local embedded project, isolated home, synthetic board session and
// in-process HTTP. No configured project, network transport or Herdr pane.
func TestStrandCanvasEnrolled(t *testing.T) {
	if testing.Short() {
		t.Skip("requires local bd 1.4")
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("requires local bd 1.4")
	}
	f := canvasFixture(t)
	dir, home := t.TempDir(), t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bd, append([]string{"--sandbox", "--json"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "XDG_CONFIG_HOME=" + home, "DOLT_ROOT_PATH=" + home, "TMPDIR=" + home,
			"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "BD_NON_INTERACTIVE=1", "DO_NOT_TRACK=1",
			"DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1", "DOLT_DISABLE_EVENT_FLUSH=1", "BEADS_ACTOR=fixture"}
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bd %s: %v %s", args[0], err, b)
		}
		return string(b)
	}
	if !strings.Contains(run("version"), `"version": "1.4.`) {
		t.Skip("requires local bd 1.4")
	}
	run("init", "--prefix=wg", "--skip-hooks", "--skip-agents", "--non-interactive")
	run("create", "--id=wg-a", "--title=First", "--external-ref=amythest:card:k_123")
	run("create", "--id=wg-b", "--title=Second")
	base, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := base.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	src := editSource(dir, initial.ProjectID)
	path := mountCanvasFixture(t, f, src)
	strandCanvasCall(t, f, path, "", 403)
	p, ok := f.server.strand().ResolveEditProject(src, map[string]string{"fixture": f.view})
	if !ok {
		t.Fatal("bad test config")
	}
	if err := base.ForRequest(p.Authority, access.Proof{}).EnableGates(t.Context(), initial.Revision, nil); err != nil {
		t.Fatal(err)
	}
	read := func(path string) strandapi.CanvasView {
		t.Helper()
		var v strandapi.CanvasView
		if err := json.Unmarshal(strandCanvasCall(t, f, path, "", 200), &v); err != nil {
			t.Fatal(err)
		}
		if v.Project != "fixture" || v.BeadRef.Project != initial.ProjectID || v.Revision == "" {
			t.Fatal("unverified view")
		}
		return v
	}
	c := f.server.canvases
	unrelated, _ := c.Create("private-board", canvas.Placement{Card: "wg-a", Board: "elsewhere"})
	v := read(path)
	if !v.CanEdit || len(v.Items) != 0 {
		t.Fatal("unrelated placement matched")
	}
	action := func(kind, id string, rev int64) string {
		b, _ := json.Marshal(map[string]any{"action": kind, "id": id, "rev": rev, "revision": v.Revision})
		return string(b)
	}
	strandCanvasCall(t, f, path, action("link", unrelated.ID, 0), 403)
	strandCanvasCall(t, f, path, action("share", unrelated.ID, 0), 403)
	create := fmt.Sprintf(`{"action":"create","title":"Draft","revision":%q}`, v.Revision)
	strandCanvasCall(t, f, path, create, 200)
	strandCanvasCall(t, f, path, create, 409)
	v = read(path)
	if len(v.Items) != 1 || !v.Items[0].Attached {
		t.Fatalf("create: %+v", v)
	}
	id := v.Items[0].ID
	scene := []byte(`{"elements":[{"id":"abc","type":"text","text":"one"}]}`)
	if _, err := c.Save(id, canvas.SaveInput{Scene: scene}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Send(id, "private message"); err != nil {
		t.Fatal(err)
	}
	strandCanvasCall(t, f, path, action("share", id, 0), 409)
	strandCanvasCall(t, f, path, action("share", id, 1), 200)
	v = read(path)
	if len(v.Pins) != 1 || !v.Pins[0].Selected || v.Pins[0].Rev != 1 {
		t.Fatalf("share: %+v", v)
	}
	if _, err := c.Save(id, canvas.SaveInput{BaseRev: 1, Scene: []byte(`{"elements":[]}`)}); err != nil {
		t.Fatal(err)
	}
	download := "&path=strand-canvas/" + id + "/r1.excalidraw&oid=" + v.Pins[0].OID
	if !bytes.Equal(strandCanvasCall(t, f, path+download, "", 200), scene) {
		t.Fatal("mutable handoff")
	}
	other := strings.Replace(path, "wg-a", "wg-b", 1)
	if got := read(other); len(got.Items) != 0 || len(got.Pins) != 0 {
		t.Fatal("other bead")
	}
	strandCanvasCall(t, f, other+download, "", 404)
	strandCanvasCall(t, f, path+download+"0", "", 404)
	// Re-read the migration reference from bd, including a transfer from
	// the drawing's original workspace. Explicit attachment then survives
	// another refile without modifying either board or placement.
	boards := board.NewStore(os.Getenv("KANBAN_ROOT"), time.Now)
	if _, err := boards.CreateBoard("new"); err != nil {
		t.Fatal(err)
	}
	doc := []byte("---\nkanban: 4\nname: new\nmeta:\n  k_123:\n    audit:\n      - action: moved_board\n        fromBoard: old\n        toBoard: new\n---\n\n# Ready\n\n## Moved ^k_123\n")
	if err := os.WriteFile(filepath.Join(os.Getenv("KANBAN_ROOT"), "new", "board.md"), doc, 0600); err != nil {
		t.Fatal(err)
	}
	moved, err := c.Create("Moved", canvas.Placement{Board: "old", Workspace: "Alpha", Card: "k_123"})
	if err != nil {
		t.Fatal(err)
	}
	v = read(path)
	if len(v.Items) != 2 || v.Items[0].ID != moved.ID || v.Items[0].Attached {
		t.Fatalf("expected one migrated drawing: %+v", v)
	}
	strandCanvasCall(t, f, path, action("link", moved.ID, 0), 200)
	if m, err := c.Meta(moved.ID); err != nil || m != moved {
		t.Fatal("changed original placement")
	}
	if _, err := c.SetLink(moved.ID, canvas.Placement{Clear: true, Workspace: "Beta"}); err != nil {
		t.Fatal(err)
	}
	v = read(path)
	if len(v.Items) != 2 || !v.Items[0].Attached {
		t.Fatal("lost association after changing workspace")
	}
	strandCanvasCall(t, f, path+"&candidate="+unrelated.ID, "", 404)
	free, err := c.Create("Workspace", canvas.Placement{Workspace: "Beta"})
	if err != nil {
		t.Fatal(err)
	}
	strandCanvasCall(t, f, path+"&candidate="+free.ID, "", 200)
	strandCanvasCall(t, f, path, action("link", free.ID, 0), 200)
	// A real workspace switch and unpair must preserve the link and
	// selected revision even after the live drawing moved on.
	picker := pairing.Store{Dir: filepath.Join(t.TempDir(), "preferences")}
	space := routing.Space{Machine: "local", ID: "demo"}
	world := routing.World{Graphs: map[string]strand.Graph{initial.ProjectID: initial.Graph}, Spaces: map[routing.Space]bool{space: true}}
	for _, step := range []struct{ op, bead string }{{"select", "wg-a"}, {"select", "wg-b"}, {"select", "wg-a"}, {"unpair", "wg-a"}} {
		state, err := picker.Load()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := picker.Update(world, pairing.Change{Revision: state.Revision, Op: step.op, Space: space,
			Graph: strand.BeadRef{Project: initial.ProjectID, Bead: step.bead}}); err != nil {
			t.Fatal(err)
		}
	}
	after := read(path)
	if len(after.Items) != 3 || !slices.Equal(after.Pins, v.Pins) || !bytes.Equal(strandCanvasCall(t, f, path+download, "", 200), scene) {
		t.Fatal("workspace navigation changed canvas evidence")
	}
	// A downloaded revision cannot substitute live or corrupted bytes.
	object := filepath.Join(f.server.cfg.DataDir, "strand-objects", "sha256", strings.TrimPrefix(v.Pins[0].OID, "sha256:"))
	if err := os.WriteFile(object, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	strandCanvasCall(t, f, path+download, "", 503)
	src.Grants[access.User("writer")] = []access.Capability{access.Read}
	mountCanvasFixture(t, f, src)
	if read(path).CanEdit {
		t.Fatal("read grant implies edit")
	}
	strandCanvasCall(t, f, path, action("share", id, 2), 403)
	strandCanvasCall(t, f, path+"&candidate="+free.ID, "", 403)
}

func TestStrandCanvasLibrary(t *testing.T) {
	f, base, initial := handoffFixture(t)
	enc, _ := json.Marshal(map[string]any{"roots": []map[string]string{{"alias": "fixture", "root": "wg-root"}}, "source": f.src})
	t.Setenv("AMYTHEST_STRAND_LIBRARY", string(enc))
	t.Setenv("AMYTHEST_STRAND_EDITS", "")
	t.Setenv("AMYTHEST_STRAND_ENROLL", "")
	views := map[string]string{"fixture": f.view}
	lib, err := f.server.strand().ResolveLibrary(views)
	if err != nil {
		t.Fatal(err)
	}
	if err := base.ForRequest(lib.Project.Authority, access.Proof{}).EnableGates(t.Context(), initial.Revision, nil); err != nil {
		t.Fatal(err)
	}
	f.server.cfg.DataDir = t.TempDir()
	f.server.canvases, err = canvas.New(filepath.Join(f.server.cfg.DataDir, "canvases"))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(views)
	f.server.mux = http.NewServeMux()
	f.server.strand().MountViews(string(raw))
	f.server.handler = f.server.privateGuard(f.server.mux)
	path := strandapi.CanvasPath + "?project=fixture&project_id=" + url.QueryEscape(initial.ProjectID) + "&bead="
	call := func(id, body string, status int) []byte {
		t.Helper()
		return strandCanvasCall(t, f.editFixture, path+id, body, status)
	}
	var v strandapi.CanvasView
	read := func() {
		t.Helper()
		if err := json.Unmarshal(call("wg-made", "", 200), &v); err != nil || !v.CanEdit || v.Revision == "" {
			t.Fatalf("library read failed: %v %+v", err, v)
		}
	}
	read()
	create := fmt.Sprintf(`{"action":"create","title":"Sketch","revision":%q}`, v.Revision)
	call("wg-solo", "", 403)
	call("wg-solo", create, 403)
	call("wg-made", create, 200)
	call("wg-made", create, 409)
	read()
	if len(v.Items) != 1 || !v.Items[0].Attached {
		t.Fatal("missing new drawing")
	}
	existing, err := f.server.canvases.Create("Existing", canvas.Placement{})
	if err != nil {
		t.Fatal(err)
	}
	call("wg-made", fmt.Sprintf(`{"action":"link","id":%q,"rev":%d,"revision":%q}`, existing.ID, existing.Rev, v.Revision), 200)
	read()
	if len(v.Items) != 2 || !v.Items[0].Attached || !v.Items[1].Attached {
		t.Fatal("missing linked drawing")
	}
}
