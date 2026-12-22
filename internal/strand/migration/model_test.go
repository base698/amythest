package migration

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
)

func modelTime(text string) time.Time {
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		panic(err)
	}
	return at
}

// modelBoards are out of order on purpose: boards by name, cards by column, and
// Done before active. Every persisted field of the first board and card is set.
func modelBoards() []board.Board {
	made, done := modelTime("2026-08-01T10:00:00.123456789-07:00"), modelTime("2026-08-04T10:00:00.000000001Z")
	plain := func(id string, status board.Status) board.Card {
		c := board.Card{ID: id, Title: "Card " + id, Status: status, Priority: board.P2, CreatedAt: made, UpdatedAt: made}
		if status == board.Done {
			c.DoneAt = &done
		}
		return c
	}
	full := board.Card{ID: "k_full", Title: "Every field 😀 <b>&amp;</b>", Description: "Tabs\tand\n\n- lists\n\n[[kanban/a/board]]\n", DueDate: "2027-02-28",
		Milestone: "v2", Priority: board.P0, Status: board.Done, Assignee: "ada", Agent: "claude-sonnet", Blocked: true, Labels: []string{"zeta", "alpha"},
		Comments: []board.Comment{{ID: "c2", Author: "ada", Body: "Said first", CreatedAt: made}, {ID: "c1", Author: "lin", Body: "Same second\n\nsaid second", CreatedAt: made.Add(1)},
			{ID: "c0", Author: "lin", Body: "No date"}},
		Attachments: []board.Attachment{{ID: "a1", Filename: "plan.png", ContentType: "image/png", Size: 42, CreatedAt: made}},
		Audit: []board.AuditEntry{{Action: "moved", Actor: "ada", FromBoard: "b", ToBoard: "z", CreatedAt: made.Add(2)},
			{Action: "moved", Actor: "lin", FromBoard: "z", ToBoard: "z", CreatedAt: made.Add(1)}},
		CreatedAt: made, UpdatedAt: made.Add(time.Hour + 5), DoneAt: &done}
	// Another card may use the same comment ID.
	blocked := plain("k_blocked", board.Ready)
	blocked.Blocked, blocked.Comments = true, []board.Comment{{ID: "c1", Author: "lin", Body: "Waiting", CreatedAt: made}}
	undated := plain("k_undated", board.Done)
	undated.DoneAt = nil
	return []board.Board{
		{Version: 4, Name: "z", DisplayName: "Last: \"quoted\"", Description: "Synthetic", Workspace: "Lab", Icon: "🧪", Color: "#336699", SortOrder: -7,
			Pinned: true, Archived: true, FocusCardID: "k_ready2", DispatchEnabled: true,
			Cards: []board.Card{full, undated, plain("k_ready2", board.Ready), plain("k_verify", board.Verify), plain("k_ready1", board.Ready), plain("k_first", board.Done), plain("k_triage", board.Triage)}},
		{Version: 4, Name: "empty", DisplayName: "Nothing here"},
		{Version: 2, Name: "b", DisplayName: "Early", Cards: []board.Card{plain("k_doing", board.InProgress), blocked, plain("k_later", board.Backlog)}},
	}
}

// sameModel compares whole values, not through the code under test.
func sameModel(t *testing.T, got, sent []board.Board, order map[string]string) {
	t.Helper()
	cards, settings := map[string]board.Card{}, map[string]board.Board{}
	for _, b := range sent {
		for _, c := range b.Cards {
			cards[c.ID] = c
		}
		b.Cards = nil
		settings[b.Name] = b
	}
	if len(got) != len(sent) || !slices.IsSortedFunc(got, func(a, b board.Board) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatalf("%d boards came back for %d, or out of order", len(got), len(sent))
	}
	for _, b := range got {
		var ids []string
		for _, c := range b.Cards {
			ids = append(ids, c.ID)
			if want := canonical(cards[c.ID]); !reflect.DeepEqual(c, want) {
				t.Errorf("card %s:\n got %+v\nwant %+v", c.ID, c, want)
			}
		}
		if text := strings.Join(ids, " "); text != order[b.Name] {
			t.Errorf("board %s order: %s, want %s", b.Name, text, order[b.Name])
		}
		if b.Cards == nil {
			t.Errorf("board %s has null cards", b.Name)
		}
		b.Cards = nil
		if !reflect.DeepEqual(b, settings[b.Name]) {
			t.Errorf("board %s: %+v, want %+v", b.Name, b, settings[b.Name])
		}
	}
}

