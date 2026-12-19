package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/mcp"
	"github.com/base698/amythest/internal/strand/area"
)

func TestAreaSessionsAndRevisions(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := area.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{areas: c}
	sign := withSessionCSRF(t, s)
	check := func(method, body string, code int, modify func(*http.Request)) {
		t.Helper()
		req := sign(httptest.NewRequest(method, areaPath, strings.NewReader(body)))
		req.Header.Set("Content-Type", "application/json")
		if modify != nil {
			modify(req)
		}
		w := httptest.NewRecorder()
		s.handleAreas(w, req)
		if w.Code != code {
			t.Errorf("%s %d, want %d: %s", method, w.Code, code, w.Body.String())
		}
	}
	check("GET", "", 200, nil)
	check("GET", "", 404, func(r *http.Request) { r.URL.RawQuery = "watch=missing" })
	check("GET", "", 403, func(r *http.Request) { r.Header.Set("Authorization", "Bearer fake") })
	check("POST", "{}", 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	check("POST", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
	check("POST", "{}", 428, nil)
	check("POST", `{"action":"new","action":"edit"}`, 400, nil)
	check("POST", `{"action":"new","revision":"old"}`, 409, nil)
	if mcp.AreaHandler(c, "agent:test") == nil {
		t.Fatal("missing MCP handler")
	}
}
