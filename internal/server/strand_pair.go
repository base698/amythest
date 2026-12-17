package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/store"
)

const strandPairPath = "/kanban/api/strand/picker"

// The catalog narrows the configured enrollment and Read grants. It cannot
// introduce a project, open a repository by request or grant Work access.
type pairProject struct {
	Alias string `json:"alias"`
	ID    string `json:"project_id"`
}

type pairOwner struct {
	User     string                `json:"user"`
	Projects []pairProject         `json:"projects"`
	Spaces   []pairing.Destination `json:"spaces"`
}

type pairCatalog struct {
	Owners []pairOwner `json:"owners"`
}

type pairResponse struct {
	Spaces   []pairing.Destination `json:"spaces"`
	Projects []pairProject         `json:"projects"`
	View     *pairing.View         `json:"view,omitempty"`
}

func (s *Server) mountStrandPairing(views map[string]string) {
	root := os.Getenv("AMYTHEST_STRAND_PAIRING")
	raw := os.Getenv("AMYTHEST_STRAND_EDITS")
	if root == "" || raw == "" || s.cfg.AuthMode != "private" || s.kanbanAuth == nil {
		return
	}
	projects := s.strandEditProjects(raw, views)
	dir, err := filepath.EvalSymlinks(root)
	if !filepath.IsAbs(root) || err != nil || !privatePairDir(root) || len(projects) == 0 {
		return
	}
	seen := map[string]bool{}
	avoid := []string{s.cfg.Vault, os.Getenv("AMYTHEST_STRAND_SNAPSHOT")}
	for _, path := range views {
		avoid = append(avoid, path)
	}
	for _, p := range projects {
		if seen[p.id] {
			return
		}
		seen[p.id] = true
		avoid = append(avoid, p.repo)
	}
	for _, path := range avoid {
		if path == "" {
			continue
		}
		resolved, err := strandEditExportPath(path)
		if err != nil || pairContains(dir, resolved) || pairContains(resolved, dir) {
			return
		}
	}
	handler := func(w http.ResponseWriter, r *http.Request) {
		s.serveStrandPairing(w, r, dir, projects)
	}
	s.mux.HandleFunc(strandPairPath, handler)
	s.mux.HandleFunc(strandPairPath+"/preview", handler)
}

func pairContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && filepath.IsLocal(rel)
}

func privatePairDir(path string) bool {
	info, err := os.Lstat(filepath.Clean(path))
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0
}

// In addition to duplicate, unknown and null checks, require exact struct
// field spelling and all required fields (including an explicit draft text).
func decodePair(data []byte, dst any) bool {
	if !decodeStrandEdit(data, dst) {
		return false
	}
	var fields any
	if json.Unmarshal(data, &fields) != nil {
		return false
	}
	var canonical any
	typed, err := json.Marshal(dst)
	return err == nil && json.Unmarshal(typed, &canonical) == nil && reflect.DeepEqual(fields, canonical)
}

func readPairOwner(dir, user string) (pairOwner, error) {
	var zero pairOwner
	if !privatePairDir(dir) {
		return zero, access.ErrForbidden
	}
	path := filepath.Join(dir, "catalog.json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return zero, access.ErrForbidden
	}
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return zero, access.ErrForbidden
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	var catalog pairCatalog
	if err != nil || len(raw) > 1<<20 || !decodePair(raw, &catalog) {
		return zero, access.ErrForbidden
	}
	var result pairOwner
	users := map[string]bool{}
	for _, o := range catalog.Owners {
		if users[o.User] || strings.TrimSpace(o.User) == "" {
			return zero, access.ErrForbidden
		}
		users[o.User] = true
		spaces := map[routing.Space]bool{}
		for _, d := range o.Spaces {
			if spaces[d.Space] || !pairing.ValidSpace(d.Space) {
				return zero, access.ErrForbidden
			}
			spaces[d.Space] = true
		}
		aliases, ids := map[string]bool{}, map[string]bool{}
		for _, p := range o.Projects {
			if aliases[p.Alias] || ids[p.ID] || p.Alias == "" || p.ID == "" {
				return zero, access.ErrForbidden
			}
			aliases[p.Alias], ids[p.ID] = true, true
		}
		if o.User == user {
			result = o
		}
	}
	if len(result.Projects) == 0 || len(result.Spaces) == 0 {
		return zero, access.ErrForbidden
	}
	return result, nil
}

