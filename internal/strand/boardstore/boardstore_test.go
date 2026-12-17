package boardstore

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/migration"
)

func TestTextEditAllowlist(t *testing.T) {
	title, blank := " next ", ""
	labels := []string{}
	priority, status, blocked := board.P1, board.Ready, false
	for _, patch := range []board.CardPatch{
		{DueDate: &blank}, {Milestone: &blank}, {Priority: &priority}, {Status: &status},
		{Assignee: &blank}, {Agent: &blank}, {Blocked: &blocked}, {Labels: &labels},
	} {
		patch.Title = &title
		if e, err := textEdit(patch); !errors.Is(err, ErrUnsupported) || e.Title != nil {
			t.Fatalf("accepted partial edit %+v", patch)
		}
	}
	for _, bad := range []string{" ", "x\ny", "x\x00y", strings.Repeat("x", 201)} {
		if _, err := textEdit(board.CardPatch{Title: &bad, Description: &blank}); err == nil {
			t.Fatal("invalid title accepted")
		}
	}
	edit, err := textEdit(board.CardPatch{Title: &title, Description: &blank, ExpectedDescription: &blank})
	if err != nil || *edit.Title != "next" || *edit.Description != "" {
		t.Fatalf("bad edit: %+v, %v", edit, err)
	}
}

func TestAttachmentsRejectSubstitution(t *testing.T) {
	root := t.TempDir()
	a := board.Attachment{ID: "a", Filename: "notes.txt", Size: 4}
	item := migration.Attachment{ID: "a", Card: "c", Ref: migration.Ref("attachment", "c", "a"), Path: "kanban/home/attachments/c/a-notes.txt", Size: 4, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("safe")))}
	inv := migration.Inventory{Boards: []migration.Board{{ID: "home", Attachments: []migration.Attachment{item}}}}
	files, err := NewAttachments(root, inv)
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	refuse := func() {
		t.Helper()
		if f, err := files.open("c", a); err == nil {
			f.Close()
			t.Fatal("accepted substituted payload")
		}
	}
	dir := filepath.Join(root, "home", "attachments", "c")
	file := filepath.Join(dir, "a-notes.txt")
	check(os.MkdirAll(dir, 0700))
	check(os.WriteFile(file, []byte("evil"), 0600))
	refuse()
	check(os.WriteFile(file, []byte("safe"), 0600))
	check(os.Rename(file, file+".real"))
	check(os.Symlink(file+".real", file))
	refuse()
	check(os.Remove(file))
	check(os.Rename(file+".real", file))
	check(os.Rename(dir, dir+".real"))
	check(os.Symlink(dir+".real", dir))
	refuse()
	inv.Boards[0].Attachments[0].Path = "kanban/home/attachments/c/../../board.md"
	if _, err := NewAttachments(root, inv); err == nil {
		t.Fatal("traversal accepted")
	}
}

func TestArchiveValidation(t *testing.T) {
	v := View{boards: map[string]board.Board{"test": {Name: "test"}}}
	if _, err := v.ListArchived("test", strings.Repeat("q", 201), 1); err == nil {
		t.Fatal("long query accepted")
	}
	for _, limit := range []int{-1, 0, 101} {
		if _, err := v.ListArchived("test", "", limit); err == nil {
			t.Fatal("bad limit accepted")
		}
	}
	if _, err := v.Load("missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing board: %v", err)
	}
	if got, err := v.ListArchived("test", "", 1); err != nil || got == nil || len(got) != 0 {
		t.Fatal("expected empty array")
	}
}
