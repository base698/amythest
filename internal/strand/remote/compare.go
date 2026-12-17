package remote

import (
	"maps"
	"slices"
	"time"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/store"
)

type Report struct {
	Name           string          `json:"name"`
	URL            string          `json:"url"`
	ProjectID      string          `json:"project_id"`
	LocalRevision  string          `json:"local_revision"`
	ServerRevision string          `json:"server_revision"`
	CheckedAt      time.Time       `json:"checked_at"`
	Freshness      string          `json:"freshness"`
	Actor          access.Identity `json:"actor"`
	Applied        []string        `json:"applied,omitempty"`
	Changes        []Change        `json:"changes"`
	Retry          string          `json:"retry,omitempty"`
}

type Change struct {
	ID          string   `json:"id"`
	Outgoing    []string `json:"outgoing,omitempty"`
	Incoming    []string `json:"incoming,omitempty"`
	Conflicts   []string `json:"conflicts,omitempty"`
	Unsupported string   `json:"unsupported,omitempty"`
	Refused     string   `json:"refused,omitempty"` // by the server, during this push
	Base        *Fields  `json:"base,omitempty"`
	Local       *Fields  `json:"local,omitempty"`
	Server      *Fields  `json:"server,omitempty"`
}

type plan struct {
	Change
	push, pull, takeServer Patch
	keepLocal              Fields
}

// Observe only fields that actually agree. Replacing the whole base with
// either side here would silently lose pending edits in the other direction.
func compare[T comparable](p *plan, key string, known bool, base *T, local, server T, push, pull, takeServer **T, keepLocal *T) {
	switch {
	case local == server:
		*base = local
	case known && *base == server:
		p.Outgoing = append(p.Outgoing, key)
		*push = &local
	case known && *base == local:
		p.Incoming = append(p.Incoming, key)
		*pull = &server
	default:
		p.Conflicts = append(p.Conflicts, key)
		*takeServer = &server
		*keepLocal = server
	}
}

func differences(id string, b Fields, known bool, l, r Fields) (plan, Fields) {
	p := plan{Change: Change{ID: id}, keepLocal: b}
	if !known {
		p.keepLocal = r
	}
	before := b
	compare(&p, "title", known, &b.Title, l.Title, r.Title, &p.push.Title, &p.pull.Title, &p.takeServer.Title, &p.keepLocal.Title)
	compare(&p, "description", known, &b.Description, l.Description, r.Description, &p.push.Description, &p.pull.Description, &p.takeServer.Description, &p.keepLocal.Description)
	compare(&p, "acceptance_criteria", known, &b.Acceptance, l.Acceptance, r.Acceptance, &p.push.Acceptance, &p.pull.Acceptance, &p.takeServer.Acceptance, &p.keepLocal.Acceptance)
	compare(&p, "priority", known, &b.Priority, l.Priority, r.Priority, &p.push.Priority, &p.pull.Priority, &p.takeServer.Priority, &p.keepLocal.Priority)
	if len(p.Conflicts) > 0 {
		p.Local, p.Server = &l, &r
		if known {
			p.Base = &before
		}
	}
	return p, b
}

// Fingerprint local non-content fields separately. They never travel to the
// server. Exclude derived fields like ready membership and descendant counts.
func otherFields(v store.Snapshot) map[string]string {
	out := make(map[string]string, len(v.Nodes))
	for _, n := range v.Nodes {
		hash, _ := gates.Digest([]any{n.Type, n.Status, n.Assignee, n.Labels, n.ExternalRef, n.Parent, n.Dependencies, v.Metadata[n.ID]})
		out[n.ID] = hash
	}
	return out
}

func (st *state) plans(v store.Snapshot, observe bool) []plan {
	local, other := content(v), otherFields(v)
	ids := make(map[string]bool)
	for id := range local {
		ids[id] = true
	}
	for id := range st.Server.Beads {
		ids[id] = true
	}
	for id := range st.Other {
		ids[id] = true
	}
	var plans []plan
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		l, here := local[id]
		r, there := st.Server.Beads[id]
		b, known := st.Base[id]
		p := plan{Change: Change{ID: id}}
		switch {
		case !here && !there:
			continue
		case !here:
			p.Unsupported = "missing locally"
		case !there:
			p.Unsupported = "missing on server"
		default:
			var next Fields
			p, next = differences(id, b, known, l, r)
			if observe && (known || l == r) {
				st.Base[id] = next
			}
			if other[id] != st.Other[id] {
				p.Unsupported = "local non-content fields changed"
			}
		}
		if p.Unsupported != "" || p.push.editable() || p.pull.editable() || len(p.Conflicts) > 0 {
			plans = append(plans, p)
		}
	}
	return plans
}
