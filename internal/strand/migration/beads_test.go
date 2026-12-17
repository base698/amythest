package migration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

// bd init takes seconds, so every test starts from a copy of one empty project.
var emptyProject = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "strand-migration-test-")
	if err != nil {
		return "", err
	}
	out, err := bd(context.Background(), dir, nil, nil, "version")
	if err != nil || !strings.Contains(string(out), `"version": "1.4.`) {
		return dir, fmt.Errorf("bd 1.4 is not on PATH: %s %w", out, err)
	}
	_, err = CreateProject(context.Background(), filepath.Join(dir, "empty"), "am")
	return dir, err
})

func TestMain(m *testing.M) {
	code := m.Run()
	if !testing.Short() {
		dir, _ := emptyProject()
		os.RemoveAll(dir)
	}
	os.Exit(code)
}

func newProject(t *testing.T) *Project {
	t.Helper()
	from := filepath.Join(must(emptyProject())(t), "empty", ".beads")
	dir := t.TempDir()
	must(0, os.Mkdir(filepath.Join(dir, ".beads"), 0o700))(t)
	must(0, os.CopyFS(filepath.Join(dir, ".beads"), os.DirFS(from)))(t)
	return must(OpenProject(t.Context(), dir))(t)
}

func needBD(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires real bd 1.4")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
}

// generateHard adds a board with everything bd can't hold as it is: comment IDs
// shared by two cards, comments in the same second, times with fractions or
// missing, labels out of order, and fields bd doesn't have.
func generateHard(t *testing.T) fixture {
	t.Helper()
	needBD(t)
	f := generate(t)
	write(t, f.kanban("hard", "board.yaml"), `version: 3
name: hard
displayName: "Hard: <cases> & \"quotes\""
description: Synthetic edge cases
workspace: Lab
color: "#336699"
sortOrder: 7
pinned: true
focusCardId: k_Case
dispatchEnabled: true
cards:
    - id: k_Case
      title: "Same ID in capitals 😀 <b>&amp;</b>"
      description: "Tabs\tand\n\n- lists\n  - nested\n\n[[kanban/catalog/board]]"
      dueDate: "2026-09-30"
      milestone: v2
      priority: p0
      status: ready
      assignee: ada
      agent: claude-sonnet
      labels: [zeta, alpha, mid]
      comments:
        - {id: c1, author: ada, body: "Same second, said first", createdAt: 2026-08-02T09:00:00.9Z}
        - {id: c0, author: grace, body: "Same second, said second\n\nwith a paragraph", createdAt: 2026-08-02T09:00:00.95Z}
      audit:
        - {action: moved, actor: ada, fromBoard: sandbox, toBoard: hard, createdAt: 2026-08-02T08:00:00.000000001Z}
        - {action: moved, actor: grace, fromBoard: hard, toBoard: hard, createdAt: 2026-08-02T08:00:00Z}
      createdAt: 2026-08-01T10:00:00.999999999Z
      updatedAt: 2026-08-02T09:00:00.987654321Z
    - id: k_case
      title: Ready but blocked
      priority: p3
      status: ready
      blocked: true
      comments:
        - {id: c1, author: lin, body: "The same comment ID on another card", createdAt: 2026-08-02T09:00:00Z}
        - {id: c2, author: lin, body: "No date"}
      createdAt: 2026-08-01T10:00:00Z
      updatedAt: 2026-08-01T10:00:00Z
    - {id: k_started, title: Started, priority: p1, status: in_progress, assignee: grace, createdAt: 2026-08-01T10:00:00Z, updatedAt: 2026-08-01T10:00:00Z}
    - {id: k_check, title: Verify me, priority: p2, status: verify, createdAt: 2026-08-01T10:00:00Z, updatedAt: 2026-08-01T10:00:00Z}
    - {id: k_new, title: Just in, priority: p2, status: triage, createdAt: 2026-08-01T10:00:00Z, updatedAt: 2026-08-01T10:00:00Z}
`)
	write(t, f.kanban("hard", "done.yaml"), `version: 3
name: hard
displayName: Hard
cards:
    - {id: k_late, title: Finished second, priority: p2, status: done, createdAt: 2026-08-01T10:00:00Z, updatedAt: 2026-08-03T10:00:00Z, doneAt: 2026-08-03T10:00:00.5Z}
    - {id: k_early, title: Finished first, priority: p2, status: done, createdAt: 2026-08-01T10:00:00Z, updatedAt: 2026-08-02T10:00:00Z, doneAt: 2026-08-02T10:00:00Z}
    - {id: k_unknown, title: Finished sometime, priority: p2, status: done, createdAt: 2026-08-01T10:00:00Z, updatedAt: 2026-08-02T10:00:00Z}
`)
	return f
}

