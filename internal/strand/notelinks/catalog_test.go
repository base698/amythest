package notelinks

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/markdown"
	"github.com/base698/amythest/internal/messages"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/vault"
	"github.com/base698/amythest/internal/work"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func makeNotes(t *testing.T, s *Snapshot, files map[string]string) {
	t.Helper()
	root := t.TempDir()
	for path, text := range files {
		file := filepath.Join(root, path)
		check(t, os.MkdirAll(filepath.Dir(file), 0700))
		check(t, os.WriteFile(file, []byte(text), 0600))
	}
	v, err := vault.Scan(root)
	check(t, err)
	db, err := index.Open(t.TempDir())
	check(t, err)
	t.Cleanup(func() { db.Close() })
	check(t, db.Reconcile(v, markdown.New("/notes/")))
	s.Vault, s.SearchNotes, s.Files = v, db.SearchWithOptions, map[string][]byte{}
	for _, n := range v.Notes {
		s.Files[n.Path] = []byte(files[n.Path])
	}
}

var (
	issue = strand.BeadRef{Project: "verified", Bead: "wg-1"}
	other = strand.BeadRef{Project: "other", Bead: "wg-1"}
	chat  = Work("run", "lab:doc")
	inbox = Message("room/a", "lab:doc")
)

func fixture() (Snapshot, Grants) {
	s := Snapshot{
		Base: "/notes/", PublicURL: "https://fixture.invalid/notes/",
		Projects: []Project{
			{ID: "verified", View: "my view", Graph: strand.Graph{ProjectID: "verified", Nodes: []*strand.Node{
				{ID: "wg-1", Title: "Aurora", Description: "[[Plan#Notes]]", ExternalRef: "amythest:card:k_forged"},
				{ID: "wg-a", Workgraph: &strand.Workgraph{Archived: true}},
				{ID: "wg-b", Parent: "wg-a", Title: "Aurora branch"},
				{ID: "wg-done", Title: "Aurora done", Status: "closed"},
			}}},
			{ID: "other", View: "unrelated", Graph: strand.Graph{ProjectID: "other", Nodes: []*strand.Node{
				{ID: "wg-1", Title: "Aurora restricted", Description: "[[Plan]]"},
			}}},
		},
		Cards:       []Card{{"k_old", issue, false}, {"k_past", strand.BeadRef{Project: "verified", Bead: "wg-done"}, true}},
		Work:        []work.Document{{Key: chat.Key, Run: chat.Run, Kind: "chat", Title: "user", Body: "Aurora work-only", Created: "2026-01-12T10:00:00Z"}},
		Messages:    []messages.Message{{ID: inbox.Message, Conversation: inbox.Conversation, Body: "Aurora inbox-only", Sender: "Mira"}},
		Attachments: &Attachments{},
	}
	g := Grants{Projects: map[string][]access.Capability{"verified": {access.Read, access.Edit}},
		Sources: map[Ref][]access.Capability{Note("Plan"): {access.Read}, chat: {access.Read, access.Edit}, inbox: {access.Read, access.Edit}}}
	return s, g
}

func page(t *testing.T, c *Catalog, g Grants, r Ref) Page {
	t.Helper()
	p, err := c.Page(g, r)
	check(t, err)
	return p
}

func TestForwardBacklinksAndRename(t *testing.T) {
	s, g := fixture()
	const body = "[[Missing|same]] [[strand/verified/wg-1|same]] [[strand/other/wg-1|same]] [[strand/verified/wg-1]]\n" +
		"[[work/run/lab:doc]] [[message/room%2Fa/lab:doc]]\n" +
		"`[[strand/verified/wg-b]]` ![[strand/verified/wg-b]]\n\n```\n[[strand/verified/wg-b]]\n```"
	makeNotes(t, &s, map[string]string{"Plan.md": body})
	c, err := New(s)
	check(t, err)
	p := page(t, c, g, Note("Plan"))
	if len(p.Forward) != 3 || len(p.Backlinks) != 1 || p.Backlinks[0].Ref != Bead(issue) || len(p.Inline) != 4 || p.Wikilinks != 6 || p.Inline[0].Position != 1 || p.Inline[1].Position != 3 {
		t.Fatalf("%+v", p)
	}
	for _, src := range []Ref{Bead(issue), chat, inbox} {
		v := page(t, c, g, src)
		if len(v.Backlinks) != 1 || v.Backlinks[0].Ref != Note("Plan") {
			t.Fatalf("%+v", v)
		}
	}
	delete(g.Sources, chat)
	delete(g.Sources, inbox)
	p = page(t, c, g, Note("Plan"))
	raw, _ := json.Marshal(p)
	if len(p.Inline) != 2 || len(p.Forward) != 1 || strings.Contains(string(raw), "lab:doc") || strings.Contains(string(raw), "restricted") {
		t.Fatal(string(raw))
	}
	q, err := url.Parse(p.Inline[0].URL)
	check(t, err)
	if q.Path != "kanban/_strand" || q.Query().Get("project") != "my view" || q.Query().Get("bead") != "wg-1" {
		t.Fatal(q)
	}
	// Resolve the old note name via the native frontmatter alias. A view
	// rename must change only the local URL, not the canonical reference.
	makeNotes(t, &s, map[string]string{"New/Road map.md": "---\naliases: [Plan]\n---\n" + body})
	s.Projects[0].View = "new/view"
	s.Projects[0].Graph.Nodes[0].Title = "Retitled"
	g.Sources[Note("New/Road-map")] = []access.Capability{access.Read}
	c, err = New(s)
	check(t, err)
	p = page(t, c, g, Bead(issue))
	if len(p.Forward) != 1 || p.Forward[0].URL != "New/Road-map" || len(p.Backlinks) != 1 || p.Backlinks[0].URL != "New/Road-map" || p.Self.Title != "Retitled" || !strings.Contains(p.Self.URL, "new%2Fview") {
		t.Fatalf("%+v", p)
	}
	if _, err = c.Page(g, Note("Plan")); err != ErrMissing {
		t.Fatal("stale note", err)
	}
}

