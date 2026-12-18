package strand

import (
	"strings"
	"testing"
)

func TestBoardRequirements(t *testing.T) {
	const base = "https://example.org/notes/kanban"
	const prefix = "**Requires** "
	link := func(bead string) string {
		return "[Review](" + base + "/_strand?project=Build%20it&view=graph&bead=" + bead + ")"
	}
	parse := func(text string) []Dependency {
		return BoardRequirements("Build it", "app", text, map[string]bool{"app": true, "a": true, "b": true}, base)
	}
	deps := parse(prefix + strings.Join([]string{link("a"), link("moved"), link("a"), link("b")}, " · ") + "\n\nNotes")
	if len(deps) != 2 || deps[0].Target != "a" || deps[1].Target != "b" || deps[1].Type != "blocks" {
		t.Fatal(deps)
	}
	for _, text := range []string{
		"**Feeds** " + link("a"), link("a"), "Intro\n" + prefix + link("a"), prefix + link("app"),
		prefix + link("a&bead=b"), prefix + link("a#fragment"), prefix + link("a") + " other text",
		prefix + strings.Replace(link("a"), base, "https://elsewhere.invalid", 1),
		prefix + strings.Replace(link("a"), "Build%20it", "Other", 1),
	} {
		if got := parse(text); len(got) != 0 {
			t.Fatalf("unexpected dependency in %q", text)
		}
	}
}
