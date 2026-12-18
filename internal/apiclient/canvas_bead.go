package apiclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/base698/amythest/internal/canvas"
)

// LinkCanvasToBead attaches a live drawing. This never publishes evidence or
// advances the independent counter used by canvas wait.
func LinkCanvasToBead(ctx context.Context, cfg Config, key, project, bead, id string, rev int64) error {
	changed := errors.New("drawing, project or sign-in changed; refresh before attaching")
	if cfg.Strand.Viewer != "amythest" || key == "" || project == "" || bead == "" || !canvas.ValidID(id) || rev < 0 {
		return changed
	}
	c, err := strandClient(cfg)
	if err != nil {
		return err
	}
	meta, err := c.CanvasMeta(ctx, id)
	if err != nil || meta.ID != id || meta.Rev != rev || strandKeys(ctx, c, project)[project] != key {
		return changed
	}
	session := c.session
	view, err := c.strandProject(ctx, StrandView{Viewer: "amythest", Base: cfg.KanbanBase()}, project, bead)
	if err != nil || c.session != session || view.Bead == nil || view.Bead.ID != bead || view.Bead.Column == "done" {
		return changed
	}
	if card := view.Bead.Card; card != nil {
		if card.Board == "" || card.ID == "" || meta.Board != "" && meta.Board != card.Board {
			return changed
		}
		if meta.Card == card.ID && meta.Board == card.Board {
			return nil
		}
		if meta.Card != "" {
			return errors.New("this drawing is already on another card")
		}
		at := canvas.Placement{Workspace: meta.Workspace, Board: card.Board, Card: card.ID}
		body := struct {
			canvas.Placement
			Expected canvas.Placement `json:"expected"`
		}{at, canvas.Placement{Workspace: meta.Workspace, Board: meta.Board, Card: meta.Card}}
		var saved CanvasMeta
		if err = c.doWithSession(ctx, http.MethodPost, canvasPath(id, "/link"), body, &saved, session); err != nil {
			return err
		}
		if saved.ID != id || saved.Board != card.Board || saved.Card != card.ID {
			return changed
		}
		return nil
	}
	const path = "/kanban/api/strand"
	q := url.Values{"project": {project}}
	projectID, version := view.canvasProject, view.canvasRevision
	if projectID == "" {
		var enrollment struct {
			Project   string       `json:"project"`
			ProjectID string       `json:"project_id"`
			Revision  string       `json:"revision"`
			Nodes     []StrandNode `json:"nodes"`
		}
		if c.do(ctx, http.MethodGet, path+"/edits?"+q.Encode(), nil, &enrollment) != nil || enrollment.Project != project {
			return errors.New("this project has no live Canvas connection")
		}
		matches := 0
		for _, n := range enrollment.Nodes {
			if n.ID == bead {
				matches++
			}
		}
		if matches != 1 {
			return changed
		}
		projectID, version = enrollment.ProjectID, enrollment.Revision
	}
	if projectID == "" || version == "" {
		return changed
	}
	q.Set("project_id", projectID)
	q.Set("bead", bead)
	endpoint := path + "/canvas?" + q.Encode()
	var current struct {
		Project   string `json:"project"`
		ProjectID string `json:"project_id"`
		Bead      string `json:"bead"`
		Revision  string `json:"revision"`
		CanEdit   bool   `json:"canEdit"`
		Items     []struct {
			ID       string
			Attached bool
		} `json:"items"`
	}
	if err = c.do(ctx, http.MethodGet, endpoint, nil, &current); err != nil {
		return err
	}
	if current.Project != project || current.ProjectID != projectID || current.Bead != bead || current.Revision != version || c.session != session {
		return changed
	}
	for _, item := range current.Items {
		if item.ID == id && item.Attached {
			return nil
		}
	}
	if !current.CanEdit {
		return errors.New("edit access required for this bead")
	}
	var saved struct {
		ProjectID string `json:"project_id"`
		Bead      string `json:"bead"`
		ID        string `json:"id"`
		Rev       *int64 `json:"rev"`
	}
	if err = c.doWithSession(ctx, http.MethodPost, endpoint, map[string]any{"action": "link", "revision": version, "id": id, "rev": rev}, &saved, session); err != nil {
		return err
	}
	if saved.ProjectID != projectID || saved.Bead != bead || saved.ID != id || saved.Rev == nil || *saved.Rev != rev {
		return errors.New("could not confirm attachment; check the bead before retrying")
	}
	return nil
}