func TestLegacyTransferAndArchiveURLs(t *testing.T) {
	s, g := fixture()
	files := map[string]string{
		"Moved.md":   "[[kanban/old/board#^card-k_old|move]]",
		"Current.md": "[[kanban/new/board#^card-k_old]]",
		"URL.md":     "[Old](https://fixture.invalid/notes/kanban/old#card-k_old)",
		"Old.md":     "[[amythest:card:k_old]]",
		"Archive.md": "/notes/kanban/new/done#k_past",
		"Fake.md":    "[Wrong](https://elsewhere.invalid/notes/kanban/old#card-k_old) [[strand/my view/wg-1]] [[amythest:card:k_forged]]",
	}
	makeNotes(t, &s, files)
	for path := range files {
		g.Sources[Note(vault.Slugify(path))] = []access.Capability{access.Read}
	}
	c, err := New(s)
	check(t, err)
	for _, slug := range []string{"Moved", "Current", "URL", "Old"} {
		p := page(t, c, g, Note(slug))
		if len(p.Forward) != 1 || p.Forward[0].Ref != Bead(issue) {
			t.Fatalf("%s: %+v", slug, p)
		}
	}
	if p := page(t, c, g, Bead(issue)); len(p.Backlinks) != 4 {
		t.Fatalf("%+v", p)
	}
	if p := page(t, c, g, Note("Fake")); len(p.Forward) != 0 {
		t.Fatalf("%+v", p)
	}
	if p := page(t, c, g, Note("Archive")); len(p.Forward) != 1 || !p.Forward[0].Archived {
		t.Fatalf("%+v", p)
	}
	if target, ok := c.CardTarget(g, "k_old"); !ok || target.Ref != Bead(issue) {
		t.Fatal(target)
	}
	for _, id := range []string{"k_forged", "wg-1", "k_ol"} {
		if _, ok := c.CardTarget(g, id); ok {
			t.Fatal(id)
		}
	}
	s.Cards = append(s.Cards, Card{"k_old", other, false})
	if _, err := New(s); err == nil {
		t.Fatal("duplicate across projects")
	}
}