func TestImportModel(t *testing.T) {
	needBD(t)
	t.Parallel()
	boards := modelBoards()
	for _, v := range []any{boards[0], boards[0].Cards[0], boards[0].Cards[0].Comments[0], boards[0].Cards[0].Attachments[0], boards[0].Cards[0].Audit[0]} {
		for i, r := 0, reflect.ValueOf(v); i < r.NumField(); i++ {
			field := r.Type().Field(i)
			// Legacy boards have no area revision. Bead is populated by
			// the read projection only after the board has been imported.
			if field.Type == reflect.TypeOf(board.BeadSource{}) && field.Name == "Bead" {
				if field.Tag.Get("yaml") != "-" || !r.Field(i).IsZero() {
					t.Error("a legacy board must not persist a bead snapshot")
				}
				continue
			}
			if r.Field(i).IsZero() {
				t.Errorf("the fixture leaves %s.%s empty", r.Type(), field.Name)
			}
		}
	}
	p := newProject(t)
	if n := must(p.ImportModel(t.Context(), boards))(t); n != 13 {
		t.Errorf("created %d beads, want 3 boards and 10 cards", n)
	}
	if !reflect.DeepEqual(boards, modelBoards()) {
		t.Error("the caller's boards changed")
	}
	order := map[string]string{"z": "k_triage k_ready2 k_ready1 k_verify k_full k_undated k_first", "empty": "", "b": "k_later k_blocked k_doing"}
	got := must(p.BoardModel(t.Context()))(t)
	sameModel(t, got, boards, order)

	// bd itself has the native values, not only the metadata copy.
	rows := native[[]bead](t, p, "--readonly", "show", "am-k_full")
	if r := rows[0]; r.Status != "closed" || r.DueAt == nil || r.DueAt.Format(time.DateOnly) != "2027-02-28" || r.Assignee != "ada" || r.Priority != 0 || len(r.Labels) != 2 {
		t.Errorf("native bead: %+v", r)
	}

	// A project in use is refused whole, even for no boards, and stays as it was.
	for _, next := range [][]board.Board{boards, boards[1:2], nil} {
		if n, err := p.ImportModel(t.Context(), next); n != 0 || !errors.Is(err, ErrNotEmpty) {
			t.Errorf("import into a used project: %d %v", n, err)
		}
	}
	if again := must(p.BoardModel(t.Context()))(t); !reflect.DeepEqual(again, got) {
		t.Error("a refused import changed the project")
	}

	// The next generation is what came back, so a second trip changes nothing.
	next := newProject(t)
	must(next.ImportModel(t.Context(), got))(t)
	if again := must(next.BoardModel(t.Context()))(t); !reflect.DeepEqual(again, got) {
		t.Error("the second generation differs from the first")
	}
}

func TestImportModelWithNoBoards(t *testing.T) {
	needBD(t)
	t.Parallel()
	p := newProject(t)
	for _, none := range [][]board.Board{nil, {}} {
		if n, err := p.ImportModel(t.Context(), none); n != 0 || err != nil {
			t.Fatalf("no boards: %d %v", n, err)
		}
	}
	if got := must(p.BoardModel(t.Context()))(t); got == nil || len(got) != 0 {
		t.Errorf("no boards came back as %v", got)
	}
	// Anything else in the project counts, even what Boards would ignore.
	must(p.bd(t.Context(), nil, nil, "remember", "someone else's note"))(t)
	if _, err := p.ImportModel(t.Context(), nil); !errors.Is(err, ErrNotEmpty) {
		t.Errorf("a project with a memory: %v", err)
	}
}

