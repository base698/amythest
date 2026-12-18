package notelinks

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/index"
)

var ErrQuery = errors.New("invalid search filters")

// Hit keeps the native Notes search shape. Excerpts are plain text with
// the index's optional highlight markers until escaped at the HTTP boundary.
type Hit struct {
	Item
	Excerpt string `json:"excerpt"`
	Date    string `json:"date,omitempty"`
	Reason  string `json:"archived_reason,omitempty"`
	rank    int
}

func filters(q string, o *index.SearchOptions) (string, error) {
	var words []string
	for _, word := range strings.Fields(q) {
		key, value, filter := strings.Cut(word, ":")
		switch {
		case filter && key == "type":
			o.Kind = value
		case filter && key == "after":
			o.StartDate = value
		case filter && key == "before":
			o.EndDate = value
		default:
			words = append(words, word)
		}
	}
	switch o.Kind {
	case "", "note", "job", "task", "bead", "card", "message", "work":
	default:
		return "", ErrQuery
	}
	for _, d := range []string{o.StartDate, o.EndDate} {
		if _, err := time.Parse("2006-01-02", d); d != "" && err != nil {
			return "", ErrQuery
		}
	}
	if o.EndDate != "" && o.StartDate > o.EndDate {
		return "", ErrQuery
	}
	return strings.Join(words, " "), nil
}

func excerpt(s, term string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= 240 {
		return s
	}
	lower := strings.ToLower(s)
	i := strings.Index(lower, term)
	start := 0
	if i > 0 {
		start = min(len(r)-240, max(0, len([]rune(lower[:i]))-60))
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

// Search runs the native FTS query only over allowed note slugs. Work and
// Messages never enter that index. Their grants are checked before matching,
// generating excerpts, ranking or applying the global limit.
func (c *Catalog) Search(g Grants, q string, o index.SearchOptions) ([]Hit, error) {
	out := []Hit{}
	q, err := filters(q, &o)
	if err != nil {
		return nil, err
	}
	if strings.Trim(q, "\" ") == "" && o.Kind == "" && o.StartDate == "" && o.EndDate == "" {
		return out, nil
	}
	limit := o.Limit
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	o.Limit = 50
	// A non-nil caller scope is an additional Notes-only restriction.
	scope := o.Slugs
	var scopeSet map[string]bool
	if scope != nil {
		scopeSet = make(map[string]bool, len(scope))
		for _, slug := range scope {
			scopeSet[slug] = true
		}
	}
	o.Slugs = []string{}
	query := strings.ToLower(strings.ReplaceAll(q, `"`, ""))
	terms := strings.Fields(query)
	for r, row := range c.records {
		it, ok := c.item(g, r)
		if !ok || it.Archived && !o.IncludeArchived {
			continue
		}
		if r.Kind == "note" {
			if scopeSet == nil || scopeSet[r.Slug] {
				o.Slugs = append(o.Slugs, r.Slug)
			}
			continue
		}
		if scope != nil || o.Kind != "" && o.Kind != r.Kind &&
			!(o.Kind == "card" && len(row.aliases) > 0) && !(o.Kind == "message" && r.Kind == "work") {
			continue
		}
		if row.date < o.StartDate || o.EndDate != "" && (row.date == "" || row.date > o.EndDate) {
			continue
		}
		id := cmp.Or(r.Bead, r.Key, r.Message)
		heading := strings.ToLower(strings.Join([]string{it.Title, id, strings.Join(row.aliases, " ")}, " "))
		body := strings.ToLower(row.text)
		rank := 1
		match := true
		for _, word := range terms {
			if strings.Contains(heading, word) {
				continue
			}
			if !strings.Contains(body, word) {
				match = false
				break
			}
			rank = 2
		}
		if !match {
			continue
		}
		if strings.EqualFold(it.Title, query) || strings.EqualFold(id, query) || slices.Contains(row.aliases, q) {
			rank = 0
		}
		out = append(out, Hit{Item: it, Excerpt: excerpt(row.text, query), Date: row.date, rank: rank})
	}
	if len(o.Slugs) > 0 && (o.Kind == "" || o.Kind == "note" || o.Kind == "job" || o.Kind == "task") {
		if c.searchNotes == nil {
			return nil, ErrInvalid
		}
		slices.Sort(o.Slugs)
		rows, err := c.searchNotes(q, o)
		if err != nil {
			return nil, err
		}
		for _, v := range rows {
			_, ok := slices.BinarySearch(o.Slugs, v.Slug)
			if !ok || v.Kind != "note" && v.Kind != "task" && v.Kind != "job" {
				continue
			}
			it, ok := c.item(g, Note(v.Slug))
			if !ok || v.Archived && !o.IncludeArchived {
				continue
			}
			it.Title, it.Kind, it.Archived = v.Title, v.Kind, v.Archived || it.Archived
			rank := 2
			if strings.EqualFold(it.Title, query) {
				rank = 0
			} else if strings.Contains(strings.ToLower(it.Title), query) {
				rank = 1
			}
			out = append(out, Hit{Item: it, Excerpt: v.Excerpt, Date: v.Date, Reason: v.ArchivedReason, rank: rank})
		}
	}
	slices.SortStableFunc(out, func(a, b Hit) int {
		if a.Archived != b.Archived {
			if a.Archived {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.Date, a.Date), cmp.Compare(a.Title, b.Title),
			cmp.Compare(a.URL, b.URL), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Excerpt, b.Excerpt))
	})
	return out[:min(len(out), limit)], nil
}

// Record is one readable non-note source for the global search engine,
// which does its own matching and ranking.
type Record struct {
	Item
	ID      string   // bead ID, Work key or message ID
	Aliases []string // legacy card IDs that resolve to this bead
	Text    string   // body text
	Date    string
}

// Records returns the beads, Work and messages g may read. Grants are
// checked here, before the engine matches, ranks, counts or limits.
// Notes are left to the vault source.
func (c *Catalog) Records(g Grants, kinds ...string) []Record {
	out := []Record{}
	for r, row := range c.records {
		if r.Kind == "note" || len(kinds) > 0 && !slices.Contains(kinds, r.Kind) {
			continue
		}
		it, ok := c.item(g, r)
		if !ok {
			continue
		}
		out = append(out, Record{Item: it, ID: cmp.Or(r.Bead, r.Key, r.Message), Aliases: slices.Clone(row.aliases), Text: row.text, Date: row.date})
	}
	slices.SortFunc(out, func(a, b Record) int { return cmp.Compare(a.URL, b.URL) })
	return out
}
