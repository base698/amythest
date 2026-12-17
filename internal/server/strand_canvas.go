package server

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

const strandCanvasPath = "/kanban/api/strand/canvas"

type strandCanvasItem struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Rev      int64     `json:"rev"`
	Updated  time.Time `json:"updated"`
	Drawing  bool      `json:"drawing"`
	Inbox    int64     `json:"inbox"`
	Applied  int64     `json:"applied"`
	Attached bool      `json:"attached"`
}

func canvasItem(m canvas.Meta, attached bool) strandCanvasItem {
	return strandCanvasItem{
		ID: m.ID, Title: m.Title, Rev: m.Rev, Updated: m.Updated, Drawing: m.Drawing || m.Stale,
		Inbox: m.Inbox, Applied: m.Applied, Attached: attached,
	}
}

type strandCanvasView struct {
	Project string `json:"project"`
	strand.BeadRef
	Revision string             `json:"revision"`
	CanEdit  bool               `json:"canEdit"`
	Items    []strandCanvasItem `json:"items"`
	Pins     []strandCanvasPin  `json:"pins"`
}

type strandCanvasAction struct {
	Revision string `json:"revision"`
	Action   string `json:"action"`
	Title    string `json:"title"`
	ID       string `json:"id"`
	Rev      *int64 `json:"rev"`
}

func (a *strandCanvasAction) decode(raw []byte) bool {
	var fields map[string]json.RawMessage
	if !decodeStrandEdit(raw, &fields) || json.Unmarshal(raw, a) != nil || a.Revision == "" ||
		fields["revision"] == nil || fields["action"] == nil {
		return false
	}
	switch a.Action {
	case "create":
		return len(fields) == 3 && fields["title"] != nil && strings.TrimSpace(a.Title) != "" && utf8.RuneCountInString(a.Title) <= canvas.MaxTitleRunes
	case "link", "share":
		return len(fields) == 4 && fields["id"] != nil && fields["rev"] != nil && canvas.ValidID(a.ID) && a.Rev != nil && *a.Rev >= 0
	}
	return false
}