func TestHistoryAndAttachmentOwnership(t *testing.T) {
	s, g := fixture()
	h := history.New()
	s.History = h
	check(t, h.AddSession(history.Session{ID: "s", Collector: "lab", Agent: "test"}))
	check(t, h.Bind(s.Projects[0].Graph, history.Binding{ID: "b", Session: "s", By: "owner", Version: 1, Bead: issue}))
	check(t, h.AddRun(history.Run{ID: "run", Session: "s", Binding: "b"}))
	ev := history.Evidence{Kind: history.Message, ID: chat.Key, Run: chat.Run}
	check(t, h.AddEvidence(ev, true))
	check(t, h.File(s.Projects[1].Graph, history.Filing{Evidence: ev, By: "owner", Version: 1, Bead: other}))
	c, err := New(s)
	check(t, err)
	p := page(t, c, g, chat)
	if len(p.Forward) != 1 || p.Forward[0].Ref != Bead(issue) {
		t.Fatal(p)
	}
	if err = c.Attach(g, "user:a", inbox, other); err != ErrMissing {
		t.Fatal(err)
	}
	for _, bad := range []Ref{Work("wrong", chat.Key), Message("wrong", inbox.Message), Note("Plan")} {
		if err = c.Attach(g, "user:a", bad, issue); err == nil {
			t.Fatal(bad)
		}
	}
	g.Sources[inbox] = []access.Capability{access.Read}
	if err = c.Attach(g, "user:a", inbox, issue); err != ErrForbidden {
		t.Fatal(err)
	}
	g.Sources[inbox] = []access.Capability{access.Read, access.Edit}
	g.Projects[issue.Project] = []access.Capability{access.Read}
	if err = c.Attach(g, "user:a", inbox, issue); err != ErrForbidden {
		t.Fatal(err)
	}
	g.Projects[issue.Project] = []access.Capability{access.Read, access.Edit}
	check(t, c.Attach(g, "user:a", inbox, issue))
	check(t, c.Attach(g, "user:b", inbox, issue))
	check(t, c.Attach(g, "user:b", chat, issue))
	if s.Attachments.by[edge{inbox, Bead(issue)}] != "user:a" {
		t.Fatal("replay changed author")
	}
	// Rebuild from the same reference ledger without changing native data.
	c, err = New(s)
	check(t, err)
	p = page(t, c, g, Bead(issue))
	raw, _ := json.Marshal(p)
	if len(p.Backlinks) != 2 || strings.Contains(string(raw), "-only") || len(h.On(issue).Filed) != 0 || s.Messages[0].Handled {
		t.Fatal(string(raw))
	}
	if p = page(t, c, g, inbox); len(p.Forward) != 1 || p.Forward[0].Ref != Bead(issue) {
		t.Fatal(p)
	}
	delete(g.Sources, inbox)
	if _, err = c.Page(g, inbox); err != ErrMissing {
		t.Fatal(err)
	}
	if len(page(t, c, g, Bead(issue)).Backlinks) != 1 {
		t.Fatal("revoked message visible")
	}
	delete(g.Projects, issue.Project)
	if len(page(t, c, g, chat).Forward) != 0 {
		t.Fatal("revoked project visible")
	}
	if _, ok := c.CardTarget(g, "k_old"); ok {
		t.Fatal("old ID bypass")
	}
	g.Projects[other.Project] = []access.Capability{access.Read}
	if p = page(t, c, g, chat); len(p.Forward) != 1 || p.Forward[0].Ref != Bead(other) {
		t.Fatal(p)
	}
	// Same document key in the wrong run is not evidence.
	s.Work[0].Run = "wrong"
	c, err = New(s)
	check(t, err)
	g.Sources[Work("wrong", chat.Key)] = []access.Capability{access.Read}
	if len(page(t, c, g, Bead(other)).Backlinks) != 0 {
		t.Fatal("history matched by key only")
	}
}

func TestSearchVisibilityAndArchives(t *testing.T) {
	s, g := fixture()
	makeNotes(t, &s, map[string]string{"Plan.md": "Aurora checklist\n- [ ] Aurora test", "Archive/Then.md": "Aurora relic", "Hidden.md": "Aurora restricted"})
	g.Sources[Note("Archive/Then")] = []access.Capability{access.Read}
	s.Archived = map[Ref]bool{inbox: true}
	c, err := New(s)
	check(t, err)
	search := func(q string, archive bool) []Hit {
		t.Helper()
		hits, err := c.Search(g, q, index.SearchOptions{IncludeArchived: archive})
		check(t, err)
		again, err := c.Search(g, q, index.SearchOptions{IncludeArchived: archive})
		check(t, err)
		if !slices.Equal(hits, again) {
			t.Fatal("unstable")
		}
		b, _ := json.Marshal(hits)
		if strings.Contains(string(b), "restricted") {
			t.Fatal(string(b))
		}
		return hits
	}
	h := search("Aurora", false)
	if len(h) != 4 || h[0].Ref != Bead(issue) {
		t.Fatalf("%+v", h)
	}
	h = search("Aurora", true)
	if len(h) != 8 {
		t.Fatalf("%+v", h)
	}
	for i, v := range h {
		if v.Archived != (i >= 4) {
			t.Fatal(v)
		}
	}
	for q, n := range map[string]int{"type:message Aurora": 2, "type:work after:2026-01-13": 0, "type:note Aurora": 2, "k_old": 1, "amythest:card:k_past": 1, "type:card": 2, "type:bead Aurora": 3} {
		if got := search(q, true); len(got) != n {
			t.Fatalf("%s: %+v", q, got)
		}
	}
	if len(search("k_past", false)) != 0 {
		t.Fatal("archive leak")
	}
	if _, err = c.Search(g, "type:nope", index.SearchOptions{}); !errors.Is(err, ErrQuery) {
		t.Fatal(err)
	}
	if hits, err := c.Search(g, "Aurora", index.SearchOptions{Slugs: []string{}}); err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
	g = Grants{}
	if len(search("Aurora", true)) != 0 {
		t.Fatal("no grants")
	}
}