// These stop before bd starts: the project here has no database at all.
func TestImportModelRefusesWhatBeadsCannotHold(t *testing.T) {
	p := &Project{prefix: "am", dir: t.TempDir()}
	for name, change := range map[string]func(b []board.Board){
		"card on two boards":  func(b []board.Board) { b[2].Cards[0].ID = "k_full" },
		"board twice":         func(b []board.Board) { b[1].Name = "z" },
		"board named as card": func(b []board.Board) { b[2].Cards[0].ID = "board-empty" },
		"bad board name":      func(b []board.Board) { b[1].Name = "../up" },
		"no board title":      func(b []board.Board) { b[1].DisplayName = "" },
		"no card title":       func(b []board.Board) { b[0].Cards[0].Title = " " },
		"bad card ID":         func(b []board.Board) { b[0].Cards[0].ID = "k full" },
		"unknown column":      func(b []board.Board) { b[0].Cards[0].Status = "someday" },
		"unknown priority":    func(b []board.Board) { b[0].Cards[0].Priority = "p4" },
		"bad due date":        func(b []board.Board) { b[0].Cards[0].DueDate = "tomorrow" },
		"repeated comment ID": func(b []board.Board) { b[0].Cards[0].Comments[0].ID = "c1" },
		"repeated attachments": func(b []board.Board) {
			b[0].Cards[0].Attachments = append(b[0].Cards[0].Attachments, b[0].Cards[0].Attachments...)
		},
		"same comment twice": func(b []board.Board) {
			c := b[0].Cards[0].Comments
			c[1].Author, c[1].Body = c[0].Author, c[0].Body
		},
		"invalid text": func(b []board.Board) { b[0].Cards[0].Description = "\xff" },
	} {
		t.Run(name, func(t *testing.T) {
			boards := modelBoards()
			change(boards)
			n, err := p.ImportModel(t.Context(), boards)
			if n != 0 || err == nil || !strings.HasPrefix(err.Error(), "nothing was imported: ") {
				t.Fatalf("%d %v", n, err)
			}
			if strings.Contains(err.Error(), "Every field") || strings.Contains(err.Error(), "Said first") {
				t.Errorf("the error quotes a card: %v", err)
			}
		})
	}
}

func TestImportModelWholeInventory(t *testing.T) {
	needBD(t)
	boards, order := make([]board.Board, 12), map[string]string{}
	at := modelTime("2026-01-01T00:00:00.000000007Z")
	statuses := []board.Status{board.Triage, board.Backlog, board.Ready, board.InProgress, board.Verify, board.Done, board.Done}
	for i := range boards {
		boards[i] = board.Board{Version: 4, Name: fmt.Sprintf("board-%02d", i), DisplayName: fmt.Sprint("Board ", i), Archived: i == 11}
	}
	for i := range 300 {
		c := board.Card{ID: fmt.Sprintf("k_%03d", 299-i), Title: fmt.Sprint("Synthetic ", i), Description: strings.Repeat("Text of a card. ", 60), Priority: board.P1,
			Status: statuses[i/12%7], DueDate: at.AddDate(0, 0, i).Format(time.DateOnly), Labels: []string{"b", "a"}, CreatedAt: at.Add(time.Duration(i)), UpdatedAt: at.Add(time.Duration(i) * time.Hour)}
		for n := range 1 + (499-i)/300 {
			c.Comments = append(c.Comments, board.Comment{ID: fmt.Sprint("c", n), Author: "ada", Body: fmt.Sprint("Comment ", n, strings.Repeat(" and more", 20)), CreatedAt: at.Add(time.Duration(n))})
		}
		for n := range i % 4 {
			c.Audit = append(c.Audit, board.AuditEntry{Action: "moved", Actor: "ada", FromBoard: "board-00", ToBoard: "board-01", CreatedAt: at.Add(time.Duration(n))})
		}
		if c.Status == board.Done {
			done := at.Add(time.Duration(i) * time.Minute)
			c.DoneAt = &done
		}
		b := &boards[i%12]
		b.Cards = append(b.Cards, c)
	}
	comments := 0
	for _, b := range boards {
		var ids []string
		for _, status := range append(slices.Clone(board.ActiveStatuses), board.Done) {
			for _, c := range b.Cards {
				if c.Status == status {
					ids = append(ids, c.ID)
					comments += len(c.Comments)
				}
			}
		}
		order[b.Name] = strings.Join(ids, " ")
	}
	must(emptyProject())(t)
	start := time.Now()
	p := newProject(t)
	opened := time.Since(start)
	start = time.Now()
	n := must(p.ImportModel(t.Context(), boards))(t)
	wrote := time.Since(start)
	start = time.Now()
	got := must(p.BoardModel(t.Context()))(t)
	t.Logf("%d beads, %d comments: copy and open %v, ImportModel %v, BoardModel %v", n, comments, opened.Round(time.Millisecond), wrote.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	if n != 312 || comments != 500 {
		t.Errorf("%d beads and %d comments are not the whole inventory", n, comments)
	}
	sameModel(t, got, boards, order)
}
