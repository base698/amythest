package notelinks

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/base698/amythest/internal/markdown/obsidian"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/vault"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// The native renderer preserves a broken link's label but loses its target.
// Match by ordinal and label within the same render, excluding transclusions.
type Inline struct {
	Position int    `json:"position"`
	Label    string `json:"label"`
	URL      string `json:"url"`
}

type mention struct {
	position int
	label    string
	target   Ref
}

var (
	cardID    = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	boardLink = regexp.MustCompile(`^kanban/[a-z0-9][a-z0-9-]{0,63}(/(?:board|done)(?:\.md)?)?#\^?(card-)?([a-zA-Z0-9_-]+)$`)
)

// legacyCard accepts the task mover's wikilink, the old board UI and
// done.md search URLs. Never strip a foreign host or guess from a prefix.
func legacyCard(raw string, s Snapshot) string {
	if id, ok := strings.CutPrefix(raw, "amythest:card:"); ok && cardID.MatchString(id) {
		return id
	}
	if strings.HasPrefix(raw, "//") {
		return ""
	}
	base := strings.TrimRight(s.Base, "/") + "/"
	if old, err := url.Parse(s.PreviousURL); err == nil && old.Host != "" {
		raw = strings.TrimPrefix(raw, strings.TrimRight(s.PreviousURL, "/")+"/")
		raw = strings.TrimPrefix(raw, strings.TrimRight(old.Path, "/")+"/")
	}
	if s.PublicURL != "" {
		raw = strings.TrimPrefix(raw, strings.TrimRight(s.PublicURL, "/")+"/")
	}
	if strings.HasPrefix(raw, base) {
		raw = strings.TrimPrefix(raw, base)
	} else {
		raw = strings.TrimPrefix(raw, "/")
	}
	m := boardLink.FindStringSubmatch(raw)
	if m == nil || m[2] == "" && m[1] == "" {
		return ""
	}
	return m[3]
}

// Escape each component individually, including any slash in a native key.
func target(raw string) Ref {
	p := strings.Split(raw, "/")
	if len(p) != 3 {
		return Ref{}
	}
	a, e1 := url.PathUnescape(p[1])
	b, e2 := url.PathUnescape(p[2])
	if e1 != nil || e2 != nil {
		return Ref{}
	}
	switch p[0] {
	case "strand":
		return Bead(strand.BeadRef{Project: a, Bead: b})
	case "work":
		return Work(a, b)
	case "message":
		return Message(a, b)
	}
	return Ref{}
}

func (c *Catalog) resolve(s Snapshot) {
	md := goldmark.New(goldmark.WithExtensions(extension.GFM, extension.Footnote, extension.Typographer),
		goldmark.WithParserOptions(parser.WithInlineParsers(
			util.Prioritized(obsidian.NewWikilinkParser(), 150),
			util.Prioritized(obsidian.NewInlineFieldParser(), 160),
			util.Prioritized(obsidian.NewHighlightParser(), 170),
			util.Prioritized(obsidian.NewTagParser(), 998))))
	parse := func(src Ref, body []byte) {
		tree := md.Parser().Parse(text.NewReader(body))
		link := func(dst Ref) bool {
			if src == dst || c.records[dst] == nil {
				return false
			}
			c.edges[edge{src, dst}] = true
			return true
		}
		_ = ast.Walk(tree, func(node ast.Node, enter bool) (ast.WalkStatus, error) {
			if !enter {
				return ast.WalkContinue, nil
			}
			switch n := node.(type) {
			case *obsidian.Wikilink:
				if n.Embed {
					break
				}
				pos := c.count[src]
				c.count[src]++
				raw := n.Target
				if n.Fragment != "" {
					raw += "#" + n.Fragment
				}
				dst := target(raw)
				if id := legacyCard(raw, s); id != "" {
					dst = c.cards[id]
				} else if dst.Kind == "" && src.Kind == "bead" && s.Vault != nil {
					// Native aliases continue to work after a rename. Never
					// reroute a shadowed note to the winner of a slug collision.
					if note, ok := s.Vault.Resolve(n.Target); ok {
						if canonical, _ := s.Vault.BySlug(note.Slug); canonical == note {
							dst = Note(note.Slug)
						}
					}
				}
				if link(dst) && src.Kind == "note" {
					c.inline[src] = append(c.inline[src], mention{pos, n.Label(), dst})
				}
			case *ast.Link:
				link(c.cards[legacyCard(string(n.Destination), s)])
				return ast.WalkSkipChildren, nil
			case *ast.AutoLink:
				link(c.cards[legacyCard(string(n.URL(body)), s)])
			case *ast.Text:
				// Goldmark can split a plain archive URL at an underscore.
				// Join only adjacent text, never across Markdown boundaries.
				if prev, ok := n.PreviousSibling().(*ast.Text); ok && prev.Segment.Stop == n.Segment.Start {
					break
				}
				stop := n.Segment.Stop
				for next := n.NextSibling(); next != nil; next = next.NextSibling() {
					part, ok := next.(*ast.Text)
					if !ok || part.Segment.Start != stop {
						break
					}
					stop = part.Segment.Stop
				}
				for _, token := range strings.Fields(string(body[n.Segment.Start:stop])) {
					if strings.Contains(token, "kanban/") {
						link(c.cards[legacyCard(strings.Trim(token, "(),.;"), s)])
					}
				}
			case *ast.CodeSpan, *ast.Image:
				return ast.WalkSkipChildren, nil
			}
			return ast.WalkContinue, nil
		})
	}
	for path, data := range s.Files {
		_, body := vault.ParseFrontmatter(data)
		parse(Note(vault.Slugify(path)), body)
	}
	for _, p := range s.Projects {
		for _, n := range p.Graph.Nodes {
			from := Bead(strand.BeadRef{Project: p.ID, Bead: n.ID})
			parse(from, []byte(n.Description))
			parse(from, []byte(n.Acceptance))
		}
	}
}
