package strand

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// BeadRef identifies a bead across checkouts. A workspace name, URL or session
// can change; only a verified Beads project ID and the full issue ID travel.
type BeadRef struct {
	Project string `json:"project_id"`
	Bead    string `json:"bead"`
}

// Ref requires an exact issue ID. Workgraph aliases are only for navigation.
func (g Graph) Ref(id string) (BeadRef, error) {
	if strings.TrimSpace(g.ProjectID) == "" {
		return BeadRef{}, errors.New("missing Beads project identity")
	}
	for _, n := range g.Nodes {
		if n.ID == id {
			return BeadRef{Project: g.ProjectID, Bead: id}, nil
		}
	}
	return BeadRef{}, fmt.Errorf("unknown bead %q", id)
}

// PlanController prepares metadata for a new or existing workgraph. The
// caller must keep the original issue ID, edges and files when promoting a
// task to an epic. Never serialize a projected Node over the raw issue.
func PlanController(metadata json.RawMessage, graphID string, next *Session) (json.RawMessage, error) {
	if strings.TrimSpace(graphID) == "" {
		return nil, errors.New("missing workgraph ID")
	}
	if next != nil && (strings.TrimSpace(next.ID) == "" || next.Provider == "" ||
		next.Provider == "Test" || next.Queued || next.Helper ||
		strings.HasPrefix(next.ID, "queue:") || strings.HasPrefix(next.ID, "test:")) {
		return nil, errors.New("controller must be a main session")
	}
	var meta, w map[string]json.RawMessage
	if len(metadata) != 0 {
		if err := json.Unmarshal(metadata, &meta); err != nil {
			return nil, err
		}
	}
	if meta == nil {
		meta = make(map[string]json.RawMessage)
	}
	if raw := meta["workgraph"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &w); err != nil {
			return nil, err
		}
	}
	if w == nil {
		w = make(map[string]json.RawMessage)
	}
	var current string
	if raw := w["id"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &current); err != nil || current != graphID {
			return nil, errors.New("workgraph ID cannot change")
		}
	}
	w["id"], _ = json.Marshal(graphID)
	var prior []json.RawMessage
	if raw := w["priorControllers"]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &prior); err != nil {
			return nil, err
		}
	}
	if raw := w["controller"]; len(raw) > 0 && string(raw) != "null" {
		var old Session
		if err := json.Unmarshal(raw, &old); err != nil || old.ID == "" {
			return nil, errors.New("invalid current controller")
		}
		if next != nil && next.ID == old.ID {
			if old.Provider != next.Provider {
				return nil, errors.New("controller provider cannot change for an existing session")
			}
			// A retry keeps the pinned review and any provider-specific fields.
			meta["workgraph"], _ = json.Marshal(w)
			return json.Marshal(meta)
		}
		prior = append(prior, raw)
		w["priorControllers"], _ = json.Marshal(prior)
		delete(w, "controller")
		delete(w, "approval")
	}
	if next != nil {
		w["controller"], _ = json.Marshal(next)
		delete(w, "approval")
	}
	meta["workgraph"], _ = json.Marshal(w)
	return json.Marshal(meta)
}
