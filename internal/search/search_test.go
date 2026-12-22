package search

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/strand/notelinks"
	"github.com/base698/amythest/internal/vault"
	"github.com/base698/amythest/internal/work"
)

func fixed(c ...Candidate) Source {
	return func(Query) ([]Candidate, error) { return c, nil }
}

func titles(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Title
	}
	return out
}

func TestTierOrder(t *testing.T) {
	// Each source lists its own best match first; the engine must still put
	// the exact ID, then file name, then title, then title words, then body.
	body := Candidate{Hit: Hit{Kind: "note", Title: "Long note", URL: "a"}, Content: true, Order: 0}
	words := Candidate{Hit: Hit{Kind: "note", Title: "Garmin workouts archive", URL: "b"}, Content: true, Order: 1}
	title := Candidate{Hit: Hit{Kind: "task", Title: "Garmin Workouts", URL: "c"}, Content: true, Order: 2}
	name := Candidate{Hit: Hit{Kind: "note", Title: "Workout plan", URL: "d"}, Filename: "Garmin Workouts.md", Order: 3}
	id := Candidate{Hit: Hit{Kind: "bead", Title: "Something else", URL: "e"}, IDs: []string{"garmin workouts"}, Order: 4}
	hits, err := Search("garmin workouts", Options{Limit: 10}, fixed(body, words, title, name, id))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(titles(hits), "|")
	want := "Something else|Workout plan|Garmin Workouts|Garmin workouts archive|Long note"
	if got != want {
		t.Fatalf("order\n got %s\nwant %s", got, want)
	}
	if hits[0].Match != MatchID || hits[1].Match != MatchFilename || hits[2].Match != MatchTitle || hits[3].Match != MatchTitleWords || hits[4].Match != MatchContent {
		t.Fatalf("match reasons: %+v", hits)
	}
}

func TestExactFilenameBeatsManyBodyMentions(t *testing.T) {
	var many []Candidate
	for i := range 30 {
		many = append(many, Candidate{Hit: Hit{Kind: "note", Title: "Mentions", URL: string(rune('a' + i))}, Content: true, Order: i})
	}
	file := Candidate{Hit: Hit{Kind: "file", Title: "field-review.html", URL: "assets/x/field-review.html"}, Filename: "field-review.html"}
	hits, err := Search("field-review.html", Options{}, fixed(many...), fixed(file))
	if err != nil || len(hits) != 10 || hits[0].URL != file.URL || hits[0].Match != MatchFilename {
		t.Fatalf("exact file name must be first: %v %+v", err, hits)
	}
	// The extension is optional.
	hits, _ = Search("Field-Review", Options{}, fixed(many...), fixed(file))
	if hits[0].URL != file.URL {
		t.Fatalf("stem match: %+v", hits[0])
	}
}

func TestPunctuatedIDIsExact(t *testing.T) {
	b := Candidate{Hit: Hit{Kind: "bead", Title: "Field review", URL: "kanban/_strand?bead=wg-2d55fa937b0912ea"}, IDs: []string{"wg-2d55fa937b0912ea"}}
	other := Candidate{Hit: Hit{Kind: "note", Title: "wg 2d55fa937b0912ea notes", URL: "n"}, Content: true}
	hits, _ := Search("WG-2d55fa937b0912ea", Options{}, fixed(other, b))
	if len(hits) != 2 || hits[0].Kind != "bead" || hits[0].Match != MatchID {
		t.Fatalf("%+v", hits)
	}
}

