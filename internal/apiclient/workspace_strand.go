package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/routing"
)

// WorkspaceProject translates a verified project ID to its navigation alias.
type WorkspaceProject struct {
	Alias string `json:"alias"`
	ID    string `json:"project_id"`
}

// WorkspaceStrand is the private picker's own response, with the same wire
// types as the web page. View is absent until a workspace is selected.
type WorkspaceStrand struct {
	Base     string                `json:"base"`
	Spaces   []pairing.Destination `json:"spaces"`
	Projects []WorkspaceProject    `json:"projects"`
	View     *pairing.View         `json:"view,omitempty"`
}

// The server's store is limited to 16 MiB, which JSON escaping can enlarge.
const maxWorkspaceStrand = 64 << 20

var errWorkspaceStrand = errors.New("Cannot verify the workspace picker response.")

// ReadWorkspaceStrand returns the last explicitly selected workspace, or an
// exact one. It has no write path: pairing, preferences and drafts change only
// in the picker. A title, folder or Herdr label never stands in for an ID.
func ReadWorkspaceStrand(ctx context.Context, cfg Config, space *routing.Space) (WorkspaceStrand, error) {
	var none WorkspaceStrand
	path := "/kanban/api/strand/picker"
	if space != nil {
		if !pairing.ValidSpace(*space) {
			return none, errors.New("specify the exact machine and workspace ID")
		}
		path += "?" + url.Values{"machine": {space.Machine}, "space": {space.ID}}.Encode()
	}
	// This checks the configured viewer and endpoint before any request, then
	// lists the projects this sign-in may navigate to.
	views, err := ReadStrand(ctx, cfg, "", "")
	if err != nil {
		return none, err
	}
	if views.Viewer != "amythest" {
		return none, errors.New("Strand is local. Choose amythest in strand.viewer to read the workspace picker.")
	}
	c := New(cfg)
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	out := WorkspaceStrand{}
	if err := c.readPrivate(ctx, path, &out); err != nil {
		var status *APIError
		if errors.As(err, &status) {
			switch status.Status {
			case http.StatusNotFound:
				return none, errors.New("The workspace picker is not enabled on this server.")
			case http.StatusUnauthorized, http.StatusForbidden:
				return none, errors.New("The workspace picker is not available to this sign-in or workspace.")
			}
		}
		return none, errors.New("Cannot read the workspace picker. Try again.")
	}
	out.Base = cfg.KanbanBase()
	if !out.valid(views.Projects, space) {
		return none, errWorkspaceStrand
	}
	return out, nil
}

// readPrivate is a GET for routes that also require the session's CSRF token.
// A denial is final. Only an expired session signs in again, once.
func (c *Client) readPrivate(ctx context.Context, path string, out any) error {
	for retry := false; ; retry = true {
		sess, err := c.ensureSession(ctx, retry)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.Endpoint+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Cookie", sess.Cookie)
		req.Header.Set("X-CSRF-Token", sess.CSRF)
		resp, err := c.http.Do(req)
		if err != nil {
			return wrapUnavailableTransport(err)
		}
		if resp.StatusCode == http.StatusUnauthorized && !retry {
			resp.Body.Close()
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return decodeError(resp)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxWorkspaceStrand+1))
		if err != nil {
			return err
		}
		if len(raw) > maxWorkspaceStrand {
			return errWorkspaceStrand
		}
		return json.Unmarshal(raw, out)
	}
}

// Match the web client's checks (strandPickerClient.ts:readPicker), so both
// clients either show one selection or refuse the same response.
func (p WorkspaceStrand) valid(aliases []string, want *routing.Space) bool {
	spaces := map[routing.Space]bool{}
	for _, d := range p.Spaces {
		if _, seen := spaces[d.Space]; seen || !pairing.ValidSpace(d.Space) {
			return false
		}
		spaces[d.Space] = d.Online
	}
	names, ids := map[string]bool{}, map[string]bool{}
	for _, project := range p.Projects {
		if project.ID == "" || ids[project.ID] || names[project.Alias] || !slices.Contains(aliases, project.Alias) {
			return false
		}
		names[project.Alias], ids[project.ID] = true, true
	}
	if len(spaces) == 0 || len(ids) == 0 {
		return false
	}
	v := p.View
	if v == nil {
		return want == nil
	}
	if _, known := spaces[v.Space]; !known || want != nil && v.Space != *want || v.Revision == "" || len(v.Spaces) != len(spaces) {
		return false
	}
	for _, d := range v.Spaces {
		if online, known := spaces[d.Space]; !known || online != d.Online {
			return false
		}
	}
	graphs := map[strand.BeadRef]pairing.Entry{}
	for _, e := range v.Graphs {
		if _, seen := graphs[e.Graph]; seen || !ids[e.Graph.Project] || e.Graph.Bead == "" {
			return false
		}
		graphs[e.Graph] = e
	}
	if v.Current == nil {
		return true
	}
	row := graphs[v.Current.Graph]
	if !row.Paired || v.Current.Bead.Project != v.Current.Graph.Project || v.Current.Bead.Bead == "" {
		return false
	}
	seen := map[strand.BeadRef]bool{}
	for _, b := range v.Current.Beads {
		if b.Ref.Project != v.Current.Graph.Project || b.Ref.Bead == "" || seen[b.Ref] {
			return false
		}
		seen[b.Ref] = true
	}
	if row.Stale {
		return v.Current.Draft == "" && len(v.Current.Beads) == 0
	}
	_, _, ok := p.Selection()
	return ok
}

// Selection is the exact bead both clients treat as selected. It is absent
// after an unpair, and when the saved bead has left its graph.
func (p WorkspaceStrand) Selection() (pairing.Entry, pairing.Bead, bool) {
	if p.View == nil || p.View.Current == nil {
		return pairing.Entry{}, pairing.Bead{}, false
	}
	c := p.View.Current
	i := slices.IndexFunc(p.View.Graphs, func(e pairing.Entry) bool {
		return e.Graph == c.Graph && e.Available && e.Paired && !e.Stale
	})
	j := slices.IndexFunc(c.Beads, func(b pairing.Bead) bool { return b.Ref == c.Bead })
	if i < 0 || j < 0 {
		return pairing.Entry{}, pairing.Bead{}, false
	}
	return p.View.Graphs[i], c.Beads[j], true
}

// Link opens the selected bead under its graph, as the picker does on select.
func (p WorkspaceStrand) Link() string {
	graph, bead, ok := p.Selection()
	if !ok {
		return ""
	}
	for _, project := range p.Projects {
		if project.ID == graph.Graph.Project {
			return p.Base + "/_strand?" + url.Values{
				"project": {project.Alias}, "view": {"graph"}, "scope": {graph.Graph.Bead}, "bead": {bead.Ref.Bead},
			}.Encode()
		}
	}
	return ""
}
