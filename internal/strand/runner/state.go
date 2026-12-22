package runner

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/routing"
)

// Phase is how far a launch got. It says nothing about the bead.
type Phase string

const (
	Launching Phase = "launching" // an agent may or may not exist, see settle
	Running   Phase = "running"
	Ended     Phase = "ended" // the turn or process is over, the bead stays open
)

// Run is one agent, with everything it was given and who asked for it.
type Run struct {
	Key      string         `json:"key"`
	Bead     strand.BeadRef `json:"bead"`
	Order    Order          `json:"order"`
	Route    routing.Route  `json:"route,omitzero"` // without Config.Route, only its space
	Phase    Phase          `json:"phase"`
	Revision string         `json:"revision"`          // project snapshot it launched from
	Version  string         `json:"version,omitempty"` // reviewed version, if reviews are enforced
	Inputs   []Input        `json:"inputs"`
	Process  Process        `json:"process"`
	Started  time.Time      `json:"started"`
	Session  string         `json:"session,omitempty"` // the provider's own ID, once reported
	Outcome  string         `json:"outcome,omitempty"`

	selected []Input // as chosen, before delivery
}

func (r Run) Ref() RunRef { return RunRef{Bead: r.Bead, Key: r.Key} }

// RunRef names a run. The zero value means a person, rather than an agent.
type RunRef struct {
	Bead strand.BeadRef `json:"bead"`
	Key  string         `json:"key"`
}

// record is everything the runner remembers about one bead. Claim is the
// assignee it claims the bead with. It is saved before the claim, so after a
// crash the bead itself shows whether the claim landed.
type record struct {
	Bead  strand.BeadRef `json:"bead"`
	Claim string         `json:"claim,omitempty"`
	Order *Order         `json:"order,omitempty"`
	Runs  []Run          `json:"runs,omitempty"`
}

// pending returns the order that still needs an agent. An entry queued in
// Herdr counts only if the runner has never handled this bead, because its
// queued flag stays set after the launch.
func (rec *record) pending(queued *Order) *Order {
	order := rec.Order
	if order == nil && len(rec.Runs) == 0 {
		order = queued
	}
	if order == nil || slices.ContainsFunc(rec.Runs, func(r Run) bool { return r.Order.ID == order.ID }) {
		return nil
	}
	return order
}

// holds reports whether the runner has claimed the bead and still has it.
func (rec *record) holds(n *strand.Node) bool {
	return rec.Claim != "" && n.Assignee == rec.Claim && n.Status == "in_progress"
}

func (rec *record) last() *Run {
	if len(rec.Runs) == 0 {
		return nil
	}
	return &rec.Runs[len(rec.Runs)-1]
}

func newKey() string {
	var b [16]byte
	rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

// folder hashes the reference. IDs that differ only in case must not share a
// folder on macOS.
func (r *Runner) folder(ref strand.BeadRef) string {
	sum := sha256.Sum256([]byte(ref.Project + "\x00" + ref.Bead))
	return filepath.Join(r.Dir, hex.EncodeToString(sum[:16]))
}

func (r *Runner) load(ref strand.BeadRef) (record, error) {
	rec, err := readRecord(filepath.Join(r.folder(ref), "record.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return record{Bead: ref}, nil
	}
	if err == nil && rec.Bead != ref {
		err = fmt.Errorf("%w: launch record of %s names %s", history.ErrConflict, ref.Bead, rec.Bead.Bead)
	}
	return rec, err
}

func readRecord(path string) (rec record, err error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(raw, &rec); err != nil {
			err = fmt.Errorf("%s: %w", path, err)
		}
	}
	return rec, err
}

func (r *Runner) save(rec record) error {
	return writeJSON(filepath.Join(r.folder(rec.Bead), "record.json"), rec)
}

// writeJSON replaces a file in one step and syncs it before returning.
func writeJSON(path string, v any) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".part-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	err = enc.Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// lock serializes work on one bead between runners that share Dir. The kernel
// releases it if the process dies. A sweep never waits for it.
func (r *Runner) lock(ctx context.Context, ref strand.BeadRef, wait bool) (func(), error) {
	dir := r.folder(ref)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				// A process being forked right now briefly shares this file, so
				// closing it alone could leave the bead locked.
				syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		if !wait {
			f.Close()
			return nil, ErrBusy
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Every launch has a folder with two prepared files, agent and revoked. The
// first one linked to "decision" settles for good whether the agent may start.
// The start check in command links agent, and settle links revoked. Linking is
// atomic and never replaces a file, so exactly one of them can win.
const startCheck = `/bin/ln "$0/agent" "$0/decision" 2>/dev/null || exit 75; exec "$@"`

func prepareDecision(dir string) error {
	for _, name := range []string{"agent", "revoked"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0400); err != nil {
			return err
		}
	}
	return nil
}

// revoke reports whether the launch can no longer start an agent. False means
// the agent got there first.
func revoke(dir string) (bool, error) {
	err := os.Link(filepath.Join(dir, "revoked"), filepath.Join(dir, "decision"))
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return false, err
	}
	won, err := os.ReadFile(filepath.Join(dir, "decision"))
	return string(won) == "revoked", err
}

func started(dir string) bool {
	won, _ := os.ReadFile(filepath.Join(dir, "decision"))
	return string(won) == "agent"
}

// tidy removes folders of launches that never became a run. An old launch that
// is still on its way finds no agent file there, so it can't start either.
func (r *Runner) tidy(rec record) error {
	dir := r.folder(rec.Bead)
	entries, err := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() && !slices.ContainsFunc(rec.Runs, func(run Run) bool { return run.Key == e.Name() }) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(dir, e.Name())))
		}
	}
	return err
}