func TestArchivedDatesKindsAndPaging(t *testing.T) {
	live := Candidate{Hit: Hit{Kind: "note", Title: "plan a", URL: "a", Date: "2026-12-01"}, Content: true}
	old := Candidate{Hit: Hit{Kind: "note", Title: "plan b", URL: "b", Date: "2025-01-01", Archived: true}, Content: true}
	msg := Candidate{Hit: Hit{Kind: "message", Title: "plan c", URL: "c", Date: "2026-12-02"}, Content: true}
	src := func(q Query) ([]Candidate, error) {
		out := []Candidate{live, old}
		if q.Wants("message") {
			out = append(out, msg)
		}
		return out, nil
	}
	if hits, _ := Search("plan", Options{}, src); strings.Join(titles(hits), ",") != "plan a" {
		t.Fatalf("archived and messages are opt-in: %v", titles(hits))
	}
	if hits, _ := Search("plan", Options{IncludeArchived: true}, src); strings.Join(titles(hits), ",") != "plan a,plan b" {
		t.Fatalf("archived after live: %v", titles(hits))
	}
	if hits, _ := Search("plan type:message", Options{}, src); strings.Join(titles(hits), ",") != "plan c" {
		t.Fatalf("explicit message scope: %v", titles(hits))
	}
	if hits, _ := Search("plan after:2026-01-01", Options{IncludeArchived: true}, src); strings.Join(titles(hits), ",") != "plan a" {
		t.Fatalf("date filter: %v", titles(hits))
	}
	if hits, _ := Search("plan", Options{IncludeArchived: true, Limit: 1, Offset: 1}, src); strings.Join(titles(hits), ",") != "plan b" {
		t.Fatalf("paging: %v", titles(hits))
	}
	for _, bad := range []string{"plan type:nope", "plan after:yesterday", "after:2026-02-01 before:2026-01-01"} {
		if _, err := Search(bad, Options{}, src); !errors.Is(err, ErrQuery) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if hits, err := Search("   ", Options{}, src); err != nil || len(hits) != 0 {
		t.Fatalf("empty query: %v %v", hits, err)
	}
}

func TestDuplicateKeepsBestMatch(t *testing.T) {
	body := Candidate{Hit: Hit{Kind: "note", Title: "Plan", URL: "x"}, Content: true}
	name := Candidate{Hit: Hit{Kind: "note", Title: "Plan", URL: "x"}, Filename: "Plan.md"}
	hits, _ := Search("plan", Options{}, fixed(body), fixed(name))
	if len(hits) != 1 || hits[0].Match != MatchFilename {
		t.Fatalf("%+v", hits)
	}
}

func TestNameLookupThatMatchesNothingIsDropped(t *testing.T) {
	c := Candidate{Hit: Hit{Kind: "file", Title: "a.png", URL: "a"}, Filename: "a.png"}
	if hits, _ := Search("zebra", Options{}, fixed(c)); len(hits) != 0 {
		t.Fatalf("%+v", hits)
	}
}

func TestStrandSourceUsesOnlyGivenRecords(t *testing.T) {
	rec := func() ([]notelinks.Record, error) {
		return []notelinks.Record{
			{Item: notelinks.Item{Ref: notelinks.Ref{Kind: "bead", Project: "p1", Bead: "wg-1"}, Title: "Gait timing", URL: "kanban/_strand?bead=wg-1&project=Lab-Rover&view=board"}, ID: "wg-1", Aliases: []string{"k_old"}, Text: "tune the servo cadence"},
			{Item: notelinks.Item{Ref: notelinks.Ref{Kind: "message", Conversation: "c", Message: "m"}, Title: "Chat", URL: "m"}, ID: "m", Text: "servo"},
		}, nil
	}
	hits, err := Search("servo", Options{}, Strand(rec))
	if err != nil || len(hits) != 1 || hits[0].Bead != "wg-1" || hits[0].Project != "Lab-Rover" || hits[0].Match != MatchContent {
		t.Fatalf("%v %+v", err, hits)
	}
	if hits, _ := Search("k_old", Options{}, Strand(rec)); len(hits) != 1 || hits[0].Match != MatchID {
		t.Fatalf("legacy card alias: %+v", hits)
	}
	if hits, _ := Search("servo project:other", Options{}, Strand(rec)); len(hits) != 0 {
		t.Fatalf("project filter: %+v", hits)
	}
}

func TestWorkSource(t *testing.T) {
	src := Work(func(o work.SearchOptions) ([]work.SearchHit, error) {
		return []work.SearchHit{{Document: work.Document{Key: "k1", Kind: "artifact", Title: "out/field-review.html", Body: "report", Run: "r1", Created: "2026-12-17T10:00:00Z"}, Project: "Lab-Rover"}}, nil
	})
	hits, err := Search("field-review.html", Options{}, src)
	if err != nil || len(hits) != 1 || hits[0].Match != MatchFilename || hits[0].Run != "r1" || hits[0].WorkKind != "artifact" || hits[0].URL != "strand/focus?key=k1&run=r1" {
		t.Fatalf("%v %+v", err, hits)
	}
}

type fakeDB struct {
	rows []index.SearchResult
	docs map[string]index.SearchResult
}

func (f fakeDB) SearchWithOptions(q string, o index.SearchOptions) ([]index.SearchResult, error) {
	return f.rows, nil
}
func (f fakeDB) NoteDocs(slugs []string) (map[string]index.SearchResult, error) {
	out := map[string]index.SearchResult{}
	for _, s := range slugs {
		if d, ok := f.docs[s]; ok {
			out[s] = d
		}
	}
	return out, nil
}

func TestVaultSourceFindsNamesAndFiles(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Fitness/Garmin Workouts.md", "# Garmin Workouts\nplan")
	write("Long.md", "# Long\nGarmin Workouts mentioned")
	write("Assets/garmin-workouts.png", "png")
	v, err := vault.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	g, _ := v.BySlug(vault.Slugify("Fitness/Garmin Workouts.md"))
	l, _ := v.BySlug(vault.Slugify("Long.md"))
	db := fakeDB{
		rows: []index.SearchResult{{Slug: l.Slug, Title: "Long", Kind: "note", URL: "long", Excerpt: "Garmin Workouts mentioned"},
			{Slug: g.Slug, Title: "Do Garmin Workouts sync", Kind: "task", URL: "garmin"}},
		docs: map[string]index.SearchResult{g.Slug: {Slug: g.Slug, Title: "Garmin Workouts", Kind: "note", URL: "garmin", Date: "2026-12-13"}},
	}
	src := Vault{Vault: v, DB: db}.Source()
	hits, err := Search("Garmin Workouts.md", Options{}, src)
	if err != nil || len(hits) == 0 || hits[0].URL != "garmin" || hits[0].Kind != "note" || hits[0].Match != MatchFilename {
		t.Fatalf("%v %+v", err, hits)
	}
	hits, _ = Search("garmin-workouts", Options{}, src)
	if len(hits) == 0 || hits[0].Kind != "file" || hits[0].URL != "assets/Assets/garmin-workouts.png" {
		t.Fatalf("asset by name: %+v", hits)
	}
	// Restricted callers never see unlisted notes or vault files.
	hits, _ = Search("Garmin Workouts", Options{}, Vault{Vault: v, DB: fakeDB{docs: db.docs}, Slugs: map[string]bool{l.Slug: true}}.Source())
	for _, h := range hits {
		if h.Slug == g.Slug || h.Kind == "file" {
			t.Fatalf("restricted leak: %+v", h)
		}
	}
}
