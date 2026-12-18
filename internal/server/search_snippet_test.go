package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/base698/amythest/internal/config"
)

func TestSnippetHTMLEscapesContentAndKeepsHighlights(t *testing.T) {
	in := "code \x02<img src=x onerror=alert(1)>\x03 rest"
	got := snippetHTML(in)
	want := "code <b>&lt;img src=x onerror=alert(1)&gt;</b> rest"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestRetiredCatalogIsNotMountedOrCreated(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Note.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	s, err := New(config.Config{Vault: root, DataDir: dataDir, BaseURL: "/", SiteName: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(filepath.Join(dataDir, "catalog.db")); !os.IsNotExist(err) {
		t.Fatalf("unexpected catalog file, stat returned %v", err)
	}
	for _, target := range []string{"/db", "/db/example"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status=%d want 404", target, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/db/query", nil)
	if _, pattern := s.mux.Handler(req); pattern != "" && pattern != "/" {
		t.Fatalf("unexpected query handler %q", pattern)
	}
}
