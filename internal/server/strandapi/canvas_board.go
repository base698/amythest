package strandapi

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/store"
)

var canvasBoardName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var canvasCardID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

type CanvasCard struct {
	Current string
	Card    string
	Boards  map[string]bool
}

func (c CanvasCard) Contains(m canvas.Meta) bool {
	return c.Card != "" && m.Card == c.Card && c.Boards[strings.ToLower(strings.TrimSpace(m.Board))]
}

// Resolve migration and old Herdr references only from the enrolled store.
// An inaccessible second project cannot rule out an ambiguous reference.
// Suppress this convenience in that case, leaving explicit pins alone.
func (s *Handler) ResolveCanvasCard(ctx context.Context, projects map[string]EditProject, who access.Identity, proof access.Proof, g strand.Graph, n *strand.Node) CanvasCard {
	var none CanvasCard
	id := linkedCardID(n.ExternalRef, s.cfg().AuthPublicURL, s.cfg().PreviousPublicURL())
	if g.ProjectID == "" || !canvasCardID.MatchString(id) {
		return none
	}
	conflict := func(graph strand.Graph) bool {
		for _, other := range graph.Nodes {
			if other != n && linkedCardID(other.ExternalRef, s.cfg().AuthPublicURL, s.cfg().PreviousPublicURL()) == id {
				return true
			}
		}
		return false
	}
	if conflict(g) {
		return none
	}
	for _, project := range projects {
		if project.ID == g.ProjectID {
			continue
		}
		if !slices.Contains(project.Authority.Grants(project.ID)[who], access.Read) {
			return none
		}
		base, err := store.Open(ctx, project.Repo)
		if err != nil {
			return none
		}
		view, err := ReadEdit(ctx, base.ForRequest(project.Authority, proof), project.ID)
		if err != nil || conflict(view.graph) {
			return none
		}
	}
	card, err := s.lookupStrandCanvasCard(id)
	if err != nil {
		return none
	}
	if !strings.HasPrefix(n.ExternalRef, "amythest:card:") {
		slug, _ := cardLink(n.ExternalRef, s.cfg().AuthPublicURL, s.cfg().PreviousPublicURL())
		if !card.Boards[slug] {
			return none
		}
	}
	return card
}

// Never consult a retired Markdown tree for a migrated board, even if
// the new backend has no record of the card or cannot verify its data.
func (s *Handler) lookupStrandCanvasCard(id string) (CanvasCard, error) {
	if !canvasCardID.MatchString(id) {
		return CanvasCard{}, nil
	}
	switch b := s.kanban().(type) {
	case interface {
		LookupCard(string) (string, board.Card, error)
	}:
		name, card, err := b.LookupCard(id)
		if err != nil || card.ID != id {
			return CanvasCard{}, err
		}
		return CanvasCardHistory(name, card), nil
	case *board.Store, nil:
		root := os.Getenv("KANBAN_ROOT")
		if root == "" {
			root = filepath.Join(s.cfg().Vault, "kanban")
		}
		return findStrandCanvasCard(root, id), nil
	default:
		return CanvasCard{}, errors.New("board backend cannot verify card placement")
	}
}

func CanvasCardHistory(name string, card board.Card) CanvasCard {
	if !canvasBoardName.MatchString(name) {
		return CanvasCard{}
	}
	found := CanvasCard{Current: name, Card: card.ID, Boards: map[string]bool{name: true}}
	current := name
	for _, a := range slices.Backward(card.Audit) {
		if a.Action != "moved_board" && a.Action != "moved_archived_board" {
			continue
		}
		if a.ToBoard != current || !canvasBoardName.MatchString(a.FromBoard) {
			return CanvasCard{}
		}
		found.Boards[a.FromBoard] = true
		current = a.FromBoard
	}
	return found
}

// Read both active and archived documents without Store.Load (which can
// migrate files and replay journals). No inferred, duplicate or partial
// placement is eligible. A board rename or workspace change isn't a move.
func findStrandCanvasCard(root, id string) CanvasCard {
	var none, found CanvasCard
	dirs, err := os.ReadDir(root)
	if err != nil {
		return none
	}
	for _, dir := range dirs {
		name := dir.Name()
		if !canvasBoardName.MatchString(name) {
			continue
		}
		if dir.Type()&os.ModeSymlink != 0 {
			return none
		}
		if !dir.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(root, name))
		if err != nil {
			return none
		}
		for _, file := range files {
			if strings.HasSuffix(file.Name(), ".wal") {
				return none
			}
		}
		active := false
		for _, stem := range []string{"board", "done"} {
			path := filepath.Join(root, name, stem+".md")
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				path = filepath.Join(root, name, stem+".yaml")
				info, err = os.Lstat(path)
			}
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() {
				return none
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return none
			}
			b, err := board.ParseSnapshot(raw, path)
			if err != nil || b.Name != name || b.Version < 1 || b.Version > 4 {
				return none
			}
			if stem == "board" {
				active = true
			}
			if !active {
				return none
			}
			for _, card := range b.Cards {
				if card.ID != id {
					continue
				}
				if found.Card != "" || !bytes.Contains(raw, []byte(id)) {
					return none
				}
				found = CanvasCardHistory(name, card)
				if found.Card == "" {
					return none
				}
			}
		}
	}
	return found
}

// Resolve the exact card in the configured board first. The placement
// lookup then rejects duplicate card IDs and discontinuous move histories.
// A bare snapshot, matching title or comment URL cannot claim a drawing.
func (s *Handler) serveBoardCanvases(w http.ResponseWriter, r *http.Request, project, boardID, bead string) {
	view, err := s.BoardView(project, boardID)
	if err != nil {
		http.Error(w, "Board unavailable", http.StatusServiceUnavailable)
		return
	}
	for _, n := range view.Nodes {
		if n.ID != bead || n.Card == nil || n.Card.Board != boardID {
			continue
		}
		card, err := s.lookupStrandCanvasCard(n.Card.ID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			http.Error(w, "Board unavailable", http.StatusServiceUnavailable)
			return
		}
		if card.Current != boardID {
			break
		}
		items, err := (strandCanvasBinding{card: card}).items(s.canvases())
		if err != nil {
			canvasError(w, err)
			return
		}
		s.writeJSON(w, struct {
			Project string       `json:"project"`
			Board   string       `json:"board"`
			Bead    string       `json:"bead"`
			Card    string       `json:"card"`
			Items   []CanvasItem `json:"items"`
		}{project, boardID, bead, card.Card, items})
		return
	}
	http.NotFound(w, r)
}
