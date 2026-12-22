package area

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

// RunnerStore pins a locally configured runner to one area identity. A
// generation path is never a checkout. All mutations go through the catalog.
type RunnerStore struct {
	Catalog *Catalog
	Project string
}

func (s RunnerStore) AreaSnapshot(ctx context.Context) (store.Snapshot, map[string]strand.Readiness, error) {
	m, v, err := s.Catalog.read()
	if err != nil {
		return store.Snapshot{}, nil, err
	}
	for _, g := range m.Stores {
		if g.ProjectID != s.Project || !storeDir.MatchString(g.Path) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(s.Catalog.dir, g.Path, ".beads", "strand-gates")); !errors.Is(err, os.ErrNotExist) {
			return store.Snapshot{}, nil, gates.ErrAuthority
		}
		snap := g.Snapshot
		snap.Revision = v.Revision
		snap.Nodes = nil
		ready := map[string]strand.Readiness{}
		for _, b := range v.Nodes {
			if b.Area != s.Project {
				continue
			}
			snap.Nodes = append(snap.Nodes, &b.Node)
			r := strand.Readiness{Claimable: b.Claimable, Blocked: b.hasBlockers(), Holds: b.Holds}
			// Release is an explicit stop. A pending order must not reclaim
			// the bead on the next sweep. Manual Restart is still available.
			if b.Released && r.Claimable {
				r.Claimable = false
				r.Holds = []strand.Hold{{Kind: strand.HoldStage, Detail: "released, use Restart to resume"}}
			}
			ready[b.ID] = r
		}
		return snap, ready, nil
	}
	return store.Snapshot{}, nil, store.ErrProject
}
func (s RunnerStore) Read(ctx context.Context) (store.Snapshot, error) {
	snap, _, err := s.AreaSnapshot(ctx)
	return snap, err
}
func (s RunnerStore) Claim(ctx context.Context, revision string, ref strand.BeadRef, assignee string, _ map[string]strand.Verdict) error {
	v, err := s.Catalog.Read()
	if err != nil {
		return err
	}
	if revision != v.Revision {
		return store.ErrStale
	}
	b := v.Find(ref.Bead)
	if b == nil || b.ID != ref.Bead || b.Area != s.Project || ref.Project != s.Project {
		return store.ErrProject
	}
	if b.Released {
		return store.ErrNotReady
	}
	_, err = s.Catalog.Apply(ctx, "runner", Change{Action: "claim", Revision: revision, Bead: ref.Bead, Session: assignee})
	return err
}

// During launch no other claim, move or prerequisite write can intervene.
// The initial Claim already passed the native store's guarded write.
func (s RunnerStore) LaunchArea(ctx context.Context, revision string, ref strand.BeadRef, claim string, start func() error) error {
	lock, err := s.Catalog.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	snap, ready, err := s.AreaSnapshot(ctx)
	if err != nil {
		return err
	}
	if snap.Revision != revision {
		return store.ErrStale
	}
	if ref.Project != s.Project || claim == "" {
		return store.ErrProject
	}
	for _, n := range snap.Nodes {
		if n.ID == ref.Bead && n.Status == "in_progress" && n.Assignee == claim && !ready[n.ID].Blocked {
			return start()
		}
	}
	return store.ErrNotReady
}

// Ordinary project writes and reviewer dispatch are unavailable to this handle.
func (RunnerStore) Reviews(context.Context) (store.Reviews, error) {
	return store.Reviews{}, gates.ErrAuthority
}
func (RunnerStore) Recover(context.Context) (store.Recovery, error) {
	return store.Recovery{}, store.ErrProject
}
func (RunnerStore) Update(context.Context, string, strand.BeadRef, store.Edit) error {
	return store.ErrProject
}
func (RunnerStore) Dispatch(context.Context, string, strand.BeadRef, review.Checkpoint, func(gates.Task) error) error {
	return gates.ErrAuthority
}
