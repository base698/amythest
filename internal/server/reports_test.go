package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrivateReport(t *testing.T) {
	s := privateTestServer(t)
	request := func(method, path string, b []byte, c *http.Cookie, csrf string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		if c != nil {
			r.AddCookie(c)
		}
		r.Header.Set("X-CSRF-Token", csrf)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	login := request("POST", "/kanban/api/login", []byte(`{"username":"owner","password":"correct horse"}`), nil, "")
	var session map[string]string
	if err := json.Unmarshal(login.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	c := login.Result().Cookies()[0]
	data := []byte("<!doctype html><h1>Test</h1><script>document.title='OK'</script>")
	raw, _ := json.Marshal(map[string][]byte{"html": data})
	const endpoint = "/kanban/api/reports"
	if w := request("POST", endpoint, raw, c, ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	id := fmt.Sprintf("%x", sha256.Sum256(data))
	for range 2 {
		w := request("POST", endpoint, raw, c, session["csrf"])
		if w.Code != 200 || !strings.Contains(w.Body.String(), id) {
			t.Fatal(w.Code, w.Body)
		}
	}
	path := "/kanban/_report/" + id + ".html"
	if w := request("GET", path, nil, nil, ""); w.Code != 303 {
		t.Fatal(w.Code)
	}
	w := request("GET", path, nil, c, "")
	policy := w.Header().Get("Content-Security-Policy")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || !strings.Contains(policy, "sandbox allow-scripts") || strings.Contains(policy, "allow-same-origin") || !strings.Contains(policy, "connect-src 'none'") {
		t.Fatal(w.Code, w.Header().Get("Content-Type"), policy)
	}
	if w = request("GET", path+"x", nil, c, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
