package boardstore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/migration"
)

// Backend owns a dedicated Beads project. A generation is immutable once
// published. The only commit point is replacing CURRENT after verifying
// every row and payload. The previous generation is kept for recovery.
// Locks span processes and include the read on which each change is based.
type Backend struct {
	dir    string
	now    func() time.Time
	loadMu sync.Mutex
	cached atomic.Pointer[generation]
}
type head struct {
	Current  string
	Previous string
	Project  string
	Export   string
	Hash     string
	Files    []migration.Attachment
}
type generation struct {
	head
	view  *View
	model []board.Board
	files *Attachments
}

var errInvalid = errors.New("invalid or modified Strand board generation")

// Initialize imports a verified copy once. Neither startup nor a failed
// request can bootstrap a new project or silently use a legacy board.
func Initialize(ctx context.Context, dir string, boards []board.Board, filesRoot string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errInvalid
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	b := &Backend{dir: dir, now: time.Now}
	// Ensure the imported model can pass through the same lossless
	// projection required by subsequent edits before publishing it.
	scratch, err := os.MkdirTemp(dir, ".check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if _, err := board.Materialize(scratch, boards, time.Now); err != nil {
		return err
	}
	template := filepath.Join(dir, "template")
	if _, err := migration.CreateProject(ctx, template, "am"); err != nil {
		return err
	}
	if err := syncTree(template); err != nil {
		return err
	}
	return b.lock(true, func() error {
		_, err := b.commit(ctx, nil, boards, filesRoot)
		return err
	})
}

func OpenBackend(dir string, now func() time.Time) (board.Backend, error) {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || !filepath.IsAbs(dir) || now == nil {
		return nil, errInvalid
	}
	b := &Backend{dir: dir, now: now}
	if err := b.read(func(g *generation) error { return nil }); err != nil {
		return nil, err
	}
	b.cleanOrphanedOps()
	return b, nil
}

// cleanOrphanedOps removes leftover .operation-* scratch directories from
// crashed writers without touching published generations.
func (b *Backend) cleanOrphanedOps() {
	_ = b.lock(true, func() error {
		entries, err := os.ReadDir(b.dir)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), ".operation-") {
				_ = os.RemoveAll(filepath.Join(b.dir, e.Name()))
			}
		}
		return nil
	})
}

