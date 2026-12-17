package inbox

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

const (
	MaxNote    = 4000 // runes
	startLimit = 20 * time.Second
)

// Request names one Item exactly as it was shown. Nothing in it is authority.
type Request struct {
	ProjectID    string `json:"project_id"`
	Revision     string `json:"revision"`
	Review       string `json:"review"`
	Action       Action `json:"action"`
	Note         string `json:"note,omitempty"`
	Confirmation string `json:"confirmation,omitempty"` // for Ceremony.Finish
}

func (r Request) validate(project string) error {
	if r.ProjectID != project {
		return access.ErrForbidden
	}
	control := func(c rune) bool { return unicode.IsControl(c) && c != '\n' && c != '\t' }
	if r.Revision == "" || r.Review == "" || !slices.Contains(actions, r.Action) || !utf8.ValidString(r.Note) ||
		utf8.RuneCountInString(r.Note) > MaxNote || strings.ContainsFunc(r.Note, control) ||
		r.Action == RequestChanges && strings.TrimSpace(r.Note) == "" {
		return ErrInvalid
	}
	return nil
}

// digest goes into the challenge, which otherwise can't tell a rejection from a
// request for changes.
func (r Request) digest() string { return "sha256:" + key("request", r.Review, r.Action, r.Note) }

type Started struct {
	Bead   string    `json:"bead"`
	Review string    `json:"review"`
	At     time.Time `json:"at"`
	// State is asked, started or unknown. The last one means the call failed
	// and may still have started something. It is never repeated.
	State string `json:"state"`
}

// Result describes the project as read back after the write.
type Result struct {
	Decision Past `json:"decision"`
	Replayed bool `json:"replayed"` // it was already recorded
	// Released lists the predicted beads that no review holds any more.
	Released []string `json:"released"`
	Started  *Started `json:"started,omitempty"`
	Revision string   `json:"revision"`
}

// pick finds the reviewed item in a fresh read. It never moves a request on to
// a newer revision or version.
func (p *project) pick(req Request) (Item, error) {
	if req.Revision != p.revision {
		return Item{}, store.ErrStale
	}
	items, err := p.items()
	if err != nil {
		return Item{}, err
	}
	i := slices.IndexFunc(items, func(it Item) bool { return it.Review == req.Review })
	if i < 0 {
		return Item{}, access.ErrStale
	}
	if why := items[i].Unavailable[req.Action]; why != "" {
		return Item{}, &UnavailableError{req.Action, why}
	}
	return items[i], nil
}

func (it Item) decision(a Action) gates.Decision {
	return gates.Decision{Gate: it.gate, Seen: it.Version, Verdict: a.verdict()}
}

func (p *project) takeoverChallenge(it Item, req Request) gates.Challenge {
	return gates.Challenge{Who: p.who(), Ref: strand.BeadRef{Project: p.Project, Bead: it.Bead}, Snapshot: p.revision,
		Operation: string(TakeOver), Digest: req.digest()}
}

// Begin checks a request against the current project and returns the prompt for
// the person. It records nothing.
func (s Service) Begin(ctx context.Context, req Request) (string, error) {
	if err := req.validate(s.Project); err != nil {
		return "", err
	}
	if req.Confirmation != "" {
		return "", ErrInvalid
	}
	p, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	it, err := p.pick(req)
	if err != nil {
		return "", err
	}
	if req.Action == TakeOver {
		return s.Ceremony.Begin(ctx, p.takeoverChallenge(it, req))
	}
	// Let the store run all its checks and say what it wants confirmed. This
	// callback always refuses, so the store can't record anything.
	var asked *gates.Challenge
	err = s.Open(func(_ context.Context, c gates.Challenge) error {
		c.Digest = req.digest()
		asked = &c
		return errPreview
	}).Decide(ctx, req.Revision, it.decision(req.Action))
	if asked == nil {
		return "", err
	}
	return s.Ceremony.Begin(ctx, *asked)
}

// Decide records one confirmed action. Repeating a recorded one returns the
// same result without asking again. A different one for that version fails.
func (s Service) Decide(ctx context.Context, req Request) (Result, error) {
	if err := req.validate(s.Project); err != nil {
		return Result{}, err
	}
	if !s.can(access.Read, access.Review) {
		return Result{}, access.ErrForbidden
	}
	unlock, err := s.ledger().lock(ctx)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	p, err := s.load(ctx)
	if err != nil {
		return Result{}, err
	}
	if req.Action == TakeOver {
		return p.takeOver(ctx, req)
	}
	if rec := p.record(req.Review); rec != nil {
		past, err := p.past(*rec)
		if err != nil {
			return Result{}, err
		}
		if past.By != s.who() || past.Action != req.Action || past.Note != req.Note {
			return Result{}, gates.ErrDecided
		}
		return p.settle(ctx, req.Review, true)
	}
	it, err := p.pick(req)
	if err != nil {
		return Result{}, err
	}
	if req.Confirmation == "" {
		return Result{}, access.ErrUnconfirmed
	}
	e := entry{Action: req.Action, Note: req.Note, Gate: it.gate, Version: it.Version, Revision: p.revision, By: s.who()}
	if e.Evidence, err = p.parts(it.Bead); err != nil {
		return Result{}, err
	}
	if req.Action == Approve {
		for _, r := range it.Impact.Releases {
			e.Releases = append(e.Releases, r.Bead)
		}
	}
	// The store calls this under its lock, after checking the session, CSRF,
	// grants, version and authorship, and checks the session again afterwards.
	// The log comes first, so no decision goes unexplained. If the store then
	// fails, the entry matches no record and is ignored.
	err = s.Open(func(ctx context.Context, c gates.Challenge) error {
		c.Digest = req.digest()
		if err := s.Ceremony.Finish(ctx, c, req.Confirmation); err != nil {
			return err
		}
		e.At = time.Now().UTC()
		return p.log.write(req.Review, e)
	}).Decide(ctx, req.Revision, it.decision(req.Action))
	if err != nil {
		return Result{}, err
	}
	if p, err = s.load(ctx); err != nil {
		return Result{}, err
	}
	return p.settle(ctx, req.Review, false)
}

