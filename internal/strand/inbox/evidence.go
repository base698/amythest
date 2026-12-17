package inbox

import (
	"maps"
	"slices"

	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
)

// Evidence is one bead that the current version covers, the reviewed one first.
type Evidence struct {
	Bead   string `json:"bead"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Files  []File `json:"files,omitempty"`
	// The host may offer a preview only for an exact authorized publication.
	// Never expose object identifiers, authors or storage settings.
	Selection   []artifact.Pointer `json:"-"`
	Publication string             `json:"publication,omitempty"`
}

type File struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// Basis says what Changes compares the current version with.
type Basis string

const (
	First       Basis = "first"       // nobody has decided this review before
	LastReview  Basis = "last_review" // the last version that got a decision
	Unavailable Basis = "unavailable" // that decision was made elsewhere
)

type Changes struct {
	Basis Basis    `json:"basis"`
	Since *Past    `json:"since,omitempty"`
	Beads []Change `json:"beads,omitempty"`
	// Unexplained means that the version moved without a visible difference,
	// for example because work was reopened.
	Unexplained bool `json:"unexplained,omitempty"`
}

// Change names what differs on one bead: title, description, acceptance, links,
// details or files, or that it was added, removed, closed or reopened.
type Change struct {
	Bead  string       `json:"bead"`
	Title string       `json:"title"`
	What  []string     `json:"what"`
	Files []FileChange `json:"files,omitempty"`
}

type FileChange struct {
	Path string `json:"path"`
	What string `json:"what"` // added, changed or removed
}

func (p *project) evidence(id string) []Evidence {
	var out []Evidence
	for _, c := range p.covers(id) {
		n := p.nodes[c.id]
		e := Evidence{Bead: n.ID, Title: n.Title, Status: n.Status}
		if m := p.tasks[n.ID].Manifest; m != nil {
			if selected, err := m.Selected(); err == nil {
				e.Selection = selected
			}
			for _, f := range m.Artifacts {
				e.Files = append(e.Files, File{f.Path, f.Size})
			}
		}
		out = append(out, e)
	}
	return out
}

// part fingerprints one bead as a version saw it. The log keeps these instead
// of issue text.
type part struct {
	Title  string            `json:"title"`
	Closed bool              `json:"closed"`
	Fields map[string]string `json:"fields"`
	Files  map[string]string `json:"files"` // path to OID
}

var fields = []string{"title", "description", "acceptance", "links", "details", "files"}

func (p *project) parts(id string) (map[string]part, error) {
	out := map[string]part{}
	for _, c := range p.covers(id) {
		n, m := p.nodes[c.id], p.tasks[c.id].Manifest
		row := *n
		// Versions leave these out too. Metadata holds the workgraph.
		row.Status, row.Assignee, row.Depth, row.ChildProgress, row.BDReady, row.Workgraph = "", "", 0, nil, nil, nil
		values := map[string]any{
			"title": row.Title, "description": row.Description, "acceptance": row.Acceptance, "files": m,
			"links": []any{row.Parent, row.LegacyParent, row.Dependencies, row.Handoffs, row.HandoffWarnings},
		}
		// Whatever else a bead has counts as details, including new fields.
		row.Title, row.Description, row.Acceptance = "", "", ""
		row.Parent, row.LegacyParent, row.Dependencies, row.Handoffs, row.HandoffWarnings = "", false, nil, nil, nil
		values["details"] = []any{row, p.metadata[c.id]}
		v := part{Title: n.Title, Closed: c.closure && n.Status == "closed", Fields: map[string]string{}, Files: map[string]string{}}
		for name, value := range values {
			digest, err := gates.Digest(value)
			if err != nil {
				return nil, err
			}
			v.Fields[name] = digest
		}
		if m != nil {
			for _, f := range m.Artifacts {
				v.Files[f.Path] = f.OID
			}
		}
		out[c.id] = v
	}
	return out, nil
}

// changes compares with the last decided version of the same gate.
func (p *project) changes(g review.Gate) (Changes, error) {
	version := p.tasks[g.Task].Version
	for _, r := range slices.Backward(p.records) {
		if r.Gate != g || r.Seen == version {
			continue
		}
		since, err := p.past(r)
		if err != nil {
			return Changes{}, err
		}
		e, err := p.entry(r)
		if err != nil || e == nil {
			return Changes{Basis: Unavailable, Since: &since}, err
		}
		now, err := p.parts(g.Task)
		if err != nil {
			return Changes{}, err
		}
		beads := compare(e.Evidence, now)
		return Changes{Basis: LastReview, Since: &since, Beads: beads, Unexplained: len(beads) == 0}, nil
	}
	return Changes{Basis: First}, nil
}

func compare(old, now map[string]part) []Change {
	var out []Change
	all := maps.Clone(old)
	maps.Copy(all, now)
	for _, id := range slices.Sorted(maps.Keys(all)) {
		was, before := old[id]
		is, after := now[id]
		c := Change{Bead: id, Title: all[id].Title}
		switch {
		case !before:
			c.What = []string{"added"}
		case !after:
			c.What = []string{"removed"}
		default:
			for _, f := range fields {
				if was.Fields[f] != is.Fields[f] {
					c.What = append(c.What, f)
				}
			}
			if is.Closed && !was.Closed {
				c.What = append(c.What, "closed")
			} else if was.Closed && !is.Closed {
				c.What = append(c.What, "reopened")
			}
		}
		paths := maps.Clone(was.Files)
		if paths == nil {
			paths = map[string]string{}
		}
		maps.Copy(paths, is.Files)
		for _, path := range slices.Sorted(maps.Keys(paths)) {
			a, had := was.Files[path]
			b, has := is.Files[path]
			switch {
			case !had:
				c.Files = append(c.Files, FileChange{path, "added"})
			case !has:
				c.Files = append(c.Files, FileChange{path, "removed"})
			case a != b:
				c.Files = append(c.Files, FileChange{path, "changed"})
			}
		}
		if len(c.What) > 0 {
			out = append(out, c)
		}
	}
	return out
}
