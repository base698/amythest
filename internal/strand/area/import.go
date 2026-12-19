package area

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
)

type Home struct{ Areas []HomeArea }
type HomeArea struct {
	Name, Board string
	Items       []struct {
		Key, Title, Summary string
		Links               []struct{ Card, Note string }
	}
}

func (c *Catalog) Import(ctx context.Context, source string, home Home, bases []string, report func(string)) error {
	lock, err := c.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err = os.Stat(filepath.Join(c.dir, "CURRENT")); !errors.Is(err, os.ErrNotExist) {
		return store.ErrConflict
	}
	src := migration.Sources{Vault: source, Kanban: source}
	inv, err := migration.Take(src)
	if err != nil {
		return err
	}
	if problems := inv.Blockers(); len(problems) > 0 {
		return fmt.Errorf("inventory failed: %v", problems)
	}
	boards, err := migration.ReadBoardModels(src)
	if err != nil {
		return err
	}
	available := map[string]board.Board{}
	for _, b := range boards {
		available[b.Name] = b
		if !slices.ContainsFunc(home.Areas, func(a HomeArea) bool { return a.Board == b.Name }) {
			home.Areas = append(home.Areas, HomeArea{Name: b.DisplayName, Board: b.Name})
		}
	}
	if len(home.Areas) == 0 {
		return invalid("no source areas or boards")
	}
	// Rehearse Robotics first. No store becomes visible until all verify.
	slices.SortStableFunc(home.Areas, func(a, b HomeArea) int {
		if a.Board == b.Board {
			return 0
		}
		if a.Board == "ratbot" {
			return -1
		}
		if b.Board == "ratbot" {
			return 1
		}
		return 0
	})
	m := new(manifest)
	for _, a := range home.Areas {
		b, found := available[a.Board]
		if !found && a.Board != "" {
			return fmt.Errorf("missing board %s", a.Board)
		}
		delete(available, a.Board)
		if a.Name == "" {
			return invalid("missing area name")
		}
		path := "store-" + randomID()
		p, err := migration.CreateArea(ctx, filepath.Join(c.dir, path), "a"+randomID()[:10])
		if err != nil {
			return err
		}
		rows, err := seed(p.Prefix(), a, b, bases)
		if err != nil {
			return err
		}
		snap, err := p.ImportAreaRows(ctx, rows, "")
		if err != nil {
			return fmt.Errorf("import %s: %w", a.Name, err)
		}
		m.Stores = append(m.Stores, generation{Path: path, Snapshot: snap})
		v, err := project(m, "")
		if err != nil {
			return err
		}
		for _, old := range b.Cards {
			x := v.Find(old.ID)
			if x == nil || x.Card == nil {
				return fmt.Errorf("card alias missing for %s", old.ID)
			}
			orig, _ := json.Marshal(old)
			now, _ := json.Marshal(x.Card)
			if string(orig) != string(now) {
				return fmt.Errorf("card history mismatch for %s", old.ID)
			}
			if x.Claimable && (old.Status != board.Ready || old.Blocked || b.Archived) {
				return fmt.Errorf("unsafe scheduling change on %s", old.ID)
			}
		}
		report(fmt.Sprintf("%s: %d verified cards, %d beads", a.Name, len(b.Cards), len(rows)))
	}
	if len(available) != 0 {
		return store.ErrConflict
	}
	for _, b := range inv.Boards {
		if len(b.Attachments) == 0 {
			continue
		}
		dir := filepath.Join(c.dir, "files", b.ID, "attachments")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		if err = os.CopyFS(dir, os.DirFS(filepath.Join(source, b.ID, "attachments"))); err != nil {
			return err
		}
	}
	data, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(c.dir, "inventory.json"), data, 0600); err != nil {
		return err
	}
	if _, err = c.publish(m, ""); err != nil {
		return err
	}
	report(fmt.Sprintf("Verified %d active, %d done, %d comments, %d attachments and %d audit entries", inv.Totals.ActiveCards, inv.Totals.DoneCards, inv.Totals.Comments, inv.Totals.Attachments, inv.Totals.Audit))
	return nil
}

func seed(prefix string, a HomeArea, b board.Board, bases []string) ([]migration.AreaRow, error) {
	var rows []migration.AreaRow
	add := func(n strand.Node, data metadata) {
		raw, _ := json.Marshal(data)
		rows = append(rows, migration.AreaRow{Node: n, Metadata: raw, Card: data.Legacy})
	}
	root := prefix + "-area"
	parent := func(id, title, description string, notes []string) {
		add(strand.Node{ID: id, Title: title, Description: description, Type: "epic", Status: "open", Priority: 2, Parent: root}, metadata{Fields: strand.AreaFields{Level: "project", Notes: notes}})
	}
	settings := b
	settings.Cards = nil
	meta := metadata{Fields: strand.AreaFields{Level: "area"}}
	if b.Name != "" {
		meta.Settings = &settings
	}
	status := "open"
	if b.Archived {
		status = "deferred"
	}
	add(strand.Node{ID: root, Title: a.Name, Type: "epic", Status: status, Priority: 2, Description: b.Description}, meta)
	owners := map[string]string{}
	fallback := ""
	for i, item := range a.Items {
		id := fmt.Sprintf("%s-project%d", prefix, i+1)
		var notes []string
		for _, link := range item.Links {
			if link.Note != "" {
				notes = append(notes, link.Note)
			}
			if link.Card != "" && owners[link.Card] == "" {
				owners[link.Card] = id
			}
		}
		parent(id, item.Title, item.Summary, notes)
		if item.Key == "trace" || item.Key == "bank" || item.Key == "forge" || item.Key == "ops" {
			fallback = id
		}
	}
	members := map[string]bool{}
	for _, card := range b.Cards {
		members["am-"+card.ID] = true
	}
	for _, card := range b.Cards {
		id := owners[card.ID]
		if id == "" {
			if fallback == "" {
				fallback = prefix + "-general"
				parent(fallback, a.Name+" · General", "", nil)
			}
			id = fallback
		}
		n := strand.Node{ID: prefix + "-" + card.ID, Title: card.Title, Type: "task", Description: card.Description, Status: nativeCardStatus(card, b.Archived), Assignee: card.Assignee, Labels: card.Labels, Parent: id, ExternalRef: migration.Ref("card", card.ID)}
		if _, err := fmt.Sscanf(string(card.Priority), "p%d", &n.Priority); err != nil {
			return nil, err
		}
		for _, d := range strand.BoardRequirements(a.Name, "am-"+card.ID, card.Description, members, bases...) {
			d.Target = prefix + "-" + strings.TrimPrefix(d.Target, "am-")
			n.Dependencies = append(n.Dependencies, d)
		}
		add(n, metadata{Fields: strand.AreaFields{Level: "task"}, Legacy: &card, Board: b.Name})
	}
	return rows, nil
}
func nativeCardStatus(c board.Card, archived bool) string {
	switch {
	case c.Status == board.Done:
		return "closed"
	case c.Blocked:
		return "blocked"
	case archived && c.Status == board.Ready:
		return "deferred"
	case c.Status == board.Ready:
		return "open"
	case c.Status == board.Verify:
		return "review"
	}
	return string(c.Status)
}
