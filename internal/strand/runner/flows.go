package runner

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

// Order asks for one agent on one bead.
type Order struct {
	ID       string `json:"id"`       // the same for every retry of a request
	Provider string `json:"provider"` // codex or claude
	Dir      string `json:"dir"`      // working folder
	Prompt   string `json:"prompt,omitempty"`
	Parent   RunRef `json:"parent"` // the delegating run, or zero for a person
	// Inputs selects results of direct prerequisites, by bead ID. Nil takes all
	// the results of that bead and an empty list takes none. A prerequisite
	// that isn't listed only has to be closed.
	Inputs map[string][]string `json:"inputs,omitempty"`
	Files  []Input             `json:"files,omitempty"` // from Attach
}

const herdrQueue = "queue:"

func (o Order) queuedInHerdr() bool { return strings.HasPrefix(o.ID, herdrQueue) }

func (o Order) validate() error {
	switch {
	case strings.TrimSpace(o.ID) == "":
		return fmt.Errorf("%w: an order needs an ID", history.ErrInvalid)
	case o.Provider != "codex" && o.Provider != "claude":
		return fmt.Errorf("%w: choose codex or claude, not %q", history.ErrInvalid, o.Provider)
	case !filepath.IsAbs(o.Dir) || strings.ContainsRune(o.Dir+o.Prompt, 0):
		return fmt.Errorf("%w: working folder or prompt", history.ErrInvalid)
	}
	if st, err := os.Stat(o.Dir); err != nil || !st.IsDir() {
		return fmt.Errorf("%w: missing working folder %s", history.ErrInvalid, o.Dir)
	}
	return nil
}

