package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/preview"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/storage"
)

const (
	strandArtifactList = "/kanban/api/strand/artifacts"
	strandArtifactFile = "/kanban/api/strand/artifact"
	maxStrandManifest  = 4 << 20
)

// The administrator pins a manifest, its project/bead binding and its reader
// together. Neither snapshot metadata nor the manifest can grant access.
type strandPublication struct {
	Project string `json:"project"`
	Bead    string `json:"bead"`
	Reader  string `json:"reader"`
	OID     string `json:"oid"`
	Size    int64  `json:"size"`
	Goal    string `json:"goal,omitempty"`
}

// Do not let JSON's last-key-wins or case folding silently change a grant.
func (g *strandPublication) UnmarshalJSON(data []byte) error {
	invalid := errors.New("invalid Strand publication grant")
	fields := map[string]any{
		"project": &g.Project, "bead": &g.Bead, "reader": &g.Reader, "oid": &g.OID, "size": &g.Size, "goal": &g.Goal,
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return invalid
	}
	for dec.More() {
		tok, err := dec.Token()
		key, _ := tok.(string)
		if err != nil || fields[key] == nil || dec.Decode(fields[key]) != nil {
			return invalid
		}
		if key == "goal" && (!preview.ValidName(g.Goal) || filepath.Ext(g.Goal) != ".html") {
			return invalid
		}
		delete(fields, key)
	}
	delete(fields, "goal") // optional, always an explicit administrator choice
	if len(fields) != 0 {
		return invalid
	}
	return nil
}

type strandArtifactEntry struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	Goal        bool   `json:"goal,omitempty"`
	selection   []artifact.Pointer
	publication string
}

type strandBundle struct {
	handler preview.Handler
	files   []strandArtifactEntry
}

