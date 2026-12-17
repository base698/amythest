package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/base698/amythest/internal/strand/store"
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

const configDir = "strand-remotes"

type state struct {
	Version   int
	Name, URL string
	CheckedAt time.Time
	Failure   string
	Server    View
	Base      map[string]Fields
	Other     map[string]string
}

type Entry struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	ProjectID string `json:"project_id"`
}

func directory(repo string, create bool) (string, error) {
	dir := filepath.Join(repo, ".beads", configDir)
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("expected a private Strand remotes directory")
	}
	return dir, nil
}

// List only reads the named configuration. No network, secrets or bd writes.
func List(repo, project string) ([]Entry, error) {
	entries := []Entry{}
	dir, err := directory(repo, false)
	if errors.Is(err, os.ErrNotExist) {
		return entries, nil
	}
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok {
			continue
		}
		st, err := load(dir, name, project)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{name, st.URL, st.Server.ProjectID})
	}
	return entries, nil
}

func load(dir, name, project string) (*state, error) {
	if !namePattern.MatchString(name) {
		return nil, errors.New("invalid remote name")
	}
	path := filepath.Join(dir, name+".json")
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("expected private remote state")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st state
	if json.Unmarshal(raw, &st) != nil || st.Name != name || st.Version != 1 || st.Base == nil || st.Other == nil ||
		st.Server.Beads == nil || st.Server.Revision == "" || st.CheckedAt.IsZero() {
		return nil, fmt.Errorf("invalid state for %q, preserve it and inspect before retrying", name)
	}
	if project == "" || st.Server.ProjectID != project {
		return nil, store.ErrProject
	}
	if _, err := endpoint(st.URL, project); err != nil {
		return nil, err
	}
	return &st, nil
}

// Serialize base changes across processes without holding the store's own
// lock over HTTP. Each local mutation still uses the exact store revision.
func lock(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "sync.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock remote state, retry after the current sync: %w", err)
	}
	return f, nil
}

func (st *state) save(dir string) error {
	f, err := os.CreateTemp(dir, ".sync-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(st)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, st.Name+".json")); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
