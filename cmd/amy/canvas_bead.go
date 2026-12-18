package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// The collector's exact live pane selects a suggested target only. Attachment
// always rechecks the account, project, bead and drawing on the server.
func canvasContext(dir, terminal string, created int64, provider string) map[string]string {
	if terminal == "" || created <= 0 {
		return nil
	}
	var state struct {
		Sessions map[string]struct {
			Pane struct{ ID, Agent, Status, Provider, Project, Bead string }
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "hub.json"))
	if err != nil || json.Unmarshal(raw, &state) != nil {
		return nil
	}
	var result map[string]string
	for _, s := range state.Sessions {
		p := s.Pane
		if p.ID != terminal || p.Status == "gone" || p.Bead == "" || p.Project == "" || (p.Agent != "codex" && p.Agent != "claude") {
			continue
		}
		if p.Provider != fmt.Sprintf("hc:%s@%d", terminal, created) && (provider == "" || p.Provider != provider) {
			continue
		}
		if result != nil {
			return nil
		}
		result = map[string]string{"project": p.Project, "bead": p.Bead}
	}
	return result
}
