package boardstore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
)

func TestManagedGenerationIntegrity(t *testing.T) {
	if testing.Short() {
		t.Skip("requires embedded bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
	ctx := t.Context()
	root := t.TempDir()
	seed := board.NewStore(root, time.Now)
	if _, err := seed.CreateBoard("sample"); err != nil {
		t.Fatal(err)
	}
	c, err := seed.CreateCard("sample", board.CardInput{Title: "Original", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = seed.AddAttachment("sample", c.ID, "payload.txt", "text/plain", strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	initial, err := seed.ReadWithArchive("sample")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "managed")
	if err := Initialize(ctx, path, []board.Board{initial}, root); err != nil {
		t.Fatal(err)
	}
	backend, err := OpenBackend(path, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(path, "CURRENT")
	data, err := os.ReadFile(pointer)
	if err != nil {
		t.Fatal(err)
	}
	var h head
	if err = json.Unmarshal(data, &h); err != nil || len(h.Files) != 1 {
		t.Fatal("missing attachment inventory", err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkRefused := func() {
		t.Helper()
		if _, err := backend.AddComment("sample", c.ID, "client", "new"); err == nil {
			t.Fatal("write replaced damaged or changed storage")
		}
		if current, err := os.ReadFile(pointer); err != nil || string(current) != string(data) {
			t.Fatal("unexpected publication", err)
		}
	}
	// Never trust an altered pointer even when the model is in the cache.
	h.Previous = "generation-42"
	changed, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	write(pointer, changed)
	if _, err := backend.Load("sample"); !errors.Is(err, errInvalid) {
		t.Fatal("accepted changed head", err)
	}
	write(pointer, data)
	folder := filepath.Join(path, h.Current)
	file := filepath.Join(folder, "payloads", strings.TrimPrefix(h.Files[0].Path, "kanban/"))
	write(file, []byte("xyz"))
	checkRefused()
	write(file, []byte("abc"))
	// External bd writes are unsupported. Their presence must stop publication
	// even when the compatibility view cannot express the change.
	p, err := migration.OpenProject(ctx, filepath.Join(folder, "repo"))
	if err != nil {
		t.Fatal(err)
	}
	addUnmanagedRow(t, ctx, p)
	checkRefused()
	if _, err := OpenBackend(path, time.Now); err == nil {
		t.Fatal("reopened modified generation")
	}
}

func addUnmanagedRow(t *testing.T, ctx context.Context, p *migration.Project) {
	t.Helper()
	snapshot, err := p.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Create(ctx, snapshot.Revision, store.NewIssue{Title: "Outside edit"}); err != nil {
		t.Fatal(err)
	}
}
