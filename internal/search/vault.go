package search

import (
	"cmp"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/vault"
)

// Vault searches notes, tasks, legacy board cards, jobs and asset files.
// Names (paths, file names, titles, aliases) are matched in memory so an
// exact name is found even when its words are rare in the full-text index;
// body text comes from the incremental FTS5 index.
type Vault struct {
	Vault *vault.Vault
	DB    interface {
		SearchWithOptions(string, index.SearchOptions) ([]index.SearchResult, error)
		NoteDocs([]string) (map[string]index.SearchResult, error)
	}
	// Slugs restricts notes and their tasks; nil means the whole vault.
	Slugs map[string]bool
}

const maxNameHits = 200

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func board(p string) bool {
	return strings.HasPrefix(p, "kanban/") && (path.Base(p) == "board.md" || path.Base(p) == "done.md")
}

// Source returns the vault as a search source.
func (s Vault) Source() Source {
	return func(q Query) ([]Candidate, error) {
		if s.DB == nil {
			return nil, nil
		}
		var out []Candidate
		query := strings.Join(q.Words, " ")
		allowed := func(slug string) bool { return s.Slugs == nil || s.Slugs[slug] }

		// Names first: notes by path, file name, title and alias.
		if s.Vault != nil && len(q.Words) > 0 && (q.Wants("note") || q.Wants("job")) {
			named := map[string]*vault.Note{}
			type hit struct {
				slug string
				rank int
			}
			var hits []hit
			for _, n := range s.Vault.Notes {
				if board(n.Path) || !allowed(n.Slug) {
					continue
				}
				c := noteCandidate(n)
				t := tier(&c, query, q.Words)
				if t == MatchContent {
					continue
				}
				named[n.Slug] = n
				hits = append(hits, hit{n.Slug, tiers[t]})
			}
			// Keep the best names when a common word matches many titles.
			slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(a.rank, b.rank) })
			var slugs []string
			for _, h := range hits[:min(len(hits), maxNameHits)] {
				slugs = append(slugs, h.slug)
			}
			docs, err := s.DB.NoteDocs(slugs)
			if err != nil {
				return nil, err
			}
			for _, slug := range slugs {
				doc, ok := docs[slug]
				if !ok {
					continue // not indexed yet; the next rescan adds it
				}
				c := noteCandidate(named[slug])
				c.Title, c.Kind, c.Date, c.DateSource, c.URL = doc.Title, doc.Kind, doc.Date, doc.DateSource, doc.URL
				c.Archived, c.ArchivedReason, c.Excerpt = doc.Archived, doc.ArchivedReason, doc.Excerpt
				if q.Project != "" || !q.Wants(c.Kind) {
					continue
				}
				out = append(out, c)
			}
		}

		// Asset files by name. Their contents are not indexed.
		if s.Vault != nil && len(q.Words) > 0 && q.Wants("file") && q.Project == "" && s.Slugs == nil {
			var files []Candidate
			for _, rel := range s.Vault.Assets {
				c := Candidate{Hit: Hit{Kind: "file", Title: path.Base(rel), Path: rel, Slug: rel, URL: "assets/" + escapePath(rel)},
					IDs: []string{rel}, Filename: path.Base(rel)}
				c.Match = tier(&c, query, q.Words)
				if c.Match == MatchContent && !allWords(Normalize(rel), q.Words) {
					continue
				}
				c.Content = c.Match == MatchContent // matched on folder names
				files = append(files, c)
			}
			slices.SortStableFunc(files, func(a, b Candidate) int { return cmp.Compare(tiers[a.Match], tiers[b.Match]) })
			out = append(out, files[:min(len(files), maxNameHits)]...)
		}

		// Body text and everything else the full-text index holds.
		if q.Project != "" || q.Kind == "file" || q.Kind == "bead" || q.Kind == "work" || q.Kind == "message" {
			return out, nil
		}
		o := index.SearchOptions{Limit: min(q.Want*4+20, 500), MaxLimit: 500, IncludeArchived: q.IncludeArchived,
			StartDate: q.After, EndDate: q.Before, Kind: q.Kind}
		if s.Slugs != nil {
			o.Slugs = make([]string, 0, len(s.Slugs))
			for slug := range s.Slugs {
				o.Slugs = append(o.Slugs, slug)
			}
		}
		rows, err := s.DB.SearchWithOptions(q.Text, o)
		if err != nil {
			return nil, ErrQuery
		}
		for i, r := range rows {
			c := Candidate{Hit: Hit{Kind: r.Kind, Title: r.Title, Excerpt: r.Excerpt, URL: r.URL, Slug: r.Slug, Date: r.Date,
				DateSource: r.DateSource, Archived: r.Archived, ArchivedReason: r.ArchivedReason, Score: r.Score}, Content: true, Order: i}
			switch r.Kind {
			case "note", "job":
				if n, ok := s.byslug(r.Slug); ok {
					named := noteCandidate(n)
					c.Path, c.IDs, c.Filename = named.Path, named.IDs, named.Filename
				}
			case "card":
				if _, frag, ok := strings.Cut(r.URL, "#"); ok {
					id, _ := url.PathUnescape(strings.TrimPrefix(frag, "card-"))
					c.ID, c.Card = id, id
					c.IDs = []string{id}
				}
			}
			out = append(out, c)
		}
		return out, nil
	}
}

func noteCandidate(n *vault.Note) Candidate {
	ids := []string{n.Path, strings.TrimSuffix(n.Path, ".md"), n.Slug}
	ids = append(ids, n.FM.MetaStrings("aliases")...)
	return Candidate{Hit: Hit{Kind: "note", Title: n.Title, Slug: n.Slug, Path: n.Path}, IDs: ids, Filename: path.Base(n.Path)}
}

func (s Vault) byslug(slug string) (*vault.Note, bool) {
	if s.Vault == nil {
		return nil, false
	}
	return s.Vault.BySlug(slug)
}
