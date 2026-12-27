package area

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/boardstore"
	"github.com/base698/amythest/internal/strand/migration"
)

// Legacy supplies old URL, search and attachment reads. View rejects writes.
type Legacy struct {
	boardstore.View
	c       *Catalog
	files   *boardstore.Attachments
	mu      sync.Mutex
	stat    os.FileInfo
	current *boardstore.View
}

func (c *Catalog) Legacy() (*Legacy, error) {
	data, err := os.ReadFile(filepath.Join(c.dir, "inventory.json"))
	if err != nil {
		return nil, err
	}
	var inv migration.Inventory
	if err = json.Unmarshal(data, &inv); err != nil {
		return nil, err
	}
	files, err := boardstore.NewAttachments(filepath.Join(c.dir, "files"), inv)
	if err != nil {
		return nil, err
	}
	m, v, err := c.read()
	if err != nil {
		return nil, err
	}
	if len(m.Stores) == 0 {
		return nil, fmt.Errorf("missing area stores")
	}
	for _, g := range m.Stores {
		if !storeDir.MatchString(g.Path) {
			return nil, fmt.Errorf("invalid store directory")
		}
		if st, err := os.Lstat(filepath.Join(c.dir, g.Path, ".beads")); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("missing area database")
		}
	}
	l := &Legacy{c: c, files: files}
	projected := boardstore.ProjectBoards(v.legacyBoards(), files)
	for _, b := range inv.Boards {
		for _, a := range b.Attachments {
			if m.DeletedCards[a.Card] && v.Find(a.Card) == nil {
				continue
			}
			f, _, err := projected.OpenAttachment(b.ID, a.Card, a.ID)
			if err != nil {
				return nil, err
			}
			if err = f.Close(); err != nil {
				return nil, err
			}
		}
	}
	_, err = l.read()
	return l, err
}

func (l *Legacy) read() (*boardstore.View, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	stat, err := os.Stat(filepath.Join(l.c.dir, "CURRENT"))
	if err != nil {
		return nil, err
	}
	if l.stat != nil && os.SameFile(stat, l.stat) && stat.ModTime() == l.stat.ModTime() {
		return l.current, nil
	}
	v, err := l.c.Read()
	if err != nil {
		return nil, err
	}
	l.current = boardstore.ProjectBoards(v.legacyBoards(), l.files)
	l.stat = stat
	return l.current, nil
}
func (v View) legacyBoards() map[string]board.Board {
	all := map[string]board.Board{}
	for name, b := range v.boards {
		b.Cards = nil
		all[name] = b
	}
	names := map[string]string{}
	for _, n := range v.Nodes {
		if n.Level == "area" && n.Board != "" {
			names[n.Area] = n.Board
		}
	}
	for _, n := range v.Nodes {
		name := n.Board
		if n.Card == nil {
			name = names[n.Area]
			if name == "" || n.Level != "task" || n.Status == "discarded" {
				continue
			}
		}
		b := all[name]
		c := v.ProjectedCard(n)
		b.Cards = append(b.Cards, c)
		all[name] = b
	}
	return all
}

// ProjectedCard uses the current bead fields even when the original imported
// card still has its old values. Return the exact same shape after an edit.
func (v View) ProjectedCard(n *Bead) board.Card {
	c := board.Card{ID: n.ID, Status: board.Ready}
	if n.Card != nil {
		c = *n.Card
		c.Comments = append([]board.Comment(nil), c.Comments...)
	}
	c.Bead = board.BeadSource{ID: n.ID, Revision: v.Revision, Content: n.Versions.Content, Discussion: n.Versions.Discussion}
	c.Title, c.Description, c.Assignee = n.Title, n.Description, n.Assignee
	c.DueDate = n.date()
	c.Labels = n.Labels
	c.Priority = board.Priority(fmt.Sprintf("p%d", n.Priority))
	switch n.Status {
	case "open":
		c.Status = board.Ready
	case "review":
		c.Status = board.Verify
	case "closed", "discarded":
		c.Status = board.Done
	case "in_progress", "triage", "backlog":
		c.Status = board.Status(n.Status)
	}
	c.Blocked = n.hasBlockers()
	for i, m := range n.Comments {
		at, _ := time.Parse(time.RFC3339Nano, m.At)
		c.Comments = append(c.Comments, board.Comment{ID: fmt.Sprintf("%s-%d", n.ID, i), Author: m.Author, Body: m.Text, CreatedAt: at})
	}
	return c
}

func (l *Legacy) BoardNames() []string {
	v, e := l.read()
	if e != nil {
		return nil
	}
	return v.BoardNames()
}
func (l *Legacy) ListBoards() ([]board.BoardSummary, error) {
	v, e := l.read()
	if e != nil {
		return nil, e
	}
	return v.ListBoards()
}
func (l *Legacy) Load(name string) (board.Board, error) {
	v, e := l.read()
	if e != nil {
		return board.Board{}, e
	}
	return v.Load(name)
}
func (l *Legacy) ReadWithArchive(name string) (board.Board, error) {
	v, e := l.read()
	if e != nil {
		return board.Board{}, e
	}
	return v.ReadWithArchive(name)
}
func (l *Legacy) ListArchived(name, q string, limit int) ([]board.Card, error) {
	v, e := l.read()
	if e != nil {
		return nil, e
	}
	return v.ListArchived(name, q, limit)
}
func (l *Legacy) ListAttachments(name, id string) ([]board.Attachment, error) {
	v, e := l.read()
	if e != nil {
		return nil, e
	}
	return v.ListAttachments(name, id)
}
func (l *Legacy) OpenAttachment(name, id, file string) (*os.File, board.Attachment, error) {
	v, e := l.read()
	if e != nil {
		return nil, board.Attachment{}, e
	}
	return v.OpenAttachment(name, id, file)
}
