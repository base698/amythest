package boardstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/migration"
	"golang.org/x/sys/unix"
)

// Attachments indexes only verified payload locations from a trusted migration
// inventory. Board membership can change without moving the original bytes.
type Attachments struct {
	root  string
	files map[attachmentKey]migration.Attachment
}

type attachmentKey struct{ card, id string }

func NewAttachments(kanbanRoot string, inv migration.Inventory) (*Attachments, error) {
	if !filepath.IsAbs(kanbanRoot) || len(inv.Blockers()) != 0 {
		return nil, errors.New("attachments require an absolute Kanban root and a clean inventory")
	}
	out := &Attachments{root: kanbanRoot, files: map[attachmentKey]migration.Attachment{}}
	for _, b := range inv.Boards {
		for _, a := range b.Attachments {
			key := attachmentKey{a.Card, a.ID}
			_, used := out.files[key]
			if used || !component(b.ID) || !component(a.Card) || !component(a.ID) ||
				a.Ref != migration.Ref("attachment", a.Card, a.ID) ||
				path.Dir(a.Path) != path.Join("kanban", b.ID, "attachments", a.Card) || path.Clean(a.Path) != a.Path {
				return nil, fmt.Errorf("invalid or duplicate attachment %q", a.Ref)
			}
			out.files[key] = a
		}
	}
	return out, nil
}

func component(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}

func (v *View) ListAttachments(name, cardID string) ([]board.Attachment, error) {
	link, err := v.ResolveCard(cardID)
	if err != nil || link.Board != name || (!v.includeDoneFiles && link.Card.Status == board.Done) {
		return nil, os.ErrNotExist
	}
	return link.Card.Attachments, nil
}

func (v *View) OpenAttachment(name, cardID, id string) (*os.File, board.Attachment, error) {
	all, err := v.ListAttachments(name, cardID)
	if err != nil {
		return nil, board.Attachment{}, err
	}
	for _, a := range all {
		if a.ID == id {
			f, err := v.source.files.open(cardID, a)
			if err != nil {
				return nil, board.Attachment{}, err
			}
			return f, a, nil
		}
	}
	return nil, board.Attachment{}, os.ErrNotExist
}

func (files *Attachments) open(card string, a board.Attachment) (*os.File, error) {
	if files == nil {
		return nil, errors.New("attachment storage is not configured")
	}
	item, ok := files.files[attachmentKey{card, a.ID}]
	if !ok {
		return nil, os.ErrNotExist
	}
	if !component(a.Filename) || path.Base(item.Path) != a.ID+"-"+a.Filename || a.Size != item.Size || a.Size < 0 || a.Size > board.MaxAttachmentSize {
		return nil, errors.New("attachment differs from inventory")
	}

	// Never resolve a link, including in a parent directory. Hold a descriptor
	// to each parent until the next component has been opened.
	dir, err := os.OpenFile(files.root, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(item.Path, "kanban/"), "/")
	for i, part := range parts {
		if !component(part) {
			dir.Close()
			return nil, errors.New("invalid attachment path")
		}
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		fd, err := unix.Openat(int(dir.Fd()), part, flags, 0)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = os.NewFile(uintptr(fd), part)
	}
	f := dir
	if err := verify(f, item); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func verify(f *os.File, item migration.Attachment) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != item.Size {
		return errors.New("invalid attachment file")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, item.Size+1))
	if err != nil {
		return err
	}
	if n != item.Size || hex.EncodeToString(h.Sum(nil)) != item.SHA256 {
		return errors.New("attachment checksum mismatch")
	}
	_, err = f.Seek(0, io.SeekStart)
	return err
}