func imported(t *testing.T, f fixture) (*Project, Inventory, []content) {
	t.Helper()
	inv, boards, err := read(f.src)
	if err != nil {
		t.Fatal(err)
	}
	if n := inv.Blockers(); len(n) > 0 {
		t.Fatal("the fixture has blockers: ", n)
	}
	p := newProject(t)
	if n := must(p.Import(t.Context(), boards))(t); n != records(inv) {
		t.Fatalf("created %d beads, want %d", n, records(inv))
	}
	return p, inv, boards
}

func records(inv Inventory) int {
	return len(inv.Boards) + inv.Totals.ActiveCards + inv.Totals.DoneCards
}

// native asks bd directly, so a mistake shared by encode and decode still shows.
func native[T any](t *testing.T, p *Project, args ...string) T {
	t.Helper()
	var out T
	data := must(p.bd(t.Context(), nil, nil, args...))(t)
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("bd %v: %v: %s", args, err, data)
	}
	return out
}

// inventoryOf exports what Beads holds to board files and inventories those.
func inventoryOf(t *testing.T, p *Project, f fixture) Inventory {
	t.Helper()
	var target Target
	must(target.Import(must(p.Boards(t.Context()))(t)))(t)
	vault := t.TempDir()
	must(0, target.Export(filepath.Join(vault, "kanban")))(t)
	must(0, filepath.WalkDir(f.kanban(), func(file string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(f.kanban(), file)
		if err != nil || d.IsDir() || !strings.Contains(rel, "attachments") {
			return err
		}
		return copyFile(file, filepath.Join(vault, "kanban", rel))
	}))(t)
	return must(Take(Sources{Vault: vault}))(t)
}

func sameBoards(t *testing.T, want, got []Board) {
	t.Helper()
	for i, b := range want {
		if i >= len(got) {
			t.Errorf("%-10s missing after the round trip", b.ID)
			continue
		}
		g := got[i]
		t.Logf("%-10s %-28q archived=%-5t %d active %d done %d comments %d audit %d files  %.12s -> %.12s", b.ID, b.DisplayName, b.Archived,
			b.Counts.ActiveCards, b.Counts.DoneCards, b.Counts.Comments, b.Counts.Audit, b.Counts.Attachments, b.Hash, g.Hash)
	}
	if d := Diff(want, got); len(d) > 0 || !reflect.DeepEqual(want, got) {
		t.Errorf("the boards changed: %s", strings.Join(d, "; "))
	}
}

