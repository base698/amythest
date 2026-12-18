package search

import (
	"net/url"
	"path"
	"strings"

	"github.com/base698/amythest/internal/strand/notelinks"
	"github.com/base698/amythest/internal/work"
)

// Strand searches the beads, published Work and (when asked for) messages
// the caller may read. Records must already be grant-filtered: see
// notelinks.Records.
func Strand(records func() ([]notelinks.Record, error)) Source {
	return func(q Query) ([]Candidate, error) {
		if records == nil || !(q.Wants("bead") || q.Wants("work") || q.Wants("message")) || len(q.Words) == 0 && q.Kind == "" {
			return nil, nil
		}
		rows, err := records()
		if err != nil {
			return nil, err
		}
		var out []Candidate
		for _, r := range rows {
			if r.Kind != "bead" && r.Kind != "work" && r.Kind != "message" || !q.Wants(r.Kind) {
				continue
			}
			view := ""
			if u, err := url.Parse(r.URL); err == nil {
				view = u.Query().Get("project")
			}
			if q.Project != "" && !strings.EqualFold(q.Project, view) && q.Project != r.Project {
				continue
			}
			c := Candidate{Hit: Hit{Kind: r.Kind, Title: r.Title, URL: r.URL, Slug: r.Slug, ID: r.ID, Project: view,
				ProjectID: r.Project, Bead: r.Bead, Run: r.Run, Key: r.Key, Date: r.Date, Archived: r.Archived},
				IDs: append([]string{r.ID}, r.Aliases...)}
			if r.Kind == "bead" && view != "" {
				c.IDs = append(c.IDs, view+"/"+r.ID, view+":"+r.ID)
			}
			if len(q.Words) > 0 {
				c.Content = Matches(q, r.Text)
				if !c.Content && tier(&c, strings.Join(q.Words, " "), q.Words) == MatchContent {
					continue
				}
			}
			c.Excerpt = Excerpt(r.Text, q)
			out = append(out, c)
		}
		return out, nil
	}
}

// Work searches agent output in work.db: chats, commits, artifacts and
// observations.
func Work(search func(work.SearchOptions) ([]work.SearchHit, error)) Source {
	return func(q Query) ([]Candidate, error) {
		if search == nil || !q.Wants("work") || len(q.Words) == 0 {
			return nil, nil
		}
		hits, err := search(work.SearchOptions{Query: q.Text, Project: q.Project, After: q.After, Before: q.Before, Limit: min(q.Want*4+20, 100)})
		if err != nil {
			return nil, ErrQuery
		}
		out := make([]Candidate, 0, len(hits))
		for i, h := range hits {
			c := Candidate{Hit: Hit{Kind: "work", WorkKind: h.Kind, Title: strings.Join(strings.Fields(h.Title), " "), Excerpt: h.Body,
				URL: "strand/focus?" + url.Values{"run": {h.Run}, "key": {h.Key}}.Encode(), Slug: h.Key, ID: h.Key, Run: h.Run, Key: h.Key, Project: h.Project, Card: h.Card, Date: h.Created},
				IDs: []string{h.Key}, Content: true, Order: i}
			if h.Kind == "artifact" || strings.ContainsAny(h.Title, "/.") && !strings.ContainsAny(h.Title, " \n") {
				c.Filename = path.Base(h.Title)
				c.Path = h.Title
				c.IDs = append(c.IDs, h.Title)
			}
			if c.Title == "" {
				c.Title = strings.Join(strings.Fields(h.Body), " ")
			}
			out = append(out, c)
		}
		return out, nil
	}
}
