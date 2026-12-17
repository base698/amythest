// Package review models human review requirements within one Beads project.
// It does not authenticate actors, run tasks or enforce decisions.
package review

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Actor comes from a trusted caller. The zero value has agent privileges.
type Actor struct {
	ID            string
	VerifiedHuman bool
}

func (a Actor) human() bool {
	return a.VerifiedHuman && strings.TrimSpace(a.ID) != ""
}

var ErrHumanRequired = errors.New("verified human required")

type Checkpoint string

const (
	Start    Checkpoint = "start"
	Spawn    Checkpoint = "spawn"
	Handoff  Checkpoint = "handoff"
	Complete Checkpoint = "complete"
)

func (c Checkpoint) valid() bool {
	return c == Start || c == Spawn || c == Handoff || c == Complete
}

type Scope string

const (
	Bead    Scope = "bead"
	Subtree Scope = "subtree"
	Edge    Scope = "edge"
)

// Rule requires review at one checkpoint. A subtree includes its root.
// An edge runs from prerequisite From to dependent Target.
type Rule struct {
	Scope  Scope
	Target string
	From   string // only for Edge
	At     Checkpoint
}

func (r Rule) applies(task string, lineage map[string]bool) bool {
	if r.Scope == Subtree {
		return lineage[r.Target]
	}
	return r.Target == task
}

// Gate is one application of a rule to a particular task.
type Gate struct {
	Task string
	Rule Rule
}

// Approval covers a single gate for the current check.
type Approval struct {
	Gate Gate
	By   Actor
}

// Result describes only the review policy for an agent action.
type Result struct {
	AgentAllowed bool
	TakenOverBy  string
	Pending      []Gate
}

type requirement struct {
	rule   Rule
	except map[string]bool // exact tasks exempted by a human
}

// Policy holds in-memory rules in declaration order.
type Policy struct {
	parents map[string]string
	rules   []requirement
	taken   map[string]string
}

// New copies the containment links. Include each root with an empty parent.
// Check validates the requested lineage so unrelated branches remain usable.
func New(parents map[string]string) *Policy {
	return &Policy{parents: maps.Clone(parents), taken: make(map[string]string)}
}

func (p *Policy) known(id string) bool {
	_, ok := p.parents[id]
	return ok && strings.TrimSpace(id) != ""
}

func (p *Policy) lineage(task string) (map[string]bool, error) {
	path := make(map[string]bool)
	for id := task; ; id = p.parents[id] {
		if !p.known(id) {
			return nil, fmt.Errorf("unknown bead %q", id)
		}
		if path[id] {
			return nil, fmt.Errorf("containment cycle at %q", id)
		}
		path[id] = true
		if p.parents[id] == "" {
			return path, nil
		}
	}
}

// SetRule adds or removes a requirement. Anyone can add one. Repeating an
// addition preserves existing exceptions, even when an agent repeats it.
func (p *Policy) SetRule(by Actor, r Rule, required bool) error {
	if !required && !by.human() {
		return ErrHumanRequired
	}
	if !r.At.valid() || !p.known(r.Target) {
		return fmt.Errorf("invalid review rule %+v", r)
	}
	switch r.Scope {
	case Bead, Subtree:
		if r.From != "" {
			return errors.New("only edge rules have a prerequisite")
		}
	case Edge:
		if !p.known(r.From) || r.From == r.Target {
			return fmt.Errorf("invalid prerequisite %q for %q", r.From, r.Target)
		}
	default:
		return fmt.Errorf("unknown review scope %q", r.Scope)
	}
	for i, req := range p.rules {
		if req.rule == r {
			if !required {
				p.rules = slices.Delete(p.rules, i, i+1)
			}
			return nil
		}
	}
	if required {
		p.rules = append(p.rules, requirement{rule: r, except: make(map[string]bool)})
	}
	return nil
}

// SetException waives or restores one gate without changing the source rule.
func (p *Policy) SetException(by Actor, g Gate, exempt bool) error {
	if !by.human() {
		return ErrHumanRequired
	}
	path, err := p.lineage(g.Task)
	if err != nil {
		return err
	}
	for _, req := range p.rules {
		if req.rule == g.Rule && req.rule.applies(g.Task, path) {
			if exempt {
				req.except[g.Task] = true
			} else {
				delete(req.except, g.Task)
			}
			return nil
		}
	}
	return fmt.Errorf("no matching review rule for %q", g.Task)
}

// SetTakeover reserves a task for human control or returns it to normal
// review policy. Neither action approves any gate.
func (p *Policy) SetTakeover(by Actor, task string, active bool) error {
	if !by.human() {
		return ErrHumanRequired
	}
	if !p.known(task) {
		return fmt.Errorf("unknown bead %q", task)
	}
	if active {
		p.taken[task] = by.ID
	} else {
		delete(p.taken, task)
	}
	return nil
}

// Check returns every unsatisfied gate at this checkpoint in rule order.
// The caller must supply only verified, current approvals. Check ignores
// nonhuman approvals and retains no approvals between calls.
func (p *Policy) Check(task string, at Checkpoint, approvals ...Approval) (Result, error) {
	if !at.valid() {
		return Result{}, fmt.Errorf("unknown checkpoint %q", at)
	}
	path, err := p.lineage(task)
	if err != nil {
		return Result{}, err
	}
	out := Result{TakenOverBy: p.taken[task]}
	for _, req := range p.rules {
		r := req.rule
		if r.At != at || !r.applies(task, path) || req.except[task] {
			continue
		}
		g := Gate{Task: task, Rule: r}
		if !slices.ContainsFunc(approvals, func(a Approval) bool {
			return a.Gate == g && a.By.human()
		}) {
			out.Pending = append(out.Pending, g)
		}
	}
	out.AgentAllowed = out.TakenOverBy == "" && len(out.Pending) == 0
	return out, nil
}
