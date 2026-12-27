package area

import (
	"errors"
	"testing"

	"github.com/base698/amythest/internal/strand/store"
)

func TestTaskDueDate(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	a := run(Change{Action: "new", Level: "area", Title: "School"})
	p := run(Change{Action: "new", Level: "project", Title: "Registration", Parent: a})
	first, second, clear := "2026-12-25", "2027-01-03", ""
	id := run(Change{Action: "new", Level: "task", Title: "Check registration", Parent: p, DueDate: &first})
	check := func(want string) {
		t.Helper()
		fresh, err := c.Read()
		if err != nil {
			t.Fatal(err)
		}
		b := fresh.Find(id)
		if b.date() != want || fresh.ProjectedCard(b).DueDate != want || b.Status != "open" {
			t.Fatalf("wrong deadline or status: %+v", b)
		}
	}
	check(first)
	before := v.Find(id).Versions
	edit := Change{Action: "edit", Bead: id, DueDate: &second, Expected: before.Content}
	run(edit)
	check(second)
	after := v.Find(id).Versions
	if before.Content == after.Content || before.Workflow != after.Workflow {
		t.Fatal("wrong version group")
	}
	edit.Revision = v.Revision
	if _, err := c.Apply(ctx, "user", edit); !errors.Is(err, store.ErrStale) {
		t.Fatal("accepted stale date", err)
	}
	rev := v.Revision
	run(Change{Action: "edit", Bead: id, DueDate: &second})
	if v.Revision != rev {
		t.Fatal("unchanged date wrote a new revision")
	}
	for _, bad := range []string{"2027-02-29", "2027-1-3", "tomorrow", "0000-01-01"} {
		if _, err := c.Apply(ctx, "user", Change{Action: "edit", Revision: v.Revision, Bead: id, DueDate: &bad}); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid date", bad, err)
		}
	}
	run(Change{Action: "edit", Bead: id, Title: "New title"})
	check(second)
	run(Change{Action: "edit", Bead: id, DueDate: &clear})
	check("")
}
