package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/store"
)

func TestThreeWay(t *testing.T) {
	base := Fields{"base", "description", "old", 2}
	local := Fields{"local", "description", "accepted", 0}
	seen := Fields{"server", "", "accepted", 2}
	p, next := differences("b", base, true, local, seen)
	if !slices.Equal(p.Conflicts, []string{"title"}) || !slices.Equal(p.Incoming, []string{"description"}) ||
		!slices.Equal(p.Outgoing, []string{"priority"}) || *p.push.Priority != 0 || *p.pull.Description != "" ||
		*p.takeServer.Title != "server" || p.keepLocal.Title != "server" || p.keepLocal.Description != "description" ||
		next.Title != "base" || next.Acceptance != "accepted" || next.Priority != 2 {
		t.Fatalf("%+v next=%+v", p, next)
	}
	unknown, _ := differences("b", Fields{}, false, local, seen)
	if unknown.Base != nil || len(unknown.Conflicts) != 3 || unknown.push.editable() || unknown.pull.editable() {
		t.Fatalf("unbased %+v", unknown)
	}
	same, base2 := differences("b", base, true, local, local)
	if same.push.editable() || same.pull.editable() || base2 != local {
		t.Fatal("retry did not converge")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientBoundaries(t *testing.T) {
	for _, bad := range []string{"http://sync.invalid", "https://name:secret@sync.invalid", "file:///data", "https://sync.invalid?token=secret", "https://sync.invalid/#secret", "http://localhost"} {
		if _, err := endpoint(bad, "p"); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("unsafe URL accepted or echoed %v", err)
		}
	}
	for _, good := range []string{"https://sync.invalid/base", "http://127.0.0.1:8020", "http://[::1]:8020"} {
		if _, err := endpoint(good, "p"); err != nil {
			t.Error(err)
		}
	}
	for _, tc := range []struct {
		code int
		body string
		want error
	}{
		{401, "", access.ErrUnauthenticated}, {403, "", access.ErrForbidden}, {409, "", store.ErrStale},
		{503, "", ErrUnavailable}, {307, "", ErrProtocol}, {200, `{"project_id":"other","revision":"a","actor":"a","beads":{}}`, store.ErrProject},
		{200, `{"project_id":"p","revision":"a","actor":"a","beads":{}}{}`, ErrProtocol},
		{200, `{"project_id":"p","revision":"a","actor":"a","beads":{"b":{"title":"t"}}}`, ErrProtocol},
	} {
		n := 0
		c := Client{Bearer: "made-up", Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			n++
			if r.URL.Path != "/base"+SyncPath || r.Header.Get("Authorization") != "Bearer made-up" || r.URL.Query().Get("project") != "p" || r.Header.Get("Cookie") != "" {
				t.Fatal("wrong request")
			}
			w := httptest.NewRecorder()
			w.Header().Set("Location", "https://other.invalid/stolen")
			w.WriteHeader(tc.code)
			w.WriteString(tc.body)
			return w.Result(), nil
		})}
		_, err := c.exchange(t.Context(), "https://sync.invalid/base", "p", nil)
		if !errors.Is(err, tc.want) || n != 1 {
			t.Errorf("%d: got %v (%d calls), want %v", tc.code, err, n, tc.want)
		}
	}
}

func TestStaleStopsAndCheckpointsPrefix(t *testing.T) {
	dir := t.TempDir()
	v := store.Snapshot{Graph: strand.Graph{ProjectID: "p", Nodes: []*strand.Node{
		{ID: "a", Title: "one"}, {ID: "b", Title: "two"}, {ID: "c", Title: "user", Status: "closed"},
	}}}
	b := Fields{Title: "base"}
	st := &state{Name: "origin", URL: "https://sync.invalid", Version: 1, Base: map[string]Fields{"a": b, "b": b, "c": b}, Other: otherFields(v),
		Server: View{ProjectID: "p", Revision: "r1", Actor: "client:one", Beads: map[string]Fields{"a": b, "b": b, "c": b}}}
	st.Other["c"] = "old"
	calls := 0
	c := Client{Bearer: "synthetic", Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		var edit Patch
		if err := json.NewDecoder(r.Body).Decode(&edit); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		if calls == 1 && edit.ID == "a" && edit.Revision == "r1" {
			json.NewEncoder(w).Encode(View{ProjectID: "p", Revision: "r2", Actor: "client:one", Beads: map[string]Fields{"a": {Title: "one"}, "b": b, "c": b}})
		} else if calls == 2 && edit.ID == "b" && edit.Revision == "r2" {
			w.WriteHeader(409)
		} else {
			t.Fatalf("unexpected patch %+v", edit)
		}
		return w.Result(), nil
	})}
	s := session{state: st, dir: dir, client: c, local: v}
	err := s.transfer(t.Context(), "push")
	if !errors.Is(err, store.ErrStale) || calls != 2 {
		t.Fatalf("%v after %d calls", err, calls)
	}
	saved, err := load(dir, "origin", "p")
	if err != nil {
		t.Fatal(err)
	}
	if saved.Base["a"].Title != "one" || saved.Base["b"].Title != "base" || saved.Server.Revision != "r2" {
		t.Fatalf("bad checkpoint: %+v", saved)
	}
	if _, err = load(dir, "origin", "other"); !errors.Is(err, store.ErrProject) {
		t.Fatal(err)
	}
	plans := saved.plans(v, false)
	if len(plans) != 2 || plans[1].Unsupported == "" {
		t.Fatal(plans)
	}
	data, err := os.ReadFile(filepath.Join(dir, "origin.json"))
	if err != nil || bytes.Contains(data, []byte("synthetic")) {
		t.Fatal("missing or unsafe checkpoint")
	}
}

func TestPatchBoundary(t *testing.T) {
	for _, body := range []string{
		`{"id":"b","title":"new"}`,
		`{"id":"b","revision":"r","title":"new","status":"closed"}`,
		`{"id":"b","revision":"r","priority":5}`,
		`{"id":"b","revision":"r","title":"new","actor":"owner"}`,
		`{"id":"b","revision":"r","title":"new"} {}`,
	} {
		var p Patch
		if decode(strings.NewReader(body), maxPatch, &p) == nil && p.valid() {
			t.Fatalf("unsafe patch: %s", body)
		}
	}
	r := httptest.NewRequest("GET", "/", http.NoBody)
	r.AddCookie(&http.Cookie{Name: "browser", Value: "good"})
	r.Header.Add("Authorization", "")
	r.Header.Add("Authorization", "Bearer duplicate")
	if got := (Server{SessionCookie: "browser"}).proof(r); got.Cookie != "" || got.Bearer != "" {
		t.Fatal("ambiguous credentials")
	}
	if err := decode(io.LimitReader(strings.NewReader("{} "), 3), 2, &Patch{}); err == nil {
		t.Fatal("limit ignored")
	}
}