func TestRejectUnverifiedOrConflictingInputs(t *testing.T) {
	for _, breakIt := range []func(*Snapshot){
		func(s *Snapshot) { s.Projects[0].Graph.ProjectID = "" },
		func(s *Snapshot) { s.Projects[0].ID = "other" },
		func(s *Snapshot) { s.Projects[1].View = s.Projects[0].View },
		func(s *Snapshot) { s.Cards[0].Target.Bead = "missing" },
		func(s *Snapshot) { s.Work = append(s.Work, work.Document{Kind: "chat", Run: "other", Key: chat.Key}) },
		func(s *Snapshot) { s.Work[0].ArtifactID = "file" },
	} {
		s, _ := fixture()
		breakIt(&s)
		if _, err := New(s); err == nil {
			t.Fatal("accepted conflicting or unverified input")
		}
	}
}

func TestNativeBoardTransferPreservesReference(t *testing.T) {
	s, g := fixture()
	store := board.NewStore(t.TempDir(), func() time.Time { return time.Unix(1000, 0) })
	for _, name := range []string{"old", "new"} {
		_, err := store.CreateBoard(name)
		check(t, err)
	}
	card, err := store.CreateCard("old", board.CardInput{Title: "Generated", Status: board.Triage})
	check(t, err)
	makeNotes(t, &s, map[string]string{"Plan.md": "[[kanban/old/board#^card-" + card.ID + "|original]]"})
	s.Cards = []Card{{ID: card.ID, Target: issue}}
	before, err := New(s)
	check(t, err)
	first := page(t, before, g, Note("Plan"))
	if len(first.Inline) != 1 {
		t.Fatal(first)
	}
	moved, err := store.MoveCardToBoard("old", "new", card.ID, "fixture")
	check(t, err)
	s.Cards = []Card{{ID: moved.ID, Target: issue}}
	after, err := New(s)
	check(t, err)
	if p := page(t, after, g, Note("Plan")); !slices.Equal(first.Inline, p.Inline) || p.Forward[0].Ref != Bead(issue) {
		t.Fatal(p)
	}
	if p := page(t, after, g, Bead(issue)); len(p.Backlinks) != 1 || p.Backlinks[0].Slug != "Plan" {
		t.Fatal(p)
	}
	s.Files["Plan.md"] = []byte("stale bytes")
	if _, err = New(s); err != ErrInvalid {
		t.Fatal("stale note accepted")
	}
}

func TestConcurrentReplayAndRead(t *testing.T) {
	s, g := fixture()
	c, err := New(s)
	check(t, err)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if err := c.Attach(g, "user:test", chat, issue); err != nil {
				t.Error(err)
			}
			p, err := c.Page(g, Bead(issue))
			if err != nil || len(p.Backlinks) != 1 {
				t.Error(p, err)
			}
		})
	}
	wg.Wait()
}

func TestLateTargetAndNativeSearchScope(t *testing.T) {
	s, g := fixture()
	makeNotes(t, &s, map[string]string{
		"Plan.md":    "Follow [[strand/verified/wg-later|same]].",
		"Private.md": "Hidden result",
	})
	before, err := New(s)
	check(t, err)
	if p := page(t, before, g, Note("Plan")); len(p.Forward) != 0 || len(p.Inline) != 0 {
		t.Fatal(p)
	}
	// Adding a target requires no change to the original note or render cache.
	s.Projects[0].Graph.Nodes = append(s.Projects[0].Graph.Nodes, &strand.Node{ID: "wg-later", Title: "New result"})
	after, err := New(s)
	check(t, err)
	p := page(t, after, g, Note("Plan"))
	if len(p.Inline) != 1 || p.Inline[0].Label != "same" || len(p.Forward) != 1 || p.Forward[0].Bead != "wg-later" {
		t.Fatal(p)
	}
	back := page(t, after, g, p.Forward[0].Ref)
	if len(back.Backlinks) != 1 || back.Backlinks[0].Slug != "Plan" {
		t.Fatal(back)
	}
	for _, word := range []string{"work-only", "inbox-only", "New result"} {
		rows, err := s.SearchNotes(word, index.SearchOptions{IncludeArchived: true})
		check(t, err)
		if len(rows) > 0 {
			t.Fatalf("private data copied to Notes index: %+v", rows)
		}
	}
	// Check both the outbound scope and the defensive result filter.
	s.SearchNotes = func(q string, o index.SearchOptions) ([]index.SearchResult, error) {
		if !slices.Equal(o.Slugs, []string{"Plan"}) {
			t.Fatalf("wrong scope: %v", o.Slugs)
		}
		return []index.SearchResult{{Kind: "note", Slug: "Private", Title: "Hidden result"}}, nil
	}
	c, err := New(s)
	check(t, err)
	hits, err := c.Search(g, "result", index.SearchOptions{Limit: 1})
	check(t, err)
	if len(hits) != 1 || hits[0].Bead != "wg-later" {
		t.Fatal(hits)
	}
}