// Input is one result handed to an agent. Files are verified copies inside the
// run's own folder. A pull request or other link has only a target.
type Input struct {
	Source string `json:"source"` // the bead that produced or attached it
	Target string `json:"target"` // path in its manifest, original file or URL
	Title  string `json:"title,omitempty"`
	Kind   string `json:"kind,omitempty"`
	OID    string `json:"oid,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Path   string `json:"path,omitempty"`

	attached bool // keeps the bytes it had when it was attached
}

// Attach stores the current bytes of some files so that an order can pass them
// on. The agent gets these bytes even if a file changes before the launch.
func (r *Runner) Attach(ctx context.Context, source string, paths ...string) ([]Input, error) {
	if r.Objects == nil {
		return nil, errors.New("attaching files needs objects")
	}
	var out []Input
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("%w: file %s needs an absolute path", history.ErrInvalid, p)
		}
		in := Input{Source: source, Target: p}
		if err := r.pin(ctx, &in); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

// workgraph has the Herdr fields that strand.Workgraph leaves out.
type workgraph struct {
	ID        string          `json:"id"`
	Space     string          `json:"space"`
	Machine   json.RawMessage `json:"machine"`
	Published []string        `json:"published"`
	Flows     []struct {
		strand.Flow
		Targets []string `json:"targets"` // nil takes everything published
	} `json:"flows"`
	Member *struct {
		ID, Provider, Cwd, Prompt string
		Queued                    bool
	} `json:"member"`
	Imports   map[string][]string `json:"imports"`
	Files     []item              `json:"files"`
	Outputs   []item              `json:"outputs"`
	RootFiles []item              `json:"rootFiles"`
}

type item struct {
	Target, Title, Kind, OID string
	Size                     int64
}

// view is one consistent read of the project. Tasks is nil when the project
// doesn't enforce reviews.
type view struct {
	store.Snapshot
	nodes map[string]*strand.Node
	owner map[string]string // bead to its nearest Herdr workgraph, as an epic ID
	ready map[string]strand.Readiness
	tasks map[string]*gates.Task
}

// view can finish an interrupted write first. Only the store knows how.
func (r *Runner) view(ctx context.Context, repair bool) (*view, error) {
	if s, ok := r.Store.(areaStore); ok {
		snap, ready, err := s.AreaSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		v := &view{Snapshot: snap, nodes: map[string]*strand.Node{}, owner: map[string]string{}, ready: ready}
		for _, n := range snap.Nodes {
			v.nodes[n.ID] = n
		}
		return v, nil
	}
	rs, hasCombined := r.Store.(interface {
		ReviewedSnapshot(context.Context) (store.Snapshot, store.Reviews, error)
	})
	for range attempts {
		var (
			snap        store.Snapshot
			reviews     store.Reviews
			err         error
			noAuthority bool
		)
		if hasCombined {
			snap, reviews, err = rs.ReviewedSnapshot(ctx)
			if repair && errors.Is(err, store.ErrPending) {
				if _, err = r.Store.Recover(ctx); err != nil {
					return nil, err
				}
				continue
			}
			if errors.Is(err, gates.ErrAuthority) {
				noAuthority = true
				snap, err = r.Store.Read(ctx)
				if repair && errors.Is(err, store.ErrPending) {
					if _, err = r.Store.Recover(ctx); err != nil {
						return nil, err
					}
					continue
				}
			} else if errors.Is(err, access.ErrUnknown) {
				snap, err = r.Store.Read(ctx)
				if err == nil && len(snap.Nodes) > 0 {
					return nil, access.ErrUnknown
				}
			}
		} else {
			snap, err = r.Store.Read(ctx)
			if repair && errors.Is(err, store.ErrPending) {
				if _, err = r.Store.Recover(ctx); err != nil {
					return nil, err
				}
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		v := &view{Snapshot: snap, nodes: map[string]*strand.Node{}, owner: map[string]string{}}
		for _, n := range snap.Nodes { // parents come first
			v.nodes[n.ID] = n
			v.owner[n.ID] = v.owner[n.Parent]
			if n.Type == "epic" && n.Workgraph != nil && n.Workgraph.ID != "" {
				v.owner[n.ID] = n.ID
			}
		}
		if len(snap.Nodes) == 0 {
			return v, nil
		}
		if !hasCombined {
			reviews, err = r.Store.Reviews(ctx)
			if errors.Is(err, gates.ErrAuthority) {
				noAuthority = true
				err = nil
			}
			if err != nil {
				return nil, err
			}
		}
		if noAuthority {
			// Either no reviews are enforced or this handle can't check them.
			// Claim and launch both refuse the second case.
			v.ready = strand.Evaluate(snap.Graph, nil)
			return v, nil
		}
		if reviews.Revision != snap.Revision {
			continue
		}
		v.tasks, v.ready = reviews.Tasks, map[string]strand.Readiness{}
		for id, t := range reviews.Tasks {
			v.ready[id] = t.Readiness
		}
		return v, nil
	}
	return nil, store.ErrStale
}

func (v *view) workgraph(id string) (workgraph, error) {
	var meta struct{ Workgraph workgraph }
	if raw := v.Metadata[id]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &meta); err != nil {
			return workgraph{}, fmt.Errorf("metadata of %s: %w", id, err)
		}
	}
	return meta.Workgraph, nil
}

// queued reads a session that was queued in Herdr.
func (v *view) queued(id string) (*Order, error) {
	if n := v.nodes[id]; n.Workgraph == nil || n.Workgraph.Member == nil || !n.Workgraph.Member.Queued {
		return nil, nil
	}
	w, err := v.workgraph(id)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(w.Member.ID, herdrQueue) {
		return nil, fmt.Errorf("%w: queued session %q", history.ErrInvalid, w.Member.ID)
	}
	// Removing a prerequisite leaves its selection behind.
	maps.DeleteFunc(w.Imports, func(source string, _ []string) bool { return !v.prerequisite(id, source) })
	return &Order{ID: w.Member.ID, Provider: strings.ToLower(w.Member.Provider), Dir: w.Member.Cwd,
		Prompt: w.Member.Prompt, Inputs: w.Imports}, nil
}

func (v *view) prerequisite(id, source string) bool {
	return slices.Contains(v.nodes[id].Dependencies, strand.Dependency{Type: "blocks", Target: source})
}

// space returns the Herdr space of the nearest workgraph.
func (v *view) space(id string) (string, error) {
	w, err := v.workgraph(v.owner[id])
	if m := string(w.Machine); err == nil && m != "" && m != "null" && m != `""` {
		err = errors.New("a queued session needs a local Herdr space")
	}
	return w.Space, err
}

// HeldError says why a bead can't start yet.
type HeldError struct{ Holds []strand.Hold }

func (e *HeldError) Error() string {
	var why []string
	for _, h := range e.Holds {
		why = append(why, strings.TrimSpace(string(h.Kind)+" "+h.Source)+": "+h.Detail)
	}
	return "waiting: " + strings.Join(why, ", ")
}

// check reports whether a bead can start. Claimed means the runner already
// holds it, so only what would block work in progress still counts.
func (v *view) check(id, claim string, claimed bool, order *Order) error {
	n, ready := v.nodes[id], v.ready[id]
	if claimed && ready.Blocked || !claimed && !ready.Claimable {
		return &HeldError{ready.Holds}
	}
	if !claimed && n.Assignee != "" && n.Assignee != claim {
		return &HeldError{[]strand.Hold{{Kind: strand.HoldStage, Detail: "assigned to " + n.Assignee}}}
	}
	// Reviews can also hold the act of starting an agent, on either side.
	for _, bead := range []string{id, order.Parent.Bead.Bead} {
		if t := v.tasks[bead]; t != nil {
			if err := t.Check(review.Spawn); err != nil {
				return fmt.Errorf("starting an agent from %s: %w", bead, err)
			}
		}
	}
	return nil
}

// inputs resolves exactly what was selected for a bead: results of its direct
// prerequisites and of the handoffs it receives. It goes back one step only.
// Anything selected that isn't there is an error, so an agent never starts with
// less than it was promised.
func (v *view) inputs(id string, order *Order) ([]Input, error) {
	var out []Input
	add := func(from []string, names []string, outgoing []string) error {
		found, err := v.results(from, names, outgoing)
		for _, in := range found {
			if !slices.ContainsFunc(out, func(old Input) bool { return old.Source == in.Source && old.Target == in.Target }) {
				out = append(out, in)
			}
		}
		return err
	}
	n := v.nodes[id]
	for _, source := range slices.Sorted(maps.Keys(order.Inputs)) {
		names := order.Inputs[source]
		if !v.prerequisite(id, source) {
			return nil, fmt.Errorf("%w: %s isn't a direct prerequisite of %s", history.ErrInvalid, source, id)
		}
		if err := add([]string{source}, names, nil); err != nil {
			return nil, err
		}
	}
	if len(n.Handoffs) == 0 {
		return out, nil
	}
	for _, epic := range v.Nodes {
		if epic.Type != "epic" || epic.Workgraph == nil || len(epic.Workgraph.Flows) == 0 {
			continue
		}
		w, err := v.workgraph(epic.ID)
		if err != nil {
			return nil, err
		}
		for _, f := range w.Flows {
			// Session IDs belong to the workgraph that declares the handoff.
			local := f.Entry == "" && !strings.HasPrefix(f.To, "workgraph:")
			if local && v.owner[id] != epic.ID || !slices.ContainsFunc(n.Handoffs, func(h strand.Flow) bool { return reflect.DeepEqual(h, f.Flow) }) {
				continue
			}
			from, published := v.sources(epic.ID, f.From)
			if err := add(from, f.Targets, published); err != nil {
				return nil, fmt.Errorf("handoff from %s: %w", f.From, err)
			}
		}
	}
	return out, nil
}

// sources lists the beads behind a handoff. For a workgraph it also returns the
// files that graph chose to publish, which is never nil.
func (v *view) sources(epic, from string) (beads, published []string) {
	graph, cross := strings.CutPrefix(from, "workgraph:")
	for _, n := range v.Nodes {
		w := n.Workgraph
		switch {
		case cross && n.Type == "epic" && w != nil && w.ID == graph:
			meta, _ := v.workgraph(n.ID)
			published = append([]string{}, meta.Published...)
			if t := v.tasks[n.ID]; t != nil && t.Manifest != nil {
				return []string{n.ID}, published // the graph's own result
			}
			beads = append(beads, n.ID)
		case cross && slices.Contains(beads, v.owner[n.ID]),
			!cross && v.owner[n.ID] == epic && n.Type != "epic" && w != nil && w.Member != nil && w.Member.ID == from:
			beads = append(beads, n.ID)
		}
	}
	return beads, published
}

// results picks named results from some beads, or all of them if names is nil.
// Where reviews are enforced, only published manifests count. Elsewhere the
// files come from Herdr, and a workgraph offers only what it published.
func (v *view) results(from, names, published []string) ([]Input, error) {
	var out []Input
	found := map[string]int{}
	for _, bead := range from {
		w, err := v.workgraph(bead)
		if err != nil {
			return nil, err
		}
		items := slices.DeleteFunc(slices.Concat(w.RootFiles, w.Files, w.Outputs), func(a item) bool {
			return published != nil && !slices.Contains(published, a.Target)
		})
		if v.tasks == nil {
			seen := map[string]bool{}
			for _, a := range items {
				if !seen[a.Target] && (names == nil || slices.Contains(names, a.Target)) {
					seen[a.Target] = true
					found[a.Target] = 1 // several beads can share a file
					out = append(out, Input{Source: bead, Target: a.Target, Title: a.Title, Kind: a.Kind, OID: a.OID, Size: a.Size})
				}
			}
			continue
		}
		t := v.tasks[bead]
		if t == nil || t.Manifest == nil {
			if len(items) > 0 && names == nil {
				return nil, fmt.Errorf("%s has selected files that were never published for review", bead)
			}
			continue
		}
		m := *t.Manifest
		if names != nil {
			m.Inputs = []string{}
			for _, name := range names {
				if slices.ContainsFunc(m.Artifacts, func(p artifact.Pointer) bool { return p.Path == name }) {
					m.Inputs = append(m.Inputs, name)
					found[name]++
				}
			}
		}
		pins, err := m.Selected()
		if err != nil {
			return nil, fmt.Errorf("results of %s: %w", bead, err)
		}
		for _, p := range pins {
			out = append(out, Input{Source: bead, Target: p.Path, OID: p.OID, Size: p.Size})
		}
	}
	if v.tasks == nil && names == nil {
		names = published
	}
	for _, name := range names {
		if found[name] != 1 {
			return nil, fmt.Errorf("selected input %q matches %d results of %s", name, found[name], strings.Join(from, ", "))
		}
	}
	return out, nil
}

// deliver copies the selected files into a run's folder. It pins a Herdr path to
// the bytes it has now, and falls back to a recorded pin if the file is gone.
func (r *Runner) deliver(ctx context.Context, dir string, inputs []Input) ([]Input, error) {
	out := slices.Clone(inputs)
	for i := range out {
		in := &out[i]
		if strings.HasPrefix(in.Target, "https://") {
			continue
		}
		name := filepath.FromSlash(in.Target) // keeps relative links between assets
		if filepath.IsAbs(in.Target) {
			name = filepath.Join(strconv.Itoa(i), filepath.Base(in.Target))
			if !in.attached {
				if err := r.pin(ctx, in); err != nil {
					return nil, err
				}
			}
		}
		if !filepath.IsLocal(name) || !filepath.IsLocal(in.Source) || filepath.Base(in.Source) != in.Source {
			return nil, fmt.Errorf("%w: input %q of %q", history.ErrInvalid, in.Target, in.Source)
		}
		in.Path = filepath.Join(dir, "files", in.Source, name)
		if err := r.copy(ctx, *in); err != nil {
			return nil, fmt.Errorf("input %s: %w", in.Target, err)
		}
	}
	return out, nil
}

func (in Input) pointer() artifact.Pointer {
	return artifact.Pointer{Path: "input", Author: "strand-runner", OID: in.OID, Size: in.Size}
}

func (r *Runner) pin(ctx context.Context, in *Input) error {
	real, err := filepath.EvalSymlinks(in.Target)
	if errors.Is(err, os.ErrNotExist) && in.OID != "" {
		return nil
	}
	if err != nil {
		return err
	}
	st, err := os.Lstat(real)
	if err != nil || real != in.Target || !st.Mode().IsRegular() {
		return cmp.Or(err, fmt.Errorf("input %s must be a regular file, not a link", in.Target))
	}
	f, err := os.Open(real)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if in.Size, err = io.Copy(h, f); err != nil {
		return err
	}
	in.OID = fmt.Sprintf("sha256:%x", h.Sum(nil))
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// Put hashes again, so a file that is changing can't get in.
	return r.Objects.Put(ctx, in.pointer(), f)
}

func (r *Runner) copy(ctx context.Context, in Input) error {
	src, err := r.Objects.Get(ctx, in.pointer())
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(in.Path), 0700); err != nil {
		return err
	}
	dst, err := os.OpenFile(in.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0400)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}