func (b *Backend) lock(exclusive bool, fn func() error) error {
	f, err := os.OpenFile(filepath.Join(b.dir, "writer.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	if err = syscall.Flock(int(f.Fd()), mode); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func syncTree(root string) error {
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if !d.Type().IsRegular() {
			return errInvalid
		}
		return syncPath(path)
	})
	if err != nil {
		return err
	}
	slices.Reverse(dirs)
	for _, p := range dirs {
		if err = syncPath(p); err != nil {
			return err
		}
	}
	return nil
}
func validGen(name string) bool {
	id, ok := strings.CutPrefix(name, "generation-")
	_, err := strconv.ParseUint(id, 10, 32)
	return ok && err == nil
}
func projectID(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, ".beads", "metadata.json"))
	if err != nil {
		return "", err
	}
	var ref struct {
		ID string `json:"project_id"`
	}
	if json.Unmarshal(raw, &ref) != nil || ref.ID == "" {
		return "", errInvalid
	}
	return ref.ID, nil
}
func hashGeneration(meta head, model []board.Board) (string, error) {
	meta.Hash = ""
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(meta); err != nil {
		return "", err
	}
	if err := json.NewEncoder(h).Encode(model); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func (b *Backend) current(ctx context.Context) (*generation, error) {
	return b.load(ctx, false)
}

func (b *Backend) load(ctx context.Context, refresh bool) (*generation, error) {
	data, err := os.ReadFile(filepath.Join(b.dir, "CURRENT"))
	if err != nil {
		return nil, err
	}
	var h head
	if json.Unmarshal(data, &h) != nil || !validGen(h.Current) || h.Project == "" || h.Hash == "" ||
		h.Previous != "" && (!validGen(h.Previous) || h.Previous == h.Current) {
		return nil, errInvalid
	}
	folder := filepath.Join(b.dir, h.Current)
	repo := filepath.Join(folder, "repo")
	id, err := projectID(repo)
	if err != nil || id != h.Project {
		return nil, errInvalid
	}
	if !refresh {
		if v := b.cached.Load(); v != nil && reflect.DeepEqual(h, v.head) {
			return v, nil
		}
		// Serialize cold-cache loads so concurrent readers do not stampede bd.
		b.loadMu.Lock()
		defer b.loadMu.Unlock()
		if v := b.cached.Load(); v != nil && reflect.DeepEqual(h, v.head) {
			return v, nil
		}
	}
	p, err := migration.OpenProject(ctx, repo)
	if err != nil {
		return nil, err
	}
	model, digest, err := p.BoardSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	hash, err := hashGeneration(h, model)
	if err != nil || hash != h.Hash || digest != h.Export {
		return nil, errInvalid
	}
	g := makeGeneration(folder, h, model)
	b.cached.Store(g)
	return g, nil
}

func makeGeneration(folder string, h head, model []board.Board) *generation {
	files := &Attachments{root: filepath.Join(folder, "payloads"), files: map[attachmentKey]migration.Attachment{}}
	for _, item := range h.Files {
		files.files[attachmentKey{item.Card, item.ID}] = item
	}
	v := &View{boards: map[string]board.Board{}}
	for _, value := range model {
		v.boards[value.Name] = value
	}
	return &generation{h, v, model, files}
}

// Pass an existing file descriptor to keep a download valid across moves
// and garbage collection. Verify on every copy, including staged uploads.
func copyPayload(root, dest string, prior *Attachments, name, card string, a board.Attachment) (migration.Attachment, error) {
	var empty migration.Attachment
	if !component(name) || !component(card) || !component(a.ID) || !component(a.Filename) || a.Size < 0 || a.Size > board.MaxAttachmentSize {
		return empty, errInvalid
	}
	rel := filepath.Join(name, "attachments", card, a.ID+"-"+a.Filename)
	var in *os.File
	var err error
	if prior != nil {
		in, err = prior.open(card, a)
	} else {
		if !filepath.IsAbs(root) {
			return empty, errInvalid
		}
		src := root
		for _, part := range strings.Split(rel, string(os.PathSeparator)) {
			src = filepath.Join(src, part)
			st, err := os.Lstat(src)
			if err != nil {
				return empty, err
			}
			if st.Mode()&os.ModeSymlink != 0 {
				return empty, errInvalid
			}
		}
		in, err = os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	}
	if err != nil {
		return empty, err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != a.Size {
		return empty, errInvalid
	}
	path := filepath.Join(dest, rel)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return empty, err
	}
	h := sha256.New()
	n, copyErr := io.Copy(h, io.LimitReader(in, a.Size+1))
	if copyErr != nil {
		return empty, copyErr
	}
	if n != a.Size {
		return empty, errInvalid
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if prior != nil && sum != prior.files[attachmentKey{card, a.ID}].SHA256 {
		return empty, errInvalid
	}
	// Hardlink verified immutable files when on the same filesystem to avoid
	// duplicating attachment bytes on every write; fall back to copying across devices.
	srcPath := ""
	if prior != nil {
		srcPath = filepath.Join(prior.root, strings.TrimPrefix(prior.files[attachmentKey{card, a.ID}].Path, "kanban/"))
	} else {
		srcPath = filepath.Join(root, rel)
	}
	if linkErr := os.Link(srcPath, path); linkErr != nil {
		if _, err = in.Seek(0, io.SeekStart); err != nil {
			return empty, err
		}
		out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return empty, err
		}
		copied, werr := io.Copy(out, io.LimitReader(in, a.Size+1))
		if err = errors.Join(werr, out.Close()); err != nil {
			return empty, err
		}
		if copied != a.Size {
			return empty, errInvalid
		}
	}
	return migration.Attachment{Ref: migration.Ref("attachment", card, a.ID), Card: card, ID: a.ID, Size: a.Size, Path: "kanban/" + rel, SHA256: sum}, nil
}

func payloads(boards []board.Board, root, dest string, prior *Attachments) ([]migration.Attachment, error) {
	var out []migration.Attachment
	for _, b := range boards {
		for _, c := range b.Cards {
			for _, a := range c.Attachments {
				item, err := copyPayload(root, dest, prior, b.Name, c.ID, a)
				if err != nil {
					return nil, err
				}
				out = append(out, item)
			}
		}
	}
	return out, nil
}

func (b *Backend) commit(ctx context.Context, prev *generation, boards []board.Board, src string) (bool, error) {
	folder, err := os.MkdirTemp(b.dir, "generation-")
	if err != nil {
		return false, err
	}
	published := false
	defer func() {
		if !published {
			os.RemoveAll(folder)
		}
	}()
	repo := filepath.Join(folder, "repo")
	if err = os.CopyFS(repo, os.DirFS(filepath.Join(b.dir, "template"))); err != nil {
		return false, err
	}
	id, err := projectID(repo)
	if err != nil || prev != nil && id != prev.Project {
		return false, errInvalid
	}
	p, err := migration.OpenProject(ctx, repo)
	if err != nil {
		return false, err
	}
	if _, err = p.ImportModel(ctx, boards); err != nil {
		return false, fmt.Errorf("verify new Beads generation: %w", err)
	}
	model, digest, err := p.BoardSnapshot(ctx)
	if err != nil {
		return false, err
	}
	h := head{Project: id, Current: filepath.Base(folder), Export: digest}
	if prev != nil {
		h.Previous = prev.Current
	}
	h.Files, err = payloads(model, src, filepath.Join(folder, "payloads"), nil)
	if err != nil {
		return false, err
	}
	h.Hash, err = hashGeneration(h, model)
	if err != nil {
		return false, err
	}
	if err = syncTree(folder); err != nil {
		return false, err
	}
	if err = syncPath(b.dir); err != nil {
		return false, err
	}
	f, err := os.CreateTemp(b.dir, ".head-")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(h); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if err = os.Rename(f.Name(), filepath.Join(b.dir, "CURRENT")); err != nil {
		return false, err
	}
	published = true
	b.cached.Store(makeGeneration(folder, h, model))
	if err = syncPath(b.dir); err != nil {
		return true, fmt.Errorf("published board generation, sync failed: %w", err)
	}
	if prev != nil && validGen(prev.Previous) && prev.Previous != h.Current && prev.Previous != h.Previous {
		// Only remove a generation this writer superseded, never a directory
		// discovered by scanning the workspace or an operator's backup.
		os.RemoveAll(filepath.Join(b.dir, prev.Previous))
	}
	return true, nil
}

func (b *Backend) read(fn func(*generation) error) error {
	return b.lock(false, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		g, err := b.current(ctx)
		if err != nil {
			return err
		}
		return fn(g)
	})
}

// Reuse the exact validation, placement and audit rules of board.Store.
// The scratch files are disposable. No request reads from them after the
// transaction and they are never a fallback for a failed Beads operation.
func (b *Backend) mutate(fn func(*board.Store) error) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	g, err := b.load(ctx, true)
	if err != nil {
		return false, err
	}
	scratch, err := os.MkdirTemp(b.dir, ".operation-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(scratch)
	s, err := board.Materialize(scratch, g.model, b.now)
	if err != nil {
		return false, err
	}
	if _, err = payloads(g.model, "", scratch, g.files); err != nil {
		return false, err
	}
	if err = fn(s); err != nil {
		return false, err
	}
	next, err := s.ExportModel()
	if err != nil {
		return false, err
	}
	slices.SortFunc(next, func(a, b board.Board) int { return cmp.Compare(a.Name, b.Name) })
	return b.commit(ctx, g, next, scratch)
}
func (b *Backend) write(fn func(*board.Store) error) error {
	return b.lock(true, func() error { _, err := b.mutate(fn); return err })
}
