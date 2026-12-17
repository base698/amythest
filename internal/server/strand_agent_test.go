package server

import (
	"bytes"
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/remote"
)

func syncCredential(t *testing.T, f editFixture, action, id string, want int) (string, auth.Credential) {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"kind": "agent", "action": action, "id": id, "label": "temporary replica"})
	syncMust(t, err)
	r := httptest.NewRequest(http.MethodPost, "/api/auth/credentials", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	syncBrowser(f)(r)
	w := httptest.NewRecorder()
	f.server.handler.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s credential status %d, want %d", action, w.Code, want)
	}
	var out struct {
		Token      string
		Credential auth.Credential
	}
	if want == 200 && action != "revoke" {
		syncMust(t, json.Unmarshal(w.Body.Bytes(), &out))
		if out.Token == "" || out.Credential.Kind != "agent" || out.Credential.ClientID == "" || out.Credential.ID == "" {
			t.Fatal("missing agent credential")
		}
	}
	return out.Token, out.Credential
}

// Only GET and PATCH of the exact private sync endpoint may reach a
// configured project, and then only for the matching client and grants.
func TestStrandAgentAccess(t *testing.T) {
	f := newEditFixture(t)
	s := f.server
	s.handler = s.privateGuard(http.NotFoundHandler())
	syncCredential(t, f, "create", "", 400)
	if _, err := s.kanbanAuth.Register("test", "agent", time.Now()); err == nil {
		t.Fatal("agent device registration must be refused")
	}
	src := editSource(t.TempDir(), "demo")
	mountSyncFixture(t, f, src)
	settings := func() string {
		r := httptest.NewRequest("GET", "/settings/access", nil)
		syncBrowser(f)(r)
		w := httptest.NewRecorder()
		s.handler.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		return w.Body.String()
	}
	if !strings.Contains(settings(), `option value="agent"`) {
		t.Fatal("missing Strand sync option")
	}
	// Neither a missing cookie nor a missing CSRF token can issue secrets.
	noSession := f
	noSession.cookie = &http.Cookie{Name: kanbanSessionCookie, Value: "expired"}
	syncCredential(t, noSession, "create", "", 401)
	noCSRF := f
	noCSRF.csrf = ""
	syncCredential(t, noCSRF, "create", "", 403)
	token, c := syncCredential(t, f, "create", "", 200)
	if page := settings(); !strings.Contains(page, "client:"+c.ClientID) || strings.Contains(page, token) {
		t.Fatal("expected just the stable grant ID")
	}
	req := func(method, path string, extra func(*http.Request)) int {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		if extra != nil {
			extra(r)
		}
		w := httptest.NewRecorder()
		s.handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, path := range []string{"/mcp", "/api/auth/credentials", "/settings/access", "/api/notes", strandapi.EditsPath, strandapi.InboxPath, strandapi.ArtifactFilePath, strandapi.CanvasPath, remote.SyncPath + "/"} {
		if status := req("GET", path, nil); status != 403 {
			t.Fatalf("%s returned %d", path, status)
		}
	}
	for _, method := range []string{"POST", "HEAD", "DELETE", "PUT", "OPTIONS"} {
		if status := req(method, remote.SyncPath, nil); status != 403 {
			t.Fatalf("%s returned %d", method, status)
		}
	}
	for _, extra := range []func(*http.Request){syncBrowser(f), func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+token) }} {
		if req("GET", remote.SyncPath, extra) != 403 {
			t.Fatal("accepted mixed identities")
		}
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	syncRequest(t, s.handler, "demo", "", 403, bearer)
	src.Grants[access.Client(c.ClientID)] = []access.Capability{access.Read}
	mountSyncFixture(t, f, src)
	syncRequest(t, s.handler, "other", "", 403, bearer)
	syncRequest(t, s.handler, "demo", `{"id":"wg-a","revision":"r","title":"x"}`, 403, bearer)
	// With bd absent, a successful read grant reaches the store (503).
	// A lost grant would instead fail authorization (403).
	t.Setenv("PATH", t.TempDir())
	syncRequest(t, s.handler, "demo", "", 503, bearer)
	// An authorized request stops at validation of the malformed query.
	if req("GET", remote.SyncPath, nil) != 400 {
		t.Fatal("missing sync route")
	}
	replacement, next := syncCredential(t, f, "replace", c.ID, 200)
	if replacement == token || next.ClientID != c.ClientID || next.ID == c.ID {
		t.Fatal("unexpected rotation")
	}
	page := settings()
	if !strings.Contains(page, c.ID[:10]) || !strings.Contains(page, next.ID[:10]) {
		t.Fatal("rotation rows lack unique IDs")
	}
	syncRequest(t, s.handler, "demo", "", 503, bearer)
	s.strandSyncEnabled = false
	syncCredential(t, f, "replace", next.ID, 400)
	syncRequest(t, s.handler, "demo", "", 403, bearer)
	s.strandSyncEnabled = true
	syncCredential(t, f, "revoke", c.ID, 200)
	syncCredential(t, f, "replace", c.ID, 400)
	syncRequest(t, s.handler, "demo", "", 401, bearer)
	token = replacement
	syncRequest(t, s.handler, "demo", "", 503, bearer)
	if req("GET", remote.SyncPath, nil) != 400 {
		t.Fatal("revoked replacement")
	}
	syncCredential(t, f, "revoke", next.ID, 200)
	syncRequest(t, s.handler, "demo", "", 401, bearer)
	_, expired, err := s.kanbanAuth.CreateCredential("expired", "agent", time.Now().Add(-time.Hour), time.Minute)
	syncMust(t, err)
	syncCredential(t, f, "replace", expired.ID, 400)
}
