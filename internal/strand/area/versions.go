package area

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/base698/amythest/internal/strand/store"
)

// Versions separate the bead's own inputs from derived readiness and rollups.
// A link stores the target ID, never the target's hash. Only containment
// contributes descendant hashes, so even cyclic related links are harmless.
type Versions struct {
	Content       string `json:"content"`
	Workflow      string `json:"workflow"`
	Relationships string `json:"relationships"`
	Discussion    string `json:"discussion"`
	Tree          string `json:"tree"`
}

type versionEntry struct {
	generation string
	inputs     string
	children   []string
	versions   Versions
}
type versionIndex map[string]versionEntry

func hashValue(values ...any) string {
	data, err := json.Marshal(values)
	if err != nil {
		panic(err)
	} // closed set of already validated JSON fields
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (c *Catalog) versionTree(m *manifest, v *View) {
	var prior versionIndex
	if p := c.versions.Load(); p != nil {
		prior = *p
	}
	next := make(versionIndex, len(v.Nodes))
	for _, g := range m.Stores {
		for _, n := range g.Nodes {
			b := v.byID[n.ID]
			if b == nil {
				continue
			} // forwarding marker
			entry := prior[b.ID]
			if entry.generation == "" || entry.generation != g.Path {
				input := hashValue(g.ProjectID, n, g.Metadata[n.ID])
				if entry.inputs != input {
					content := hashValue("content", b.ID, b.Type, b.Title, b.Description, b.Acceptance, b.Priority, b.Labels, b.ExternalRef)
					// Preserve existing tokens until a task overrides its imported date.
					if b.DueDate != nil {
						content = hashValue(content, *b.DueDate)
					}
					entry = versionEntry{inputs: input, versions: Versions{
						Content:       content,
						Workflow:      hashValue("workflow", b.ID, b.Status, b.Assignee, b.Session, b.Previous, b.Released, b.Requests, b.Workgraph),
						Relationships: hashValue("links", b.ID, b.Area, b.Level, b.Parent, n.Dependencies, b.Related, b.External, b.Notes, b.Repositories, b.Origin, b.OriginalID),
						Discussion:    hashValue("discussion", b.ID, b.Comments),
					}}
				}
				entry.generation = g.Path
			}
			next[n.ID] = entry
		}
	}
	children := make(map[string][]string)
	for i := len(v.Nodes) - 1; i >= 0; i-- {
		b := v.Nodes[i]
		e := next[b.ID]
		hashes := children[b.ID]
		slices.Sort(hashes)
		if e.versions.Tree == "" || !slices.Equal(e.children, hashes) {
			x := e.versions
			e.versions.Tree = hashValue("bead", b.ID, x.Content, x.Workflow, x.Relationships, x.Discussion, hashes)
			e.children = hashes
			next[b.ID] = e
		}
		b.Versions = e.versions
		children[b.Parent] = append(children[b.Parent], e.versions.Tree)
	}
	slices.Sort(children[""])
	v.Tree = hashValue("catalog", children[""], v.Aliases, m.Sources, m.DeletedCards)
	v.HistoryHead = m.HistoryHead
	c.versions.Store(&next)
}

// A scoped token is an extra precondition, including when the global revision
// is current. Older callers and actions with broader invariants stay strict.
func (v View) checkVersion(in Change) error {
	if in.Expected == "" {
		if in.Revision != v.Revision {
			return store.ErrStale
		}
		return nil
	}
	b := v.Find(in.Bead)
	var expected string
	switch in.Action {
	case "edit", "comment":
		if b != nil {
			expected = b.Versions.Content
			if in.Action == "comment" {
				expected = b.Versions.Discussion
			}
		}
	case "new":
		if p := v.Find(in.Parent); p != nil && in.Level != "area" {
			expected = p.Versions.Relationships
		}
	default:
		return invalid("scoped versions are only valid for edits, comments and creating children")
	}
	if expected != in.Expected {
		return store.ErrStale
	}
	return nil
}

// Send a delta only for a known base. Include affected projections even if
// their source versions stayed unchanged (backlinks, rollups and holds).
func (v *View) changedRows(base View) {
	v.DeltaBase = base.Revision
	nodes := []*Bead{}
	for _, b := range v.Nodes {
		v.Order = append(v.Order, b.ID)
		prior := base.byID[b.ID]
		if prior != nil && prior.Versions == b.Versions {
			old, _ := json.Marshal(prior)
			now, _ := json.Marshal(b)
			if bytes.Equal(old, now) {
				continue
			}
		}
		nodes = append(nodes, b)
	}
	v.Nodes = nodes
}
