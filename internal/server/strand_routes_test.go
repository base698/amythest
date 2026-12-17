package server

import (
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
)

func TestStrandRemoteRoutes(t *testing.T) {
	f, base, initial := handoffFixture(t)
	enc, _ := json.Marshal(map[string]any{"roots": []map[string]string{{"alias": "fixture", "root": "wg-root"}}, "source": f.src})
	t.Setenv("AMYTHEST_STRAND_LIBRARY", string(enc))
	t.Setenv("AMYTHEST_STRAND_EDITS", "")
	t.Setenv("AMYTHEST_STRAND_ENROLL", "")
	views := map[string]string{"fixture": f.view}
	l, err := f.server.strand().ResolveLibrary(views)
	if err != nil {
		t.Fatal(err)
	}
	f.server.mux = http.NewServeMux()
	f.server.strand().MountInbox(views, strandapi.InboxOptions{Library: l, Ceremony: &inboxPerson{asked: make(map[string]gates.Challenge)}})
	f.server.handler = f.server.privateGuard(f.server.mux)
	if err := base.ForRequest(l.Project.Authority, access.Proof{}).EnableGates(t.Context(), initial.Revision, nil); err != nil {
		t.Fatal(err)
	}
	read := func() strandapi.HandoffPanel {
		var panel strandapi.HandoffPanel
		if err := json.Unmarshal(f.call(t, "GET", strandapi.RoutesPath, nil, 200), &panel); err != nil {
			t.Fatal(err)
		}
		if len(panel.Routes) != 2 || !panel.CanConfirm || !panel.CanConfigure || panel.Revision == "" {
			t.Fatalf("bad panel %+v", panel)
		}
		return panel
	}
	panel := read()
	h := panel.Routes[0]
	if len(h.Tasks) != 1 || h.Tasks[0].ID != "wg-made" || !h.Editable {
		t.Fatal(h)
	}
	ask := strandapi.RoutesPath + "/confirm"
	body := strandapi.HandoffRequest{Revision: panel.Revision, ID: h.ID, Gate: "milestone", Beads: []string{"wg-solo"}}
	f.call(t, "POST", ask, body, 400)
	body.Beads = []string{"wg-made", "wg-made"}
	f.call(t, "POST", ask, body, 400)
	body.Beads = []string{"wg-made"}
	f.call(t, "POST", ask, body, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	f.call(t, "POST", ask, body, 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.example.invalid") })
	f.call(t, "POST", strandapi.RoutesPath, body, 400)
	var prompt struct{ Prompt string }
	if err := json.Unmarshal(f.call(t, "POST", ask, body, 200), &prompt); err != nil || prompt.Prompt == "" {
		t.Fatal("no prompt")
	}
	if read().Revision != panel.Revision {
		t.Fatal("prompt committed a change")
	}
	body.Response = prompt.Prompt
	forged := body
	forged.ID = panel.Routes[1].ID
	f.call(t, "POST", strandapi.RoutesPath, forged, 403)
	f.call(t, "POST", strandapi.RoutesPath, body, 200)
	f.call(t, "POST", strandapi.RoutesPath, body, 409)
	after := read()
	if after.Revision == panel.Revision || after.Routes[0].Gate != "milestone" || after.Routes[1].Gate != "approval" {
		t.Fatal(after)
	}
	saved, err := base.Read(t.Context())
	if err != nil || !strings.Contains(string(saved.Metadata["wg-root"]), "secret-metadata") {
		t.Fatal("lost metadata", err)
	}
	queue := string(f.call(t, "GET", strandapi.InboxPath, nil, 200))
	if strings.Contains(queue, `"bead":"`+h.Receiver+`"`) {
		t.Fatal("old rule still active")
	}
}

func TestStrandLibraryMixedCase(t *testing.T) {
	f := newInboxFixture(t, t.TempDir(), "sample")
	views := map[string]string{"Example A": f.view, "TEST-B": f.view}
	for i, roots := range [][]map[string]string{
		{{"alias": "Example A", "root": "one"}, {"alias": "TEST-B", "root": "two"}},
		{{"alias": "Example A", "root": "one"}, {"alias": "Example A", "root": "two"}},
		{{"alias": "Example A", "root": "one"}, {"alias": "TEST-B", "root": "one"}},
		{{"alias": "unknown", "root": "one"}},
	} {
		raw, _ := json.Marshal(map[string]any{"source": f.src, "roots": roots})
		t.Setenv("AMYTHEST_STRAND_LIBRARY", string(raw))
		l, err := f.server.strand().ResolveLibrary(views)
		if (i == 0) != (err == nil) || (i == 0 && l.Roots["Example A"] != "one") {
			t.Fatalf("example %d: %v", i, err)
		}
	}
}
