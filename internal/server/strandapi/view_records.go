package strandapi

import (
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/notelinks"
)

// ViewRecords returns the beads of the snapshot views
// (AMYTHEST_STRAND_VIEWS) for the global search. Those views are readable by
// the private-mode login user, the same rule as /kanban/api/strand, so the
// caller must only pass them to that user (a session, or a reader token
// acting as the owner).
//
// Every caller reads the same snapshot, so Command-K, amy and the Strand
// endpoint return the same beads. For an alias the live library serves, only
// the ID and title are searchable: the library withholds descriptions,
// acceptance and labels after cutover, and search must not reveal them.
// Board views are left out: their cards are already in the vault index.
func (s *Handler) ViewRecords() []notelinks.Record {
	var out []notelinks.Record
	for _, alias := range slices.Sorted(maps.Keys(s.viewSources)) {
		g, err := strand.ReadSnapshot(s.viewSources[alias])
		if err != nil {
			// A parser error can include issue text; never log it.
			slog.Warn("search: Strand snapshot unavailable", "project", alias)
			continue
		}
		live := s.viewLive[alias]
		for _, n := range projectView(alias, g).Nodes {
			q := url.Values{"project": {alias}, "view": {"board"}, "bead": {n.ID}}
			r := notelinks.Record{
				Item: notelinks.Item{Ref: notelinks.Bead(strand.BeadRef{Project: alias, Bead: n.ID}),
					Title: n.Title, URL: "kanban/_strand?" + q.Encode(), Archived: n.Archived},
				ID: n.ID,
			}
			if r.Title == "" {
				r.Title = n.ID
			}
			if !live {
				r.Text = strings.Join([]string{n.Description, n.Acceptance, strings.Join(n.Labels, " ")}, "\n")
			}
			out = append(out, r)
		}
	}
	return out
}