func (r *Runner) run(ref RunRef) (Run, error) {
	rec, err := r.load(ref.Bead)
	if err != nil {
		return Run{}, err
	}
	for _, run := range rec.Runs {
		if run.Key == ref.Key {
			return run, nil
		}
	}
	return Run{}, fmt.Errorf("%w: run %q of %s", history.ErrUnknown, ref.Key, ref.Bead.Bead)
}

func (r *Runner) records() ([]record, error) {
	folders, err := os.ReadDir(r.Dir)
	if err != nil {
		return nil, err
	}
	var out []record
	for _, d := range folders {
		rec, err := readRecord(filepath.Join(r.Dir, d.Name(), "record.json"))
		if errors.Is(err, fs.ErrNotExist) {
			continue // locked, but nothing recorded yet
		}
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}

// Runs lists every run started from Dir, oldest first.
func (r *Runner) Runs() ([]Run, error) {
	records, err := r.records()
	if err != nil {
		return nil, err
	}
	var runs []Run
	for _, rec := range records {
		runs = append(runs, rec.Runs...)
	}
	slices.SortFunc(runs, func(a, b Run) int { return a.Started.Compare(b.Started) })
	return runs, nil
}

// Item is a bead with an order or a run. Waiting says why a sweep wouldn't start
// an agent now. It is empty if one would start, or if none was asked for.
type Item struct {
	Bead    strand.BeadRef `json:"bead"`
	Title   string         `json:"title,omitempty"`
	Status  string         `json:"status,omitempty"` // empty if the bead is gone
	Order   *Order         `json:"order,omitempty"`  // not launched yet
	Waiting string         `json:"waiting,omitempty"`
	Runs    []Run          `json:"runs,omitempty"`
}

// Inspect lists the beads recorded in Dir. It changes nothing, so interrupted
// writes and launches stay as they are for the next sweep.
func (r *Runner) Inspect(ctx context.Context) ([]Item, error) {
	if r.Store == nil {
		return nil, errNoStore
	}
	v, err := r.view(ctx, false)
	if err != nil {
		return nil, err
	}
	records, err := r.records()
	if err != nil {
		return nil, err
	}
	items := []Item{}
	for _, rec := range records {
		item := Item{Bead: rec.Bead, Runs: rec.Runs}
		n := v.nodes[rec.Bead.Bead]
		if n != nil && rec.Bead.Project == v.ProjectID {
			item.Title, item.Status = n.Title, n.Status
			item.Order = rec.pending(nil)
		}
		switch last := rec.last(); {
		case last != nil && last.Phase == Launching:
			item.Waiting = "unfinished launch, the next sweep settles it"
		case item.Order != nil && n.Status == "closed":
			item.Waiting = "the bead is closed"
		case item.Order != nil:
			if _, err := r.plan(v, rec, item.Order); err != nil {
				item.Waiting = err.Error()
			}
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b Item) int { return cmp.Compare(a.Bead.Bead, b.Bead.Bead) })
	return items, nil
}

var errNoStore = errors.New("this needs a store")

// Enqueue asks for an agent on a bead. Repeating a request with the same ID is
// harmless, even after the launch. A new ID replaces an order that hasn't
// launched, and is refused while an agent may still be working.
//
// It grants nothing, but the runner launches with its own credentials. Check
// the caller's access before exposing this to anyone else.
func (r *Runner) Enqueue(ctx context.Context, ref strand.BeadRef, order Order) error {
	if r.Store == nil {
		return errNoStore
	}
	if len(order.Inputs) == 0 {
		order.Inputs = nil // as it reads back
	}
	if len(order.Files) == 0 {
		order.Files = nil
	}
	if err := order.validate(); err != nil {
		return err
	}
	if order.Parent.Bead != (strand.BeadRef{}) && order.Parent.Bead.Project != ref.Project {
		return fmt.Errorf("%w: the delegating run is in %q", history.ErrProject, order.Parent.Bead.Project)
	}
	if _, err := r.ancestry(order); err != nil {
		return err
	}
	snap, err := r.Store.Read(ctx)
	if err != nil {
		return err
	}
	if at, err := snap.Ref(ref.Bead); err != nil || at != ref {
		return fmt.Errorf("%w: bead %q in project %q", history.ErrUnknown, ref.Bead, ref.Project)
	}
	unlock, err := r.lock(ctx, ref, true)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := r.load(ref)
	if err != nil {
		return err
	}
	known := []*Order{rec.Order}
	for i := range rec.Runs {
		known = append(known, &rec.Runs[i].Order)
	}
	for _, old := range known {
		if old != nil && old.ID == order.ID {
			if !reflect.DeepEqual(*old, order) {
				return fmt.Errorf("%w: order %q", history.ErrConflict, order.ID)
			}
			return nil
		}
	}
	// A sweep would pass over these without a word.
	i := slices.IndexFunc(snap.Nodes, func(n *strand.Node) bool { return n.ID == ref.Bead })
	if n := snap.Nodes[i]; r.container(n) || n.Status == "closed" || n.Status == "discarded" {
		return fmt.Errorf("%w: %s is %s %s, not open work", history.ErrInvalid, n.ID, n.Status, n.Type)
	}
	if r.Allow != nil {
		if err := r.Allow(snap, ref, order); err != nil {
			return err
		}
	}
	if err := r.checkCoordinator(snap.Nodes, order.Parent); err != nil {
		return err
	}
	if last := rec.last(); last != nil && last.Phase != Ended {
		return fmt.Errorf("%w: run %s of %s hasn't ended", ErrBusy, last.Key, ref.Bead)
	}
	rec.Order = &order
	return r.save(rec)
}

// A run remains in history after its coordinator releases the bead. Verify
// the current claim both before replacing an order and on the snapshot
// fenced by LaunchArea. Reporting a finished turn alone keeps the claim.
func (r *Runner) checkCoordinator(nodes []*strand.Node, parent RunRef) error {
	if _, area := r.Store.(areaStore); !area || parent == (RunRef{}) {
		return nil
	}
	rec, err := r.load(parent.Bead)
	if err != nil {
		return err
	}
	if last := rec.last(); last != nil && last.Key == parent.Key {
		for _, node := range nodes {
			if node.ID == parent.Bead.Bead && rec.holds(node) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: coordinator %s no longer owns this delegation, queue a new order", ErrBusy, parent.Bead.Bead)
}

// Report records what an agent's hooks saw: the provider's session ID, the
// outcome of its turn, or both. Each is kept once. Neither changes the bead, so
// a finished turn leaves its task open. An outcome also resolves ErrLost.
func (r *Runner) Report(ctx context.Context, ref RunRef, session, outcome string) error {
	unlock, err := r.lock(ctx, ref.Bead, true)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := r.load(ref.Bead)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rec.Runs, func(run Run) bool { return run.Key == ref.Key })
	dir := filepath.Join(r.folder(ref.Bead), ref.Key)
	if i < 0 || rec.Runs[i].Phase == Launching && !started(dir) {
		return fmt.Errorf("%w: run %q of %s", history.ErrUnknown, ref.Key, ref.Bead.Bead)
	}
	run := &rec.Runs[i]
	for _, f := range []struct {
		old  *string
		next string
	}{{&run.Session, session}, {&run.Outcome, outcome}} {
		if f.next != "" && *f.old != "" && *f.old != f.next {
			return fmt.Errorf("%w: run %q already reported %q", history.ErrConflict, ref.Key, *f.old)
		}
		if f.next != "" {
			*f.old = f.next
		}
	}
	if outcome != "" {
		// An ended run must not start later. This does nothing if it did start.
		if _, err := revoke(dir); err != nil {
			return err
		}
		run.Phase = Ended
	}
	return r.save(rec)
}

// ancestry lists the runs that led to an order, nearest first.
func (r *Runner) ancestry(order Order) ([]Run, error) {
	var out []Run
	for at := order.Parent; at != (RunRef{}); {
		if len(out) == r.MaxDepth {
			return nil, fmt.Errorf("%w: limit %d", ErrDepth, r.MaxDepth)
		}
		run, err := r.run(at)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
		at = run.Order.Parent
	}
	return out, nil
}

// History returns the runs as history records. A bead that was deleted later
// still has its runs, because each bead was checked when the run launched.
func (r *Runner) History() (*history.History, error) {
	runs, err := r.Runs()
	if err != nil {
		return nil, err
	}
	session := func(run Run) history.Session {
		return history.Session{ID: run.Key, Collector: r.Name, Agent: run.Order.Provider, ProviderRef: run.Session}
	}
	by := map[RunRef]string{}
	for _, run := range runs {
		by[run.Ref()] = session(run).StrandID()
		if run.Session == "" {
			by[run.Ref()] = run.Key
		}
	}
	h := history.New()
	for _, run := range runs {
		b := history.Binding{ID: run.Key, Session: run.Key, Version: 1, Bead: run.Bead, By: "owner"}
		if run.Order.Parent != (RunRef{}) {
			b.By = by[run.Order.Parent]
		} else if run.Order.queuedInHerdr() {
			b.By = run.Order.ID // Herdr doesn't record who queued it
		}
		at := strand.Graph{ProjectID: run.Bead.Project, Nodes: []*strand.Node{{ID: run.Bead.Bead}}}
		if err := errors.Join(h.AddSession(session(run)), h.Bind(at, b),
			h.AddRun(history.Run{ID: run.Key, Session: run.Key, Binding: run.Key, Outcome: run.Outcome})); err != nil {
			return nil, err
		}
	}
	return h, nil
}
