package pairing

import (
	"errors"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/routing"
)

// Intent names a new launch on the selected bead. The host supplies identity
// and origin separately. Neither the actor nor a run can come from this wire type.
type Intent struct {
	Selection
	Override *routing.Space `json:"override,omitempty"`
}

type Preview struct {
	Intent
	Route     routing.Route   `json:"route"`
	Placement string          `json:"placement,omitempty"`
	Problem   string          `json:"problem,omitempty"`
	Choices   []routing.Space `json:"choices,omitempty"`
}

// Preview only handles new launches. For open sessions, bindings, delegates
// and replays use State.Router(recordedRuns).Plan with their actual identities.
// A blocked plan carries a non-nil error AND a displayable Problem.
func (s State) Preview(w routing.World, intent Intent, openedHere bool, actor review.Actor) (Preview, error) {
	nodes, err := s.check(w, intent.Selection)
	if err != nil {
		return Preview{}, err
	}
	q := routing.Request{Bead: intent.Bead}
	if openedHere {
		q.In = intent.Space
	}
	if intent.Override != nil {
		if !ValidSpace(*intent.Override) {
			return Preview{}, history.ErrInvalid
		}
		q.Override = routing.Override{Space: *intent.Override, By: actor}
	}
	r := s.Router(nil)
	route, err := r.Plan(w, q)
	p := Preview{Intent: intent, Route: route}
	var choice *routing.Choice
	switch {
	case errors.As(err, &choice):
		p.Problem, p.Choices = "choose", choice.Spaces
		return p, err
	case errors.Is(err, routing.ErrOffline):
		p.Problem = "offline"
	case errors.Is(err, history.ErrUnknown):
		p.Problem = "missing"
	case err != nil:
		return Preview{}, err
	}
	switch {
	case intent.Override != nil:
		p.Placement = "once"
	case openedHere:
		p.Placement = "here"
	default:
		// Annotate the router's answer without making a second routing decision.
		p.Placement = "paired"
		for _, l := range s.Links {
			if l.Launch && l.Space == route.Space && contains(nodes, l.Bead, intent.Bead) {
				p.Placement = "preferred"
				break
			}
		}
	}
	return p, err
}

// Terminal identifies a single incarnation. A reused terminal ID isn't enough.
type Terminal struct {
	ID        string
	CreatedMS int64
}

// LinkedPane comes from a verified association for this bead on this machine,
// never from browser input. ProviderSession is the provider-qualified Strand ID.
type LinkedPane struct {
	Bead            strand.BeadRef
	Machine         string
	ProviderSession string
	Terminal        Terminal
}

// Pane is one entry in a fresh inventory of live panes. No title or path.
type Pane struct {
	Space           routing.Space
	ID              string
	ProviderSession string
	Terminal        Terminal
}

var ErrCheckSession = errors.New("check session: no unique verified live pane")

func sessionID(s string) bool {
	provider, ref, ok := strings.Cut(s, ":")
	return ok && id(provider) && id(ref) && provider != "queue" && provider != "test"
}

// ResolveJump is focus-only. Keep the result on the host for RecheckJump.
func (s State) ResolveJump(w routing.World, sel Selection, link LinkedPane, live []Pane) (Pane, error) {
	if _, err := s.check(w, sel); err != nil {
		return Pane{}, err
	}
	hasTerminal := link.Terminal != (Terminal{})
	if link.Bead != sel.Bead || link.Machine != sel.Space.Machine || !w.Spaces[sel.Space] ||
		(hasTerminal && (!id(link.Terminal.ID) || link.Terminal.CreatedMS <= 0)) ||
		(link.ProviderSession == "" && !hasTerminal) ||
		(link.ProviderSession != "" && !sessionID(link.ProviderSession)) {
		return Pane{}, ErrCheckSession
	}
	var found Pane
	for _, p := range live {
		if p.Space.Machine != link.Machine {
			continue
		}
		if hasTerminal {
			if p.Terminal != link.Terminal {
				continue
			}
			if link.ProviderSession != "" && p.ProviderSession != "" && link.ProviderSession != p.ProviderSession {
				return Pane{}, ErrCheckSession
			}
		} else if p.ProviderSession != link.ProviderSession {
			continue
		}
		if found.ID != "" || !ValidSpace(p.Space) || !id(p.ID) || !w.Spaces[p.Space] {
			return Pane{}, ErrCheckSession
		}
		found = p
	}
	if found.ID == "" {
		return Pane{}, ErrCheckSession
	}
	return found, nil
}

// RecheckJump takes a fresh authorized link and inventory at click time.
// The host still has to guard the actual focus against a last-moment reuse.
func (st Store) RecheckJump(w routing.World, sel Selection, link LinkedPane, live []Pane, expected Pane) error {
	s, err := st.Load()
	if err != nil {
		return err
	}
	found, err := s.ResolveJump(w, sel, link, live)
	if err != nil {
		return err
	}
	if found != expected {
		return ErrCheckSession
	}
	return nil
}