func TestBeadsRoundTrip(t *testing.T) {
	t.Parallel()
	f := generateHard(t)
	p, inv, boards := imported(t, f)
	sameBoards(t, inv.Boards, inventoryOf(t, p, f).Boards)
	if n := must(p.Import(t.Context(), boards))(t); n != 0 {
		t.Errorf("the second import created %d beads", n)
	}

	// The old board ID survives behind its label, and Strand sees the archive flag.
	s := must(p.Read(t.Context()))(t)
	nodes := map[string]*strand.Node{}
	for _, n := range s.Nodes {
		nodes[n.ID] = n
	}
	if n := nodes["am-board-catalog"]; n == nil || n.Title != "Library" || n.ExternalRef != "amythest:board:catalog" || n.Type != "epic" || n.Workgraph != nil {
		t.Errorf("catalog: %+v", n)
	}
	if n := nodes["am-board-sandbox"]; n == nil || n.Workgraph == nil || !n.Workgraph.Archived {
		t.Errorf("archived sandbox: %+v", n)
	}
	for name, want := range map[string]string{"first": "am-board-catalog open", "moved": "am-board-catalog backlog", "shipped": "am-board-catalog closed",
		"open": "am-board-sandbox deferred", "released": "am-board-sandbox closed"} {
		if n := nodes["am-"+f.ids[name]]; n == nil || n.Parent+" "+n.Status != want || n.ExternalRef != Ref("card", f.ids[name]) {
			t.Errorf("%s: %+v, want %s", name, n, want)
		}
	}
	if problems := p.offered(s, boards); len(problems) > 0 {
		t.Errorf("ready work: %s", strings.Join(problems, "\n"))
	}

	// Comments on the archived card and on two cards that shared a comment ID.
	type comment struct {
		Author, Text string
		CreatedAt    time.Time `json:"created_at"`
	}
	comments := func(card string) (out []string) {
		for _, c := range native[[]comment](t, p, "--readonly", "comments", "am-"+card) {
			out = append(out, c.Author+" "+c.CreatedAt.Format(time.RFC3339Nano)+" "+c.Text)
		}
		slices.Sort(out)
		return out
	}
	released := boardByID(t, inv, "sandbox")
	if got := comments(f.ids["released"]); len(got) != 1 || !strings.HasPrefix(got[0], "ada 2026-08-01T") || !strings.HasSuffix(got[0], " Released") || released.Counts.Comments != 1 {
		t.Errorf("archived comment in bd: %q", got)
	}
	if got, want := comments("k_Case"), []string{"ada 2026-08-02T09:00:00Z Same second, said first",
		"grace 2026-08-02T09:00:00Z Same second, said second\n\nwith a paragraph"}; !slices.Equal(got, want) {
		t.Errorf("comments in bd: %q, want %q", got, want)
	}
	if got, want := comments("k_case"), []string{"lin 1970-01-01T00:00:00Z No date", "lin 2026-08-02T09:00:00Z The same comment ID on another card"}; !slices.Equal(got, want) {
		t.Errorf("comments in bd: %q, want %q", got, want)
	}

	// Exact values that bd rounds, sorts or has no field for.
	i := slices.IndexFunc(boards, func(b content) bool { return b.settings.Name == "hard" })
	back := must(p.Boards(t.Context()))(t)
	for ref, want := range flatten(boards[i : i+1]) {
		if got := flatten(back[i : i+1])[ref]; len(changed(want, got)) > 0 {
			for _, field := range changed(want, got) {
				t.Errorf("%s %s:\n got %s\nwant %s", ref, field, got[field], want[field])
			}
		}
	}
}

