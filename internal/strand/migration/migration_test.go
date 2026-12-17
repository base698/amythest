package migration

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/work"
)

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	src  Sources
	ids  map[string]string // card IDs by short name
	root string
}

func (f fixture) kanban(parts ...string) string {
	return filepath.Join(append([]string{f.src.Vault, "kanban"}, parts...)...)
}

// generate builds a vault through the real stores: an active "catalog" board
// shown as Library, an archived "sandbox" board, and a "garden" board still in
// the v3 format because nobody has opened it since.
func generate(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	f := fixture{root: root, ids: map[string]string{}, src: Sources{
		Vault: filepath.Join(root, "vault"), WorkDB: filepath.Join(root, "work.db"), Canvases: filepath.Join(root, "canvases"),
	}}
	now := time.Date(2026, 8, 1, 10, 0, 0, 123456789, time.UTC)
	store := board.NewStore(f.kanban(), func() time.Time { now = now.Add(time.Minute); return now })
	must(store.CreateBoardWithInput(board.BoardInput{Name: "catalog", DisplayName: "Library", Workspace: "Library", SortOrder: 2}))(t)
	must(store.CreateBoardWithInput(board.BoardInput{Name: "sandbox", DisplayName: "Proof", SortOrder: 1}))(t)
	card := func(name, on string, status board.Status) {
		f.ids[name] = must(store.CreateCard(on, board.CardInput{Title: "Card " + name, Description: "Notes on " + name + "\n\n- one\n- two", Status: status, Labels: []string{"v2", "api"}}))(t).ID
	}
	attach := func(name, on, text string) {
		must(store.AddAttachment(on, f.ids[name], name+" plan.txt", "text/plain", strings.NewReader(text), int64(len(text))))(t)
	}
	for _, name := range []string{"first", "second", "third"} {
		card(name, "catalog", board.Ready)
	}
	// People order cards by hand, so creation order must not win.
	must(store.MoveCard("catalog", f.ids["third"], board.Ready, f.ids["first"]))(t)
	must(store.AddComment("catalog", f.ids["first"], "ada", "Looks good\n\nto ship"))(t)
	must(store.AddComment("catalog", f.ids["first"], "grace", "Second look"))(t)
	attach("first", "catalog", "active attachment")
	card("shipped", "catalog", board.Verify)
	attach("shipped", "catalog", "archived attachment")
	must(store.MoveCard("catalog", f.ids["shipped"], board.Done, ""))(t)

	card("moved", "sandbox", board.Backlog)
	must(store.MoveCardToBoard("sandbox", "catalog", f.ids["moved"], "ada"))(t)
	card("open", "sandbox", board.Ready) // archiving a board leaves its open cards
	card("released", "sandbox", board.Verify)
	attach("released", "sandbox", "release notes")
	must(store.AddComment("sandbox", f.ids["released"], "ada", "Released"))(t)
	must(store.MoveCard("sandbox", f.ids["released"], board.Done, ""))(t)
	archived := true
	must(store.PatchBoardSettings("sandbox", board.BoardSettingsPatch{Archived: &archived}))(t)

	f.ids["legacy"] = "card0001"
	write(t, f.kanban("garden", "board.yaml"), `version: 3
name: garden
displayName: Garden
cards:
    - {id: card0001, title: Plant beans, priority: p1, status: triage, createdAt: 2026-08-01T10:30:00+02:00, updatedAt: 2026-08-01T10:30:00Z}
`)
	write(t, f.kanban("garden", "done.yaml"), "version: 3\nname: garden\ndisplayName: Garden\ncards: []\n")

	write(t, filepath.Join(f.src.Vault, "Projects", "Plan.md"), fmt.Sprintf(`# Plan
- Moved [[kanban/catalog/board#^card-%s|%s]]
- [Old home](https://host/notes/kanban/sandbox#card-%s)
- Archive: /kanban/sandbox/done#%s
- Labels: /kanban/sandbox/v2/api and [[kanban/catalog/board#Ready]]
- Deleted [[kanban/catalog/board#^card-k_deleted]], never existed /kanban/nowhere
- Not links: /kanban/api/boards, my-kanban/sandbox
`, f.ids["first"], f.ids["first"], f.ids["moved"], f.ids["released"]))
	write(t, filepath.Join(f.src.Vault, "Other.md"), "No links here.\n")
	write(t, filepath.Join(f.src.Vault, ".trash", "Old.md"), "/kanban/sandbox\n")
	for id, m := range map[string]string{
		"aaaaaaaaaaaa": `{"id":"aaaaaaaaaaaa","title":"Sketch","workspace":"Library","board":"catalog","card":"` + f.ids["first"] + `"}`,
		"bbbbbbbbbbbb": `{"id":"bbbbbbbbbbbb","title":"Earlier","board":"sandbox","card":"` + f.ids["moved"] + `"}`,
		"cccccccccccc": `{"id":"cccccccccccc","title":"Scratch"}`,
	} {
		write(t, filepath.Join(f.src.Canvases, id, "meta.json"), m)
		write(t, filepath.Join(f.src.Canvases, id, "scene.json"), "{}")
	}

	db := must(work.Open(work.Config{DB: f.src.WorkDB, MediaDir: filepath.Join(root, "media")}))(t)
	must(db.Stream("laptop", "g1"))(t)
	seq := int64(0)
	event := func(kind string, b work.Binding) {
		seq++
		must(db.Ingest("laptop", work.Batch{Generation: "g1", Events: []work.Event{{Seq: seq, Kind: kind, At: now, Pane: "pane", Session: "session",
			Run: "run", Binding: b.ID, BindingVersion: b.Version}}}))(t)
	}
	event("slot.seen", work.Binding{})
	bound := must(db.Bind("owner", "r1", "laptop", "session", f.ids["released"], 0))(t)
	event("run.start", bound)
	must(db.Bind("owner", "r2", "laptop", "session", "k_deleted", 1))(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return f
}

// tree records every path, size, mode, time and byte, so any write shows.
func tree(t *testing.T, root string) string {
	t.Helper()
	var out strings.Builder
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		fmt.Fprintln(&out, p, info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			out.Write(data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func boardByID(t *testing.T, inv Inventory, id string) Board {
	t.Helper()
	i := slices.IndexFunc(inv.Boards, func(b Board) bool { return b.ID == id })
	if i < 0 {
		t.Fatalf("no board %q in %+v", id, inv.Boards)
	}
	return inv.Boards[i]
}

func TestInventoryCoversEverythingWithoutWriting(t *testing.T) {
	f := generate(t)
	before := tree(t, f.root)
	inv := must(Take(f.src))(t)
	again := must(Take(f.src))(t)
	if tree(t, f.root) != before {
		t.Fatal("the inventory wrote to its sources")
	}
	a, b := must(json.Marshal(inv))(t), must(json.Marshal(again))(t)
	if !bytes.Equal(a, b) {
		t.Fatal("two inventories of the same files differ")
	}
	if bytes.Contains(a, []byte("Notes on first")) || bytes.Contains(a, []byte("Looks good")) {
		t.Fatal("the manifest contains card text")
	}
	if n := inv.Blockers(); len(n) > 0 {
		t.Fatal(n)
	}

	want := Counts{ActiveCards: 6, DoneCards: 2, Columns: map[string]int{"ready": 4, "backlog": 1, "triage": 1, "done": 2},
		Comments: 3, Attachments: 3, AttachmentBytes: 49, Audit: 1}
	if !reflect.DeepEqual(inv.Totals, want) {
		t.Errorf("totals %+v, want %+v", inv.Totals, want)
	}
	ops, sandbox := boardByID(t, inv, "catalog"), boardByID(t, inv, "sandbox")
	if ops.DisplayName != "Library" || ops.Ref != "amythest:board:catalog" || ops.Archived {
		t.Errorf("Library lost its ID: %+v", ops)
	}
	if !sandbox.Archived || sandbox.Counts.ActiveCards != 1 || sandbox.Counts.DoneCards != 1 || sandbox.Counts.Attachments != 1 || sandbox.Counts.Comments != 1 {
		t.Errorf("archived board is incomplete: %+v", sandbox)
	}
	var ready []string
	for _, c := range ops.Cards {
		if c.Column == "ready" {
			if c.Position != len(ready) {
				t.Errorf("%s has position %d, want %d", c.ID, c.Position, len(ready))
			}
			ready = append(ready, c.ID)
		}
	}
	if !slices.Equal(ready, []string{f.ids["third"], f.ids["first"], f.ids["second"]}) {
		t.Errorf("wrong order %v", ready)
	}

	type link struct{ board, card, state, now string }
	var links []link
	for _, l := range inv.Links {
		if l.Source != "notes/Projects/Plan.md" {
			t.Errorf("unexpected source %+v", l)
		}
		links = append(links, link{l.Board, l.Card, l.State, l.Now})
	}
	if want := []link{
		{"catalog", f.ids["first"], Resolved, ""}, {"sandbox", f.ids["moved"], Moved, "catalog"},
		{"sandbox", f.ids["released"], Resolved, ""}, {"sandbox", "", Resolved, ""}, {"catalog", "", Resolved, ""},
		{"catalog", "k_deleted", Missing, ""}, {"nowhere", "", Missing, ""},
	}; !slices.Equal(links, want) {
		t.Errorf("links %+v\nwant  %+v", links, want)
	}
	if len(inv.Canvases) != 2 || inv.Canvases[0].State != Resolved || inv.Canvases[1].State != Moved || inv.Canvases[1].Now != "catalog" {
		t.Errorf("canvases %+v", inv.Canvases)
	}
	if !reflect.DeepEqual(inv.Work.Counts, map[string]int{"bindings": 2, "runs": 1}) {
		t.Errorf("work %+v", inv.Work)
	}
	for _, r := range inv.Work.Rows {
		if r.Card == f.ids["released"] && (r.State != Resolved || r.Board != "sandbox") || r.Card == "k_deleted" && r.State != Missing {
			t.Errorf("work row %+v", r)
		}
	}
}

// Opening a board, and converting it from an older format, must not look like
// a content change, or hashes taken before and after a deploy can't be compared.
func TestBoardHashesSurviveTheServer(t *testing.T) {
	f := generate(t)
	before := must(Take(f.src))(t)
	must(board.NewStore(f.kanban(), nil).ListBoards())(t)
	if _, err := os.Stat(f.kanban("garden", "board.md")); err != nil {
		t.Fatal("the server did not convert the old board", err)
	}
	after := must(Take(f.src))(t)
	if d := Diff(before.Boards, after.Boards); len(d) > 0 || !reflect.DeepEqual(before.Boards, after.Boards) {
		t.Fatal("opening boards changed their hashes", d)
	}
	if before.Hash == after.Hash {
		t.Fatal("the file conversion should change the overall hash")
	}

	store := board.NewStore(f.kanban(), nil)
	must(store.MoveCard("catalog", f.ids["second"], board.Ready, f.ids["third"]))(t)
	must(store.AddComment("catalog", f.ids["first"], "ada", "One more"))(t)
	changed := must(Take(f.src))(t)
	want := []string{"card " + f.ids["first"] + " changed", "card " + f.ids["second"] + " changed", "column catalog/board.md/ready reordered"}
	slices.Sort(want)
	if got := Diff(after.Boards, changed.Boards); !slices.Equal(got, want) {
		t.Fatalf("diff %q, want %q", got, want)
	}
	if boardByID(t, after, "sandbox").Hash != boardByID(t, changed, "sandbox").Hash {
		t.Fatal("an edit changed another board's hash")
	}
}

func TestBlockersAndWarnings(t *testing.T) {
	edit := func(file, old, new string) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) {
			data := string(must(os.ReadFile(f.kanban(file)))(t))
			r := strings.NewReplacer("FIRST", f.ids["first"], "SECOND", f.ids["second"], "OPEN", f.ids["open"], "SHIPPED", f.ids["shipped"])
			if old = r.Replace(old); !strings.Contains(data, old) {
				t.Fatalf("%s has no %q", file, old)
			}
			write(t, f.kanban(file), strings.Replace(data, old, r.Replace(new), 1))
		}
	}
	create := func(file string) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) { write(t, f.kanban(file), "x") }
	}
	for name, test := range map[string]struct {
		severity, detail string
		change           func(*testing.T, fixture)
	}{
		"same ID on one board":   {Blocker, "is used 2 times", edit("catalog/board.md", "^SECOND", "^FIRST")},
		"same ID on two boards":  {Blocker, "is used 2 times", edit("sandbox/board.md", "^OPEN", "^FIRST")},
		"ID was never saved":     {Blocker, "computed from the title", edit("catalog/board.md", " ^SECOND", "")},
		"card has no dates":      {Blocker, "no creation date", edit("garden/board.yaml", ", createdAt: 2026-08-01T10:30:00+02:00, updatedAt: 2026-08-01T10:30:00Z", "")},
		"board ID was renamed":   {Blocker, `names the board "library"`, edit("catalog/board.md", "name: catalog", "name: library")},
		"conflict markers":       {Blocker, "git conflict markers", edit("catalog/board.md", "Notes on first", "<<<<<<< HEAD\nNotes on first\n>>>>>>> other")},
		"unknown column":         {Blocker, "can't be read and rendered", edit("catalog/board.md", "# Ready", "# Someday")},
		"interrupted archive":    {Blocker, "interrupted write", create("catalog/.done-archive.wal")},
		"interrupted move":       {Blocker, "interrupted write", create(".cross-board-move-6f.70.wal")},
		"interrupted delete":     {Blocker, "interrupted write", create("catalog/attachments/.deleting-card-k_x/a.txt")},
		"orphaned attachment":    {Warning, "no board or card refers", create("catalog/attachments/k_gone/a-b.txt")},
		"conflicted copy":        {Warning, "no board or card refers", create("catalog/board 2.md")},
		"text outside a card":    {Warning, "belong to no card", edit("catalog/board.md", "# Ready\n", "# Ready\nRemember this\n")},
		"heading was deleted":    {Warning, "no card heading", edit("catalog/done.md", "## Card shipped ^SHIPPED\n", "")},
		"description is a field": {Blocker, "changes when", edit("garden/board.yaml", "priority: p1", `priority: p1, description: "due:: soon\nor later"`)},
		"comment was deleted": {Warning, "matched by order", func(t *testing.T, f fixture) {
			lines := strings.Split(string(must(os.ReadFile(f.kanban("catalog/board.md")))(t)), "\n")
			lines = slices.DeleteFunc(lines, func(l string) bool { return strings.HasSuffix(l, "Second look") })
			write(t, f.kanban("catalog/board.md"), strings.Join(lines, "\n"))
		}},
		"archive without active": {Blocker, "no board.md", func(t *testing.T, f fixture) { must(0, os.Remove(f.kanban("sandbox/board.md")))(t) }},
		"attachment is missing": {Blocker, "missing from disk", func(t *testing.T, f fixture) {
			must(0, os.RemoveAll(f.kanban("sandbox/attachments", f.ids["released"])))(t)
		}},
		"attachment was cut short": {Blocker, "but the card records", func(t *testing.T, f fixture) {
			file := must(filepath.Glob(f.kanban("sandbox/attachments/*/*")))(t)[0]
			write(t, file, "short")
		}},
		"symlink": {Blocker, "not a regular file", func(t *testing.T, f fixture) {
			must(0, os.Symlink(f.kanban("sandbox/board.md"), f.kanban("sandbox/link.md")))(t)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := generate(t)
			test.change(t, f)
			inv := must(Take(f.src))(t)
			if !slices.ContainsFunc(inv.Issues, func(i Issue) bool { return i.Severity == test.severity && strings.Contains(i.Detail, test.detail) }) {
				t.Fatalf("no %s %q in %+v", test.severity, test.detail, inv.Issues)
			}
			_, err := Rehearse(t.Context(), f.src, filepath.Join(f.root, "out"), false)
			if blocked := err != nil && strings.Contains(err.Error(), "blockers"); blocked != (test.severity == Blocker) {
				t.Fatalf("rehearsal: %v", err)
			}
		})
	}
}

