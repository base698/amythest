// Package store edits a single, explicitly selected, local Beads project.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var (
	ErrProject  = errors.New("strand: wrong or unsupported Beads project")
	ErrStale    = errors.New("strand: stale revision")
	ErrPending  = errors.New("strand: unfinished write, call Recover")
	ErrConflict = errors.New("strand: recovery state diverged")
	ErrNotReady = errors.New("strand: bead is not claimable")
)

// Store pins the project and embedded database. It has no cached graph.
type Store struct {
	dir, bd string
	project project
	auth    *credentials
}

type project struct {
	ID       string `json:"project_id"`
	Database string `json:"dolt_database"`
	Backend  string `json:"backend"`
	Mode     string `json:"dolt_mode"`
}

func (s *Store) path(name string) string {
	return filepath.Join(s.dir, ".beads", name)
}

func (s *Store) check() (project, error) {
	var p project
	for _, name := range []string{"redirect", ".env", "http_target.json", "routes.jsonl", "proxied_server_client_info.json"} {
		if _, err := os.Lstat(s.path(name)); !errors.Is(err, os.ErrNotExist) {
			return p, fmt.Errorf("%w: unexpected %s", ErrProject, name)
		}
	}
	meta := s.path("metadata.json")
	if real, err := filepath.EvalSymlinks(meta); err != nil || real != meta {
		return p, fmt.Errorf("%w: expected local %s", ErrProject, meta)
	}
	raw, err := os.ReadFile(meta)
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(raw, &p); err != nil || p.Backend != "dolt" || p.Mode != "embedded" ||
		strings.TrimSpace(p.ID) == "" || !filepath.IsLocal(p.Database) || filepath.Base(p.Database) != p.Database || p.Database == "." {
		return p, fmt.Errorf("%w: expected embedded Dolt with project_id", ErrProject)
	}
	if s.project.ID != "" && s.project != p {
		return p, ErrProject
	}
	db := s.path(filepath.Join("embeddeddolt", p.Database, ".dolt"))
	if real, err := filepath.EvalSymlinks(db); err != nil || real != db {
		return p, fmt.Errorf("%w: expected local %s", ErrProject, db)
	}
	return p, nil
}

// Open verifies the local identity before any issue command. It never
// initializes a missing database, follows a redirect or recovers implicitly.
func Open(ctx context.Context, repo string) (*Store, error) {
	s, err := checkedStore(repo)
	if err != nil {
		return nil, err
	}
	if err := s.locked(ctx, (*transaction).validateContext); err != nil {
		return nil, err
	}
	return s, nil
}

// checkedStore checks local files only. Callers must validate bd context
// under strand.lock before issuing any issue command.
func checkedStore(repo string) (*Store, error) {
	if repo == "" {
		return nil, ErrProject
	}
	dir, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, bd: bd}
	s.project, err = s.check()
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (t *transaction) validateContext() error {
	var info struct {
		ID       string `json:"project_id"`
		Backend  string `json:"backend"`
		Mode     string `json:"dolt_mode"`
		Database string `json:"database"`
		Dir      string `json:"beads_dir"`
		Redirect bool   `json:"is_redirected"`
		Version  string `json:"bd_version"`
	}
	if err := t.query(&info, "context"); err != nil {
		return err
	}
	if info.Redirect || info.Dir != t.path("") || info.ID != t.project.ID || info.Database != t.project.Database ||
		info.Mode != t.project.Mode || info.Backend != t.project.Backend || !strings.HasPrefix(info.Version, "1.4.") {
		return fmt.Errorf("%w: bd 1.4 context mismatch", ErrProject)
	}
	return nil
}

type transaction struct {
	stage *stageRead
	*Store
	ctx  context.Context
	home string
	lock *os.File
}

// The lock file is permanent. Unlinking it would let a waiter lock a
// different inode. Pass the descriptor to bd so a surviving child still
// excludes recovery after its parent dies.
func (s *Store) locked(ctx context.Context, fn func(*transaction) error) error {
	if _, err := s.check(); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path("strand.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	waitStart := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	lockWait.observe(waitStart)
	// Project identity or routing may have changed while waiting, even on a cache hit.
	if _, err := s.check(); err != nil {
		return err
	}
	home, err := os.MkdirTemp("", "strand-bd-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	return fn(&transaction{Store: s, ctx: ctx, home: home, lock: f})
}

func environment(dir, home string) []string {
	// bd context verifies projects under the platform temporary root.
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		tmp = os.TempDir()
	}
	return []string{
		"TMPDIR=" + tmp, "HOME=" + home, "DOLT_ROOT_PATH=" + home, "XDG_CONFIG_HOME=" + home,
		"PATH=" + os.Getenv("PATH"), "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1",
		"BD_NON_INTERACTIVE=1", "DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1",
		"DOLT_DISABLE_EVENT_FLUSH=1", "DO_NOT_TRACK=1", "BEADS_ACTOR=strand",
	}
}

func (t *transaction) run(read bool, input string, args ...string) ([]byte, error) {
	if _, err := t.check(); err != nil {
		return nil, err
	}
	if !read && t.stage != nil {
		t.stage.seed = AreaCache{}
		t.stage.last = AreaCache{}
	}
	flags := []string{"--sandbox", "--json", "--db", t.path("embeddeddolt")}
	if read {
		flags = append(flags, "--readonly")
	}
	cmd := exec.CommandContext(t.ctx, t.bd, append(flags, args...)...)
	cmd.Dir, cmd.Env = t.dir, environment(t.dir, t.home)
	cmd.ExtraFiles = []*os.File{t.lock}
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		if t.ctx.Err() != nil {
			return nil, t.ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if exit.ExitCode() == 13 {
				return nil, ErrStale
			}
			msg := strings.TrimSpace(string(exit.Stderr))
			var detail struct{ Error string }
			if json.Unmarshal(out, &detail) == nil && detail.Error != "" {
				msg = detail.Error
			}
			return nil, fmt.Errorf("bd %s: %w: %s", args[0], err, msg)
		}
		return nil, err
	}
	_, err = t.check()
	return out, err
}

func (t *transaction) query(v any, args ...string) error {
	out, err := t.run(true, "", args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("bd %s: %w", args[0], err)
	}
	return nil
}