// settle reports a recorded decision from the state it left behind.
func (p *project) settle(ctx context.Context, review string, replayed bool) (Result, error) {
	rec := p.record(review)
	if rec == nil {
		return Result{}, store.ErrConflict
	}
	past, err := p.past(*rec)
	if err != nil {
		return Result{}, err
	}
	out := Result{Decision: past, Replayed: replayed, Released: []string{}, Revision: p.revision}
	if past.Action != Approve || !past.Current {
		return out, nil
	}
	e, err := p.entry(*rec)
	if err != nil {
		return out, err
	}
	if e != nil {
		for _, id := range e.Releases {
			if t := p.tasks[id]; t != nil && !t.Block() {
				out.Released = append(out.Released, id)
			}
		}
	}
	out.Started, err = p.start(ctx, rec.Gate, rec.Seen, review)
	return out, err
}

// start asks for the approved bead and no other. The log keeps one file per
// bead and version, written before the call. So two approvals of the same
// version, a retry or a crash can't ask twice.
func (p *project) start(ctx context.Context, g review.Gate, version, id string) (*Started, error) {
	name := startPrefix + key("start", p.Project, g.Task, version)
	var st Started
	found, err := p.log.read(name, &st)
	if err != nil {
		return nil, err
	}
	if found {
		if st.Review != id {
			return nil, nil
		}
		return &st, nil
	}
	t := p.tasks[g.Task]
	if p.Start == nil || g.Rule.At == review.Complete || !startable(p.nodes[g.Task], t.Readiness, t.Pending) {
		return nil, nil
	}
	st = Started{Bead: g.Task, Review: id, At: time.Now().UTC(), State: "asked"}
	if err := p.log.write(name, st); err != nil {
		return nil, err
	}
	// The person may close the page. The call is already committed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startLimit)
	defer cancel()
	next := st
	next.State = "started"
	if p.Start(ctx, Release{ID: name, Bead: strand.BeadRef{Project: p.Project, Bead: g.Task}, Version: version, Revision: p.revision}) != nil {
		next.State = "unknown"
	}
	if p.log.write(name, next) != nil {
		return &st, nil // the log still says asked
	}
	return &next, nil
}

// takeOver assigns the bead to this person through the store. It never takes a
// live claim. Every review stays open, and this person can't decide it any more.
func (p *project) takeOver(ctx context.Context, req Request) (Result, error) {
	items, err := p.items()
	if err != nil {
		return Result{}, err
	}
	i := slices.IndexFunc(items, func(it Item) bool { return it.Review == req.Review })
	if i < 0 {
		return Result{}, access.ErrStale
	}
	it := items[i]
	n := p.nodes[it.Bead]
	done := func(p *project, at time.Time, replayed bool) Result {
		return Result{Replayed: replayed, Released: []string{}, Revision: p.revision, Decision: Past{Review: it.Review, Bead: it.Bead,
			Request: it.Request, Source: it.Source, Version: it.Version, Action: TakeOver, Note: req.Note, By: p.who(), At: at, Current: true}}
	}
	if n.Assignee == p.User {
		return done(p, time.Time{}, true), nil
	}
	if it, err = p.pick(req); err != nil {
		return Result{}, err
	}
	if req.Confirmation == "" {
		return Result{}, access.ErrUnconfirmed
	}
	c := p.takeoverChallenge(it, req)
	if err := p.Ceremony.Finish(ctx, c, req.Confirmation); err != nil {
		return Result{}, errors.Join(access.ErrUnconfirmed, err)
	}
	e := entry{Action: TakeOver, Note: req.Note, Gate: it.gate, Version: it.Version, Revision: p.revision, By: p.who(),
		At: time.Now().UTC(), From: n.Assignee}
	name := takeoverPrefix + key("takeover", it.Review, p.revision)
	if err := p.log.write(name, e); err != nil {
		return Result{}, err
	}
	client := p.Open(nil)
	if n.Status == "open" {
		err = client.Claim(ctx, p.revision, c.Ref, p.User, nil)
	} else {
		err = client.Update(ctx, p.revision, c.Ref, store.Edit{Assignee: &p.User})
	}
	if err != nil {
		return Result{}, err
	}
	after, err := p.load(ctx)
	if err != nil {
		return Result{}, err
	}
	if n := after.nodes[it.Bead]; n == nil || n.Assignee != p.User {
		return Result{}, store.ErrConflict
	}
	e.Done = true
	return done(after, e.At, false), p.log.write(name, e)
}
