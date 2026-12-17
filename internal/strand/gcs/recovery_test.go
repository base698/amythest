package gcs

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
)

const css = "body{color:navy}"

// publish writes a page with a shared stylesheet and returns its revision.
func publish(t *testing.T, s storage.Store, html string) Revision {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, map[string]string{"index.html": html, "review.css": css, "copy.css": css})
	m := artifact.Manifest{Version: artifact.Version, Bead: "review-1", Inputs: []string{"index.html"}}
	for _, name := range []string{"index.html", "review.css", "copy.css"} {
		p, err := artifact.Capture(dir, name, "ada")
		if err != nil {
			t.Fatal(err)
		}
		m.Artifacts = append(m.Artifacts, p)
	}
	m.Artifacts[0].Assets = []string{"review.css"}
	p, err := Publish(t.Context(), s, dir, m, "ada")
	if err != nil {
		t.Fatal(err)
	}
	return Revision{Manifest: p}
}

func checkRevision(t *testing.T, s storage.Store, r Revision, html string) {
	t.Helper()
	m, err := Resolve(t.Context(), s, r.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	checkRead(t, s, m.Artifacts[0], html)
	checkRead(t, s, m.Artifacts[1], css)
}

func TestIsolatedRestore(t *testing.T) {
	ctx, primary, backup := t.Context(), newBucket(t, "primary"), newBucket(t, "backup")
	writer := open(t, primary)
	old, current := publish(t, writer, "<p>one"), publish(t, writer, "<p>two")
	old.Superseded = day0.Add(day)
	saved, err := json.Marshal([]Revision{old, current})
	if err != nil {
		t.Fatal(err)
	}

	// The superseded revision resolves from the bucket with a new cache.
	checkRevision(t, open(t, primary), old, "<p>one")

	if err := Copy(ctx, open(t, primary), open(t, backup), []Revision{old, current}); err != nil {
		t.Fatal(err)
	}
	creates := backup.creates
	if err := Copy(ctx, open(t, primary), open(t, backup), []Revision{old, current}); err != nil || backup.creates != creates {
		t.Fatalf("repeated backup made %d creates, %v", backup.creates-creates, err)
	}

	// Lose the primary and every cache. Only the backup and the list remain.
	clear(primary.objects)
	primary.fault = "offline"
	primaryRequests := primary.requests
	var revisions []Revision
	if err := json.Unmarshal(saved, &revisions); err != nil {
		t.Fatal(err)
	}
	disk, _ := local(t)
	fresh := newBucket(t, "restored")
	for _, dst := range []storage.Store{disk, open(t, fresh)} {
		if err := Copy(ctx, open(t, backup), dst, revisions); err != nil {
			t.Fatal(err)
		}
	}
	backup.fault = "offline"
	for _, dst := range []storage.Store{disk, open(t, fresh)} {
		checkRevision(t, dst, revisions[0], "<p>one")
		checkRevision(t, dst, revisions[1], "<p>two")
	}
	if primary.requests != primaryRequests {
		t.Fatal("restore contacted the primary")
	}
}

func TestRestoreReportsLostObjects(t *testing.T) {
	ctx, backup := t.Context(), newBucket(t, "backup")
	s := open(t, backup)
	a, b := publish(t, s, "<p>one"), publish(t, s, "<p>two")
	page := pin(t, "<p>one")
	for _, damage := range []string{"", "<p>bad"} {
		if damage == "" {
			delete(backup.objects, key(page))
		} else {
			backup.set(page, damage)
		}
		// s still has the page cached. The copy must check the bucket anyway.
		dst, _ := local(t)
		err := Copy(ctx, s, dst, []Revision{a, b})
		if !gone(err) || !strings.Contains(err.Error(), a.Manifest.OID) || strings.Contains(err.Error(), b.Manifest.OID) {
			t.Fatalf("damage %q: Copy = %v", damage, err)
		}
		checkRevision(t, dst, b, "<p>two")
		if ok, err := dst.Has(ctx, a.Manifest); ok || err != nil {
			t.Fatalf("restored an incomplete revision: %v, %v", ok, err)
		}
		if _, err := Resolve(ctx, s, a.Manifest); !gone(err) {
			t.Fatalf("Resolve = %v", err)
		}
		backup.set(page, "<p>one")
		if err := Copy(ctx, s, dst, []Revision{a, b}); err != nil {
			t.Fatal(err)
		}
		checkRevision(t, dst, a, "<p>one")
	}
	backup.fault = "offline"
	dst, _ := local(t)
	before := backup.requests
	if err := Copy(ctx, s, dst, []Revision{a, b}); err == nil || gone(err) || backup.requests != before+1 {
		t.Fatalf("outage = %v after %d requests", err, backup.requests-before)
	}
}

func TestPublishRejectsChangedFiles(t *testing.T) {
	b := newBucket(t, "primary")
	dir := t.TempDir()
	write(t, dir, map[string]string{"a": "one"})
	p, err := artifact.Capture(dir, "a", "ada")
	if err != nil {
		t.Fatal(err)
	}
	m := artifact.Manifest{Version: artifact.Version, Artifacts: []artifact.Pointer{p}, Inputs: []string{"a"}}
	if _, err := Publish(t.Context(), open(t, b), dir, m, " "); err == nil || b.requests != 0 {
		t.Fatalf("blank author = %v", err)
	}
	write(t, dir, map[string]string{"a": "two"})
	if _, err := Publish(t.Context(), open(t, b), dir, m, "ada"); err == nil || b.requests != 0 {
		t.Fatalf("changed file = %v", err)
	}
}

func TestDryRunReport(t *testing.T) {
	ctx, b := t.Context(), newBucket(t, "primary")
	s := open(t, b)
	put := func(data string) artifact.Pointer {
		t.Helper()
		p := pin(t, data)
		if err := s.Put(ctx, p, strings.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		return p
	}
	expired, old, current := publish(t, s, "<p>one"), publish(t, s, "<p>two"), publish(t, s, "<p>three")
	stray := put("stray")
	asOf := day0.Add(400 * day)
	b.now = asOf.Add(-time.Hour)
	recent := put("recent")
	b.objects["team/sha256/notes.txt"] = object{"x", day0}
	b.objects["other/sha256/skip"] = object{"x", day0}
	expired.Superseded, old.Superseded = day0.Add(day), day0.Add(200*day)
	revisions := []Revision{expired, old, current}
	policy := Policy{History: 365 * day, Grace: 30 * day}
	held, creates := len(b.objects), b.creates

	// A cold cache must not change the answer.
	r, err := open(t, b).Report(ctx, revisions, policy, asOf)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("\n%s", r)
	want := map[string]Class{
		current.Manifest.OID: Published, pin(t, "<p>three").OID: Published, pin(t, css).OID: Published,
		old.Manifest.OID: Historical, pin(t, "<p>two").OID: Historical,
		expired.Manifest.OID: Expired, pin(t, "<p>one").OID: Expired,
		stray.OID: Orphaned, recent.OID: Orphaned,
	}
	got, candidates := map[string]Class{}, []string{}
	for _, o := range r.Objects {
		got[o.OID] = o.Class
		if o.Candidate {
			candidates = append(candidates, o.OID)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("classes = %v, want %v", got, want)
	}
	wantCandidates := []string{expired.Manifest.OID, pin(t, "<p>one").OID, stray.OID}
	slices.Sort(wantCandidates)
	slices.Sort(candidates)
	if !slices.Equal(candidates, wantCandidates) {
		t.Errorf("candidates = %v", candidates)
	}
	if len(r.Lost) != 0 || !slices.Equal(r.Unknown, []string{"team/sha256/notes.txt"}) {
		t.Errorf("lost %v, unknown %v", r.Lost, r.Unknown)
	}
	if len(b.objects) != held || b.creates != creates {
		t.Error("the report changed the bucket")
	}

	// History is kept forever unless a limit is set.
	r, err = s.Report(ctx, revisions, Policy{Grace: day}, asOf)
	if err != nil || slices.ContainsFunc(r.Objects, func(o Object) bool { return o.Class == Expired }) {
		t.Errorf("default policy expired something: %v", err)
	}

	// Only losses from retained revisions stop collection.
	delete(b.objects, key(expired.Manifest))
	if r, err = s.Report(ctx, revisions, policy, asOf); err != nil || len(r.Lost) != 0 || count(r) != 2 {
		t.Errorf("lost expired manifest: %v, lost %v, %d candidates", err, r.Lost, count(r))
	}
	manifest, page := b.objects[key(old.Manifest)], pin(t, "<p>two")
	for name, tc := range map[string]struct {
		p    artifact.Pointer
		data string
	}{"page": {p: page}, "page size": {page, "<p>"}, "manifest": {p: old.Manifest}, "manifest bytes": {old.Manifest, "{}"}} {
		if tc.data == "" {
			delete(b.objects, key(tc.p))
		} else {
			b.set(tc.p, tc.data)
		}
		r, err := s.Report(ctx, revisions, policy, asOf)
		if err != nil || len(r.Lost) != 1 || r.Lost[0].OID != tc.p.OID || count(r) != 0 {
			t.Errorf("%s: %v, lost %v, %d candidates", name, err, r.Lost, count(r))
		}
		if !strings.Contains(r.String(), "No candidates") {
			t.Errorf("%s: unexplained report:\n%s", name, r)
		}
		b.objects[key(old.Manifest)] = manifest
		b.set(page, "<p>two")
	}
}

func count(r Report) (n int) {
	for _, o := range r.Objects {
		if o.Candidate {
			n++
		}
	}
	return n
}

func TestReportRefusesUnsafeInput(t *testing.T) {
	ctx, b := t.Context(), newBucket(t, "primary")
	s := open(t, b)
	revisions, policy := []Revision{publish(t, s, "<p>one")}, Policy{Grace: day}
	asOf := day0.Add(100 * day)
	for name, run := range map[string]func() (Report, error){
		"no revisions":     func() (Report, error) { return s.Report(ctx, nil, policy, asOf) },
		"no grace":         func() (Report, error) { return s.Report(ctx, revisions, Policy{}, asOf) },
		"negative history": func() (Report, error) { return s.Report(ctx, revisions, Policy{History: -1, Grace: day}, asOf) },
		"no read time":     func() (Report, error) { return s.Report(ctx, revisions, policy, time.Time{}) },
		"future read time": func() (Report, error) { return s.Report(ctx, revisions, policy, time.Now().Add(day)) },
	} {
		if r, err := run(); err == nil || count(r) != 0 {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, fault := range []string{"offline", "no dates", "repeated page"} {
		b.fault = fault
		if r, err := s.Report(ctx, revisions, policy, asOf); err == nil || errors.Is(err, fs.ErrNotExist) || count(r) != 0 {
			t.Errorf("%s: %v", fault, err)
		}
	}
}
