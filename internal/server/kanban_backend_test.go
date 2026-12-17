package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/tasks"
)

// otherBoards is a backend that isn't a *board.Store. Its task moves use only
// what another package can build.
type otherBoards struct {
	board.Backend
	moves int
}

func (b *otherBoards) WithTaskMoveBoard(name string, fn func(*board.TaskMoveBoard) error) error {
	return b.Backend.WithTaskMoveBoard(name, func(tx *board.TaskMoveBoard) error {
		b.moves++
		return fn(board.NewTaskMoveBoard(tx.Create, tx.DeleteExact))
	})
}

// useBoardBackend replaces the opener and returns the directories it was given.
func useBoardBackend(t *testing.T, open func(string) (board.Backend, error)) *[]string {
	t.Helper()
	var opened []string
	previous := openBoardBackend
	t.Cleanup(func() { openBoardBackend = previous })
	openBoardBackend = func(dir string, now func() time.Time) (board.Backend, error) {
		if now == nil {
			t.Error("opened without a clock")
		}
		opened = append(opened, dir)
		return open(dir)
	}
	return &opened
}

func privateBoards(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "boards")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func fileTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestStrandBoardsServeEveryClient(t *testing.T) {
	legacy := t.TempDir()
	old := board.NewStore(legacy, time.Now)
	if _, err := old.CreateBoard("legacy"); err != nil {
		t.Fatal(err)
	}
	stale, err := old.CreateCard("legacy", board.CardInput{Title: "Old card"})
	if err != nil {
		t.Fatal(err)
	}
	before := fileTree(t, legacy)

	dir := privateBoards(t)
	migrated := &otherBoards{Backend: board.NewStore(dir, time.Now)}
	if _, err := migrated.CreateBoardWithInput(board.BoardInput{Name: "studio"}); err != nil {
		t.Fatal(err)
	}
	opened := useBoardBackend(t, func(string) (board.Backend, error) { return migrated, nil })
	t.Setenv("KANBAN_ROOT", legacy)
	t.Setenv("AMYTHEST_STRAND_BOARDS", dir)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Studio":"board:studio"}`)
	s := privateTestServer(t)
	if real, err := filepath.EvalSymlinks(dir); err != nil || len(*opened) != 1 || (*opened)[0] != real {
		t.Fatal("opened", *opened, err)
	}

	token, session, err := s.kanbanAuth.NewSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://notes.example.com"+path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
		r.Header.Set("X-CSRF-Token", session.CSRF)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}

	// Board API.
	if w := call("GET", "/kanban/api/boards", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "studio") || strings.Contains(w.Body.String(), "legacy") {
		t.Fatal(w.Code, w.Body.String())
	}
	w := call("POST", "/kanban/api/boards/studio/cards", `{"title":"New card","status":"ready"}`)
	var card board.Card
	if w.Code/100 != 2 || json.Unmarshal(w.Body.Bytes(), &card) != nil || card.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("GET", "/kanban/api/boards/legacy", ""); w.Code != 404 {
		t.Fatal("the old board is still served", w.Code)
	}
	// Work links, the Strand view and the renderer's list.
	if !s.workCardExists(card.ID) || s.workCardExists(stale.ID) {
		t.Fatal("Work resolves cards from the wrong boards")
	}
	if view, err := s.strand().BoardView("Studio", "studio"); err != nil || len(view.Nodes) != 2 {
		t.Fatal(view, err)
	}
	if names := s.boardNames(); len(names) != 1 || names[0] != "studio" {
		t.Fatal(names)
	}
	// Moving a task out of a note uses the backend's own transaction.
	source := []byte("# Note\n\n- [ ] Ship it\n")
	if err := os.WriteFile(filepath.Join(s.cfg.Vault, "Note.md"), source, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Rescan(); err != nil {
		t.Fatal(err)
	}
	w = call("POST", "/api/tasks/move-to-board", fmt.Sprintf(
		`{"board":"studio","slug":"Note","line":3,"expectedText":"Ship it","expectedStatus":"open","expectedVersion":%q}`, tasks.FileVersion(source)))
	if w.Code != 200 || migrated.moves != 1 {
		t.Fatal(w.Code, w.Body.String(), migrated.moves)
	}
	if b, err := migrated.Load("studio"); err != nil || len(b.Cards) != 2 {
		t.Fatal(b, err)
	}
	if !maps.Equal(before, fileTree(t, legacy)) {
		t.Fatal("the old boards changed")
	}
}

