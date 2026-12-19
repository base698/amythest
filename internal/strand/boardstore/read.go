// Package boardstore presents a migrated embedded Beads project as Kanban
// boards. Each View is a point-in-time read, suitable for one request.
package boardstore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
)

type Store struct {
	project *migration.Project
	files   *Attachments
}

// Open pins an existing local bd project. Files may be nil for metadata-only
// readers. No board directory or Markdown export is required.
func Open(ctx context.Context, repo string, files *Attachments) (*Store, error) {
	p, err := migration.OpenProject(ctx, repo)
	if err != nil {
		return nil, err
	}
	return &Store{project: p, files: files}, nil
}

type View struct {
	includeDoneFiles bool
	source           *Store
	revision         string
	boards           map[string]board.Board
	cards            map[string]location
}

type location struct {
	board       string
	index       int
	ref         strand.BeadRef
	node        *strand.Node
	editable    bool
	independent bool
	placement   placement
}

// Revision is the Strand project revision, not a timestamp or bd show token.
func (v *View) Revision() string { return v.revision }

// Read brackets the native export (including comments) with Strand revisions.
// Neither a pending transaction nor a racing edit may yield a writable view
// with a guard from a different state.
func (s *Store) Read(ctx context.Context) (*View, error) {
	before, err := s.project.Read(ctx)
	if err != nil {
		return nil, err
	}
	boards, err := s.project.BoardModel(ctx)
	if err != nil {
		return nil, err
	}
	after, err := s.project.Read(ctx)
	if err != nil {
		return nil, err
	}
	if before.Revision != after.Revision {
		return nil, store.ErrStale
	}
	return s.index(boards, after)
}

func (s *Store) index(boards []board.Board, native store.Snapshot) (*View, error) {
	v := &View{source: s, revision: native.Revision, boards: map[string]board.Board{}, cards: map[string]location{}}
	refs := map[string]*strand.Node{}
	ready := strand.Evaluate(native.Graph, nil)
	// Closing a prerequisite can release work. Reopening can invalidate it.
	// Leave linked beads and parents to the workflow-aware client.
	referenced := map[string]bool{}
	for _, n := range native.Nodes {
		for _, edge := range n.Dependencies {
			referenced[edge.Target] = true
		}
		if !strings.HasPrefix(n.ExternalRef, migration.Ref("board", "")) && !strings.HasPrefix(n.ExternalRef, migration.Ref("card", "")) {
			continue
		}
		if refs[n.ExternalRef] != nil {
			return nil, fmt.Errorf("ambiguous board or card reference %q", n.ExternalRef)
		}
		refs[n.ExternalRef] = n
	}
	for _, b := range boards {
		key := migration.Ref("board", b.Name)
		root := refs[key]
		if root == nil || root.Type != "epic" {
			return nil, fmt.Errorf("%w: missing board %s", store.ErrStale, b.Name)
		}
		delete(refs, key)
		canEdit := !b.Archived && root.Parent == "" && root.Status == "open" && plain(root, native.Metadata[root.ID])
		activeFocus := false
		for i, c := range b.Cards {
			key := migration.Ref("card", c.ID)
			n := refs[key]
			if n == nil || n.LegacyParent || n.Parent != root.ID {
				return nil, fmt.Errorf("%w: inconsistent parent for card %s", store.ErrStale, c.ID)
			}
			delete(refs, key)
			if c.ID == b.FocusCardID && c.Status != board.Done {
				activeFocus = true
			}
			plainTask := canEdit && n.Type == "task" && plain(n, native.Metadata[n.ID])
			v.cards[c.ID] = location{
				board: b.Name, index: i, ref: strand.BeadRef{Project: native.ProjectID, Bead: n.ID}, node: n,
				editable: plainTask && c.Status == board.Ready && !c.Blocked && ready[n.ID].Claimable,
				// Use the original focus before suppressing stale pointers below.
				independent: plainTask && b.FocusCardID != c.ID && !b.DispatchEnabled && !c.Blocked &&
					!referenced[n.ID] && len(n.Dependencies) == 1 && n.Dependencies[0].Type == "parent-child" &&
					len(root.Dependencies) == 0 && !ready[root.ID].Blocked,
				placement: originalPlacement(native.Metadata[n.ID]),
			}
		}
		// A native close or transfer does not rewrite the old epic.
		if !activeFocus {
			b.FocusCardID = ""
		}
		v.boards[b.Name] = b
	}
	if len(refs) != 0 {
		return nil, fmt.Errorf("%w: native board or card absent from export", store.ErrStale)
	}
	return v, nil
}