func TestImportNeverDuplicatesOrOverwrites(t *testing.T) {
	f := generate(t)
	inv, all, err := read(f.src)
	if err != nil {
		t.Fatal(err)
	}
	records := len(inv.Boards) + inv.Totals.ActiveCards + inv.Totals.DoneCards
	var target Target
	// The first attempt stopped partway; running it again must only fill gaps.
	partial := must(target.Import(all[:1]))(t)
	if created := must(target.Import(all))(t); partial == 0 || partial+created != records {
		t.Fatalf("created %d then %d, want %d in all", partial, created, records)
	}
	if created := must(target.Import(all))(t); created != 0 {
		t.Fatalf("created %d duplicates", created)
	}
	saved := digest(target)

	// Someone edited a source card between attempts.
	store := board.NewStore(f.kanban(), nil)
	must(store.AddComment("catalog", f.ids["first"], "ada", "Late edit"))(t)
	must(store.CreateCard("catalog", board.CardInput{Title: "Late card"}))(t)
	_, later, err := read(f.src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.Import(later); err == nil || !strings.Contains(err.Error(), Ref("card", f.ids["first"])) {
		t.Fatal("conflicting card accepted", err)
	}
	// The same card arriving from two boards is one card, not two.
	twice := slices.Clone(all)
	twice[0].cards = append(slices.Clone(all[0].cards), all[1].cards[0])
	if _, err := new(Target).Import(twice); err == nil {
		t.Fatal("a card was imported on two boards")
	}
	if digest(target) != saved {
		t.Fatal("a rejected import changed the target")
	}
}

func TestRehearseRestoresEverything(t *testing.T) {
	f := generate(t)
	before := tree(t, f.root)
	out := filepath.Join(t.TempDir(), "rehearsal")
	report, err := Rehearse(t.Context(), f.src, out, false)
	if err != nil {
		t.Fatalf("%v: %+v", err, report)
	}
	if tree(t, f.root) != before {
		t.Fatal("the rehearsal wrote to its sources")
	}
	if len(report.Checks) != 10 {
		t.Errorf("ran %d checks: %+v", len(report.Checks), report.Checks)
	}
	// Server-written notes render back to the same bytes. Only the board that
	// was still in the old format shows up in the cutover commit.
	if want := []string{"kanban/garden/board.md", "kanban/garden/done.md"}; !slices.Equal(report.ExportChanges, want) {
		t.Errorf("export changes %q, want %q", report.ExportChanges, want)
	}
	if text := strings.Join(report.Discarded, "\n"); !strings.Contains(text, " added") || !strings.Contains(text, "moved from") {
		t.Errorf("discarded %q", report.Discarded)
	}

	// Old IDs and bindings work through the real stores on the restored copy.
	store := board.NewStore(filepath.Join(out, "live", "kanban"), nil)
	done := must(store.ListArchived("sandbox", "", 100))(t)
	if len(done) != 1 || done[0].ID != f.ids["released"] || len(done[0].Comments) != 1 || len(done[0].Attachments) != 1 {
		t.Errorf("restored archive %+v", done)
	}
	ops := must(store.Load("catalog"))(t)
	i := slices.IndexFunc(ops.Cards, func(c board.Card) bool { return c.ID == f.ids["moved"] })
	if ops.DisplayName != "Library" || i < 0 || len(ops.Cards[i].Audit) != 1 || ops.Cards[i].Audit[0].FromBoard != "sandbox" {
		t.Errorf("restored board %+v", ops)
	}
	file, _, err := store.OpenAttachment("catalog", f.ids["first"], boardAttachment(t, ops, f.ids["first"]))
	if err != nil {
		t.Error(err)
	} else {
		file.Close()
	}
	db := must(work.Open(work.Config{DB: filepath.Join(out, "live", "work.db"), MediaDir: filepath.Join(out, "media")}))(t)
	defer db.Close()
	if data := must(db.Snapshot(f.ids["released"], ""))(t); len(data.Runs) != 1 {
		t.Errorf("restored runs %+v", data.Runs)
	}

	if _, err := Rehearse(t.Context(), f.src, out, false); err == nil {
		t.Error("reused an earlier rehearsal's directory")
	}
	if _, err := Rehearse(t.Context(), f.src, filepath.Join(f.src.Vault, "rehearsal"), false); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Error("accepted an output directory inside the vault", err)
	}
}

func boardAttachment(t *testing.T, b board.Board, card string) string {
	t.Helper()
	for _, c := range b.Cards {
		if c.ID == card && len(c.Attachments) == 1 {
			return c.Attachments[0].ID
		}
	}
	t.Fatalf("card %s has no attachment", card)
	return ""
}

func TestWorkDatabaseMustBeAClosedCopy(t *testing.T) {
	f := generate(t)
	db := must(work.Open(work.Config{DB: f.src.WorkDB, MediaDir: filepath.Join(f.root, "media")}))(t)
	if _, err := Take(f.src); err == nil || !strings.Contains(err.Error(), "online backup") {
		t.Error("read a database that is in use", err)
	}
	must(0, db.Close())(t)
	raw := must(sql.Open("sqlite", f.src.WorkDB))(t)
	must(raw.Exec("PRAGMA user_version=5"))(t)
	must(0, raw.Close())(t)
	if _, err := Take(f.src); err == nil || !strings.Contains(err.Error(), "schema 5") {
		t.Error("read an unknown schema", err)
	}
}
