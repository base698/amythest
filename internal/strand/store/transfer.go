package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
)

// SelectTask pins the local snapshot until the destination acknowledges
// the selected ID. No local path or shell command crosses the network.
// Import keeps the original for history, with a guarded forwarding marker.
func (s *Store) SelectTask(ctx context.Context, revision string, ref strand.BeadRef, importing bool, publish func(strand.Node, []strand.AreaComment) (string, error)) error {
	if err := s.validate(ref); err != nil {
		return err
	}
	return s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		v, err := t.read(ref.Bead)
		if err != nil {
			return err
		}
		if v.Revision != revision {
			return ErrStale
		}
		src := v.rows[ref.Bead]
		if !importing {
			_, err := publish(src.Node, nil)
			return err
		}
		if src.Type != "task" || src.Assignee != "" || len(src.Dependencies) > 0 || src.ExternalRef != "" || len(src.Labels) > 0 || len(v.gates) > 0 || src.Workgraph != nil || len(src.Metadata) > 0 && string(src.Metadata) != "{}" {
			return errors.New("import requires an independent, unassigned task with no gates, labels or custom metadata. Use reference for linked work")
		}
		for _, r := range v.rows {
			for _, dep := range r.Dependencies {
				if dep.Target == src.ID {
					return errors.New("reference this task while other work depends on it")
				}
			}
		}
		switch src.Status {
		case "backlog", "triage", "open", "blocked":
		default:
			return ErrNotReady
		}
		if src.Status == "open" && !strand.Evaluate(v.Graph, nil)[src.ID].Claimable {
			return ErrNotReady
		}
		var comments []struct {
			Author, Text string
			Created      time.Time `json:"created_at"`
		}
		if err = t.query(&comments, "comments", src.ID); err != nil {
			return err
		}
		history := []strand.AreaComment{}
		for _, c := range comments {
			history = append(history, strand.AreaComment{Author: c.Author, Text: c.Text, At: c.Created.UTC().Format(time.RFC3339Nano)})
		}
		dest, err := publish(src.Node, history)
		if err != nil {
			return err
		}
		if !token.MatchString(dest) || strings.EqualFold(dest, src.ID) {
			return ErrConflict
		}
		status := "deferred"
		if err = t.apply(v, src, Edit{Status: &status, forwarded: dest}, false); err != nil {
			return fmt.Errorf("destination %s created, local forwarding failed. Compare both before retrying: %w", dest, err)
		}
		return nil
	})
}