func (s *Server) readStrandCanvasAction(w http.ResponseWriter, r *http.Request, a *strandCanvasAction) bool {
	if !s.requireKanbanSessionCSRF(w, r, "change Strand canvases") {
		return false
	}
	if len(r.Header.Values("X-CSRF-Token")) != 1 {
		strandEditError(w, access.ErrForbidden)
		return false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || !a.decode(raw) {
		http.Error(w, "Invalid Canvas action", http.StatusBadRequest)
		return false
	}
	return true
}

// Only the private, enrolled edit binding can supply identity and grants.
// The view alias, exports, and browser's project ID are never authorities.
func (s *Server) mountStrandCanvas(views map[string]string) {
	raw := os.Getenv("AMYTHEST_STRAND_EDITS")
	if raw == "" || s.cfg.AuthMode != "private" || s.kanbanAuth == nil || s.canvases == nil {
		return
	}
	projects := s.strandEditProjects(raw, views)
	seen := map[string]bool{}
	for _, p := range projects {
		if seen[p.id] {
			projects = nil
			break
		}
		seen[p.id] = true
	}
	s.mux.HandleFunc(strandCanvasPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		session, ok := s.verifiedKanbanSession(w, r, "use Strand canvases")
		if !ok {
			return
		}
		cookies := r.CookiesNamed(kanbanSessionCookie)
		if len(cookies) != 1 || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) {
			strandEditError(w, access.ErrForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		download := r.Method == http.MethodGet && len(q) == 5 && len(q["path"]) == 1 && len(q["oid"]) == 1
		candidate := r.Method == http.MethodGet && len(q) == 4 && len(q["candidate"]) == 1 && canvas.ValidID(q.Get("candidate"))
		if err != nil || (!download && !candidate && len(q) != 3) || len(q["project"]) != 1 || len(q["project_id"]) != 1 ||
			len(q["bead"]) != 1 || q.Get("bead") == "" {
			http.Error(w, "Invalid Canvas request", http.StatusBadRequest)
			return
		}
		p, ok := projects[q.Get("project")]
		if !ok || q.Get("project_id") != p.id {
			strandEditError(w, access.ErrForbidden)
			return
		}
		who := access.User(session.User)
		caps := p.authority.Grants(p.id)[who]
		write := r.Method == http.MethodPost
		canEdit := slices.Contains(caps, access.Edit)
		if !slices.Contains(caps, access.Read) || (write || candidate) && !canEdit {
			strandEditError(w, access.ErrForbidden)
			return
		}
		proof := access.Proof{Cookie: cookies[0].Value}
		var action strandCanvasAction
		if write {
			if !s.readStrandCanvasAction(w, r, &action) {
				return
			}
			proof.CSRF = r.Header.Get("X-CSRF-Token")
		}

		ctx := r.Context()
		base, err := store.Open(ctx, p.repo)
		if err != nil {
			strandEditError(w, err)
			return
		}
		client := base.ForRequest(p.authority, proof)
		v, err := readStrandEdit(ctx, client, p.id)
		if err != nil {
			strandEditError(w, err)
			return
		}
		ref := strand.BeadRef{Project: p.id, Bead: q.Get("bead")}
		task := v.reviews.Tasks[ref.Bead]
		index := slices.IndexFunc(v.graph.Nodes, func(n *strand.Node) bool { return n.ID == ref.Bead })
		if index < 0 || task == nil {
			strandEditError(w, access.ErrForbidden)
			return
		}
		n := v.graph.Nodes[index]
		canEdit = canEdit && n.Status != "closed" && n.Status != "archived" && (n.Workgraph == nil || !n.Workgraph.Archived)
		if (write || candidate) && !canEdit {
			strandEditError(w, access.ErrForbidden)
			return
		}
		if write && action.Revision != v.revision {
			strandEditError(w, store.ErrStale)
			return
		}
		manifest := artifact.Manifest{Version: artifact.Version, Bead: ref.Bead, Artifacts: []artifact.Pointer{}, Inputs: []string{}}
		if task.Manifest != nil {
			manifest = *task.Manifest
		}
		linked, pins, err := strandCanvasIndex(ref, manifest)
		if err != nil {
			strandEditError(w, err)
			return
		}
		if download {
			s.strandCanvasDownload(w, r, ref, manifest, pins)
			return
		}
		if candidate {
			id := q.Get("candidate")
			m, err := s.canvases.Meta(id)
			if err != nil || m.ID != id || linked[id] || m.Board != "" || m.Card != "" {
				http.NotFound(w, r)
				return
			}
			s.writeJSON(w, canvasItem(m, false))
			return
		}
		binding := strandCanvasBinding{ref: ref, manifest: manifest, linked: linked}
		if !write || (action.Action != "create" && !linked[action.ID]) {
			binding.card = s.strandCanvasCard(ctx, projects, who, proof, v.graph, n)
		}
		if write {
			s.saveStrandCanvas(w, r, client, action, binding, string(who))
			return
		}
		items, err := binding.items(s.canvases)
		if err != nil {
			canvasError(w, err)
			return
		}
		s.writeJSON(w, strandCanvasView{q.Get("project"), ref, v.revision, canEdit, items, pins})
	})
}

type strandCanvasBinding struct {
	ref      strand.BeadRef
	manifest artifact.Manifest
	linked   map[string]bool
	card     strandCanvasCard
}

func (b strandCanvasBinding) items(c *canvas.Store) ([]strandCanvasItem, error) {
	items := []strandCanvasItem{}
	if b.card.card != "" {
		all, err := c.List()
		if err != nil {
			return nil, err
		}
		for _, m := range all {
			if canvas.ValidID(m.ID) && b.card.contains(m) && !b.linked[m.ID] {
				items = append(items, canvasItem(m, false))
			}
		}
	}
	for id := range b.linked {
		if m, err := c.Meta(id); err == nil && m.ID == id {
			items = append(items, canvasItem(m, true))
		}
	}
	slices.SortFunc(items, func(a, b strandCanvasItem) int { return b.Updated.Compare(a.Updated) })
	return items, nil
}

func (s *Server) saveStrandCanvas(w http.ResponseWriter, r *http.Request, client *store.Store, a strandCanvasAction, b strandCanvasBinding, author string) {
	links, err := storage.NewLocal(filepath.Join(s.cfg.DataDir, "strand-objects"))
	if err != nil {
		strandEditError(w, err)
		return
	}
	objects, err := strandPayloads(links)
	if err != nil {
		strandEditError(w, err)
		return
	}
	ctx := r.Context()
	var scene []byte
	var current canvas.Meta
	if a.Action == "create" {
		current, err = s.canvases.Create(a.Title, canvas.Placement{})
		if err != nil {
			canvasError(w, err)
			return
		}
	} else {
		current, err = s.canvases.Meta(a.ID)
		if err != nil || current.ID != a.ID || current.Rev != *a.Rev {
			strandEditError(w, store.ErrStale)
			return
		}
		switch a.Action {
		case "link":
			// Explicit link by ID never acquires another board's drawing.
			if b.linked[a.ID] || (current.Card != "" || current.Board != "") && !b.card.contains(current) {
				strandEditError(w, access.ErrForbidden)
				return
			}
		case "share":
			if !b.linked[a.ID] && !b.card.contains(current) {
				strandEditError(w, access.ErrForbidden)
				return
			}
			scene, err = strandCanvasScene(s.canvases, current)
			if err != nil {
				strandEditError(w, err)
				return
			}
		}
	}
	l := strandCanvasLink{b.ref, current.ID}
	next, err := l.attach(ctx, links, objects, b.manifest, author, current.Rev, scene)
	if err == nil {
		// Publish rechecks the caller, grants and exact project revision
		// under the writer lock and advances the reviewed task version.
		if err = ctx.Err(); err == nil {
			// A disconnected browser must not interrupt a journaled commit.
			writeCtx, cancel := strandWriteContext(ctx)
			defer cancel()
			err = client.Publish(writeCtx, a.Revision, b.ref, next)
		}
	}
	if err != nil {
		strandEditError(w, err)
		return
	}
	s.writeJSON(w, struct {
		strandCanvasLink
		Rev int64 `json:"rev"`
	}{l, current.Rev})
}

func (s *Server) strandCanvasDownload(w http.ResponseWriter, r *http.Request, ref strand.BeadRef, m artifact.Manifest, pins []strandCanvasPin) {
	q := r.URL.Query()
	for _, pin := range pins {
		l := strandCanvasLink{ref, pin.ID}
		path := l.scenePath(pin.Rev)
		if q.Get("path") != path || q.Get("oid") != pin.OID {
			continue
		}
		p := m.Artifacts[slices.IndexFunc(m.Artifacts, func(p artifact.Pointer) bool { return p.Path == path })]
		objects, err := storage.NewLocal(filepath.Join(s.cfg.DataDir, "strand-objects"))
		if err != nil {
			strandEditError(w, err)
			return
		}
		payloads, err := strandPayloads(objects)
		if err != nil {
			strandEditError(w, err)
			return
		}
		src, err := payloads.Get(r.Context(), p)
		if err != nil {
			strandEditError(w, err)
			return
		}
		defer src.Close()
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+pin.ID+"-"+filepath.Base(path)+`"`)
		_, _ = io.Copy(w, src)
		return
	}
	http.NotFound(w, r)
}
