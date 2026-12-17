package server

import (
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/messages"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/notelinks"
	"github.com/base698/amythest/internal/work"
)

// No Server.New, live mounts, configured projects or machine credentials.
func TestStrandNotesPrivateJoin(t *testing.T) {
	manager, err := auth.OpenManager(filepath.Join(t.TempDir(), "auth.db"), "alice", "test-password", make([]byte, 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	s := &Server{cfg: config.Config{AuthMode: "private", BaseURL: "/notes/"}, kanbanAuth: manager}
	token, session, err := manager.NewSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const project = "verified"
	ref := strand.BeadRef{Project: project, Bead: "wg-1"}
	c, err := notelinks.New(notelinks.Snapshot{
		Projects: []notelinks.Project{{ID: project, View: "view", Graph: strand.Graph{ProjectID: project, Nodes: []*strand.Node{
			{ID: ref.Bead, Title: "Visible bead", Description: "[[message/c/m]]"},
			{ID: "old", Status: "archived", Title: "Visible archive"},
		}}}},
		Cards: []notelinks.Card{{ID: "k_old", Target: ref}},
		Work: []work.Document{
			{Run: "r", Key: "a:b", Kind: "chat", Title: "Alice", Body: "Visible transcript <script>alert(1)</script>"},
			{Run: "r", Key: "a:c", Kind: "chat", Title: "Secret sibling", Body: "Visible secret"},
		},
		Messages: []messages.Message{{Conversation: "c", ID: "m", Body: "Visible inbox", Sender: "Secret sender", SourceURL: "https://provider.invalid/private"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	source := notelinks.Work("r", "a:b")
	g := notelinks.Grants{Projects: map[string][]access.Capability{project: {access.Read, access.Edit}},
		Sources: map[notelinks.Ref][]access.Capability{source: {access.Read, access.Edit}}}
	loads := 0
	revokeBeforeReply := false
	handler := s.strand().NotesHandler(func(who access.Identity, write bool, check func() error, use func(strandapi.NotesRead) error) error {
		loads++
		if who != access.User("alice") {
			t.Fatal(who)
		}
		if err := use(strandapi.NotesRead{Catalog: c, Grants: g, Revision: "fixture", Projects: map[string]strandapi.NotesVersion{"verified": {Alias: "view", Revision: "rev"}}}); err != nil {
			return err
		}
		if revokeBeforeReply {
			if err := manager.RevokeSession(token); err != nil {
				t.Fatal(err)
			}
		}
		return check()
	})
	const bead = "?project_id=verified&bead=wg-1&project=view&revision=rev"
	const message = "?run_id=r&key=a%3Ab"
	const body = `{"run_id":"r","key":"a:b"}`
	var etag string
	request := func(method, query, data string) *http.Request {
		r := httptest.NewRequest(method, strandapi.NotesPath+query, strings.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		if etag != "" && method == "POST" {
			r.Header.Set("If-Match", etag)
		}
		r.Header.Set("X-CSRF-Token", session.CSRF)
		r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
		return r
	}
	call := func(r *http.Request, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if r.Method == "GET" && w.Code == 200 && w.Header().Get("ETag") != "" {
			etag = w.Header().Get("ETag")
		}
		raw := w.Body.String()
		if w.Code != status || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(strings.ToLower(raw), "secret") || strings.Contains(raw, "provider.invalid") {
			t.Fatalf("%s: %d %q", r.URL, w.Code, raw)
		}
		return raw
	}
	get := func(q string, status int) string { t.Helper(); return call(request("GET", q, ""), status) }
	s.cfg.AuthMode = "off"
	get(bead, 404)
	s.cfg.AuthMode = "private"
	call(httptest.NewRequest("GET", strandapi.NotesPath+bead, nil), 401)
	for _, k := range []string{"Authorization", "Origin", "Cookie"} {
		r := request("GET", bead, "")
		switch k {
		case "Authorization":
			r.Header.Set(k, "Bearer token")
		case "Origin":
			r.Header.Set(k, "https://wrong.invalid")
		case "Cookie":
			r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
		}
		call(r, 403)
	}
	call(request("PUT", bead, ""), 405)
	for _, csrf := range []string{"", "wrong", session.CSRF} {
		r := request("POST", bead, body)
		if csrf == "" {
			r.Header.Del("X-CSRF-Token")
		} else if csrf == session.CSRF {
			r.Header.Add("X-CSRF-Token", csrf)
		} else {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		call(r, 403)
	}
	if loads != 0 {
		t.Fatal("unauthenticated source read")
	}
	for _, q := range []string{bead + "&bead=wg-1", bead + "&slug=Plan", "?q=a&owner=alice", "?card=k_old&card=k_other", "?q=type:bad", "?q=%zz"} {
		get(q, 400)
	}
	for _, q := range []string{"?project_id=view&bead=wg-1", "?project_id=other&bead=wg-1", "?conversation=c&message=m&open=1", "?run_id=r&key=a:c", "?card=missing"} {
		get(q, 404)
	}
	get(bead, 200)
	for _, bad := range []string{body + body, `{"key":"a:c","key":"a:b","run_id":"r"}`, `{"owner":"alice","key":"a:b","run_id":"r"}`, `{"key":"a:b","run_id":"r","body":"overwrite"}`, `{"slug":"Plan"}`, strings.Repeat(" ", 8200) + body} {
		call(request("POST", bead, bad), 400)
	}
	call(request("POST", bead, `{"conversation":"c","message":"m"}`), 404)
	call(request("POST", bead, `{"run_id":"wrong","key":"a:b"}`), 404)
	if got := get(bead, 200); !strings.Contains(got, `"backlinks":[]`) || !strings.Contains(got, `"forward":[]`) {
		t.Fatal(got)
	}
	g.Sources[source] = []access.Capability{access.Read}
	call(request("POST", bead, body), 403)
	g.Sources[source] = []access.Capability{access.Read, access.Edit}
	for range 2 {
		call(request("POST", bead, body), 204)
	}
	if got := get(bead, 200); strings.Count(got, "Alice") != 1 || strings.Contains(got, "transcript") {
		t.Fatal(got)
	}
	if got := get(message, 200); !strings.Contains(got, "Visible bead") {
		t.Fatal(got)
	}
	if got := get(message+"&open=1", 200); strings.Contains(got, "<script>") || !strings.Contains(got, "&lt;script&gt;") || !strings.Contains(got, `href="/notes/kanban/_strand?bead=wg-1&amp;project=view&amp;view=board"`) {
		t.Fatal(got)
	}
	if got := get("?card=k_old", 200); !strings.Contains(got, `"project_id":"verified"`) {
		t.Fatal(got)
	}
	for suffix, n := range map[string]int{"": 2, "&include_archived=1": 3} {
		var hits []notelinks.Hit
		if err := json.Unmarshal([]byte(get("?q=Visible"+suffix, 200)), &hits); err != nil || len(hits) != n {
			t.Fatal(hits, err)
		}
		for _, h := range hits {
			if h.Kind == "work" && !strings.Contains(h.Excerpt, "&lt;script&gt;") {
				t.Fatal(h)
			}
		}
	}
	delete(g.Sources, source)
	get(message+"&open=1", 404)
	if got := get(bead, 200); strings.Contains(got, "Alice") {
		t.Fatal(got)
	}
	delete(g.Projects, project)
	get(bead, 404)
	get("?card=k_old", 404)
	if got := get("?q=Visible&include_archived=1", 200); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
	// Revoke after a successful lookup but before the response is released.
	g.Projects[project] = []access.Capability{access.Read}
	revokeBeforeReply = true
	if got := get(bead, 401); strings.Contains(got, "Visible bead") {
		t.Fatal("revoked session received prepared data")
	}
	get(bead, 401)
}

func TestStrandNotesPublication(t *testing.T) {
	acl := `"grants":{"user:Alice":["read"]}`
	base := `{"project_id":"p","revision":"v","snapshot_sha256":"` + strings.Repeat("a", 64) + `",` + acl + `}`
	if !strandapi.DecodeNotesPublication([]byte(base), new(strandapi.NotesPublication)) {
		t.Fatal("case-sensitive browser identity lost")
	}
	for _, invalid := range []string{
		strings.Replace(base, acl, acl+","+acl, 1),
		strings.Replace(base, acl, acl+`,"Grants":{"user:Alice":["edit"]}`, 1),
		strings.Replace(base, "user:Alice", "user:*", 1),
		strings.Replace(base, "user:Alice", "client:agent", 1),
		strings.Replace(base, "read", "review", 1),
		base + base,
	} {
		if strandapi.DecodeNotesPublication([]byte(invalid), new(strandapi.NotesPublication)) {
			t.Fatal("accepted malformed grant")
		}
	}
	if _, err := strandapi.NotesGraph([]byte(`{"id":"wg-1","project_id":"other"}`), "p"); err == nil {
		t.Fatal("foreign project accepted")
	}
}
