package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/notelinks"
)

// Real mux, private middleware, persistent sessions, native Markdown renderer,
// FTS index and durable attachments. Never bind a port or read a user vault.
func TestStrandNotesIntegration(t *testing.T) {
	for _, name := range []string{"KANBAN_USERNAME", "KANBAN_PASSWORD", "KANBAN_SESSION_SECRET", "AMYTHEST_STRAND_SNAPSHOT", "AMYTHEST_STRAND_PAIRING", "AMYTHEST_STRAND_HISTORY", "AMYTHEST_STRAND_ARTIFACTS", "AMYTHEST_STRAND_EDITS", "AMYTHEST_STRAND_NOTES"} {
		t.Setenv(name, "")
	}
	t.Setenv("KANBAN_ROOT", t.TempDir())
	t.Setenv("AMYTHEST_USERNAME", "alice")
	t.Setenv("AMYTHEST_PASSWORD", "synthetic-password")
	t.Setenv("AMYTHEST_SESSION_SECRET", strings.Repeat("a", 32))
	cfg := config.Config{AuthMode: "private", Vault: t.TempDir(), DataDir: t.TempDir(), BaseURL: "/notes/", AuthPublicURL: "https://fixture.invalid/notes"}
	note := filepath.Join(cfg.Vault, "Plan.md")
	other := filepath.Join(cfg.Vault, "Hidden.md")
	dir := t.TempDir()
	view := filepath.Join(dir, "snapshot.jsonl")
	views, _ := json.Marshal(map[string]string{"desk": view})
	t.Setenv("AMYTHEST_STRAND_VIEWS", string(views))
	publication := filepath.Join(dir, "publication.json")
	ledger := filepath.Join(cfg.DataDir, "strand-notes", "attachments.json")
	write := func(path, text string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	const body = "Visible note [[strand/verified/wg-1|Launch]] [[kanban/before/board#^card-k_old|Old]]"
	const snapshot = `{"id":"wg-1","title":"Visible bead","description":"[[Plan]] [[Hidden]]"}
{"id":"wg-2","title":"Past milestone","metadata":{"workgraph":{"archived":{"session":"private-secret"}}}}
{"id":"wg-3","title":"Past delivery","metadata":"{\"workgraph\":{\"archived\":true}}"}`
	const grants = `{"user:alice":["read","edit"]}`
	const readonly = `{"user:alice":["read"]}`
	const noGrant = `{"user:bob":["read","edit"]}`
	noteHash := write(note, body)
	// Hidden is outside the publication, so it has no Strand links, but the
	// owner can open it, so the global search lists it like /api/search.
	hiddenHash := write(other, "Visible owner-only note")
	viewHash := write(view, snapshot)
	publish := func(project, source string) string {
		data := `{"project_id":"verified","snapshot_sha256":"` + viewHash + `","revision":"r7","grants":` + project + `,
		"notes":[{"path":"Plan.md","sha256":"` + noteHash + `","grants":` + readonly + `},
		{"path":"Hidden.md","sha256":"` + hiddenHash + `","grants":` + noGrant + `}],
		"cards":[{"id":"k_old","target":{"project_id":"verified","bead":"wg-1"}}],
		"work":[{"document":{"key":"lab:d","run_id":"run","kind":"chat","title":"User","body":"Visible Work text"},"grants":` + source + `},
		{"document":{"key":"lab:other","run_id":"run","kind":"chat","title":"private-secret","body":"Visible private-secret"},"grants":` + noGrant + `}],
		"messages":[{"message":{"id":"m","conversation":"room","sender":"A","body":"Visible inbox text"},"grants":` + grants + `}]}`
		digest := write(publication, data)
		pins, _ := json.Marshal(map[string]strandapi.NotesPin{"desk": {ProjectID: "verified", Path: publication, SHA256: digest}})
		t.Setenv("AMYTHEST_STRAND_NOTES", string(pins))
		return data
	}
	var s *Server
	var token, csrf string
	t.Cleanup(func() {
		if s != nil {
			s.Close()
		}
	})
	start := func() {
		t.Helper()
		if s != nil {
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		s, err = New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if token == "" {
			key, session, err := s.kanbanAuth.NewSession(time.Now())
			if err != nil {
				t.Fatal(err)
			}
			token, csrf = key, session.CSRF
		}
	}
	call := func(path, data, tag string, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if data != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(data))
		r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		if tag != "" {
			r.Header.Set("If-Match", tag)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != status || strings.Contains(w.Body.String(), "private-secret") {
			t.Fatalf("%s: got %d, want %d: %s", path, w.Code, status, w.Body)
		}
		return w
	}
	const bead = strandapi.NotesPath + "?project=desk&project_id=verified&bead=wg-1&revision=r7"
	const source = `{"key":"lab:d","run_id":"run"}`
	const msg = `{"conversation":"room","message":"m"}`
	const doc = strandapi.NotesPath + "?run_id=run&key=lab:d"
	const search = strandapi.NotesPath + "?q=Visible"
	start()
	if strings.Contains(call("/Plan", "", "", 200).Body.String(), "data-strand-version") {
		t.Fatal("enabled without opt-in")
	}
	call(bead, "", "", 404)
	raw := publish(grants, grants)
	start()
	html := call("/Plan", "", "", 200).Body.String()
	if !strings.Contains(html, `data-strand-version="`+noteHash+`"`) || !strings.Contains(html, `class="internal broken">Launch`) {
		t.Fatal(html)
	}
	var page notelinks.Page
	resp := call(strandapi.NotesPath+"?slug=Plan&version="+noteHash, "", "", 200)
	if err := json.Unmarshal(resp.Body.Bytes(), &page); err != nil || page.Version != noteHash || len(page.Forward) != 1 || len(page.Backlinks) != 1 || len(page.Inline) != 2 || page.Inline[0].URL != page.Inline[1].URL {
		t.Fatal(page, err)
	}
	call(strandapi.NotesPath+"?slug=Hidden", "", "", 404)
	call(strandapi.NotesPath+"?slug=Plan&version=stale", "", "", 409)
	call(strings.Replace(bead, "revision=r7", "revision=r6", 1), "", "", 409)
	call(strings.Replace(bead, "project=desk", "project=wrong", 1), "", "", 409)
	// The unmodified export-only board response carries no project ID.
	// Its complete displayed projection must match the private pin.
	projectJSON := call("/kanban/api/strand?project=desk", "", "", 200).Body.Bytes()
	sum := sha256.Sum256(projectJSON)
	lookup := strandapi.NotesPath + "?project=desk&bead=wg-1&view_hash="
	call(lookup+"wrong", "", "", 409)
	bound := call(lookup+hex.EncodeToString(sum[:]), "", "", 200)
	if got := bound.Body.String(); !strings.Contains(got, `"project_id":"verified"`) || !strings.Contains(got, `"revision":"r7"`) {
		t.Fatal(got)
	}
	past := strandapi.NotesPath + "?q=Past"
	if got := call(past, "", "", 200).Body.String(); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
	if got := call(past+"&include_archived=1", "", "", 200).Body.String(); strings.Count(got, `"archived":true`) != 2 || strings.Contains(got, `"can_attach":true`) {
		t.Fatal(got)
	}
	resp = call(bead, "", "", 200)
	if !strings.Contains(resp.Body.String(), `"slug":"Plan"`) || strings.Contains(resp.Body.String(), `"slug":"Hidden"`) {
		t.Fatal(resp.Body)
	}
	tag := resp.Header().Get("ETag")
	if tag == "" || resp.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal(resp.Header())
	}
	// A plain search is the global search: the same results as /api/search
	// for this user. Messages need an explicit kind.
	got := call(search, "", tag, 200).Body.String()
	if !strings.Contains(got, "Visible Work") || strings.Contains(got, "Visible inbox") || !strings.Contains(got, `"slug":"Plan"`) || !strings.Contains(got, `"slug":"Hidden"`) {
		t.Fatal(got)
	}
	if !strings.Contains(call(search+"&kind=message", "", tag, 200).Body.String(), "Visible inbox") {
		t.Fatal("messages by kind")
	}
	global := httptest.NewRequest("GET", "/api/search?q=Visible", nil)
	global.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, global)
	if rec.Code != 200 || rec.Body.String() != got {
		t.Fatalf("/api/search differs from the Strand search:\n%s\n%s", rec.Body, got)
	}
	if got := call(search+"&kind=message&for_project=verified", "", tag, 200).Body.String(); strings.Contains(got, "Plan") || !strings.Contains(got, "Visible inbox") {
		t.Fatal(got)
	}
	call(search+"&kind=message&for_project=verified", "", "", 428)
	call(search+"+type:bead&kind=message&for_project=verified", "", tag, 400)
	call(bead, source, "", 428)
	call(bead, source, `"stale"`, 409)
	saved := csrf
	csrf = "wrong"
	call(bead, source, tag, 403)
	csrf = saved
	call(bead, `{"run_id":"run","key":"lab:other"}`, tag, 404)
	call(bead, source, tag, 204)
	call(bead, msg, tag, 409)
	call(search, "", tag, 409)
	if got := call(doc, "", "", 200).Body.String(); !strings.Contains(got, "Visible bead") {
		t.Fatal(got)
	}
	start()
	resp = call(bead, "", "", 200)
	if !strings.Contains(resp.Body.String(), `"key":"lab:d"`) {
		t.Fatal("association lost after restart", resp.Body)
	}
	tag = resp.Header().Get("ETag")
	call(bead, source, tag, 204)
	call(bead, msg, tag, 204)
	st, err := os.Stat(ledger)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	links, err := os.ReadFile(ledger)
	if err != nil || strings.Contains(string(links), "Visible") || strings.Count(string(links), "user:alice") != 2 {
		t.Fatal(string(links), err)
	}
	tag = call(bead, "", "", 200).Header().Get("ETag")
	for _, test := range []struct{ file, original string }{{view, snapshot}, {note, body}, {publication, raw}} {
		write(test.file, test.original+" ")
		call(bead, "", "", 409)
		call(bead, source, tag, 409)
		write(test.file, test.original)
	}
	publish(grants, readonly)
	start()
	tag = call(bead, "", "", 200).Header().Get("ETag")
	call(bead, source, tag, 403)
	publish(grants, noGrant)
	start()
	call(doc, "", "", 404)
	if got := call(bead, "", "", 200).Body.String(); strings.Contains(got, "lab:d") || !strings.Contains(got, `"message":"m"`) {
		t.Fatal(got)
	}
	publish(noGrant, grants)
	start()
	call(bead, "", "", 404)
	call(doc, "", "", 404)
	// Without the publication grant no published Work or message is found.
	// The bead still is, because the administrator's view allowlist lets
	// this user open the whole project, as the Strand page does.
	call("/kanban/api/strand?project=desk", "", "", 200)
	if got := call(search, "", "", 200).Body.String(); strings.Contains(got, `"kind":"work"`) || strings.Contains(got, "inbox") || !strings.Contains(got, "Visible bead") || !strings.Contains(got, `"slug":"Plan"`) {
		t.Fatal(got)
	}
	// Enrollment can narrow the publication. No live store is opened.
	publish(grants, grants)
	enrollment := strandapi.EditSource{
		Repo: t.TempDir(), ProjectID: "verified", KeyHex: strings.Repeat("ab", 32),
		Grants: map[access.Identity][]access.Capability{"user:alice": {access.Read}},
	}
	setEnrollment := func(alias string) {
		data, err := json.Marshal(map[string]strandapi.EditSource{alias: enrollment})
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("AMYTHEST_STRAND_EDITS", string(data))
		start()
	}
	setEnrollment("desk")
	resp = call(bead, "", "", 200)
	if strings.Contains(resp.Body.String(), `"can_attach":true`) {
		t.Fatal("publication expanded project grants")
	}
	call(bead, source, resp.Header().Get("ETag"), 403)
	call(lookup+hex.EncodeToString(sum[:]), "", "", 409)
	aliases, _ := json.Marshal(map[string]string{"desk": view, "other": view})
	t.Setenv("AMYTHEST_STRAND_VIEWS", string(aliases))
	setEnrollment("other")
	if strings.Contains(call("/Plan", "", "", 200).Body.String(), "data-strand-version") {
		t.Fatal("alternate alias bypassed enrollment")
	}
	call(bead, "", "", 404)
	setEnrollment("desk")
	if err := s.kanbanAuth.RevokeSession(token); err != nil {
		t.Fatal(err)
	}
	call(bead, "", "", 401)
}