// People carry on working after the cutover. Their edits must come back out, and
// running the importer again must not undo them.
func TestBeadsKeepsLaterEdits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := generateHard(t)
	p, inv, boards := imported(t, f)
	backup := filepath.Join(t.TempDir(), "backup")
	must(0, p.Backup(ctx, backup))(t)
	edit := func(card string, e store.Edit) {
		t.Helper()
		s := must(p.Read(ctx))(t)
		must(0, p.Update(ctx, s.Revision, must(s.Ref("am-"+card))(t), e))(t)
	}
	s := must(p.Read(ctx))(t)
	held := must(s.Ref("am-" + f.ids["open"]))(t)
	if err := p.Claim(ctx, s.Revision, held, "agent", nil); !errors.Is(err, store.ErrNotReady) {
		t.Errorf("claimed a card on the archived board: %v", err)
	}
	must(0, p.Claim(ctx, s.Revision, must(s.Ref("am-"+f.ids["second"]))(t), "agent", nil))(t)
	title, closed := "Renamed in Strand", "closed"
	edit("k_Case", store.Edit{Title: &title})
	edit("k_check", store.Edit{Status: &closed})
	native[any](t, p, "--actor", "lin", "comments", "add", "am-"+f.ids["first"], "Written in Strand")

	after := inventoryOf(t, p, f)
	want := []string{"card " + f.ids["first"] + " changed", "card k_Case changed",
		"card " + f.ids["second"] + " moved from catalog/board.md/ready to catalog/board.md/in_progress",
		"card k_check moved from hard/board.md/verify to hard/done.md/done"}
	slices.Sort(want)
	if got := Diff(inv.Boards, after.Boards); !slices.Equal(got, want) {
		t.Errorf("edits after the cutover:\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	// Only the edited fields moved. Audit, attachments and the rest are intact.
	was, now := flatten(boards), flatten(must(p.Boards(ctx))(t))
	for card, fields := range map[string][]string{f.ids["first"]: {"comments"}, "k_Case": {"title", "updatedAt"},
		f.ids["second"]: {"assignee", "position", "status", "updatedAt"}, "k_check": {"doneAt", "file", "position", "status", "updatedAt"}} {
		if got := changed(was[Ref("card", card)], now[Ref("card", card)]); !slices.Equal(got, fields) {
			t.Errorf("card %s changed %v, want %v", card, got, fields)
		}
	}
	if c := now[Ref("card", f.ids["first"])]["comments"]; !strings.Contains(c, `"author":"lin","body":"Written in Strand"`) {
		t.Errorf("the new comment lost its author: %s", c)
	}

	revision := must(p.Read(ctx))(t).Revision
	n, err := p.Import(ctx, boards)
	if n != 0 || err == nil || !strings.Contains(err.Error(), "amythest:card:k_Case already exists with a different title, updatedAt") {
		t.Errorf("importing over later edits: %d created, %v", n, err)
	}
	if strings.Contains(fmt.Sprint(err), title) {
		t.Errorf("the error quotes card text: %v", err)
	}
	if got := must(p.Read(ctx))(t); got.Revision != revision {
		t.Error("the refused import changed the project")
	}

	// The backup from before the edits still holds exactly what was imported.
	restored := must(RestoreProject(ctx, backup, filepath.Join(t.TempDir(), "restored")))(t)
	if a, b := must(restored.Read(ctx))(t).ProjectID, must(p.Read(ctx))(t).ProjectID; a != b {
		t.Errorf("project %s was restored as %s", b, a)
	}
	if n := must(restored.Import(ctx, boards))(t); n != 0 {
		t.Errorf("%d beads were missing from the backup", n)
	}
	sameBoards(t, inv.Boards, inventoryOf(t, restored, f).Boards)
}

func TestBeadsImportNeverDuplicates(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := generateHard(t)
	inv, boards, err := read(f.src)
	if err != nil {
		t.Fatal(err)
	}
	p := newProject(t)
	native[any](t, p, "create", "--id=am-foreign", "--title=Other work", "--external-ref=gh-1", "--labels=team", `--metadata={"rig":{"n":9007199254740993}}`)
	foreign := func() string {
		rows := native[[]json.RawMessage](t, p, "--readonly", "show", "am-foreign")
		return string(rows[0])
	}
	before := foreign()

	// Two importers start together, each with its own handle on the project.
	var wg sync.WaitGroup
	created, errs := make([]int, 2), make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			other, err := OpenProject(ctx, p.dir)
			if err == nil {
				created[i], err = other.Import(ctx, boards)
			}
			errs[i] = err
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil || min(created[0], created[1]) != 0 || created[0]+created[1] != records(inv) {
		t.Fatalf("two importers created %v of %d, %v", created, records(inv), err)
	}
	if n := len(must(p.Read(ctx))(t).Nodes); n != records(inv)+1 {
		t.Errorf("%d beads, want %d and the foreign one", n, records(inv))
	}
	if after := foreign(); after != before {
		t.Errorf("unrelated work changed:\n%s\n%s", before, after)
	}

	// bd itself accepts a second bead with the same reference. If this starts to
	// fail, bd has begun to enforce uniqueness and the docs need an update.
	ref := Ref("card", f.ids["first"])
	native[any](t, p, "create", "--id=am-zcopy", "--title=Copy", "--external-ref="+ref)
	for name, fn := range map[string]func() error{
		"import": func() error { _, err := p.Import(ctx, boards); return err },
		"export": func() error { _, err := p.Boards(ctx); return err },
	} {
		if err := fn(); err == nil || !strings.Contains(err.Error(), ref+" is on 2 beads: am-"+f.ids["first"]+", am-zcopy") {
			t.Errorf("%s with a duplicate reference: %v", name, err)
		}
	}
}

func TestBeadsImportRefusesTakenIDs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := generateHard(t)
	_, boards, err := read(f.src)
	if err != nil {
		t.Fatal(err)
	}
	p := newProject(t)
	native[any](t, p, "create", "--id=am-k_case", "--title=Other work")
	if _, err := p.Import(ctx, boards); err == nil || !strings.Contains(err.Error(), "needs the ID am-k_case, which belongs to other work") {
		t.Errorf("import over another bead: %v", err)
	}
	if n := len(must(p.Read(ctx))(t).Nodes); n != 1 {
		t.Errorf("the refused import left %d beads", n)
	}
	// An unfinished Strand write must be recovered before anyone else writes.
	write(t, filepath.Join(p.dir, ".beads", "strand-pending.lock"), "{}")
	if _, err := p.Import(ctx, boards); !errors.Is(err, store.ErrPending) {
		t.Errorf("import during an unfinished write: %v", err)
	}
}

