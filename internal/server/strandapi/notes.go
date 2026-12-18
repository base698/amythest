package strandapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/notelinks"
)

const NotesPath = "/kanban/api/strand/notes"

type NotesVersion struct {
	Alias    string `json:"project"`
	Revision string `json:"revision"`
	ViewHash string `json:"view_hash,omitempty"`
}
type NotesRead struct {
	Catalog  *notelinks.Catalog
	Grants   notelinks.Grants
	Projects map[string]NotesVersion
	Revision string
}
type notesLoad func(access.Identity, bool, func() error, func(NotesRead) error) error

var errNotesQuery = errors.New("invalid Strand notes query")

// Do not hold a file lock while reading the client body or writing a response.
// Every request is checked again after acquiring the ledger and before commit.
func (s *Handler) NotesHandler(load notesLoad) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if s.cfg().AuthMode != "private" || s.kanbanAuth() == nil || load == nil {
			http.NotFound(w, r)
			return
		}
		cookies := r.CookiesNamed(kanbanSessionCookie)
		if len(r.Header.Values("Authorization")) > 0 || len(cookies) > 1 || len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		session, ok := s.verifiedKanbanSession(w, r, "view Strand links")
		if !ok {
			return
		}
		actor := access.User(session.User)
		write := r.Method == http.MethodPost
		if !write && r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || !singleStrandParams(q) {
			http.Error(w, "invalid link query", 400)
			return
		}
		var source notelinks.Ref
		if write {
			if len(r.Header.Values("X-CSRF-Token")) != 1 {
				http.Error(w, "invalid CSRF token", 403)
				return
			}
			if !s.requireKanbanSessionCSRF(w, r, "attach a message") {
				return
			}
			media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
				http.Error(w, "JSON required", 415)
				return
			}
			source = readStrandSource(http.MaxBytesReader(w, r.Body, 8192))
			if source.Kind != "work" && source.Kind != "message" {
				http.Error(w, "invalid attachment", 400)
				return
			}
		}
		if (write || q.Has("for_project")) && len(r.Header.Values("If-Match")) == 0 {
			http.Error(w, "snapshot required", http.StatusPreconditionRequired)
			return
		}
		check := func() error {
			if err := r.Context().Err(); err != nil {
				return err
			}
			current, err := s.kanbanAuth().Verify(cookies[0].Value, time.Now())
			if err != nil || actor == "" || current.User != session.User || current.CSRF != session.CSRF {
				return access.ErrUnauthenticated
			}
			return nil
		}
		var result any
		var tag string
		open := q.Get("open") == "1"
		err = load(actor, write, check, func(v NotesRead) error {
			if v.Catalog == nil || v.Revision == "" {
				return notelinks.ErrInvalid
			}
			// Bind the opaque precondition to this session and publication.
			mac := hmac.New(sha256.New, []byte(session.CSRF))
			mac.Write([]byte(v.Revision))
			tag = `"` + hex.EncodeToString(mac.Sum(nil)) + `"`
			if values := r.Header.Values("If-Match"); len(values) > 0 && (len(values) != 1 || values[0] != tag) {
				return errNotesStale
			}
			var err error
			// A plain search is the server's global search, as this user,
			// over the snapshot just loaded. The message picker (for_project)
			// keeps its project-scoped search.
			if !write && q.Has("q") && !q.Has("for_project") && s.Search != nil {
				for k := range q {
					switch k {
					case "q", "include_archived", "kind", "start_date", "end_date", "project", "limit", "offset":
					default:
						return errNotesQuery
					}
				}
				hits, err := s.Search(r, actor, v.Catalog.Records(v.Grants))
				if err != nil {
					return notelinks.ErrQuery
				}
				for i := range hits {
					hits[i].Excerpt = snippetHTML(hits[i].Excerpt)
				}
				result = hits
				return nil
			}
			result, err = v.Query(q, actor, source)
			return err
		})
		switch {
		case errors.Is(err, errNotesStale):
			http.Error(w, "snapshot changed", http.StatusConflict)
		case errors.Is(err, access.ErrUnauthenticated):
			http.Error(w, "sign in again", 401)
		case errors.Is(err, notelinks.ErrMissing):
			http.NotFound(w, r)
		case errors.Is(err, notelinks.ErrForbidden):
			http.Error(w, "attachment not allowed", 403)
		case errors.Is(err, errNotesQuery) || errors.Is(err, notelinks.ErrQuery):
			http.Error(w, "invalid link query", 400)
		case err != nil:
			http.Error(w, "links unavailable", 503)
		case write:
			w.WriteHeader(http.StatusNoContent)
		case open:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; frame-ancestors 'none'")
			_ = strandMessagePage.Execute(w, struct {
				Base string
				notelinks.Page
			}{s.base(), result.(notelinks.Page)})
		default:
			w.Header().Set("ETag", tag)
			s.writeJSON(w, result)
		}
	})
}

