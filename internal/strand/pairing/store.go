package pairing

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/routing"
)

// Store.Dir is a trusted private directory for one authenticated owner, shared
// across their local clients. It is never derived from a workspace or issue ID.
type Store struct{ Dir string }

const (
	fileName = "pairing.json"
	maxBytes = 16 << 20
)

var errState = errors.New("invalid private Strand picker state")

func (st Store) directory() error {
	if st.Dir == "" {
		return errState
	}
	info, err := os.Lstat(filepath.Clean(st.Dir))
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("Strand picker requires a private directory")
	}
	return nil
}

func (s State) valid() bool {
	if s.Version != 1 || !id(s.Revision) || s.Links == nil || s.Places == nil {
		return false
	}
	type key struct {
		space routing.Space
		graph strand.BeadRef
	}
	linked, seen := map[key]bool{}, map[key]bool{}
	pinned, selected := map[routing.Space]bool{}, map[routing.Space]bool{}
	launch := map[strand.BeadRef]bool{}
	for _, l := range s.Links {
		k := key{l.Space, l.Bead}
		if !ValidSpace(l.Space) || !validRef(l.Bead) || linked[k] || (l.Pinned && pinned[l.Space]) || (l.Launch && launch[l.Bead]) {
			return false
		}
		linked[k] = true
		if l.Pinned {
			pinned[l.Space] = true
		}
		if l.Launch {
			launch[l.Bead] = true
		}
	}
	for _, p := range s.Places {
		k := key{p.Space, p.Graph}
		if !ValidSpace(p.Space) || !validRef(p.Graph) || !validRef(p.Bead) || p.Graph.Project != p.Bead.Project || seen[k] {
			return false
		}
		seen[k] = true
		if p.Selected {
			if selected[p.Space] || !linked[k] {
				return false
			}
			selected[p.Space] = true
		}
		for bead := range p.Drafts {
			if !id(bead) {
				return false
			}
		}
		delete(linked, k)
	}
	return len(linked) == 0
}

// Load is read-only. A reader sees one complete revision even during a write.
func (st Store) Load() (State, error) {
	empty := State{Version: 1, Revision: "0", Links: []routing.Link{}, Places: []place{}}
	if err := st.directory(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return empty, nil
		}
		return State{}, err
	}
	f, err := os.OpenFile(filepath.Join(st.Dir, fileName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return State{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return State{}, errState
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return State{}, err
	}
	var s State
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if len(b) > maxBytes || !utf8.Valid(b) || dec.Decode(&s) != nil || dec.Decode(new(any)) != io.EOF || !s.valid() {
		return State{}, errState
	}
	return s, nil
}

// Update checks the displayed revision inside the writer lock. No network,
// graph or session operations are performed while holding it.
func (st Store) Update(w routing.World, c Change) (State, error) {
	return st.UpdateChecked(w, c, nil)
}

// UpdateChecked lets a service recheck the session and grants immediately
// before publishing a change, even if another process held the lock. The
// guard must not reenter this store.
func (st Store) UpdateChecked(w routing.World, c Change, guard func() error) (State, error) {
	if err := os.MkdirAll(st.Dir, 0700); err != nil {
		return State{}, err
	}
	if err := st.directory(); err != nil {
		return State{}, err
	}
	lock, err := os.OpenFile(filepath.Join(st.Dir, "pairing.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return State{}, err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return State{}, err
	}
	s, err := st.Load()
	if err != nil {
		return State{}, err
	}
	if err := s.apply(w, c); err != nil {
		return State{}, err
	}
	s.Revision = rand.Text()
	if !s.valid() {
		return State{}, errState
	}
	b, err := json.Marshal(s)
	if err != nil || len(b) > maxBytes {
		return State{}, errors.New("could not encode Strand picker within 16 MiB")
	}
	f, err := os.CreateTemp(st.Dir, ".pairing-")
	if err != nil {
		return State{}, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return State{}, err
	}
	if guard != nil {
		if err = guard(); err != nil {
			return State{}, err
		}
	}
	if err = os.Rename(f.Name(), filepath.Join(st.Dir, fileName)); err != nil {
		return State{}, err
	}
	dir, err := os.Open(st.Dir)
	if err != nil {
		return State{}, err
	}
	defer dir.Close()
	return s, dir.Sync()
}
