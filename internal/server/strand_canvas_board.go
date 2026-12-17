package server

import (
	"bytes"
	"context"
	"errors"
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

type strandCanvasCard struct {
	card   string
	boards map[string]bool
}

func (c strandCanvasCard) contains(m canvas.Meta) bool {
	return c.card != "" && m.Card == c.card && c.boards[strings.ToLower(strings.TrimSpace(m.Board))]
}

// Resolve migration and old Herdr references only from the enrolled store.
// An inaccessible second project cannot rule out an ambiguous reference.
// Suppress this convenience in that case, leaving explicit pins alone.
func (s *Server) strandCanvasCard(ctx context.Context, projects map[string]strandEditProject, who access.Identity, proof access.Proof, g strand.Graph, n *strand.Node) strandCanvasCard {
	var none strandCanvasCard
	id := linkedCardID(n.ExternalRef, s.cfg.AuthPublicURL)
	if g.ProjectID == "" || !canvasCardID.MatchString(id) {
		return none
	}
	conflict := func(graph strand.Graph) bool {
		for _, other := range graph.Nodes {
			if other != n && linkedCardID(other.ExternalRef, s.cfg.AuthPublicURL) == id {
				return true
			}
		}
		return false
	}
	if conflict(g) {
		return none
	}
	for _, project := range projects {
		if project.id == g.ProjectID {
			continue
		}
		if !slices.Contains(project.authority.Grants(project.id)[who], access.Read) {
			return none
		}
		base, err := store.Open(ctx, project.repo)
		if err != nil {
			return none
		}
		view, err := readStrandEdit(ctx, base.ForRequest(project.authority, proof), project.id)
		if err != nil || conflict(view.graph) {
			return none
		}
	}
	root := os.Getenv("KANBAN_ROOT")
	if root == "" {
		root = filepath.Join(s.cfg.Vault, "kanban")
	}
	card := findStrandCanvasCard(root, id)
	if !strings.HasPrefix(n.ExternalRef, "amythest:card:") {
		slug, _, _ := strings.Cut(strings.TrimPrefix(n.ExternalRef, strings.TrimRight(s.cfg.AuthPublicURL, "/")+"/kanban/"), "#card-")
		if !card.boards[slug] {
			return none
		}
	}
	return card
}

// Read both active and archived documents without Store.Load (which can
// migrate files and replay journals). No inferred, duplicate or partial
// placement is eligible. A board rename or workspace change isn't a move.
func findStrandCanvasCard(root, id string) strandCanvasCard {
	var none, found strandCanvasCard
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
				if found.card != "" || !bytes.Contains(raw, []byte(id)) {
					return none
				}
				found = strandCanvasCard{id, map[string]bool{name: true}}
				current := name
				for _, a := range slices.Backward(card.Audit) {
					if a.Action != "moved_board" && a.Action != "moved_archived_board" {
						continue
					}
					if a.ToBoard != current || !canvasBoardName.MatchString(a.FromBoard) {
						return none
					}
					found.boards[a.FromBoard] = true
					current = a.FromBoard
				}
			}
		}
	}
	return found
}