// bd commits a large import in chunks of 250, so a failure leaves part of it.
func TestBeadsImportResumes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	needBD(t)
	const cards = 600
	vault := t.TempDir()
	save := func(last string) {
		var y strings.Builder
		y.WriteString("version: 3\nname: large\ndisplayName: Large\ncards:\n")
		for i := range cards {
			title := fmt.Sprintf("Card %d", cards-i)
			if i == cards-1 {
				title = last
			}
			fmt.Fprintf(&y, "    - {id: k_%03d, title: %s, priority: p2, status: backlog, createdAt: 2026-08-01T10:00:00Z, updatedAt: 2026-08-01T10:00:00Z, comments: [{id: c, author: ada, body: Note %d, createdAt: 2026-08-01T10:00:00Z}]}\n", i, title, i)
		}
		write(t, filepath.Join(vault, "kanban", "large", "board.yaml"), y.String())
	}
	save(strings.Repeat("x", 501)) // bd's limit is 500; a hand edit can exceed it
	_, boards, err := read(Sources{Vault: vault})
	if err != nil {
		t.Fatal(err)
	}
	p := newProject(t)
	if _, err := p.Import(ctx, boards); err == nil || !strings.Contains(err.Error(), "am-k_599: title must be 500 characters or less") {
		t.Fatalf("the long title was accepted or not named: %v", err)
	}
	partial := len(must(p.Read(ctx))(t).Nodes)
	if partial == 0 || partial > cards {
		t.Fatalf("%d beads after the failure, want some but not all", partial)
	}
	save("Short enough")
	inv, boards, err := read(Sources{Vault: vault})
	if err != nil {
		t.Fatal(err)
	}
	created := must(p.Import(ctx, boards))(t)
	t.Logf("%d beads survived the failure, %d created on resuming", partial, created)
	if partial+created != records(inv) {
		t.Errorf("%d then %d beads, want %d", partial, created, records(inv))
	}
	sameBoards(t, inv.Boards, inventoryOf(t, p, fixture{src: Sources{Vault: vault}}).Boards)
}

// An enclosing workspace can export another project, server or home. None of
// them may be used, even while the new project is being created.
func TestBeadsIgnoresInheritedRouting(t *testing.T) {
	f := generateHard(t)
	_, boards, err := read(f.src)
	if err != nil {
		t.Fatal(err)
	}
	decoy := newProject(t)
	before := tree(t, decoy.dir)
	for _, name := range []string{"BEADS_DIR", "BEADS_DB", "BD_DB"} {
		t.Setenv(name, filepath.Join(decoy.dir, ".beads"))
	}
	t.Setenv("BEADS_DOLT_SERVER_HOST", "127.0.0.1")
	t.Setenv("HOME", decoy.dir)
	p := must(CreateProject(t.Context(), filepath.Join(t.TempDir(), "project"), "own"))(t)
	if n := must(p.Import(t.Context(), boards))(t); n == 0 || p.prefix != "own" || len(must(p.Read(t.Context()))(t).Nodes) != n {
		t.Errorf("imported %d beads with the prefix %s", n, p.prefix)
	}
	if tree(t, decoy.dir) != before {
		t.Error("the inherited project or home changed")
	}
}

func TestRehearseThroughBeads(t *testing.T) {
	t.Parallel()
	f := generateHard(t)
	before := tree(t, f.root)
	out := filepath.Join(t.TempDir(), "rehearsal")
	report, err := Rehearse(context.Background(), f.src, out, true)
	for _, c := range report.Checks {
		t.Logf("%-5t %s %s", c.OK, c.Name, c.Detail)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Checks) != 16 {
		t.Errorf("ran %d checks", len(report.Checks))
	}
	if tree(t, f.root) != before {
		t.Error("the rehearsal wrote to its sources")
	}
	// The previous server must be able to take over from a Beads export.
	s := board.NewStore(filepath.Join(out, "export-beads", "kanban"), nil)
	done := must(s.ListArchived("sandbox", "", 100))(t)
	if len(done) != 1 || done[0].ID != f.ids["released"] || len(done[0].Comments) != 1 || done[0].Comments[0].Author != "ada" {
		t.Errorf("archived sandbox after the export: %+v", done)
	}
}