func (v NotesRead) Query(q url.Values, actor access.Identity, source notelinks.Ref) (any, error) {
	c, g := v.Catalog, v.Grants
	// The export-only workspace has no project_id. Resolve its exact
	// displayed projection against an independently pinned local binding.
	if q.Has("view_hash") {
		if source.Kind != "" || len(q) != 3 || !q.Has("project") || !q.Has("bead") {
			return nil, errNotesQuery
		}
		for id, p := range v.Projects {
			if p.Alias == q.Get("project") && slices.Contains(g.Projects[id], access.Read) {
				if p.ViewHash == "" || q.Get("view_hash") != p.ViewHash {
					return nil, errNotesStale
				}
				q = url.Values{"project_id": {id}, "bead": {q.Get("bead")}}
				break
			}
		}
		if q.Has("view_hash") {
			return nil, notelinks.ErrMissing
		}
	}
	if q.Has("project") || q.Has("revision") || source.Kind != "" {
		id := q.Get("project_id")
		expected, ok := v.Projects[id]
		if !ok || !slices.Contains(g.Projects[id], access.Read) {
			return nil, notelinks.ErrMissing
		}
		if !q.Has("bead") || q.Get("project") != expected.Alias || q.Get("revision") != expected.Revision {
			return nil, errNotesStale
		}
		q.Del("project")
		q.Del("revision")
	}
	if source.Kind != "" {
		dst := strandNotesRef(q)
		if dst.Kind != "bead" {
			return nil, errNotesQuery
		}
		return nil, c.Attach(g, actor, source, strand.BeadRef{Project: dst.Project, Bead: dst.Bead})
	}
	if q.Has("q") {
		for k := range q {
			switch k {
			case "q", "include_archived", "kind", "start_date", "end_date", "for_project":
			default:
				return nil, errNotesQuery
			}
		}
		if q.Has("for_project") {
			// A picker must only present messages owned by the target project.
			project := q.Get("for_project")
			if project == "" || q.Get("kind") != "message" || !slices.Contains(g.Projects[project], access.Edit) || !slices.Contains(g.Projects[project], access.Read) {
				return nil, errNotesQuery
			}
			for _, word := range strings.Fields(q.Get("q")) {
				if kind, ok := strings.CutPrefix(word, "type:"); ok && kind != "message" && kind != "work" {
					return nil, errNotesQuery
				}
			}
			g = messagePickerGrants(g, project)
		}
		hits, err := c.Search(g, q.Get("q"), index.SearchOptions{Kind: q.Get("kind"), IncludeArchived: parseBoolParam(q.Get("include_archived")), StartDate: q.Get("start_date"), EndDate: q.Get("end_date")})
		for i := range hits {
			hits[i].Excerpt = snippetHTML(hits[i].Excerpt)
		}
		return hits, err
	}
	if q.Has("card") && len(q) == 1 {
		it, ok := c.CardTarget(g, q.Get("card"))
		if !ok {
			return nil, notelinks.ErrMissing
		}
		return it, nil
	}
	open := q.Get("open") == "1"
	if open {
		q.Del("open")
	}
	version := q.Get("version")
	if q.Has("slug") && version != "" {
		q.Del("version")
	}
	ref := strandNotesRef(q)
	if ref.Kind == "" || open && ref.Kind != "message" && ref.Kind != "work" {
		return nil, errNotesQuery
	}
	p, err := c.Page(g, ref)
	if err == nil && version != "" && version != p.Version {
		return nil, errNotesStale
	}
	if err == nil && ref.Kind == "bead" {
		return struct {
			notelinks.Page
			NotesVersion
		}{p, v.Projects[ref.Project]}, nil
	}
	return p, err
}

func messagePickerGrants(g notelinks.Grants, project string) notelinks.Grants {
	allowed := map[notelinks.Ref][]access.Capability{}
	for r, caps := range g.Sources {
		if (r.Kind == "message" || r.Kind == "work") && g.Owners[r] == project && slices.Contains(caps, access.Edit) {
			allowed[r] = caps
		}
	}
	g.Sources = allowed
	return g
}

func singleStrandParams(q url.Values) bool {
	for _, v := range q {
		if len(v) != 1 || len(v[0]) > 1024 {
			return false
		}
	}
	return true
}

func strandNotesRef(q url.Values) notelinks.Ref {
	switch {
	case len(q) == 1 && q.Has("slug"):
		return notelinks.Note(q.Get("slug"))
	case len(q) == 2 && q.Has("project_id") && q.Has("bead"):
		return notelinks.Bead(strand.BeadRef{Project: q.Get("project_id"), Bead: q.Get("bead")})
	case len(q) == 2 && q.Has("run_id") && q.Has("key"):
		return notelinks.Work(q.Get("run_id"), q.Get("key"))
	case len(q) == 2 && q.Has("conversation") && q.Has("message"):
		return notelinks.Message(q.Get("conversation"), q.Get("message"))
	}
	return notelinks.Ref{}
}

// An attachment contains exactly two native source identifiers. Reading
// tokens preserves duplicate keys for the same checks as the query string.
func readStrandSource(r io.Reader) notelinks.Ref {
	dec := json.NewDecoder(r)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return notelinks.Ref{}
	}
	fields := url.Values{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return notelinks.Ref{}
		}
		v, err := dec.Token()
		key, isKey := k.(string)
		value, isValue := v.(string)
		if err != nil || !isKey || !isValue || strings.TrimSpace(value) == "" {
			return notelinks.Ref{}
		}
		fields.Add(key, value)
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') || !singleStrandParams(fields) {
		return notelinks.Ref{}
	}
	if _, err := dec.Token(); err != io.EOF {
		return notelinks.Ref{}
	}
	return strandNotesRef(fields)
}

// Work's run snapshot would disclose sibling documents. Render only this
// message and its authorized neighbours, with no provider URLs or raw HTML.
var strandMessagePage = template.Must(template.New("message").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Self.Title}}</title><link rel="stylesheet" href="{{.Base}}static/styles/main.css"></head>
<body><main class="center"><article class="note">
<a href="{{.Base}}">Notes</a><h1>{{.Self.Title}}</h1>
<pre>{{.Body}}</pre>
{{if .Forward}}<h2>Links</h2><ul>{{range .Forward}}<li><a href="{{$.Base}}{{.URL}}">{{.Title}}</a></li>{{end}}</ul>{{end}}
{{if .Backlinks}}<h2>Backlinks</h2><ul>{{range .Backlinks}}<li><a href="{{$.Base}}{{.URL}}">{{.Title}}</a></li>{{end}}</ul>{{end}}
</article></main></body></html>`))
