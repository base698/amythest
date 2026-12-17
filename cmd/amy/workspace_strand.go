package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/routing"
)

const workspaceStrandUsage = `amy workspace strand — show the Strand selected in the private workspace picker

  amy workspace strand                           the last workspace you selected
  amy workspace strand -machine ID -space ID     an exact workspace
  -all     also list every graph you can pair
  -json    the picker's own data, including your private draft
  -panel   Herdr display JSON, without draft contents
  -config PATH, -endpoint URL

Read-only. Pair, pin, switch and unpair in Workspace on the Strand web page.
`

// runWorkspaceStrand shows what the web picker shows. It can't change a link,
// preference or draft, and it never launches or focuses a session.
func runWorkspaceStrand(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("amy workspace strand", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	machine := fs.String("machine", "", "")
	space := fs.String("space", "", "")
	all := fs.Bool("all", false, "")
	asJSON := fs.Bool("json", false, "")
	panel := fs.Bool("panel", false, "")
	config := fs.String("config", "", "")
	endpoint := fs.String("endpoint", "", "")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(out, workspaceStrandUsage)
		return err
	} else if err != nil {
		return fmt.Errorf("%w\n\n%s", err, workspaceStrandUsage)
	}
	if fs.NArg() != 0 || *panel && (*asJSON || *all) {
		return errors.New(workspaceStrandUsage)
	}
	// The same space ID can exist on two machines, so never guess one.
	if (*machine == "") != (*space == "") {
		return errors.New("give both -machine and -space, or neither for the last selected workspace")
	}
	var want *routing.Space
	if *machine != "" {
		want = &routing.Space{Machine: *machine, ID: *space}
	}
	cfg, err := apiclient.LoadConfig([]string{"-config", *config, "-endpoint", *endpoint})
	if err != nil {
		return errors.New("cannot load Amythest configuration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	picker, err := apiclient.ReadWorkspaceStrand(ctx, cfg, want)
	if err != nil {
		return err
	}
	if *panel {
		return writeWorkspacePanel(out, picker, want)
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(picker)
	}
	_, err = io.WriteString(out, workspaceStrandText(picker, *all))
	return err
}

// Keep the panel's display model small and explicit. In particular, don't
// send the raw picker response (which can include private text) to Herdr.
func writeWorkspacePanel(out io.Writer, p apiclient.WorkspaceStrand, want *routing.Space) error {
	type destination struct {
		routing.Space
		Online bool `json:"online"`
	}
	spaces := make([]destination, len(p.Spaces))
	for i, d := range p.Spaces {
		spaces[i] = destination{d.Space, d.Online}
	}
	result := map[string]any{"base": p.Base, "spaces": spaces}
	v := p.View
	if want == nil {
		// The web picker's last visit is not necessarily the active workspace.
		result["last"] = nil
		if v != nil {
			result["last"] = v.Space
		}
		return json.NewEncoder(out).Encode(result)
	}
	invalid := errors.New("Cannot verify the workspace picker response.")
	if v == nil || v.Space != *want {
		return invalid
	}
	for _, d := range spaces {
		if d.Space == *want {
			result["space"] = d
		}
	}
	if result["space"] == nil {
		return invalid
	}
	selected := map[string]any{"state": "none"}
	result["pairing"] = selected
	if c := v.Current; c != nil {
		i := slices.IndexFunc(p.Projects, func(project apiclient.WorkspaceProject) bool { return project.ID == c.Graph.Project })
		j := slices.IndexFunc(v.Graphs, func(entry pairing.Entry) bool { return entry.Graph == c.Graph })
		if i < 0 || j < 0 || c.Graph.Project != c.Bead.Project {
			return invalid
		}
		entry := v.Graphs[j]
		selected["project"], selected["projectId"] = p.Projects[i].Alias, c.Graph.Project
		selected["graph"], selected["title"] = c.Graph.Bead, cmp.Or(entry.Title, c.Graph.Bead)
		selected["pinned"], selected["launch"] = entry.Pinned, entry.Launch
		bead := map[string]string{"id": c.Bead.Bead, "title": ""}
		selected["bead"] = bead
		if entry.Stale {
			selected["state"], selected["draft"] = "moved", false
		} else {
			_, b, ok := p.Selection()
			if !ok {
				return invalid
			}
			selected["state"], selected["draft"] = "selected", c.Draft != ""
			bead["title"] = cmp.Or(b.Title, b.Ref.Bead)
		}
	}
	return json.NewEncoder(out).Encode(result)
}

// Titles come from issues. Keep escape sequences, line breaks and invisible
// direction changes from altering the terminal or imitating another row.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s)
}

func refText(title string, ref strand.BeadRef) string {
	return printable(cmp.Or(title, "Untitled") + "  " + ref.Project + " / " + ref.Bead)
}

func spaceText(d pairing.Destination) string {
	text := printable(d.Space.ID + " on " + d.Space.Machine)
	if !d.Online {
		text += " (offline)"
	}
	return text
}

func workspaceStrandText(p apiclient.WorkspaceStrand, all bool) string {
	var b strings.Builder
	v := p.View
	if v == nil {
		b.WriteString("No workspace is selected. Choose one in Workspace on the Strand web page,\nor read one with -machine and -space.\n\nWorkspaces\n")
		for _, d := range p.Spaces {
			fmt.Fprintf(&b, "  %s\n", spaceText(d))
		}
		return b.String()
	}
	for _, d := range v.Spaces {
		if d.Space == v.Space {
			fmt.Fprintf(&b, "Workspace  %s\n", spaceText(d))
		}
	}
	graph, bead, selected := p.Selection()
	switch {
	case selected:
		fmt.Fprintf(&b, "Strand     %s\n", refText(graph.Title, graph.Graph))
		fmt.Fprintf(&b, "Bead       %s\n", refText(bead.Title, bead.Ref))
		draft := "None"
		if n := utf8.RuneCountInString(v.Current.Draft); n > 0 {
			draft = fmt.Sprintf("Saved, %d characters (-json prints it)", n)
		}
		fmt.Fprintf(&b, "Draft      %s\n", draft)
		fmt.Fprintf(&b, "Open       %s\n", p.Link())
	case v.Current != nil:
		fmt.Fprintf(&b, "Strand     %s\n", printable(v.Current.Graph.Project+" / "+v.Current.Graph.Bead))
		fmt.Fprintf(&b, "Bead       %s is no longer in this graph. Choose another in the picker.\n", printable(v.Current.Bead.Bead))
	default:
		b.WriteString("Strand     None selected\n")
	}

	group := func(name string, rows []pairing.Entry) {
		if len(rows) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n%s\n", name)
		for _, e := range rows {
			mark := " "
			if v.Current != nil && e.Graph == v.Current.Graph {
				mark = "*"
			}
			var notes []string
			for _, n := range []struct {
				on   bool
				text string
			}{
				{e.Pinned, "default for new sessions here"}, {e.Launch, "launches prefer this workspace"},
				{!e.Available, "unavailable"}, {e.Available && e.Stale, "saved bead moved"},
			} {
				if n.on {
					notes = append(notes, n.text)
				}
			}
			line := refText(e.Title, e.Graph)
			if len(notes) > 0 {
				line += "  (" + strings.Join(notes, ", ") + ")"
			}
			fmt.Fprintf(&b, "%s %s\n", mark, line)
		}
	}
	keep := func(match func(pairing.Entry) bool) []pairing.Entry {
		return slices.DeleteFunc(slices.Clone(v.Graphs), func(e pairing.Entry) bool { return !match(e) })
	}
	recent := keep(func(e pairing.Entry) bool { return e.Recent > 0 })
	slices.SortFunc(recent, func(a, b pairing.Entry) int { return cmp.Compare(a.Recent, b.Recent) })
	group("Recent", recent)
	group("Pinned", keep(func(e pairing.Entry) bool { return e.Pinned }))
	if all {
		group("All graphs", v.Graphs)
	} else if len(v.Graphs) > 0 {
		fmt.Fprintf(&b, "\nGraphs you can choose: %d. List them with -all.\n", len(v.Graphs))
	}
	return b.String()
}
