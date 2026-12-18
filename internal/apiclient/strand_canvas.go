package apiclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/base698/amythest/internal/canvas"
)

// A pane opens the live drawing. A selected scene is separate, immutable
// evidence, and must never be passed to the editor as the current revision.
type StrandDrawing struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Rev   int64  `json:"rev"`
}

type StrandCanvases struct {
	Base     string          `json:"base"`
	Project  string          `json:"project"`
	Bead     string          `json:"bead"`
	Items    []StrandDrawing `json:"items"`
	Snapshot bool            `json:"snapshot,omitempty"`
}

func ReadStrandCanvases(ctx context.Context, cfg Config, project, bead string) (StrandCanvases, error) {
	var result StrandCanvases
	invalid := errors.New("cannot verify drawings for this bead")
	if project == "" || bead == "" {
		return result, errors.New("specify both -project and -bead for -canvases")
	}
	view, err := ReadStrand(ctx, cfg, project, bead)
	if err != nil {
		return result, err
	}
	if view.Bead == nil || view.Bead.ID != bead {
		return result, invalid
	}
	c := New(cfg)
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	const path = "/kanban/api/strand"
	q := url.Values{"project": {project}}
	var reply struct {
		Project   string          `json:"project"`
		Bead      string          `json:"bead"`
		ProjectID string          `json:"project_id"`
		Revision  string          `json:"revision"`
		Board     string          `json:"board"`
		Card      string          `json:"card"`
		Items     []StrandDrawing `json:"items"`
	}
	if card := view.Bead.Card; card != nil {
		q.Set("canvases", bead)
		if card.Board == "" || card.ID == "" || c.do(ctx, http.MethodGet, path+"?"+q.Encode(), nil, &reply) != nil ||
			reply.Board != card.Board || reply.Card != card.ID || reply.ProjectID != "" {
			return result, invalid
		}
	} else if view.canvasProject != "" {
		q.Set("project_id", view.canvasProject)
		q.Set("bead", bead)
		if view.canvasRevision == "" || c.do(ctx, http.MethodGet, path+"/canvas?"+q.Encode(), nil, &reply) != nil ||
			reply.ProjectID != view.canvasProject || reply.Revision != view.canvasRevision {
			return result, invalid
		}
	} else {
		// The published snapshot cannot supply an enrollment identity.
		var enrollment struct {
			Project   string `json:"project"`
			ProjectID string `json:"project_id"`
			Revision  string `json:"revision"`
			Nodes     []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		}
		err := c.do(ctx, http.MethodGet, path+"/edits?"+q.Encode(), nil, &enrollment)
		var api *APIError
		if errors.As(err, &api) && api.Status == http.StatusNotFound {
			// The bead exists, but this alias has no live edit binding.
			// Never substitute a drawing from a similarly named project.
			return StrandCanvases{Base: view.Base, Project: project, Bead: bead, Items: []StrandDrawing{}, Snapshot: true}, nil
		}
		if err != nil || enrollment.Project != project || enrollment.ProjectID == "" || enrollment.Revision == "" {
			return result, errors.New("this view needs a verified project for Canvas")
		}
		matches := 0
		for _, n := range enrollment.Nodes {
			if n.ID == bead {
				matches++
			}
		}
		q.Set("project_id", enrollment.ProjectID)
		q.Set("bead", bead)
		if matches != 1 || c.do(ctx, http.MethodGet, path+"/canvas?"+q.Encode(), nil, &reply) != nil ||
			reply.ProjectID != enrollment.ProjectID || reply.Revision != enrollment.Revision {
			return result, invalid
		}
	}
	if reply.Project != project || reply.Bead != bead || reply.Items == nil {
		return result, invalid
	}
	seen := map[string]bool{}
	for _, item := range reply.Items {
		if !canvas.ValidID(item.ID) || item.Rev < 0 || seen[item.ID] {
			return result, invalid
		}
		seen[item.ID] = true
	}
	return StrandCanvases{Base: view.Base, Project: project, Bead: bead, Items: reply.Items}, nil
}
