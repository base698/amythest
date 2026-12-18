// Package notelinks joins immutable, owner-supplied Notes, Strand, Work and
// Messages snapshots. The optional private ledger stores references only.
package notelinks

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/messages"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/vault"
	"github.com/base698/amythest/internal/work"
)

var (
	ErrInvalid   = errors.New("invalid Strand notes snapshot")
	ErrMissing   = errors.New("link unavailable")
	ErrForbidden = errors.New("attachment not allowed")
)

// Ref is a tagged union. Lookups match the entire key, including run or
// conversation. The empty slug is the vault's root index note.
type Ref struct {
	Kind         string `json:"kind"`
	Slug         string `json:"slug,omitempty"`
	Project      string `json:"project_id,omitempty"`
	Bead         string `json:"bead,omitempty"`
	Key          string `json:"key,omitempty"`
	Run          string `json:"run_id,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	Message      string `json:"message,omitempty"`
}

func Note(slug string) Ref      { return Ref{Kind: "note", Slug: slug} }
func Bead(b strand.BeadRef) Ref { return Ref{Kind: "bead", Project: b.Project, Bead: b.Bead} }
func Work(run, key string) Ref  { return Ref{Kind: "work", Run: run, Key: key} }
func Message(conversation, id string) Ref {
	return Ref{Kind: "message", Conversation: conversation, Message: id}
}

type Project struct {
	ID    string // independently verified Beads project ID
	View  string // local navigation alias only
	Graph strand.Graph
}

// Card is one entry in the verified migration ledger. A stale board path
// cannot override this mapping. ExternalRef alone is not a trusted ledger.
type Card struct {
	ID       string         `json:"id"`
	Target   strand.BeadRef `json:"target"`
	Archived bool           `json:"archived"`
}

type Snapshot struct {
	Projects    []Project
	Cards       []Card
	Vault       *vault.Vault
	Files       map[string][]byte // exact note bytes keyed by vault-relative path
	SearchNotes func(string, index.SearchOptions) ([]index.SearchResult, error)
	Work        []work.Document
	Messages    []messages.Message
	History     *history.History // optional immutable run attribution and filings
	Archived    map[Ref]bool
	PreviousURL string       // former mount on the same origin
	PublicURL   string       // canonical public URL including mount, for old absolute links
	Base        string       // URL path prefix, e.g. /notes/
	Attachments *Attachments // share across rebuilds to preserve explicit links
}

// Grants are for one verified private identity and one snapshot. An edge
// never confers a grant. Edit on a source authorizes attaching that message.
type Grants struct {
	Projects map[string][]access.Capability
	Sources  map[Ref][]access.Capability
	Owners   map[Ref]string // source to publishing project, when project-scoped
}

func (g Grants) has(r Ref, cap access.Capability) bool {
	if r.Kind == "bead" {
		return slices.Contains(g.Projects[r.Project], cap)
	}
	if g.Owners != nil && (g.Owners[r] == "" || !slices.Contains(g.Projects[g.Owners[r]], cap)) {
		return false
	}
	return slices.Contains(g.Sources[r], cap)
}

type Item struct {
	Ref
	Title     string `json:"title"`
	URL       string `json:"url"` // relative to the Notes mount
	Archived  bool   `json:"archived"`
	CanAttach bool   `json:"can_attach,omitempty"`
}

type Page struct {
	Self      Item     `json:"self"`
	Forward   []Item   `json:"forward"`
	Backlinks []Item   `json:"backlinks"`
	Inline    []Inline `json:"inline,omitempty"`
	Wikilinks int      `json:"wikilinks,omitempty"`
	Version   string   `json:"version,omitempty"`
	Body      string   `json:"body,omitempty"` // only on a directly opened, authorized message
}

type record struct {
	item       Item
	text, date string
	closed     bool
	version    string
	aliases    []string
}

type edge struct{ from, to Ref }

// Attachments is independent of the source snapshots, so changing a label,
// refreshing Work or moving a card does not retarget an attachment.
type Attachments struct {
	mu sync.RWMutex
	by map[edge]access.Identity
}

type Catalog struct {
	records     map[Ref]*record
	cards       map[string]Ref
	edges       map[edge]bool
	inline      map[Ref][]mention
	count       map[Ref]int
	searchNotes func(string, index.SearchOptions) ([]index.SearchResult, error)
	attachments *Attachments
}

func valid(s string) bool {
	return s != "" && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func validAuthor(id access.Identity) bool {
	user, ok := strings.CutPrefix(string(id), "user:")
	return ok && user != "*" && valid(user)
}

func (c *Catalog) add(r Ref, title, href, text, date string, archived bool) {
	c.records[r] = &record{item: Item{Ref: r, Title: title, URL: href, Archived: archived}, text: text, date: date}
}

// New completes the identity tables before resolving a single mention.
// The caller holds the owners' locks during construction or supplies copies.
func New(s Snapshot) (*Catalog, error) {
	c := &Catalog{records: map[Ref]*record{}, cards: map[string]Ref{}, edges: map[edge]bool{},
		inline: map[Ref][]mention{}, count: map[Ref]int{}, searchNotes: s.SearchNotes, attachments: s.Attachments}
	if c.attachments == nil {
		c.attachments = &Attachments{}
	}
	views, ids := map[string]bool{}, map[string]bool{}
	for _, p := range s.Projects {
		if !valid(p.ID) || !valid(p.View) || p.Graph.ProjectID != p.ID || views[p.View] || ids[p.ID] {
			return nil, ErrInvalid
		}
		views[p.View], ids[p.ID] = true, true
		g, err := strand.Project(p.Graph.Nodes)
		if err != nil {
			return nil, ErrInvalid
		}
		g.ProjectID = p.ID
		for _, n := range g.Nodes {
			if !valid(n.ID) {
				return nil, ErrInvalid
			}
			b := strand.BeadRef{Project: g.ProjectID, Bead: n.ID}
			r := Bead(b)
			archived := s.Archived[r] || n.Status == "archived" || n.Workgraph != nil && n.Workgraph.Archived
			if parent := c.records[Bead(strand.BeadRef{Project: p.ID, Bead: n.Parent})]; parent != nil {
				archived = archived || parent.item.Archived
			} else if n.Parent != "" {
				return nil, ErrInvalid
			}
			q := url.Values{"project": {p.View}, "view": {"board"}, "bead": {n.ID}}
			c.add(r, cmp.Or(n.Title, n.ID), "kanban/_strand?"+q.Encode(),
				strings.Join([]string{n.Description, n.Acceptance, strings.Join(n.Labels, " ")}, "\n"), "", archived)
			c.records[r].closed = n.Status == "closed"
		}
	}
	for _, card := range s.Cards {
		r := Bead(card.Target)
		row := c.records[r]
		if !cardID.MatchString(card.ID) || row == nil || c.cards[card.ID] != (Ref{}) {
			return nil, ErrInvalid
		}
		c.cards[card.ID] = r
		row.aliases = append(row.aliases, card.ID, "amythest:card:"+card.ID)
		row.item.Archived = row.item.Archived || card.Archived
	}
	for path, data := range s.Files {
		if s.Vault == nil || strings.HasPrefix(path, "kanban/") {
			return nil, ErrInvalid
		}
		n, ok := s.Vault.BySlug(vault.Slugify(path))
		sum := sha256.Sum256(data)
		if !ok || n.Path != path || n.Hash != hex.EncodeToString(sum[:]) {
			return nil, ErrInvalid
		}
		parts := strings.Split(n.Slug, "/")
		for i, part := range parts {
			if part == "." || part == ".." || strings.ContainsAny(part, "\\\x00") {
				return nil, ErrInvalid
			}
			parts[i] = strings.ReplaceAll(url.PathEscape(part), ":", "%3A")
		}
		r := Note(n.Slug)
		c.add(r, n.Title, strings.Join(parts, "/"), "", "", s.Archived[r])
		c.records[r].version = n.Hash
	}
	keys := map[string]bool{}
	for _, d := range s.Work {
		if !valid(d.Key) || !valid(d.Run) || keys[d.Key] || d.ArtifactID != "" || (d.Kind != "chat" && d.Kind != "observation") {
			return nil, ErrInvalid
		}
		keys[d.Key] = true
		r := Work(d.Run, d.Key)
		c.add(r, cmp.Or(d.Title, d.Kind), messageURL(r), d.Body, strings.SplitN(d.Created, "T", 2)[0], s.Archived[r])
	}
	messageIDs := map[string]bool{}
	for _, m := range s.Messages {
		r := Message(m.Conversation, m.ID)
		if !valid(m.Conversation) || !valid(m.ID) || messageIDs[m.ID] {
			return nil, ErrInvalid
		}
		messageIDs[m.ID] = true
		date := ""
		if !m.At.IsZero() {
			date = m.At.UTC().Format("2006-01-02")
		}
		c.add(r, cmp.Or(m.Sender, "Message"), messageURL(r), m.Body, date, s.Archived[r])
	}
	if s.History != nil {
		for r := range c.records {
			if r.Kind != "bead" {
				continue
			}
			a := s.History.On(strand.BeadRef{Project: r.Project, Bead: r.Bead})
			connect := func(e history.Evidence) {
				src := Work(e.Run, e.ID)
				if e.Kind == history.Message && c.records[src] != nil {
					c.edges[edge{src, r}] = true
				}
			}
			for _, e := range a.Evidence {
				connect(e)
			}
			for _, f := range a.Filed {
				connect(f.Evidence)
			}
		}
	}
	c.resolve(s)
	return c, nil
}

func messageURL(r Ref) string {
	q := url.Values{"open": {"1"}}
	if r.Kind == "work" {
		q.Set("key", r.Key)
		q.Set("run_id", r.Run)
	} else {
		q.Set("conversation", r.Conversation)
		q.Set("message", r.Message)
	}
	return "kanban/api/strand/notes?" + q.Encode()
}

func (c *Catalog) item(g Grants, r Ref) (Item, bool) {
	row := c.records[r]
	if row == nil || !g.has(r, access.Read) {
		return Item{}, false
	}
	it := row.item
	it.CanAttach = r.Kind != "note" && !row.closed && !it.Archived && g.has(r, access.Edit)
	return it, true
}

// CardTarget resolves old card IDs before filtering so private duplicates
// can never change which visible bead wins.
func (c *Catalog) CardTarget(g Grants, id string) (Item, bool) { return c.item(g, c.cards[id]) }

func (c *Catalog) Page(g Grants, r Ref) (Page, error) {
	self, ok := c.item(g, r)
	if !ok {
		return Page{}, ErrMissing
	}
	p := Page{Self: self, Forward: []Item{}, Backlinks: []Item{}, Version: c.records[r].version}
	if r.Kind == "work" || r.Kind == "message" {
		p.Body = c.records[r].text
	}
	for _, m := range c.inline[r] {
		if it, ok := c.item(g, m.target); ok {
			p.Inline = append(p.Inline, Inline{Position: m.position, Label: m.label, URL: it.URL})
		}
	}
	if len(p.Inline) > 0 {
		p.Wikilinks = c.count[r]
	}
	seen := map[edge]bool{}
	add := func(e edge) {
		if seen[e] {
			return
		}
		if owner := g.Owners[e.from]; owner != "" && (e.from.Kind == "work" || e.from.Kind == "message") && owner != e.to.Project {
			return
		}
		if e.from == r {
			if it, ok := c.item(g, e.to); ok {
				p.Forward = append(p.Forward, it)
			}
		} else if e.to == r {
			if it, ok := c.item(g, e.from); ok {
				p.Backlinks = append(p.Backlinks, it)
			}
		} else {
			return
		}
		seen[e] = true
	}
	for e := range c.edges {
		add(e)
	}
	c.attachments.mu.RLock()
	for e := range c.attachments.by {
		add(e)
	}
	c.attachments.mu.RUnlock()
	order := func(a, b Item) int { return cmp.Or(cmp.Compare(a.Title, b.Title), cmp.Compare(a.URL, b.URL)) }
	slices.SortFunc(p.Forward, order)
	slices.SortFunc(p.Backlinks, order)
	return p, nil
}

// Attach is additive and idempotent. Keep the first author, even on replay.
// Only the owner of the message may authorize linking it to an editable bead.
func (c *Catalog) Attach(g Grants, by access.Identity, source Ref, target strand.BeadRef) error {
	if source.Kind != "work" && source.Kind != "message" {
		return ErrForbidden
	}
	dst := Bead(target)
	srcItem, srcOK := c.item(g, source)
	dstItem, dstOK := c.item(g, dst)
	if !srcOK || !dstOK {
		return ErrMissing
	}
	if !validAuthor(by) || !srcItem.CanAttach || !dstItem.CanAttach || g.Owners != nil && g.Owners[source] != target.Project {
		return ErrForbidden
	}
	a := c.attachments
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.by == nil {
		a.by = map[edge]access.Identity{}
	}
	e := edge{source, dst}
	if a.by[e] == "" {
		a.by[e] = by
	}
	return nil
}
