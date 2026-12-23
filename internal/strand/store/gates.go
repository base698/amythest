package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
)

const gateDir = "strand-gates"

type credentials struct {
	authority gates.Authority
	proof     access.Proof
}

// ForRequest returns a request-scoped handle. The service supplies trusted
// authority configuration and extracts proof from the transport. An ordinary
// Open, including an already open handle, cannot write an enrolled project.
func (s *Store) ForRequest(a gates.Authority, p access.Proof) *Store {
	copy := *s
	p.Confirmed = false
	copy.auth = &credentials{a, p}
	return &copy
}

// Keep private review state separate from bd metadata and remote exports.
// The directory is a permanent enrollment marker. A lost or corrupt state
// file must not turn a managed project into an ordinary local checkout.
type envelope struct {
	Payload json.RawMessage
	MAC     []byte
}

func (t *transaction) gateFile() ([]byte, error) {
	st, err := os.Lstat(t.path(gateDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !st.IsDir() {
		return nil, gates.ErrAuthority
	}
	path := t.path(gateDir + "/state.json")
	st, err = os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return nil, gates.ErrAuthority
	}
	return os.ReadFile(path)
}

func (t *transaction) mac(payload []byte) []byte {
	m := hmac.New(sha256.New, t.auth.authority.Key[:])
	m.Write([]byte("strand-gates-v1\x00"))
	m.Write(payload)
	return m.Sum(nil)
}

func (t *transaction) state(raw []byte) (*gates.State, error) {
	if t.auth == nil && raw == nil {
		return nil, nil
	}
	if raw == nil || t.auth == nil || t.auth.authority.Key == [32]byte{} {
		return nil, gates.ErrAuthority
	}
	var signed envelope
	var s gates.State
	if json.Unmarshal(raw, &signed) != nil || !hmac.Equal(signed.MAC, t.mac(signed.Payload)) ||
		json.Unmarshal(signed.Payload, &s) != nil || s.Project != t.project.ID {
		return nil, gates.ErrAuthority
	}
	return &s, nil
}

func (t *transaction) persist(s *gates.State) error {
	payload, err := json.Marshal(s)
	if err != nil {
		return err
	}
	dir := t.path(gateDir)
	return atomicJSON(dir, filepath.Join(dir, "state.json"), envelope{payload, t.mac(payload)})
}

func (t *transaction) build(v view, s *gates.State) (*gates.Engine, error) {
	return gates.Build(v.Graph, v.Metadata, s, t.auth.authority)
}

// EnableGates is a trusted, one-time provisioning operation. Never expose
// enrollment or the authority (including its key) to a remote request.
func (s *Store) EnableGates(ctx context.Context, revision string, rules []review.Rule) error {
	return s.locked(ctx, func(t *transaction) error {
		if t.auth == nil || t.auth.authority.Key == [32]byte{} {
			return gates.ErrAuthority
		}
		if err := t.clean(); err != nil {
			return err
		}
		v, err := t.read("")
		if err != nil {
			return err
		}
		if v.Revision != revision {
			return ErrStale
		}
		if v.gates != nil {
			return gates.ErrAuthority
		}
		state := gates.New(t.project.ID, rules)
		for _, n := range v.Nodes {
			state.Contribute(n.ID, access.User(n.Assignee))
			state.Contribute(n.ID, access.Identity(n.Assignee))
		}
		if _, err = t.build(v, state); err != nil {
			return err
		}
		if err = os.Mkdir(t.path(gateDir), 0700); err != nil {
			return err
		}
		if err = t.syncDir(); err != nil {
			return err
		}
		return t.commitGates(v, state)
	})
}

// Reviews uses the same locked inputs as a write. A caller can mutate
// these returned values without affecting any later authorization.
type Reviews struct {
	Revision string
	Tasks    map[string]*gates.Task
	Records  []gates.Record
}

func (s *Store) guarded(ctx context.Context, revision string, fn func(*transaction, view, *gates.State, *gates.Engine) error) error {
	return s.guardedRead(ctx, revision, nil, fn)
}
func (s *Store) guardedRead(ctx context.Context, revision string, cache *LibraryReader, fn func(*transaction, view, *gates.State, *gates.Engine) error) error {
	return s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		v, err := cache.read(t)
		if err != nil {
			return err
		}
		if revision != "" && v.Revision != revision {
			return ErrStale
		}
		state, err := t.state(v.gates)
		if err != nil {
			return err
		}
		if state == nil {
			return gates.ErrAuthority
		}
		engine, err := t.build(v, state)
		if err != nil {
			return err
		}
		return fn(t, v, state, engine)
	})
}

func (s *Store) Reviews(ctx context.Context) (Reviews, error) {
	_, out, err := s.ReviewedSnapshot(ctx)
	return out, err
}

// ReviewedSnapshot checks enrollment and Read under the same lock as the
// native read. Do not expose the raw snapshot directly to a client.
func (s *Store) ReviewedSnapshot(ctx context.Context) (Snapshot, Reviews, error) {
	return s.reviewed(ctx, nil)
}
func (s *Store) reviewed(ctx context.Context, cache *LibraryReader) (Snapshot, Reviews, error) {
	var snapshot Snapshot
	var out Reviews
	err := s.guardedRead(ctx, "", cache, func(t *transaction, v view, state *gates.State, e *gates.Engine) error {
		if len(v.Nodes) == 0 {
			return access.ErrUnknown
		}
		ref, _ := v.Ref(v.Nodes[0].ID)
		if _, err := e.Policy.Authorize(t.auth.proof, ref, access.View, time.Now()); err != nil {
			return err
		}
		snapshot = v.Snapshot
		out = Reviews{v.Revision, e.Tasks, state.Records}
		return nil
	})
	return snapshot, out, err
}

