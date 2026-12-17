package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/store"
)

type Options struct {
	Repo, ProjectID, Name                     string
	Operation                                 string // add, status (offline), check, push, pull, resolve
	URL                                       string // add only
	ID, Choice, LocalRevision, ServerRevision string // resolve only
}

type session struct {
	*state
	client  Client
	dir     string
	local   store.Snapshot
	replica *store.Store
	applied []string
	refused map[string]bool // beads whose edit got a 403 during this push
}

// Sync opens only the explicitly selected replica. The authority can only
// be reached via the request protocol. On error a non-empty Report describes
// the last observation, including any prefix of a multi-bead transfer.
func (c Client) Sync(ctx context.Context, o Options) (Report, error) {
	var zero Report
	if !namePattern.MatchString(o.Name) {
		return zero, errors.New("use a lower-case remote name starting with a letter, then letters, digits or underscores")
	}
	switch o.Operation {
	case "add":
		if o.ProjectID == "" {
			return zero, errors.New("remote add requires --project ID")
		}
		if _, err := endpoint(o.URL, o.ProjectID); err != nil {
			return zero, err
		}
	case "resolve":
		if o.ID == "" || (o.Choice != "local" && o.Choice != "server") || o.LocalRevision == "" || o.ServerRevision == "" {
			return zero, errors.New("resolve requires a bead ID, local or server, --if-revision and --server-revision")
		}
	case "check", "status", "push", "pull":
	default:
		return zero, errors.New("unknown remote operation")
	}
	repo, err := filepath.Abs(o.Repo)
	if err != nil || o.Repo == "" {
		return zero, store.ErrProject
	}
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil {
		return zero, err
	}
	replica, err := store.Open(ctx, repo)
	if err != nil {
		return zero, err
	}
	// An enrolled checkout is an authority, never a sync client. In
	// particular do not use its privileged local Read as a push source.
	if _, err := os.Lstat(filepath.Join(repo, ".beads", "strand-gates")); !errors.Is(err, os.ErrNotExist) {
		return zero, errors.New("sync requires a separate unenrolled local replica")
	}
	dir, err := directory(repo, o.Operation == "add")
	if err != nil {
		return zero, err
	}
	f, err := lock(dir)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	v, err := replica.Read(ctx)
	if err != nil {
		return zero, err
	}
	if o.ProjectID != "" && v.ProjectID != o.ProjectID {
		return zero, store.ErrProject
	}
	st, err := load(dir, o.Name, v.ProjectID)
	if o.Operation == "add" {
		if err == nil {
			return zero, fmt.Errorf("remote %q already exists", o.Name)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return zero, err
		}
		st = &state{Version: 1, Name: o.Name, URL: o.URL, Base: map[string]Fields{}, Other: otherFields(v)}
	} else if err != nil {
		return zero, err
	}
	s := session{state: st, client: c, dir: dir, local: v, replica: replica}
	if o.Operation == "status" {
		return s.report("cached"), nil
	}
	if err = s.fetch(ctx, nil); err != nil {
		if o.Operation == "add" {
			return zero, err
		}
		return s.failed(err)
	}
	if err = s.checkpoint(); err != nil {
		return s.report("live"), err
	}
	switch o.Operation {
	case "push", "pull":
		err = s.transfer(ctx, o.Operation)
	case "resolve":
		err = s.resolve(ctx, o)
	}
	if err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrRefused) {
		return s.failed(err)
	}
	return s.report("live"), err
}

func (s *session) fetch(ctx context.Context, p *Patch) error {
	v, err := s.client.exchange(ctx, s.URL, s.local.ProjectID, p)
	if err != nil {
		return err
	}
	s.Server, s.CheckedAt, s.Failure = v, time.Now().UTC(), ""
	if p != nil {
		if row, ok := v.Beads[p.ID]; !ok || !p.matches(row) {
			return store.ErrStale
		}
	}
	return nil
}

func (s *session) checkpoint() error {
	s.plans(s.local, true)
	return s.save(s.dir)
}

func (s *session) failed(err error) (Report, error) {
	switch {
	case errors.Is(err, ErrOffline):
		s.Failure = "offline"
	case errors.Is(err, store.ErrStale):
		s.Failure = "stale"
	case errors.Is(err, access.ErrUnauthenticated), errors.Is(err, access.ErrForbidden):
		s.Failure = "denied"
	default:
		s.Failure = "unavailable"
	}
	return s.report(s.Failure), errors.Join(err, s.save(s.dir))
}

