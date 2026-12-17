package inbox

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
)

var errLog = errors.New("strand: the decision log is damaged")

const (
	takeoverPrefix = "takeover-"
	startPrefix    = "start-"
)

// entry explains one confirmed action. The store's signed state decides whether
// a review passed. This only adds who was told what, and what they saw.
type entry struct {
	Action   Action          `json:"action"`
	Note     string          `json:"note,omitempty"`
	Gate     review.Gate     `json:"gate"`
	Version  string          `json:"version"`
	Revision string          `json:"revision"` // the project as it was shown
	By       access.Identity `json:"by"`
	At       time.Time       `json:"at"`
	Evidence map[string]part `json:"evidence,omitempty"`
	Releases []string        `json:"releases,omitempty"` // as predicted
	From     string          `json:"from,omitempty"`     // previous assignee, for a takeover
	Done     bool            `json:"done,omitempty"`     // takeovers only
}

// ledger is a private folder of signed files for one project.
type ledger struct {
	dir string
	key [32]byte
}

func (s Service) ledger() ledger {
	return ledger{filepath.Join(s.Dir, key("project", s.Project)), s.Key}
}

// key names a file or review by everything that identifies it.
func key(parts ...any) string {
	raw, _ := json.Marshal(append([]any{"strand-inbox-v1"}, parts...)) // plain values only
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// The name is signed too, so one valid file can't stand in for another.
func (l ledger) mac(name string, payload []byte) []byte {
	m := hmac.New(sha256.New, l.key[:])
	m.Write([]byte("strand-inbox-v1\x00" + name + "\x00"))
	m.Write(payload)
	return m.Sum(nil)
}

type envelope struct {
	Payload json.RawMessage
	MAC     []byte
}

func (l ledger) read(name string, v any) (bool, error) {
	path := filepath.Join(l.dir, name+".json")
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return false, errLog
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var e envelope
	if json.Unmarshal(raw, &e) != nil || !hmac.Equal(e.MAC, l.mac(name, e.Payload)) || json.Unmarshal(e.Payload, v) != nil {
		return false, errLog
	}
	return true, nil
}

// write replaces a file in one step and syncs it. Hold the lock.
func (l ledger) write(name string, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(envelope{payload, l.mac(name, payload)})
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(l.dir, ".part-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(l.dir, name+".json")); err != nil {
		return err
	}
	d, err := os.Open(l.dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func (l ledger) list(prefix string) ([]string, error) {
	files, err := os.ReadDir(l.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, f := range files {
		if name, ok := strings.CutSuffix(f.Name(), ".json"); ok && strings.HasPrefix(name, prefix) {
			out = append(out, name)
		}
	}
	return out, err
}

// lock lets one decision through at a time. Take it before the store's lock.
func (l ledger) lock(ctx context.Context) (func(), error) {
	if l.key == [32]byte{} {
		return nil, gates.ErrAuthority
	}
	if err := os.Mkdir(l.dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(l.dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
