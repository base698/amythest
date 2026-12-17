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

// Script the exact requests a push may send after a write gets a 403.
func TestRefusedWrites(t *testing.T) {
	base := Fields{Title: "base"}
	type reply struct {
		request string // the method, then the bead and revision of a PATCH
		code    int
		view    *View
	}
	seen := func(revision string, rows map[string]Fields) *View {
		v := &View{ProjectID: "p", Revision: revision, Actor: "client:one", Beads: map[string]Fields{"a": base, "b": base, "c": base}}
		for id, row := range rows {
			v.Beads[id] = row
		}
		return v
	}
	two, three := Fields{Title: "two"}, Fields{Title: "three"}
	for _, tc := range []struct {
		name      string
		script    []reply
		want      error
		freshness string
		applied   []string
		refused   []string
		pending   int
	}{
		{"continues from the fresh revision", []reply{
			{"PATCH a r1", 403, nil}, {"GET", 200, seen("r2", nil)},
			{"PATCH b r2", 200, seen("r3", map[string]Fields{"b": two})},
			{"PATCH c r3", 200, seen("r4", map[string]Fields{"b": two, "c": three})},
		}, ErrRefused, "live", []string{"b", "c"}, []string{"a"}, 1},
		{"reads again only once", []reply{
			{"PATCH a r1", 403, nil}, {"GET", 200, seen("r1", nil)}, {"PATCH b r1", 403, nil}, {"PATCH c r1", 403, nil},
		}, ErrRefused, "live", nil, []string{"a", "b", "c"}, 3},
		{"stops when the project is denied", []reply{
			{"PATCH a r1", 403, nil}, {"GET", 403, nil},
		}, access.ErrForbidden, "denied", nil, nil, 3},
		{"stops when the token is revoked", []reply{
			{"PATCH a r1", 403, nil}, {"GET", 401, nil},
		}, access.ErrUnauthenticated, "denied", nil, nil, 3},
		{"stops on a later stale guard", []reply{
			{"PATCH a r1", 403, nil}, {"GET", 200, seen("r1", nil)}, {"PATCH b r1", 409, nil},
		}, store.ErrStale, "stale", nil, []string{"a"}, 3},
		{"stops on a conflict in the fresh read", []reply{
			{"PATCH a r1", 403, nil}, {"GET", 200, seen("r2", map[string]Fields{"c": {Title: "theirs"}})},
		}, ErrConflict, "live", nil, []string{"a"}, 3},
		// The write landed, but its read-back was denied for a moment.
		{"accepts a committed edit", []reply{
			{"PATCH a r1", 403, nil}, {"GET", 200, seen("r2", map[string]Fields{"a": {Title: "one"}})},
			{"PATCH b r2", 200, seen("r3", map[string]Fields{"a": {Title: "one"}, "b": two})},
			{"PATCH c r3", 200, seen("r4", map[string]Fields{"a": {Title: "one"}, "b": two, "c": three})},
		}, nil, "live", []string{"b", "c"}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := store.Snapshot{Graph: strand.Graph{ProjectID: "p", Nodes: []*strand.Node{
				{ID: "a", Title: "one", Status: "open"}, {ID: "b", Title: "two", Status: "open"}, {ID: "c", Title: "three", Status: "open"},
			}}}
			st := &state{Name: "origin", URL: "https://sync.invalid", Version: 1, Other: otherFields(v), Server: *seen("r1", nil),
				Base: map[string]Fields{"a": base, "b": base, "c": base}}
			calls := 0
			c := Client{Bearer: "synthetic", Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				got := r.Method
				if r.Method == http.MethodPatch {
					var edit Patch
					if err := json.NewDecoder(r.Body).Decode(&edit); err != nil {
						t.Fatal(err)
					}
					got += " " + edit.ID + " " + edit.Revision
				}
				if calls == len(tc.script) || got != tc.script[calls].request {
					t.Fatalf("request %d: unexpected %s", calls, got)
				}
				next := tc.script[calls]
				calls++
				w := httptest.NewRecorder()
				w.WriteHeader(next.code)
				if next.view != nil {
					json.NewEncoder(w).Encode(next.view)
				} else {
					w.WriteString("server-only detail")
				}
				return w.Result(), nil
			})}
			dir := t.TempDir()
			s := session{state: st, dir: dir, client: c, local: v}
			err := s.transfer(t.Context(), "push")
			report := s.report("live")
			if tc.freshness != "live" {
				report, err = s.failed(err)
			}
			var refused []string
			for _, change := range report.Changes {
				if change.Refused != "" {
					refused = append(refused, change.ID)
				}
			}
			if !errors.Is(err, tc.want) || calls != len(tc.script) || report.Freshness != tc.freshness || len(report.Changes) != tc.pending ||
				!slices.Equal(report.Applied, tc.applied) || !slices.Equal(refused, tc.refused) {
				t.Fatalf("%v after %d requests: %+v", err, calls, report)
			}
			data, jsonErr := json.Marshal(report)
			if jsonErr != nil || bytes.Contains(data, []byte("server-only")) {
				t.Fatalf("%v: %s", jsonErr, data)
			}
			// The edit stays pending, so a later push tries it again.
			saved, loadErr := load(dir, "origin", "p")
			if tc.want == ErrRefused && (loadErr != nil || saved.Base["a"] != base || saved.Failure != "" || len(saved.plans(v, false)) != tc.pending) {
				t.Fatalf("refusal changed the saved base: %v %+v", loadErr, saved)
			}
		})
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