func (s *session) report(freshness string) Report {
	r := Report{Name: s.Name, URL: s.URL, ProjectID: s.local.ProjectID, LocalRevision: s.local.Revision,
		ServerRevision: s.Server.Revision, Actor: s.Server.Actor, CheckedAt: s.CheckedAt,
		Freshness: freshness, Applied: s.applied, Changes: []Change{}}
	if s.Failure != "" {
		r.Freshness = s.Failure
		switch s.Failure {
		case "offline":
			r.Retry = "Reconnect and retry. The next attempt reads the server first in case a reply was lost."
		case "denied":
			r.Retry = "Check the token, project grants and edit permissions before retrying."
		case "stale":
			r.Retry = "Run remote check and compare the new revisions before retrying."
		default:
			r.Retry = "Inspect the writer and run remote check before retrying."
		}
	}
	var conflict, refused bool
	for _, p := range s.plans(s.local, false) {
		if s.refused[p.ID] && p.push.editable() {
			refused = true
			p.Refused = s.refusal(p.ID)
		}
		conflict = conflict || len(p.Conflicts) > 0
		r.Changes = append(r.Changes, p.Change)
	}
	switch {
	case s.Failure != "":
	case conflict:
		r.Retry = "Inspect both values with remote check, then resolve the conflict before retrying."
	case refused && len(s.applied) > 0:
		r.Retry = "The server accepted other edits from this token. The refused beads may be closed or archived there. Reopen them on the server or undo the local edits, which are kept, then push again."
	case refused:
		r.Retry = "The server allows reads but refused these edits. The beads may be closed or archived there, or this token may lack edit access. The local edits are kept."
	}
	return r
}

// A 403 carries no reason, and the server's bead status is not part of sync.
// State only what this checkout already knows.
func (s *session) refusal(id string) string {
	for _, n := range s.local.Nodes {
		if n.ID == id && (n.Status == "closed" || n.Status == "archived") {
			return "refused by the server, " + n.Status + " in this checkout"
		}
	}
	return "refused by the server"
}

// Set one refused edit aside so that independent edits can continue. The first
// refusal is checked against a fresh read. If that is denied too, the token
// has lost the project, so stop instead of trying every remaining bead.
func (s *session) refuse(ctx context.Context, id string) error {
	if s.refused == nil {
		if err := s.fetch(ctx, nil); err != nil {
			return err
		}
		if err := s.checkpoint(); err != nil {
			return err
		}
		s.refused = map[string]bool{}
	}
	s.refused[id] = true
	return nil
}

func (s *session) updateLocal(ctx context.Context, id string, p Patch) error {
	ref := strand.BeadRef{Project: s.local.ProjectID, Bead: id}
	if err := s.replica.Update(ctx, s.local.Revision, ref, p.edit()); err != nil {
		return err
	}
	v, err := s.replica.Read(ctx)
	if err != nil {
		return err
	}
	s.local = v
	if row, ok := content(v)[id]; !ok || !p.matches(row) {
		return store.ErrStale
	}
	return nil
}

// Recompute after every guarded write. A stale response stops the command.
// There is no retry loop, and no attempt to replay a previous request body.
// Each refused bead is tried once per push.
func (s *session) transfer(ctx context.Context, op string) error {
	for {
		plans := s.plans(s.local, false)
		for _, p := range plans {
			if len(p.Conflicts) > 0 {
				return ErrConflict
			}
		}
		var unsupported, refused bool
		var next *plan
		for i, p := range plans {
			if p.Unsupported != "" {
				unsupported = true
				continue
			}
			if op == "push" && p.push.editable() && s.refused[p.ID] {
				refused = true
				continue
			}
			if op == "push" && p.push.editable() || op == "pull" && p.pull.editable() {
				next = &plans[i]
				break
			}
		}
		if next == nil {
			if refused {
				return ErrRefused
			}
			if unsupported {
				return ErrUnsupported
			}
			return nil
		}
		if op == "push" {
			p := next.push
			p.Revision, p.ID = s.Server.Revision, next.ID
			err := s.fetch(ctx, &p)
			if errors.Is(err, access.ErrForbidden) {
				if err := s.refuse(ctx, next.ID); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
		} else if err := s.updateLocal(ctx, next.ID, next.pull); err != nil {
			return err
		}
		s.applied = append(s.applied, next.ID)
		if err := s.checkpoint(); err != nil {
			return err
		}
	}
}

// Only resolve fields in conflict. Keep unrelated incoming and outgoing
// edits pending. Choosing local stages a proposal, never a force write.
func (s *session) resolve(ctx context.Context, o Options) error {
	if s.local.Revision != o.LocalRevision || s.Server.Revision != o.ServerRevision {
		return store.ErrStale
	}
	for _, p := range s.plans(s.local, false) {
		if p.ID != o.ID || len(p.Conflicts) == 0 {
			continue
		}
		if o.Choice == "local" {
			s.Base[o.ID] = p.keepLocal
		} else if err := s.updateLocal(ctx, o.ID, p.takeServer); err != nil {
			return err
		}
		s.applied = append(s.applied, o.ID)
		return s.checkpoint()
	}
	return errors.New("no conflicting fields on this bead")
}
