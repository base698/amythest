package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
)

type SelectedTask struct {
	Destination string
	Node        strand.Node
	Comments    []strand.AreaComment
}

func (s *Store) SelectTask(ctx context.Context, revision string, ref strand.BeadRef, importing bool, publish func(strand.Node, []strand.AreaComment) (string, error)) error {
	return s.SelectTasks(ctx, revision, ref.Project, []string{ref.Bead}, importing, func(tasks []SelectedTask) (map[string]string, error) {
		dest, err := publish(tasks[0].Node, tasks[0].Comments)
		return map[string]string{ref.Bead: dest}, err
	})
}

// SelectTasks never expands a selection. Require both endpoints of every
// supported edge. This leaves unrelated work and all approval policy at home.
func (s *Store) SelectTasks(ctx context.Context, revision, project string, ids []string, importing bool, publish func([]SelectedTask) (map[string]string, error)) error {
	if len(ids) == 0 || !importing && len(ids) != 1 {
		return errors.New("choose one reference or an explicit set of import IDs")
	}
	selected := map[string]bool{}
	for _, id := range ids {
		if err := s.validate(strand.BeadRef{Project: project, Bead: id}); err != nil {
			return err
		}
		if selected[id] {
			return fmt.Errorf("duplicate source %s", id)
		}
		selected[id] = true
	}
	return s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		v, err := t.read("")
		if err != nil {
			return err
		}
		if v.Revision != revision {
			return ErrStale
		}
		for id := range selected {
			if v.rows[id].ID == "" {
				return fmt.Errorf("unknown source %s", id)
			}
		}
		if !importing {
			_, err := publish([]SelectedTask{{Node: v.rows[ids[0]].Node}})
			return err
		}
		if len(v.gates) > 0 {
			return errors.New("repository has approval policy. Use reference mode")
		}
		for _, r := range v.rows {
			for _, dep := range r.Dependencies {
				if !selected[r.ID] && !selected[dep.Target] {
					continue
				}
				if dep.Type != "blocks" && dep.Type != "related" {
					return fmt.Errorf("%s uses %s. Keep this work in reference mode", r.ID, dep.Type)
				}
				if !selected[r.ID] || !selected[dep.Target] {
					return fmt.Errorf("select both %s and %s to preserve their %s link, or use reference mode", r.ID, dep.Target, dep.Type)
				}
			}
		}
		tasks := make([]SelectedTask, 0, len(ids))
		previous := map[string]string{}
		readiness := strand.Evaluate(v.Graph, nil)
		for _, id := range ids {
			src := v.rows[id]
			if src.Type != "task" || src.Assignee != "" || src.ExternalRef != "" || src.Workgraph != nil || src.Parent != "" {
				return fmt.Errorf("%s must be an unassigned task without a parent, external reference or session. Use reference mode", id)
			}
			var meta map[string]json.RawMessage
			if len(src.Metadata) > 0 {
				if err := json.Unmarshal(src.Metadata, &meta); err != nil {
					return err
				}
			}
			if len(meta) > 0 {
				var dest, status string
				if len(meta) != 2 || src.Status != "deferred" || json.Unmarshal(meta["amythest_imported_to"], &dest) != nil || !token.MatchString(dest) || json.Unmarshal(meta["amythest_original_status"], &status) != nil {
					return fmt.Errorf("%s has custom metadata or an earlier transfer. Check its original ID or use reference mode", id)
				}
				previous[id] = dest
				src.Status = status
			}
			switch src.Status {
			case "backlog", "triage", "blocked":
			case "open":
				if previous[id] == "" && !readiness[id].Claimable {
					// A selected unfinished prerequisite explains a native readiness hold.
					blocked := false
					for _, d := range src.Dependencies {
						if d.Type == "blocks" {
							blocked = true
						}
					}
					if !blocked {
						return fmt.Errorf("%w: %s is held in the repository", ErrNotReady, id)
					}
				}
			default:
				return fmt.Errorf("%s is %s. Only unfinished inactive tasks can transfer", id, src.Status)
			}
			var comments []struct {
				Author, Text string
				Created      time.Time `json:"created_at"`
			}
			if err = t.query(&comments, "comments", id); err != nil {
				return err
			}
			task := SelectedTask{Node: src.Node, Destination: previous[id]}
			for _, c := range comments {
				task.Comments = append(task.Comments, strand.AreaComment{Author: c.Author, Text: c.Text, At: c.Created.UTC().Format(time.RFC3339Nano)})
			}
			tasks = append(tasks, task)
		}
		destinations, err := publish(tasks)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, id := range ids {
			dest := destinations[id]
			if !token.MatchString(dest) || strings.EqualFold(dest, id) || seen[dest] || previous[id] != "" && previous[id] != dest {
				return ErrConflict
			}
			seen[dest] = true
		}
		// The server has published the entire set. A retry checks the original
		// payload there, then finishes only the missing forwarding markers.
		for _, id := range ids {
			if previous[id] != "" {
				continue
			}
			current, err := t.read(id)
			if err != nil {
				return err
			}
			if current.Revision != v.Revision {
				return fmt.Errorf("%w: destination saved. Recheck the repository before retrying", ErrStale)
			}
			status := "deferred"
			if err = t.apply(current, current.rows[id], Edit{Status: &status, forwarded: destinations[id]}, false); err != nil {
				return fmt.Errorf("destination %s saved, forwarding %s failed. Compare both before retrying: %w", destinations[id], id, err)
			}
			v, err = t.read("")
			if err != nil {
				return err
			}
		}
		return nil
	})
}