func (s *Store) Decide(ctx context.Context, revision string, d gates.Decision) error {
	if revision == "" {
		return ErrStale
	}
	return s.guarded(ctx, revision, func(t *transaction, v view, state *gates.State, e *gates.Engine) error {
		changed, err := e.Decide(ctx, t.auth.proof, v.Revision, d)
		if err != nil || !changed {
			return err
		}
		return t.commitGates(v, state)
	})
}

// Publish records a validated result manifest. Storage must independently
// verify pinned bytes at upload and retrieval. A manifest never grants review.
func (s *Store) Publish(ctx context.Context, revision string, ref strand.BeadRef, m artifact.Manifest) error {
	if revision == "" {
		return ErrStale
	}
	if err := s.validate(ref); err != nil {
		return err
	}
	return s.guarded(ctx, revision, func(t *transaction, v view, state *gates.State, e *gates.Engine) error {
		actor, err := e.Policy.Authorize(t.auth.proof, ref, access.Change, time.Now())
		if err != nil {
			return err
		}
		if v.rows[ref.Bead].Status == "closed" {
			return access.ErrForbidden
		}
		if m.Bead != ref.Bead {
			return access.ErrUnknown
		}
		if err = m.Validate(); err != nil {
			return err
		}
		if old, ok := state.Published[ref.Bead]; ok {
			a, _ := gates.Digest(old)
			b, _ := gates.Digest(m)
			if a == b {
				return nil
			}
		}
		state.Published[ref.Bead] = m
		state.Generation[ref.Bead]++
		state.Contribute(ref.Bead, access.Identity(actor.ID))
		return t.commitGates(v, state)
	})
}

// Dispatch performs a spawn or receiving-side handoff while still locked.
// The callback must commit the action synchronously and never reenter Store.
func (s *Store) Dispatch(ctx context.Context, revision string, ref strand.BeadRef, at review.Checkpoint, run func(gates.Task) error) error {
	if revision == "" {
		return ErrStale
	}
	if err := s.validate(ref); err != nil {
		return err
	}
	return s.guarded(ctx, revision, func(t *transaction, v view, state *gates.State, e *gates.Engine) error {
		action := access.Handoff
		switch at {
		case review.Spawn:
			action = access.Spawn
		case review.Handoff:
		default:
			return access.ErrForbidden
		}
		actor, err := e.Policy.Authorize(t.auth.proof, ref, action, time.Now())
		if err != nil {
			return err
		}
		task := e.Tasks[ref.Bead]
		if err := task.Independent(actor.ID, ""); err != nil {
			return err
		}
		if err := task.Check(review.Start); err != nil {
			return err
		}
		if task.Block() || task.Readiness.Blocked || v.rows[ref.Bead].Status == "closed" {
			return ErrNotReady
		}
		return run(*task)
	})
}

func (t *transaction) commitGates(v view, state *gates.State) error {
	engine, err := t.build(v, state)
	if err != nil {
		return err
	}
	// Persist the authorization state first. Projection failure can never
	// make a stale record count in the writer.
	if err = t.persist(state); err != nil {
		return err
	}
	return t.projectBlocks(v, state, engine)
}

// SyncGates refreshes the native projection after grant changes, recovery,
// or a failed projection. Only the configured service can request a sync.
func (s *Store) SyncGates(ctx context.Context) error {
	return s.guarded(ctx, "", func(t *transaction, v view, state *gates.State, e *gates.Engine) error {
		return t.projectBlocks(v, state, e)
	})
}

func (t *transaction) projectBlocks(v view, state *gates.State, e *gates.Engine) error {
	for _, n := range v.Nodes {
		if n.Type == "epic" || n.Type == "gate" {
			continue
		}
		want := e.Tasks[n.ID].Block()
		owned := state.Blocked[n.ID]
		if !(want && n.Status == "open" || !want && owned && n.Status == "blocked") {
			continue
		}
		if !token.MatchString(n.ID) {
			return ErrProject
		}
		// Fetch a new bd guard for each subject after preceding status edits.
		current, err := t.read(n.ID)
		if err != nil {
			return err
		}
		r := current.rows[n.ID]
		if fingerprint(r) != fingerprint(v.rows[n.ID]) {
			return ErrStale
		}
		status := "open"
		if want {
			status = "blocked"
			state.Blocked[n.ID] = true
			if err = t.persist(state); err != nil {
				return err
			}
		}
		after, args, err := fields(r, Edit{Status: &status}, false)
		if err != nil {
			return err
		}
		args = append([]string{"update", n.ID, "--if-revision=" + current.guard, "--if-status=" + n.Status}, args...)
		if err = t.execute(current.rows, after, after, args, edges{}, ""); err != nil {
			return fmt.Errorf("project block on %s: %w", n.ID, err)
		}
		if !want {
			delete(state.Blocked, n.ID)
			if err = t.persist(state); err != nil {
				return err
			}
		}
	}
	return nil
}
