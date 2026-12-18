package strand

import (
	"net/url"
	"strings"
)

// BoardRequirements projects a card's explicit first-line Requires list into
// the read-only graph. Never follow URLs, resolve titles or derive a card ID.
// Only current members of this board and project can be prerequisites. This
// is display metadata and must never change dispatch, review or approval.
func BoardRequirements(project, id, description string, members map[string]bool, bases ...string) []Dependency {
	line, _, _ := strings.Cut(description, "\n")
	list, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "**Requires** [")
	if !ok || !members[id] || !strings.HasSuffix(list, ")") {
		return nil
	}
	seen := map[string]bool{id: true}
	var deps []Dependency
	for item := range strings.SplitSeq(strings.TrimSuffix(list, ")"), ") · [") {
		title, link, ok := strings.Cut(item, "](")
		if !ok || title == "" || strings.ContainsAny(title, "[]") {
			return nil
		}
		path, query, ok := strings.Cut(link, "?")
		if !ok || strings.ContainsAny(query, "#()") {
			continue
		}
		for _, base := range bases {
			if base == "" || path != strings.TrimRight(base, "/")+"/_strand" {
				continue
			}
			q, err := url.ParseQuery(query)
			if err != nil || len(q) != 3 || len(q["bead"]) != 1 || len(q["view"]) != 1 ||
				len(q["project"]) != 1 || q.Get("project") != project || q.Get("view") != "graph" {
				break
			}
			target := q.Get("bead")
			if members[target] && !seen[target] {
				seen[target] = true
				deps = append(deps, Dependency{Target: target, Type: "blocks"})
			}
			break
		}
	}
	return deps
}
