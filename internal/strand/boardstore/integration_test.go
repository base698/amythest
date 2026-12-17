package boardstore_test

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/boardstore"
	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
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

func equalWire(t *testing.T, got, want any) {
	t.Helper()
	a, b := must(json.Marshal(got))(t), must(json.Marshal(want))(t)
	if string(a) != string(b) {
		t.Fatalf("got %s\nwant %s", a, b)
	}
}

// Exercise the actual migration, then retain only the embedded project and
// the attachment payload tree. The server, inventory and adapter cannot share
// a board file, an in-memory card, or a cached export.
func TestEmbeddedBoardStore(t *testing.T) {
	if testing.Short() {
		t.Skip("needs real bd 1.4")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
	ctx := t.Context()
	vault := t.TempDir()
	root := filepath.Join(vault, "kanban")
	now := time.Date(2026, 8, 1, 12, 0, 0, 123456789, time.UTC)
	old := board.NewStore(root, func() time.Time { now = now.Add(time.Minute); return now })
	must(old.CreateBoardWithInput(board.BoardInput{Name: "library", DisplayName: "Books", SortOrder: 2, Workspace: "work", Color: "#223344"}))(t)
	must(old.CreateBoardWithInput(board.BoardInput{Name: "inbox", DisplayName: "Ideas", SortOrder: 1}))(t)
	must(old.CreateBoard("past"))(t)
	makeCard := func(name, title string, status board.Status) board.Card {
		t.Helper()
		return must(old.CreateCard(name, board.CardInput{Title: title, Status: status, Priority: board.P1, Labels: []string{"zeta", "alpha"}}))(t)
	}
	a := makeCard("library", "Alphabet", board.Ready)
	b := must(old.CreateCard("inbox", board.CardInput{
		Title: "Zebra", Description: "Notes\n\n- [ ] check", DueDate: "2027-04-23", Milestone: "v2",
		Agent: "agent-x", Assignee: "lin", Priority: board.P0, Status: board.Ready, Labels: []string{"zeta", "alpha"},
	}))(t)
	must(old.MoveCardToBoard("inbox", "library", b.ID, "ada"))(t)
	must(old.MoveCard("library", b.ID, board.Ready, a.ID))(t)
	must(old.AddComment("library", b.ID, "lin", "one"))(t)
	must(old.AddComment("library", b.ID, "ada", "two\n\nwith detail"))(t)
	const payload = "evidence"
	att := must(old.AddAttachment("library", b.ID, "proof.txt", "text/plain", strings.NewReader(payload), int64(len(payload))))(t)
	enabled := true
	must(old.PatchBoardSettings("library", board.BoardSettingsPatch{DispatchEnabled: &enabled, FocusCardID: &b.ID}))(t)
	must(old.CreateCard("library", board.CardInput{Title: "Wait", Status: board.Verify, Blocked: true}))(t)
	for _, title := range []string{"Released package", "Shipped changelog"} {
		c := makeCard("library", title, board.InProgress)
		must(old.AddComment("library", c.ID, "ada", "done"))(t)
		must(old.MoveCard("library", c.ID, board.Done, ""))(t)
	}
	makeCard("past", "Held by archive", board.Ready)
	must(old.PatchBoardSettings("past", board.BoardSettingsPatch{Archived: &enabled}))(t)
	makeCard("inbox", "Incoming", board.Triage)
	first := makeCard("inbox", "First", board.Ready)
	last := makeCard("inbox", "Last", board.Ready)
	must(old.AddComment("inbox", last.ID, "alex", "Keep this comment"))(t)
	must(old.CreateBoard("stacks"))(t)
	makeCard("stacks", "Already ready", board.Ready)
	imported := makeCard("stacks", "Originally archived", board.Ready)
	must(old.MoveCard("stacks", imported.ID, board.Done, ""))(t)

	names := old.BoardNames()
	summaries := must(old.ListBoards())(t)
	active, all := map[string]board.Board{}, map[string]board.Board{}
	for _, name := range names {
		active[name] = must(old.Load(name))(t)
		all[name] = must(old.ReadWithArchive(name))(t)
	}
	queries := []struct {
		q     string
		limit int
	}{{"", 100}, {"", 1}, {"rld ALPHA", 5}, {"unknown", 10}}
	var archive [][]board.Card
	for _, q := range queries {
		archive = append(archive, must(old.ListArchived("library", q.q, q.limit))(t))
	}
	src := migration.Sources{Vault: vault}
	inv := must(migration.Take(src))(t)
	rehearsal := filepath.Join(t.TempDir(), "rehearsal")
	must(migration.Rehearse(ctx, src, rehearsal, true))(t)
	base := t.TempDir()
	repo := filepath.Join(base, "project")
	filesRoot := filepath.Join(base, "files")
	must(0, os.Rename(filepath.Join(rehearsal, "beads"), repo))(t)
	must(0, os.MkdirAll(filepath.Join(filesRoot, "library"), 0700))(t)
	must(0, os.Rename(filepath.Join(root, "library", "attachments"), filepath.Join(filesRoot, "library", "attachments")))(t)
	must(0, os.RemoveAll(rehearsal))(t)
	must(0, os.RemoveAll(vault))(t)
	files := must(boardstore.NewAttachments(filesRoot, inv))(t)
	s := must(boardstore.Open(ctx, repo, files))(t)
	v := must(s.Read(ctx))(t)
	equalWire(t, v.BoardNames(), names)
	equalWire(t, must(v.ListBoards())(t), summaries)
	for _, name := range names {
		equalWire(t, must(v.Load(name))(t), active[name])
		equalWire(t, must(v.ReadWithArchive(name))(t), all[name])
	}
	for i, q := range queries {
		equalWire(t, must(v.ListArchived("library", q.q, q.limit))(t), archive[i])
	}
	checkFile := func(view *boardstore.View, name string) {
		t.Helper()
		equalWire(t, must(view.ListAttachments(name, b.ID))(t), []board.Attachment{att})
		f, got, err := view.OpenAttachment(name, b.ID, att.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		equalWire(t, got, att)
		if string(must(io.ReadAll(f))(t)) != payload {
			t.Fatal("attachment changed")
		}
	}
	checkFile(v, "library")
	link := must(v.ResolveCard(b.ID))(t)
	if link.Ref.Project == "" || link.Ref.Bead != "am-"+b.ID || link.Board != "library" || len(link.Card.Audit) != 1 {
		t.Fatalf("bad association: %+v", link)
	}
	issue := link.Ref.Bead
	raw := func() map[string]any {
		t.Helper()
		var rows []map[string]any
		if err := json.Unmarshal(native(t, repo, "--readonly", "show", "--id="+issue), &rows); err != nil || len(rows) != 1 {
			t.Fatalf("native show: %v, %v", err, rows)
		}
		return rows[0]
	}
	if got := raw()["due_at"]; got != "2027-04-23T00:00:00Z" {
		t.Fatalf("native due date %v", got)
	}
	// Mutating returned values cannot change the view or its guard.
	link.Card.Comments[0].Body = "forged"
	link.Card.Attachments[0].Filename = "x"
	link.Card.Audit[0].Actor = "x"
	equalWire(t, must(v.Load("library"))(t), active["library"])

	t.Run("unsupported and stale descriptions leave no partial edit", func(t *testing.T) {
		oldRev := raw()["revision"]
		title, wrong := "changed", "not current"
		status := board.Done
		for _, tc := range []struct {
			rev  string
			p    board.CardPatch
			want error
		}{
			{"", board.CardPatch{Title: &title}, store.ErrStale},
			{v.Revision(), board.CardPatch{Title: &title, Status: &status}, boardstore.ErrUnsupported},
			{v.Revision(), board.CardPatch{Title: &title, ExpectedDescription: &wrong}, board.ErrDescriptionChanged},
		} {
			if _, err := v.UpdateCardIf(ctx, tc.rev, "library", b.ID, tc.p); !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		}
		if _, err := v.UpdateCard("library", b.ID, board.CardPatch{Title: &title}); !errors.Is(err, boardstore.ErrUnsupported) {
			t.Fatal(err)
		}
		if _, err := v.MoveCardToBoard("library", "inbox", b.ID, "actor"); !errors.Is(err, boardstore.ErrUnsupported) {
			t.Fatal(err)
		}
		if raw()["revision"] != oldRev {
			t.Fatal("refusal changed native issue")
		}
	})
	t.Run("concurrent edits", func(t *testing.T) {
		other := must(boardstore.Open(ctx, repo, nil))(t)
		second := must(other.Read(ctx))(t)
		if second.Revision() != v.Revision() {
			t.Fatal("unstable revision")
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var results [2]board.Card
		var errs [2]error
		titles := [2]string{"From A", "From B"}
		descs := [2]string{"Description A", "Description B"}
		names := [2]string{"alex", "kim"}
		priorities := [2]board.Priority{board.P1, board.P2}
		for i, view := range []*boardstore.View{v, second} {
			wg.Go(func() {
				<-start
				results[i], errs[i] = view.UpdateCardIf(ctx, view.Revision(), "library", b.ID, board.CardPatch{
					Title: &titles[i], Description: &descs[i], ExpectedDescription: &link.Card.Description,
					Assignee: &names[i], Priority: &priorities[i],
				})
			})
		}
		close(start)
		wg.Wait()
		winner := 0
		if errs[0] != nil {
			winner = 1
		}
		if errs[winner] != nil || !errors.Is(errs[1-winner], store.ErrStale) {
			t.Fatalf("want one winner, one stale: %v", errs)
		}
		r := raw()
		if r["title"] != titles[winner] || r["description"] != descs[winner] ||
			r["assignee"] != names[winner] || r["priority"] != float64(winner+1) {
			t.Fatalf("partial native update: %v", r)
		}
		fresh := must(other.Read(ctx))(t)
		found := must(fresh.ResolveCard(b.ID))(t)
		equalWire(t, found.Card, results[winner])
		want := active["library"].Cards[0]
		want.Title, want.Description, want.UpdatedAt = titles[winner], descs[winner], found.Card.UpdatedAt
		want.Assignee, want.Priority = names[winner], priorities[winner]
		equalWire(t, found.Card, want)
		assertOnce(t, fresh, b.ID, "library", board.Ready)
		if _, err := v.UpdateCardIf(ctx, v.Revision(), "library", b.ID, board.CardPatch{Title: &titles[winner]}); !errors.Is(err, store.ErrStale) {
			t.Fatalf("replay: %v", err)
		}
	})
	if t.Failed() {
		return
	}

	t.Run("clear assignment without starting or changing priority", func(t *testing.T) {
		fresh := must(s.Read(ctx))(t)
		before := must(fresh.ResolveCard(b.ID))(t).Card
		clear := "  "
		patch := board.CardPatch{Assignee: &clear}
		if _, err := fresh.UpdateCardIf(ctx, fresh.Revision(), "inbox", b.ID, patch); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("accepted old board: %v", err)
		}
		after := must(fresh.UpdateCardIf(ctx, fresh.Revision(), "library", b.ID, patch))(t)
		before.Assignee, before.UpdatedAt = "", after.UpdatedAt
		equalWire(t, after, before)
		if r := raw(); r["status"] != "open" || r["assignee"] != nil && r["assignee"] != "" {
			t.Fatalf("unexpected native state: %v", r)
		}
		if _, err := fresh.UpdateCardIf(ctx, fresh.Revision(), "library", b.ID, patch); !errors.Is(err, store.ErrStale) {
			t.Fatalf("accepted stale clear: %v", err)
		}
	})
	t.Run("guarded archive and restore", func(t *testing.T) {
		base := must(s.Read(ctx))(t)
		if _, err := base.ArchiveCardIf(ctx, base.Revision(), "library", b.ID); !errors.Is(err, boardstore.ErrUnsupported) {
			t.Fatalf("focused: %v", err)
		}
		if _, err := base.ArchiveCardIf(ctx, base.Revision(), "library", last.ID); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("wrong board: %v", err)
		}
		if _, err := base.ArchiveCardIf(ctx, "", "inbox", last.ID); !errors.Is(err, store.ErrStale) {
			t.Fatalf("no revision: %v", err)
		}
		orig := must(base.ResolveCard(last.ID))(t)
		saved := must(base.ArchiveCardIf(ctx, base.Revision(), "inbox", last.ID))(t)
		if saved.Status != board.Done || saved.DoneAt == nil {
			t.Fatalf("close: %+v", saved)
		}
		if _, err := base.ArchiveCardIf(ctx, base.Revision(), "inbox", last.ID); !errors.Is(err, store.ErrStale) {
			t.Fatalf("replay: %v", err)
		}
		archived := must(s.Read(ctx))(t)
		assertOnce(t, archived, last.ID, "inbox", board.Done)
		equalWire(t, must(archived.ListArchived("inbox", "", 10))(t), []board.Card{saved})
		if _, err := archived.ArchiveCardIf(ctx, archived.Revision(), "inbox", first.ID); !errors.Is(err, boardstore.ErrUnsupported) {
			t.Fatalf("cannot prepend: %v", err)
		}
		if _, err := archived.RestoreCardIf(ctx, archived.Revision(), "inbox", last.ID, board.InProgress); !errors.Is(err, boardstore.ErrUnsupported) {
			t.Fatalf("start through restore: %v", err)
		}
		got := must(archived.RestoreCardIf(ctx, archived.Revision(), "inbox", last.ID, board.Ready))(t)
		if _, err := archived.RestoreCardIf(ctx, archived.Revision(), "inbox", last.ID, board.Ready); !errors.Is(err, store.ErrStale) {
			t.Fatalf("replayed restore: %v", err)
		}
		orig.Card.UpdatedAt = got.UpdatedAt
		equalWire(t, got, orig.Card)
		restored := must(s.Read(ctx))(t)
		assertOnce(t, restored, last.ID, "inbox", board.Ready)
		equalWire(t, must(restored.ResolveCard(last.ID))(t), orig)
		want := must(base.Load("inbox"))(t)
		want.Cards[len(want.Cards)-1].UpdatedAt = got.UpdatedAt
		equalWire(t, must(restored.Load("inbox"))(t), want)
		must(restored.RestoreCardIf(ctx, restored.Revision(), "stacks", imported.ID, board.Ready))(t)
		reopened := must(s.Read(ctx))(t)
		cards := must(reopened.Load("stacks"))(t).Cards
		if len(cards) != 2 || cards[1].ID != imported.ID || cards[1].Status != board.Ready || cards[1].DoneAt != nil {
			t.Fatalf("wrong restored order: %+v", cards)
		}
	})
	// An independent native writer acts between requests. No importer is
	// rerun. A non-containment edge back to the original board is harmless.
	native(t, repo, "--actor", "grace", "comments", "add", issue, "from bd")
	native(t, repo, "update", issue, "--parent=am-board-inbox", "--due=2028-06-01")
	native(t, repo, "dep", "add", issue, "am-board-library", "--type=related")
	moved := must(s.Read(ctx))(t)
	assertOnce(t, moved, b.ID, "inbox", board.Ready)
	if must(moved.Load("library"))(t).FocusCardID != "" {
		t.Fatal("the source still focuses the transferred card")
	}
	got := must(moved.ResolveCard(b.ID))(t)
	if got.Ref != link.Ref || got.Card.DueDate != "2028-06-01" || len(got.Card.Comments) != 3 || got.Card.Comments[2].Body != "from bd" ||
		got.Card.Comments[2].Author != "grace" || !slices.Contains(got.Dependencies, strand.Dependency{Target: "am-board-library", Type: "related"}) {
		t.Fatalf("native link, date or comment: %+v", got)
	}
	equalWire(t, got.Card.Audit, active["library"].Cards[0].Audit)
	checkFile(moved, "inbox")
	if _, _, err := moved.OpenAttachment("library", b.ID, att.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old board accepted: %v", err)
	}
	native(t, repo, "update", issue, "--due=")
	native(t, repo, "--actor", "lin", "close", issue)
	done := must(s.Read(ctx))(t)
	assertOnce(t, done, b.ID, "inbox", board.Done)
	archived := must(done.ListArchived("inbox", "", 10))(t)
	if len(archived) != 1 || archived[0].DoneAt == nil || archived[0].DueDate != "" || len(archived[0].Comments) != 3 || archived[0].Attachments[0].ID != att.ID {
		t.Fatalf("native close: %+v", archived)
	}
	title := "unsupported"
	if _, err := done.UpdateCardIf(ctx, done.Revision(), "inbox", b.ID, board.CardPatch{Title: &title}); !errors.Is(err, boardstore.ErrUnsupported) {
		t.Fatalf("edited archive: %v", err)
	}
	native(t, repo, "--actor", "lin", "reopen", issue)
	reopened := must(s.Read(ctx))(t)
	assertOnce(t, reopened, b.ID, "inbox", board.Ready)
	checkFile(reopened, "inbox")
	must(0, os.WriteFile(filepath.Join(repo, ".beads", "strand-pending.lock"), []byte("{}"), 0600))(t)
	if _, err := s.Read(ctx); !errors.Is(err, store.ErrPending) {
		t.Fatalf("pending read: %v", err)
	}
}

func assertOnce(t *testing.T, v *boardstore.View, id, wantBoard string, status board.Status) {
	t.Helper()
	count := 0
	for _, name := range v.BoardNames() {
		for _, c := range must(v.ReadWithArchive(name))(t).Cards {
			if c.ID == id {
				count++
				if name != wantBoard || c.Status != status {
					t.Fatalf("unexpected home %s/%s", name, c.Status)
				}
			}
		}
	}
	if count != 1 {
		t.Fatalf("found card %s %d times", id, count)
	}
}

// Always use a synthetic bd project with an explicit embedded DB, no routing
// environment, no user home, and no automatic remote or telemetry operations.
func native(t *testing.T, repo string, args ...string) []byte {
	t.Helper()
	home := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "bd", append([]string{"--sandbox", "--json", "--db", filepath.Join(repo, ".beads", "embeddeddolt")}, args...)...)
	cmd.Dir = repo
	cmd.Env = []string{
		"TZ=UTC", "PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + must(filepath.EvalSymlinks(os.TempDir()))(t), "XDG_CONFIG_HOME=" + home, "DOLT_ROOT_PATH=" + home,
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(repo), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "BD_NON_INTERACTIVE=1", "DO_NOT_TRACK=1",
		"DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1", "DOLT_DISABLE_EVENT_FLUSH=1",
	}
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Logf("bd stderr: %s", exit.Stderr)
		}
		t.Fatalf("bd %v: %v %s", args, err, out)
	}
	return out
}