func TestStrandBoardsNeverFallBack(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	mkdir := func(mode os.FileMode, parts ...string) string {
		t.Helper()
		path := filepath.Join(append([]string{base}, parts...)...)
		if err := os.MkdirAll(path, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	vault, data, legacy := mkdir(0o700, "vault"), mkdir(0o700, "data"), mkdir(0o700, "old")
	good, repo, open := mkdir(0o700, "boards"), mkdir(0o700, "repo"), mkdir(0o755, "open")
	media, inbox := mkdir(0o700, "media"), mkdir(0o700, "inbox")
	link, file := filepath.Join(base, "link"), filepath.Join(base, "file")
	if err := errors.Join(os.Symlink(good, link), os.WriteFile(file, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	via := filepath.Join(base, "via")
	if err := os.Symlink(vault, via); err != nil {
		t.Fatal(err)
	}
	mkdir(0o700, "vault", "inner")

	ok := func(string) (board.Backend, error) { return board.NewStore(good, time.Now), nil }
	type setup struct {
		dir, mode string
		env       map[string]string
		open      func(string) (board.Backend, error)
		opens     int
		want      string
	}
	for name, c := range map[string]setup{
		"relative":              {dir: "boards", want: "absolute path"},
		"blank":                 {dir: " ", want: "absolute path"},
		"missing":               {dir: filepath.Join(base, "none"), want: "existing directory"},
		"file":                  {dir: file, want: "existing directory"},
		"symlink":               {dir: link, want: "existing directory"},
		"readable by others":    {dir: open, want: "only its owner"},
		"vault":                 {dir: vault, want: "the vault"},
		"in vault":              {dir: filepath.Join(vault, "inner"), want: "the vault"},
		"in vault by link":      {dir: filepath.Join(via, "inner"), want: "the vault"},
		"around everything":     {dir: base, want: "must be separate"},
		"old boards":            {dir: legacy, want: "the Markdown boards"},
		"in old boards":         {dir: mkdir(0o700, "old", "studio"), want: "the Markdown boards"},
		"in data":               {dir: mkdir(0o700, "data", "boards"), want: "the data directory"},
		"in Work media":         {dir: mkdir(0o700, "media", "boards"), want: "Work storage"},
		"edited project":        {dir: repo, env: map[string]string{"AMYTHEST_STRAND_EDITS": fmt.Sprintf(`{"lab":{"repo":%q}}`, repo)}, want: "AMYTHEST_STRAND_EDITS"},
		"library":               {dir: repo, env: map[string]string{"AMYTHEST_STRAND_LIBRARY": fmt.Sprintf(`{"source":{"repo":%q}}`, repo)}, want: "AMYTHEST_STRAND_LIBRARY"},
		"export inside":         {dir: good, env: map[string]string{"AMYTHEST_STRAND_VIEWS": fmt.Sprintf(`{"lab":%q}`, filepath.Join(good, "lab.jsonl"))}, want: "AMYTHEST_STRAND_VIEWS"},
		"snapshot inside":       {dir: good, env: map[string]string{"AMYTHEST_STRAND_SNAPSHOT": filepath.Join(good, "s.jsonl")}, want: "AMYTHEST_STRAND_SNAPSHOT"},
		"inbox":                 {dir: inbox, env: map[string]string{"AMYTHEST_STRAND_INBOX": inbox}, want: "AMYTHEST_STRAND_INBOX"},
		"no auth":               {dir: good, mode: "off", want: "private authentication"},
		"static auth":           {dir: good, mode: "static", want: "private authentication"},
		"no password":           {dir: good, env: map[string]string{"AMYTHEST_PASSWORD": ""}, want: "private authentication"},
		"backend fails":         {dir: good, open: func(string) (board.Backend, error) { return nil, errors.New("locked") }, opens: 1, want: "locked"},
		"backend fails, usable": {dir: good, open: func(string) (board.Backend, error) { b, _ := ok(""); return b, errors.New("locked") }, opens: 1, want: "locked"},
		"nil backend":           {dir: good, open: func(string) (board.Backend, error) { return nil, nil }, opens: 1, want: "no storage"},
		"typed nil backend":     {dir: good, open: func(string) (board.Backend, error) { return (*board.Store)(nil), nil }, opens: 1, want: "no storage"},
	} {
		t.Run(name, func(t *testing.T) {
			if c.open == nil {
				c.open = ok
			}
			if c.mode == "" {
				c.mode = "private"
			}
			opened := useBoardBackend(t, c.open)
			for key, value := range map[string]string{
				"AMYTHEST_USERNAME": "owner", "AMYTHEST_PASSWORD": "correct horse", "AMYTHEST_SESSION_SECRET": "01234567890123456789012345678901",
				"KANBAN_USERNAME": "", "KANBAN_PASSWORD": "", "KANBAN_SESSION_SECRET": "", "KANBAN_ROOT": legacy, "AMYTHEST_STRAND_BOARDS": c.dir,
			} {
				t.Setenv(key, value)
			}
			for key, value := range c.env {
				t.Setenv(key, value)
			}
			cfg := config.Config{Vault: vault, DataDir: data, BaseURL: "/", AuthMode: c.mode, AuthPublicURL: "https://notes.example.com"}
			cfg.Work.MediaDir = media
			s, err := New(cfg)
			if err == nil {
				s.Close()
				t.Fatal("the server started")
			}
			if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "AMYTHEST_STRAND_BOARDS") {
				t.Fatalf("error %q doesn't mention %q", err, c.want)
			}
			if len(*opened) != c.opens {
				t.Fatal("opened", *opened)
			}
		})
	}
}

func TestStrandBoardsAreOptIn(t *testing.T) {
	opened := useBoardBackend(t, func(string) (board.Backend, error) { return nil, errors.New("not asked for") })
	legacy := t.TempDir()
	if _, err := board.NewStore(legacy, time.Now).CreateBoard("legacy"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KANBAN_ROOT", legacy)
	t.Setenv("AMYTHEST_STRAND_BOARDS", "")
	s := privateTestServer(t)
	if names := s.boardNames(); len(*opened) != 0 || len(names) != 1 || names[0] != "legacy" {
		t.Fatal(*opened, names)
	}
}