// Link resolves a card by stable ID even if its old URL names another board.
// Dependencies retain their native types. Only parent-child sets Board.
type Link struct {
	Board        string
	Card         board.Card
	Ref          strand.BeadRef
	Dependencies []strand.Dependency
}

func (v *View) ResolveCard(id string) (Link, error) {
	loc, ok := v.cards[id]
	if !ok {
		return Link{}, os.ErrNotExist
	}
	c := v.boards[loc.board].Cards[loc.index]
	return Link{loc.board, cloneCard(c), loc.ref, slices.Clone(loc.node.Dependencies)}, nil
}

func cloneCard(c board.Card) board.Card {
	c.Labels = slices.Clone(c.Labels)
	c.Comments = slices.Clone(c.Comments)
	c.Attachments = slices.Clone(c.Attachments)
	c.Audit = slices.Clone(c.Audit)
	if c.DoneAt != nil {
		at := *c.DoneAt
		c.DoneAt = &at
	}
	return c
}

func (v *View) BoardNames() []string { return slices.Sorted(maps.Keys(v.boards)) }

func (v *View) ListBoards() ([]board.BoardSummary, error) {
	out := make([]board.BoardSummary, 0, len(v.boards))
	for _, b := range v.boards {
		counts := map[board.Status]int{}
		for _, c := range b.Cards {
			if c.Status != board.Done {
				counts[c.Status]++
			}
		}
		out = append(out, board.BoardSummary{
			Name: b.Name, DisplayName: b.DisplayName, Description: b.Description, Workspace: b.Workspace,
			Icon: b.Icon, Color: b.Color, SortOrder: b.SortOrder, Pinned: b.Pinned, Archived: b.Archived,
			FocusCardID: b.FocusCardID, DispatchEnabled: b.DispatchEnabled, Counts: counts,
		})
	}
	slices.SortFunc(out, func(a, b board.BoardSummary) int {
		return cmp.Or(cmp.Compare(a.SortOrder, b.SortOrder),
			cmp.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

func (v *View) Load(name string) (board.Board, error)            { return v.load(name, false) }
func (v *View) ReadWithArchive(name string) (board.Board, error) { return v.load(name, true) }

func (v *View) load(name string, archive bool) (board.Board, error) {
	b, ok := v.boards[name]
	if !ok {
		return board.Board{}, os.ErrNotExist
	}
	cards := make([]board.Card, 0, len(b.Cards))
	for _, c := range b.Cards {
		if archive || c.Status != board.Done {
			cards = append(cards, cloneCard(c))
		}
	}
	b.Cards = cards
	return b, nil
}

func (v *View) ListArchived(name, query string, limit int) ([]board.Card, error) {
	if limit < 1 || limit > 100 {
		return nil, errors.New("archive limit must be 1-100")
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if len(query) > 200 {
		return nil, errors.New("archive query must be at most 200 characters")
	}
	b, ok := v.boards[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	out := []board.Card{}
	for _, c := range b.Cards {
		if c.Status == board.Done && (query == "" || archiveMatch(c, query)) {
			out = append(out, cloneCard(c))
		}
	}
	when := func(c board.Card) time.Time {
		if c.DoneAt != nil {
			return *c.DoneAt
		}
		return c.UpdatedAt
	}
	slices.SortStableFunc(out, func(a, b board.Card) int { return when(b).Compare(when(a)) })
	return out[:min(limit, len(out))], nil
}

// Match board.Store's archive search, including its ASCII word boundaries.
func archiveMatch(c board.Card, query string) bool {
	text := strings.ToLower(strings.Join(append([]string{c.Title, c.Description, c.Assignee}, c.Labels...), " "))
	words := strings.FieldsFunc(text, func(r rune) bool { return r < '0' || r > '9' && r < 'a' || r > 'z' })
	for _, token := range strings.Fields(query) {
		if strings.Contains(text, token) {
			continue
		}
		if !slices.ContainsFunc(words, func(word string) bool {
			i := 0
			for j := 0; j < len(word) && i < len(token); j++ {
				if word[j] == token[i] {
					i++
				}
			}
			return i == len(token)
		}) {
			return false
		}
	}
	return true
}

// ProjectBoards adapts area beads to the read-only legacy board API. All
// mutations on View return ErrUnsupported. Attachments still require a
// verified inventory entry and a matching digest.
func ProjectBoards(boards map[string]board.Board, files *Attachments) *View {
	v := &View{includeDoneFiles: true, source: &Store{files: files}, boards: boards, cards: map[string]location{}}
	for name, b := range boards {
		for i, c := range b.Cards {
			v.cards[c.ID] = location{board: name, index: i, node: &strand.Node{ID: c.ID}}
		}
	}
	return v
}