type pairAccess struct {
	owner     pairOwner
	world     routing.World
	revisions map[string]string
	granted   []pairProject
}

func (p *pairAccess) load(r *http.Request, projects map[string]strandEditProject, proof access.Proof) error {
	p.world = routing.World{Graphs: map[string]strand.Graph{}, Spaces: map[routing.Space]bool{}}
	p.revisions = map[string]string{}
	for _, d := range p.owner.Spaces {
		p.world.Spaces[d.Space] = d.Online
	}
	for _, entry := range p.owner.Projects {
		project, ok := projects[entry.Alias]
		if !ok || project.id != entry.ID || !slices.Contains(project.authority.Grants(project.id)[access.User(p.owner.User)], access.Read) {
			continue
		}
		base, err := store.Open(r.Context(), project.repo)
		if err != nil {
			return err
		}
		v, err := readStrandEdit(r.Context(), base.ForRequest(project.authority, proof), project.id)
		if err != nil {
			return err
		}
		p.revisions[entry.ID] = v.revision
		p.world.Graphs[entry.ID] = v.graph
		p.granted = append(p.granted, entry)
	}
	if len(p.granted) == 0 {
		return access.ErrForbidden
	}
	return nil
}

// Bind a displayed revision to the exact workspace, owner grants, project
// revisions and underlying picker state. Never upgrade a stale tab's revision.
func (p pairAccess) revision(s pairing.State, space routing.Space) string {
	b, _ := json.Marshal([]any{p.owner, p.granted, p.revisions, space, s.Revision})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (p pairAccess) response(s pairing.State, space routing.Space) (pairResponse, error) {
	out := pairResponse{Spaces: p.owner.Spaces, Projects: p.granted}
	if space == (routing.Space{}) {
		// Only an explicit selection establishes a last workspace. Don't
		// fall through to another one after unpair or revocation.
		if len(s.Places) == 0 || !s.Places[0].Selected {
			return out, nil
		}
		last := s.Places[0]
		if _, ok := p.world.Spaces[last.Space]; !ok || p.revisions[last.Graph.Project] == "" {
			return out, nil
		}
		space = last.Space
	}
	if _, ok := p.world.Spaces[space]; !ok {
		return out, access.ErrForbidden
	}
	// Pick normally retains offline links. Never show an ungranted ID,
	// cursor or draft. The original state remains intact on disk.
	s.Links = slices.DeleteFunc(slices.Clone(s.Links), func(l routing.Link) bool { return p.revisions[l.Bead.Project] == "" })
	v, err := s.Pick(p.world, space)
	if err != nil {
		return out, err
	}
	v.Revision = p.revision(s, space)
	out.View = &v
	return out, nil
}

func (s *Server) serveStrandPairing(w http.ResponseWriter, r *http.Request, dir string, projects map[string]strandEditProject) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	session, ok := s.verifiedKanbanSession(w, r, "use the Strand picker")
	if !ok {
		return
	}
	cookies := r.CookiesNamed(kanbanSessionCookie)
	deny := func() { http.Error(w, "Picker unavailable", http.StatusForbidden) }
	if len(cookies) != 1 || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) ||
		len(r.Header.Values("X-CSRF-Token")) != 1 || session.CSRF == "" || r.Header.Get("X-CSRF-Token") != session.CSRF {
		deny()
		return
	}
	preview := r.URL.Path == strandPairPath+"/preview"
	if preview && r.Method != http.MethodPost || !preview && r.Method != http.MethodGet && r.Method != http.MethodPatch {
		if preview {
			w.Header().Set("Allow", "POST")
		} else {
			w.Header().Set("Allow", "GET, PATCH")
		}
		http.Error(w, "Method not allowed", 405)
		return
	}
	var c pairing.Change
	var intent pairing.Intent
	var space routing.Space
	invalid := func() { http.Error(w, "Invalid picker request", 400) }
	if r.Method == http.MethodGet {
		if r.URL.RawQuery != "" {
			q, err := url.ParseQuery(r.URL.RawQuery)
			space = routing.Space{Machine: q.Get("machine"), ID: q.Get("space")}
			if err != nil || len(q) != 2 || len(q["machine"]) != 1 || len(q["space"]) != 1 || !pairing.ValidSpace(space) {
				invalid()
				return
			}
		}
	} else {
		if !s.requireKanbanSessionCSRF(w, r, "use the Strand picker") {
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
			http.Error(w, "JSON required", 415)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
		if err != nil || r.URL.RawQuery != "" {
			invalid()
			return
		}
		if preview {
			if !decodePair(data, &intent) || intent.Revision == "" {
				invalid()
				return
			}
			space = intent.Space
		} else {
			if !decodePair(data, &c) || c.Revision == "" {
				invalid()
				return
			}
			space = c.Space
		}
		if !pairing.ValidSpace(space) {
			invalid()
			return
		}
	}
	owner, err := readPairOwner(dir, session.User)
	if err != nil {
		deny()
		return
	}
	p := pairAccess{owner: owner}
	if space != (routing.Space{}) && !slices.ContainsFunc(owner.Spaces, func(d pairing.Destination) bool { return d.Space == space }) {
		deny()
		return
	}
	proof := access.Proof{Cookie: cookies[0].Value, CSRF: session.CSRF}
	if err = p.load(r, projects, proof); err != nil {
		strandEditError(w, err)
		return
	}
	guard := func() error {
		if r.Context().Err() != nil {
			return access.ErrForbidden
		}
		now, err := s.kanbanAuth.Verify(proof.Cookie, time.Now())
		if err != nil || now.User != session.User || now.CSRF != session.CSRF {
			return access.ErrUnauthenticated
		}
		fresh, err := readPairOwner(dir, session.User)
		if err != nil || !slices.Equal(fresh.Spaces, owner.Spaces) || !slices.Equal(fresh.Projects, owner.Projects) {
			return access.ErrForbidden
		}
		return nil
	}
	sum := sha256.Sum256([]byte(session.User))
	st := pairing.Store{Dir: filepath.Join(dir, hex.EncodeToString(sum[:]))}
	state, err := st.Load()
	if err != nil {
		strandEditError(w, err)
		return
	}
	conflict := func() { http.Error(w, "Refresh the Strand picker", 409) }
	if preview {
		if intent.Override != nil {
			if _, known := p.world.Spaces[*intent.Override]; !known {
				deny()
				return
			}
		}
		if p.revisions[intent.Graph.Project] == "" {
			deny()
			return
		}
		if intent.Revision != p.revision(state, space) {
			conflict()
			return
		}
		original := intent.Revision
		intent.Revision = state.Revision
		plan, err := state.Preview(p.world, intent, false, review.Actor{ID: session.User, VerifiedHuman: true})
		if err != nil && plan.Problem == "" {
			conflict()
			return
		}
		// A revoked launch preference must neither leak nor silently reroute.
		if plan.Problem == "missing" {
			http.Error(w, "Route unavailable", http.StatusUnprocessableEntity)
			return
		}
		for _, dest := range plan.Choices {
			if _, known := p.world.Spaces[dest]; !known {
				http.Error(w, "Route unavailable", http.StatusUnprocessableEntity)
				return
			}
		}
		if guard() != nil {
			deny()
			return
		}
		plan.Revision = original
		s.writeJSON(w, plan)
		return
	}
	if r.Method == http.MethodPatch {
		if p.revisions[c.Graph.Project] == "" || c.Save != nil && p.revisions[c.Save.Graph.Project] == "" {
			deny()
			return
		}
		if c.Revision != p.revision(state, space) {
			conflict()
			return
		}
		c.Revision = state.Revision
		if d := c.Save; d != nil {
			sel := pairing.Selection{Revision: c.Revision, Space: space, Graph: d.Graph, Bead: d.Bead}
			if state.CheckSelection(p.world, sel) != nil {
				conflict()
				return
			}
		}
		state, err = st.UpdateChecked(p.world, c, guard)
		switch {
		case errors.Is(err, pairing.ErrStale):
			conflict()
			return
		case errors.Is(err, access.ErrForbidden), errors.Is(err, access.ErrUnauthenticated):
			deny()
			return
		case err != nil:
			invalid()
			return
		}
	}
	result, err := p.response(state, space)
	if err != nil || guard() != nil {
		deny()
		return
	}
	s.writeJSON(w, result)
}