func (s *Server) mountStrandArtifacts(raw string) {
	if raw == "" || s.cfg.AuthMode != "private" || s.kanbanAuth == nil {
		return
	}
	bundles := s.strandBundles(raw)
	if len(bundles) == 0 {
		slog.Warn("Strand artifacts disabled: check publication grants and local manifest pins")
		return
	}
	// A project read alone grants no discovery rights. The graph can show
	// the same files as the per-bead list only to that bundle's reader.
	s.strandOutputs = func(r *http.Request, project, bead string) []strandArtifactEntry {
		ref := strand.BeadRef{Project: project, Bead: bead}
		b, ok := bundles[ref]
		if !ok {
			return nil
		}
		cookies := r.CookiesNamed(kanbanSessionCookie)
		if len(r.Header.Values("Authorization")) != 0 || len(cookies) != 1 || cookies[0].Value == "" {
			return nil
		}
		if _, err := b.handler.Policy.Authorize(access.Proof{Cookie: cookies[0].Value}, ref, access.View, time.Now()); err != nil {
			return nil
		}
		return b.files
	}
	serve := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		// Match the private guard's session-only boundary even if these
		// handlers are called directly. Never fall back from a bearer.
		cookies := r.CookiesNamed(kanbanSessionCookie)
		if len(r.Header.Values("Authorization")) != 0 || len(cookies) != 1 || cookies[0].Value == "" {
			http.Error(w, "sign in required", http.StatusUnauthorized)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		list := r.URL.Path == strandArtifactList
		ref := strand.BeadRef{Project: q.Get("project"), Bead: q.Get("bead")}
		if err != nil || len(q["project"]) != 1 || len(q["bead"]) != 1 || ref.Project == "" || ref.Bead == "" || (list && len(q) != 2) {
			http.Error(w, "invalid artifact request", http.StatusBadRequest)
			return
		}
		b, ok := bundles[ref]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !list {
			b.handler.ServeHTTP(w, r)
			return
		}
		if s.strandOutputs(r, ref.Project, ref.Bead) == nil {
			http.Error(w, "access denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			s.writeJSON(w, b.files)
		}
	}
	s.mux.HandleFunc(strandArtifactList, serve)
	s.mux.HandleFunc(strandArtifactFile, serve)
}

// Local pins, link metadata and authorization remain on this server. Only
// the operator can choose where the immutable content behind a pin lives.
func strandPayloads(local storage.Store) (storage.Store, error) {
	dir, hasDir := os.LookupEnv("AMYTHEST_STRAND_SHARED_DIR")
	key, hasKey := os.LookupEnv("AMYTHEST_STRAND_IDENTITY")
	if !hasDir && !hasKey {
		return local, nil
	}
	return storage.NewShared(dir, key)
}

// Build a complete immutable registry before mounting either route. Each
// binding has its own policy so a project Read grant cannot cross bundles.
func (s *Server) strandBundles(raw string) map[strand.BeadRef]strandBundle {
	var grants []strandPublication
	if !utf8.ValidString(raw) || json.Unmarshal([]byte(raw), &grants) != nil || len(grants) == 0 {
		return nil
	}
	root := filepath.Join(s.cfg.DataDir, "strand-objects")
	for _, dir := range []string{root, filepath.Join(root, "sha256")} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return nil
		}
	}
	store, err := storage.NewLocal(root)
	if err != nil {
		return nil
	}
	payloads, err := strandPayloads(store)
	if err != nil {
		slog.Warn("Strand payload store unavailable", "err", err)
		return nil
	}
	out := make(map[strand.BeadRef]strandBundle, len(grants))
	for _, grant := range grants {
		ref := strand.BeadRef{Project: grant.Project, Bead: grant.Bead}
		if _, exists := out[ref]; exists || !preview.ValidName(ref.Project) || !preview.ValidName(ref.Bead) {
			return nil
		}
		m, ok := grant.manifest(store)
		if !ok {
			return nil
		}
		graph := strand.Graph{ProjectID: ref.Project, Nodes: []*strand.Node{{ID: ref.Bead}}}
		policy := access.New(s.kanbanAuth)
		err := policy.SetProject(access.Project{
			Graph: graph, Rules: review.New(access.Parents(graph)),
			Published: map[string]artifact.Manifest{ref.Bead: m},
		})
		if err != nil || policy.SetGrant(access.User(grant.Reader), ref.Project, access.Read) != nil {
			return nil
		}

		files := make([]strandArtifactEntry, len(m.Inputs))
		// Selected returns the inputs first, in declaration order.
		var goal *artifact.Pointer
		// Bind a review URL to the entire publication, including assets.
		// This is a version check. The private handler still authorizes every read.
		digest := sha256.Sum256([]byte(ref.Project + "\x00" + ref.Bead + "\x00" + grant.OID))
		publication := hex.EncodeToString(digest[:])
		for i, p := range m.Artifacts[:len(m.Inputs)] {
			files[i] = strandArtifactEntry{Path: p.Path, Size: p.Size, Goal: p.Path == grant.Goal, selection: m.Artifacts, publication: publication}
			if files[i].Goal {
				goal = &m.Artifacts[i]
			}
		}
		if grant.Goal != "" && goal == nil {
			return nil
		}
		out[ref] = strandBundle{files: files, handler: preview.Handler{
			Policy: policy, SessionCookie: kanbanSessionCookie, Goal: goal, Publication: publication,
			Stores: map[string]storage.Store{ref.Project: payloads},
		}}
	}
	return out
}

func (g strandPublication) manifest(store storage.Store) (artifact.Manifest, bool) {
	var m artifact.Manifest
	if g.Size < 1 || g.Size > maxStrandManifest {
		return m, false
	}
	pin := artifact.Pointer{Path: "manifest.json", Author: "server", OID: g.OID, Size: g.Size}
	src, err := store.Get(context.Background(), pin)
	if err != nil {
		return m, false
	}
	defer src.Close()
	raw, err := io.ReadAll(io.LimitReader(src, g.Size+1))
	if err != nil || int64(len(raw)) != g.Size || json.Unmarshal(raw, &m) != nil || m.Bead != g.Bead {
		return m, false
	}
	selected, err := m.Selected()
	if err != nil || len(m.Inputs) == 0 {
		return m, false
	}
	for _, p := range selected {
		if !preview.ValidName(p.Path) {
			return m, false
		}
	}
	m.Artifacts = selected
	m.Stores = nil
	return m, true
}
