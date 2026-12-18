package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStrandHome(t *testing.T) {
	s := &Server{}
	s.cfg.DataDir = t.TempDir()
	sign := withSessionCSRF(t, s)
	handle := s.strandHomeHandler()
	request := func(method, body, auth string, want int) strandHome {
		t.Helper()
		r := httptest.NewRequest(method, "/kanban/api/strand/home", strings.NewReader(body))
		if auth != "" {
			r = sign(r)
		}
		if auth == "no-csrf" {
			r.Header.Del("X-CSRF-Token")
		}
		if auth == "foreign" {
			r.Header.Set("Origin", "https://other.invalid")
		}
		if auth == "other" {
			session, ok := s.verifiedKanbanSession(httptest.NewRecorder(), r, "read")
			if !ok {
				t.Fatal("test session unavailable")
			}
			session.User = "another user"
			r = r.WithContext(withVerifiedSession(r.Context(), session))
		}
		w := httptest.NewRecorder()
		handle(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d (%s)", w.Code, want, w.Body.String())
		}
		var home strandHome
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &home); err != nil {
				t.Fatal(err)
			}
			if w.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatal("must not cache home")
			}
		}
		return home
	}
	const input = `{"revision":"new","areas":[{"name":"Study","items":[{"key":"report","title":"Write report","links":[{"note":"Research/Plan"},{"card":"k_one"},{"project":"A","bead":"wg-one"}]}]}],"pins":["report"]}`
	request("GET", "", "", 401)
	request("PUT", input, "no-csrf", 403)
	request("PUT", input, "foreign", 403)
	request("PUT", strings.Replace(input, "Research/Plan", "../Plan", 1), "valid", 400)
	for _, bad := range []string{"javascript:alert(1)", "//example.org", "https://user:pw@example.org"} {
		request("PUT", strings.Replace(input, `"note":"Research/Plan"`, `"url":"`+bad+`"`, 1), "valid", 400)
	}
	request("PUT", strings.Replace(input, "[\"report\"]", "[\"report\",\"report\"]", 1), "valid", 400)
	request("PUT", input+"{}", "valid", 400)
	if got := request("GET", "", "valid", 200); got.Revision != "new" {
		t.Fatal("unexpected initial preferences")
	}
	saved := request(http.MethodPut, input, "valid", 200)
	if saved.Revision == "new" || saved.Revision == "" {
		t.Fatal("missing revision")
	}
	request("PUT", input, "valid", 409)
	handle = s.strandHomeHandler()
	if got := request("GET", "", "valid", 200); len(got.Pins) != 1 || got.Areas[0].Items[0].Links[1].Card != "k_one" {
		t.Fatal("preferences lost")
	}
	if got := request("GET", "", "other", 200); got.Revision != "new" {
		t.Fatal("shared preferences")
	}
}
