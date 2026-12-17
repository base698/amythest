package notelinks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
)

const maxLedger = 16 << 20

type association struct {
	Source Ref             `json:"source"`
	Target strand.BeadRef  `json:"target"`
	Author access.Identity `json:"author"`
}

type ledger struct {
	Version int           `json:"version"`
	Links   []association `json:"links"`
}

func readLedger(path string) (*Attachments, string, error) {
	a := &Attachments{by: map[edge]access.Identity{}}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return a, "empty", nil
	}
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return nil, "", ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxLedger+1))
	var saved ledger
	if err != nil || len(raw) > maxLedger || json.Unmarshal(raw, &saved) != nil || saved.Version != 1 || saved.Links == nil {
		return nil, "", ErrInvalid
	}
	// This is a private machine-written format. Reject unknown, duplicate
	// or differently cased keys instead of partially importing the ledger.
	canonical, err := json.Marshal(saved)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, "", ErrInvalid
	}
	for _, link := range saved.Links {
		r := link.Source
		work := r == Work(r.Run, r.Key) && valid(r.Run) && valid(r.Key)
		message := r == Message(r.Conversation, r.Message) && valid(r.Conversation) && valid(r.Message)
		e := edge{r, Bead(link.Target)}
		if !work && !message || !valid(link.Target.Project) || !valid(link.Target.Bead) || !validAuthor(link.Author) || a.by[e] != "" {
			return nil, "", ErrInvalid
		}
		a.by[e] = link.Author
	}
	sum := sha256.Sum256(raw)
	return a, hex.EncodeToString(sum[:]), nil
}

// WithAttachments serializes changes across processes. The callback receives
// a request-local ledger. Only additive changes survive a successful guard.
// Re-authorize inside guard immediately before publishing the staged bytes.
func WithAttachments(dir string, write bool, use func(*Attachments, string) error, guard func() error) error {
	if !filepath.IsAbs(dir) || guard == nil || use == nil {
		return ErrInvalid
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	lock, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	st, err := lock.Stat()
	if err != nil || st.Mode().Perm()&0077 != 0 {
		return ErrInvalid
	}
	mode := syscall.LOCK_SH
	if write {
		mode = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(lock.Fd()), mode); err != nil {
		return err
	}
	path := filepath.Join(dir, "attachments.json")
	a, revision, err := readLedger(path)
	if err != nil {
		return err
	}
	count := len(a.by)
	if err := use(a, revision); err != nil {
		return err
	}
	if count == len(a.by) {
		return guard()
	}
	if !write {
		return ErrForbidden
	}
	saved := ledger{Version: 1}
	for e, by := range a.by {
		saved.Links = append(saved.Links, association{e.from, strand.BeadRef{Project: e.to.Project, Bead: e.to.Bead}, by})
	}
	slices.SortFunc(saved.Links, func(a, b association) int {
		if a.Target.Project != b.Target.Project {
			return strings.Compare(a.Target.Project, b.Target.Project)
		}
		if a.Target.Bead != b.Target.Bead {
			return strings.Compare(a.Target.Bead, b.Target.Bead)
		}
		return strings.Compare(messageURL(a.Source), messageURL(b.Source))
	})
	data, err := json.Marshal(saved)
	if err != nil || len(data) > maxLedger {
		return ErrInvalid
	}
	tmp, err := os.CreateTemp(dir, ".attachments-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err = guard(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return lock.Sync()
}
