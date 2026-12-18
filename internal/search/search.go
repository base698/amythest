// Package search is Amythest's one global search. Every surface (notes
// Command-K, the Strand endpoint, amy find, MCP and the Herdr Strand mod)
// asks this engine, so a query returns the same results everywhere.
//
// Sources only produce permission-filtered candidates. The engine owns the
// ranking, which is the same for every source:
//
//	0 id        exact ID: bead or card ID, alias, Work key, full path or slug
//	1 filename  exact file name, with or without its extension
//	2 title     exact title
//	3 title_words every query word appears in the title or file name
//	4 content   the source matched the body text
//
// Within a tier, live results come before archived ones, then each source's
// own order (its relevance), then newer dates. Scores from different sources
// are never compared with each other.
package search

import (
	"cmp"
	"errors"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Match reasons, in rank order.
const (
	MatchID         = "id"
	MatchFilename   = "filename"
	MatchTitle      = "title"
	MatchTitleWords = "title_words"
	MatchContent    = "content"
)

var tiers = map[string]int{MatchID: 0, MatchFilename: 1, MatchTitle: 2, MatchTitleWords: 3, MatchContent: 4}

// Kinds a caller may filter on. "message" is only searched when asked for.
var Kinds = []string{"note", "task", "card", "job", "file", "bead", "work", "message"}

var ErrQuery = errors.New("invalid search: check date and source filters")

const (
	DefaultLimit = 10
	MaxLimit     = 50
	MaxOffset    = 200
)

// Hit is one result. The JSON shape is a superset of the old /api/search
// rows, so existing clients keep working.
type Hit struct {
	Kind           string  `json:"kind"`
	Title          string  `json:"title"`
	Excerpt        string  `json:"excerpt"` // plain text; \x02/\x03 bracket highlights until escaped at the HTTP boundary
	URL            string  `json:"url"`     // relative to the notes mount
	Slug           string  `json:"slug"`
	Path           string  `json:"path,omitempty"`
	ID             string  `json:"id,omitempty"`
	Project        string  `json:"project,omitempty"`
	ProjectID      string  `json:"project_id,omitempty"`
	Bead           string  `json:"bead,omitempty"`
	Run            string  `json:"run_id,omitempty"`
	Key            string  `json:"key,omitempty"`
	WorkKind       string  `json:"work_kind,omitempty"`
	Card           string  `json:"card_id,omitempty"`
	Date           string  `json:"date"`
	DateSource     string  `json:"date_source,omitempty"`
	Archived       bool    `json:"archived"`
	ArchivedReason string  `json:"archived_reason,omitempty"`
	Match          string  `json:"match"`
	MatchMethod    string  `json:"match_method"`
	Score          float64 `json:"-"`
}

// Candidate is a hit plus the fields the engine ranks on. Order is the
// candidate's position in its source's own relevance order.
type Candidate struct {
	Hit
	IDs      []string // exact identifiers: IDs, aliases, paths, slugs
	Filename string   // base file name, with extension
	Content  bool     // the source matched the body text
	Order    int
}

// Query is the parsed request handed to every source.
type Query struct {
	Text            string   // the query without filters
	Words           []string // lowercased, normalized words of Text
	Kind            string
	Project         string
	After, Before   string
	IncludeArchived bool
	Want            int // how many candidates per source the page needs
}

// Wants reports whether a source of this kind should run.
func (q Query) Wants(kind string) bool {
	if q.Kind == "" {
		return kind != "message"
	}
	return q.Kind == kind
}

// InDates reports whether an ISO date passes the after/before filters.
func (q Query) InDates(date string) bool {
	if q.After == "" && q.Before == "" {
		return true
	}
	if len(date) >= 10 {
		date = date[:10]
	}
	if date == "" {
		return false
	}
	return (q.After == "" || date >= q.After) && (q.Before == "" || date <= q.Before)
}

// Source returns permission-filtered candidates for q. A source must apply
// its access rules before returning anything: the engine never sees, counts
// or ranks a result the caller may not read.
type Source func(Query) ([]Candidate, error)

// Options are the request parameters outside the query text.
type Options struct {
	Kind            string
	Project         string
	After, Before   string
	IncludeArchived bool
	Limit, Offset   int
}

// Parse splits filters (type:, after:, before:, project:) out of the query
// text and validates them.
func Parse(text string, o Options) (Query, int, int, error) {
	q := Query{Kind: o.Kind, Project: o.Project, After: o.After, Before: o.Before, IncludeArchived: o.IncludeArchived}
	var words []string
	for _, word := range strings.Fields(text) {
		key, value, ok := strings.Cut(word, ":")
		switch {
		case ok && key == "type" && value != "":
			q.Kind = value
		case ok && key == "after" && value != "":
			q.After = value
		case ok && key == "before" && value != "":
			q.Before = value
		case ok && key == "project" && value != "":
			q.Project = value
		default:
			words = append(words, word)
		}
	}
	if q.Kind != "" && !slices.Contains(Kinds, q.Kind) {
		return q, 0, 0, ErrQuery
	}
	for _, d := range []string{q.After, q.Before} {
		if _, err := time.Parse("2006-01-02", d); d != "" && err != nil {
			return q, 0, 0, ErrQuery
		}
	}
	if q.After != "" && q.Before != "" && q.After > q.Before {
		return q, 0, 0, ErrQuery
	}
	q.Text = strings.Join(words, " ")
	q.Words = strings.Fields(Normalize(strings.ReplaceAll(q.Text, `"`, "")))
	limit := o.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	offset := min(max(o.Offset, 0), MaxOffset)
	q.Want = offset + limit
	return q, limit, offset, nil
}

// Normalize is the comparison form for IDs, names and titles: Unicode
// lower case with runs of whitespace collapsed. Punctuation is kept, so an
// ID like wg-2d55fa937b0912ea or a path matches only exactly.
func Normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func stem(name string) string {
	return strings.TrimSuffix(name, path.Ext(name))
}

// tier ranks one candidate for the normalized query.
func tier(c *Candidate, query string, words []string) string {
	if query == "" {
		return MatchContent
	}
	for _, id := range c.IDs {
		if id != "" && Normalize(id) == query {
			return MatchID
		}
	}
	if c.Filename != "" {
		name := Normalize(c.Filename)
		if name == query || Normalize(stem(c.Filename)) == query {
			return MatchFilename
		}
	}
	title := Normalize(c.Title)
	if title != "" && title == query {
		return MatchTitle
	}
	heading := title + " " + Normalize(stem(c.Filename))
	if len(words) > 0 && allWords(heading, words) {
		return MatchTitleWords
	}
	return MatchContent
}

// allWords reports whether every query word starts a word in s.
func allWords(s string, words []string) bool {
	fields := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	for _, w := range words {
		w = strings.Trim(w, "#")
		found := strings.Contains(s, w)
		if !found {
			for _, f := range fields {
				if strings.HasPrefix(f, w) {
					found = true
					break
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// Matches reports whether every query word occurs in one of the given texts.
// Sources without their own full-text index use it to filter candidates.
func Matches(q Query, texts ...string) bool {
	if len(q.Words) == 0 {
		return false
	}
	joined := Normalize(strings.Join(texts, " "))
	for _, w := range q.Words {
		if !strings.Contains(joined, strings.Trim(w, "#")) {
			return false
		}
	}
	return true
}

// Excerpt returns about 240 characters of s around the first query word.
func Excerpt(s string, q Query) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= 240 {
		return s
	}
	start := 0
	lower := strings.ToLower(s)
	for _, w := range q.Words {
		if i := strings.Index(lower, w); i > 0 {
			start = min(len(r)-240, max(0, len([]rune(lower[:i]))-60))
			break
		}
	}
	out := string(r[start : start+240])
	if start > 0 {
		out = "…" + out
	}
	if start+240 < len(r) {
		out += "…"
	}
	return out
}

// identity is what makes two candidates the same object. Work is keyed by
// its document key: work.db and a Strand publication can both hold it.
func identity(h Hit) string {
	if h.Kind == "work" && h.Key != "" {
		return "work\x00" + h.Key
	}
	return h.Kind + "\x00" + cmp.Or(h.URL, h.Slug+"\x00"+h.ID)
}

// Search runs every source, ranks the union and returns one page.
func Search(text string, o Options, sources ...Source) ([]Hit, error) {
	q, limit, offset, err := Parse(text, o)
	if err != nil {
		return nil, err
	}
	if len(q.Words) == 0 && q.Kind == "" && q.After == "" && q.Before == "" {
		return []Hit{}, nil
	}
	query := strings.Join(q.Words, " ")
	best := map[string]int{}
	var all []Candidate
	for _, source := range sources {
		if source == nil {
			continue
		}
		found, err := source(q)
		if err != nil {
			return nil, err
		}
		for _, c := range found {
			if c.Archived && !q.IncludeArchived || !q.InDates(c.Date) {
				continue
			}
			if q.Kind != "" && c.Kind != q.Kind {
				continue
			}
			c.Match = tier(&c, query, q.Words)
			if c.Match == MatchContent && !c.Content && len(q.Words) > 0 {
				continue // a name lookup that matched nothing
			}
			c.MatchMethod = c.Match
			key := identity(c.Hit)
			if i, ok := best[key]; ok {
				if tiers[c.Match] < tiers[all[i].Match] {
					all[i] = c
				}
				continue
			}
			best[key] = len(all)
			all = append(all, c)
		}
	}
	slices.SortStableFunc(all, func(a, b Candidate) int {
		if d := cmp.Compare(tiers[a.Match], tiers[b.Match]); d != 0 {
			return d
		}
		if a.Archived != b.Archived {
			if a.Archived {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(b.Date, a.Date), cmp.Compare(a.Title, b.Title),
			cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.URL, b.URL))
	})
	out := []Hit{}
	for i := offset; i < len(all) && len(out) < limit; i++ {
		out = append(out, all[i].Hit)
	}
	return out, nil
}
