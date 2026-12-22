package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Keep a comfortable reading measure even in a full-screen terminal. Every
// entry is a physical row so the scroll position also works inside a paragraph.
type beadPage struct {
	width  int
	lines  []string
	source bool
}

func (p *beadPage) space() {
	if len(p.lines) > 0 && p.lines[len(p.lines)-1] != "" {
		p.lines = append(p.lines, "")
	}
}

func (p *beadPage) write(style lipgloss.Style, value string) {
	for _, line := range strings.Split(value, "\n") {
		if line == "" {
			continue
		}
		for _, row := range strings.Split(ansi.Wrap(deskText(line), p.width, ""), "\n") {
			p.lines = append(p.lines, style.Render(row))
		}
	}
}

func (p *beadPage) section(title string) {
	p.space()
	p.write(groupHeaderStyle, title)
}

var beadMarkdown = goldmark.DefaultParser()

// Render prose, emphasis and link labels without emitting any terminal links
// or escapes from the source. The original Markdown is one key away.
func (p *beadPage) markdown(value string) {
	if value == "" {
		return
	}
	if p.source {
		for _, line := range strings.Split(value, "\n") {
			if line == "" {
				p.space()
			} else {
				p.write(lipgloss.Style{}, line)
			}
		}
		return
	}
	src := []byte(value)
	doc := beadMarkdown.Parse(text.NewReader(src))
	var line strings.Builder
	var ordered []int
	startLine := len(p.lines)
	var hasLink bool
	flush := func() {
		style := lipgloss.Style{}
		if hasLink {
			style = linkStyle.Underline(false)
		}
		p.write(style, line.String())
		hasLink = false
		line.Reset()
	}
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			switch node.(type) {
			case *ast.Paragraph, *ast.TextBlock, *ast.ListItem:
				flush()
			case *ast.List:
				ordered = ordered[:len(ordered)-1]
			}
			return ast.WalkContinue, nil
		}
		if len(p.lines) > startLine && node.Type() == ast.TypeBlock && node.HasBlankPreviousLines() && line.Len() == 0 {
			p.space()
		}
		switch n := node.(type) {
		case *ast.Heading:
			p.section(string(n.Text(src)))
			return ast.WalkSkipChildren, nil
		case *ast.List:
			start := -1
			if n.IsOrdered() {
				start = n.Start
			}
			ordered = append(ordered, start)
		case *ast.ListItem:
			flush()
			i := len(ordered) - 1
			line.WriteString(strings.Repeat("  ", i))
			if ordered[i] < 0 {
				line.WriteString("• ")
			} else {
				fmt.Fprintf(&line, "%d. ", ordered[i])
				ordered[i]++
			}
		case *ast.Text:
			line.Write(n.Value(src))
			if n.SoftLineBreak() || n.HardLineBreak() {
				flush()
			}
		case *ast.Link, *ast.Image:
			hasLink = true
			line.Write(node.Text(src))
			line.WriteString(" ↗")
			return ast.WalkSkipChildren, nil
		case *ast.Emphasis:
			// Standalone bold lines are commonly used as subheadings.
			if n.Level == 2 && line.Len() == 0 && (n.NextSibling() == nil || strings.HasPrefix(string(n.NextSibling().Text(src)), "\n")) {
				if len(p.lines) > startLine {
					p.space()
				}
				p.write(groupHeaderStyle, string(n.Text(src)))
				return ast.WalkSkipChildren, nil
			}
		case *ast.CodeBlock, *ast.FencedCodeBlock, *ast.HTMLBlock:
			p.write(dimStyle, string(n.Lines().Value(src)))
		case *ast.AutoLink, *ast.RawHTML, *ast.String:
			line.Write(node.Text(src))
		case *ast.ThematicBreak:
			p.space()
		}
		return ast.WalkContinue, nil
	})
	flush()
}

func (w *workDesk) description(n *area.Bead, width int) []string {
	comments := len(n.Comments)
	if n.Card != nil {
		comments += len(n.Card.Comments)
	}
	split := width >= 144 && comments > 0 && !w.source
	p := beadPage{width: max(1, min(width-4, 96)), source: w.source}
	if split {
		p.width = min((width-9)*3/5, 96)
	}
	add := func(s string) { p.write(lipgloss.Style{}, s) }
	meta := func(s string) { p.write(dimStyle, s) }
	context := w.a.path(w.a.byID[n.Parent])
	if first, rest, ok := strings.Cut(context, " / "); ok {
		context = first + " / " + strings.TrimPrefix(rest, first+" · ")
	}
	meta(context)
	p.write(cursorStyle, n.Title)
	stage := map[string]string{"working": "Working", "review": "Review", "done": "Done", "open": "Open", "blocked": "Blocked", "discarded": "Discarded"}[n.Column]
	if stage == "" {
		stage = n.Column
	}
	if n.Schedule != "" && n.Schedule != "ready" && n.Schedule != n.Column {
		stage += " · " + n.Schedule
	}
	p.write(groupHeaderStyle, stage+"  ·  "+n.ID)
	if n.Session != "" {
		meta("Session · " + n.Session)
	}
	if q := n.LatestRequest(); q != nil {
		p.section("Decision · " + q.Session + " · " + q.State)
		add(q.Question)
		for i, s := range q.Options {
			mark := "  "
			if i+1 == q.Choice || w.modal == "approve" && i+1 == w.picked {
				mark = "› "
			}
			add(fmt.Sprintf("%s%d  %s", mark, i+1, s))
		}
		if q.Report != "" {
			p.write(linkStyle, "u  Open full report ↗")
		}
		if q.SeenBy != "" {
			meta("Acknowledged by " + q.SeenBy + " · " + q.SeenAt)
		}
		if q.By != "" {
			meta(q.State + " · " + q.By + " · " + q.At)
			add(q.Note)
			if q.ReceivedAt != "" {
				meta("Received · " + q.ReceivedAt)
			} else if q.State != "withdrawn" {
				p.write(dueStyle, "Awaiting delivery")
			}
		}
	}
	for _, h := range n.Holds {
		if h.Kind == strand.HoldNative && len(n.Holds) > 1 && !p.source {
			continue
		}
		if h.Kind == "decision" || h.Kind == strand.HoldStage && (h.Detail == n.Column || h.Detail == n.Schedule || h.Detail == n.Status) {
			continue
		}
		source := h.Source
		if b := w.a.byID[w.resolve(source)]; b != nil {
			source = b.Title
		}
		if h.Kind == strand.HoldPrerequisite {
			if h.Detail != "" {
				source += " (" + h.Detail + ")"
			}
			p.write(blockedStyle, "Waiting for "+source)
		} else {
			p.write(blockedStyle, "Hold · "+strings.Join(strings.Fields(string(h.Kind)+" "+source+" "+h.Detail), " "))
		}
	}
	if n.Description != "" {
		p.section("Description")
		p.markdown(n.Description)
	}
	if n.Acceptance != "" {
		p.section("Acceptance")
		p.markdown(n.Acceptance)
	}
	links := false
	link := func(kind, name string) {
		if !links {
			p.section("Links")
			links = true
		}
		add(kind + " · " + name)
	}
	for _, d := range n.Dependencies {
		if d.Type == "parent-child" {
			continue
		}
		name := d.Target
		if b := w.a.byID[w.resolve(name)]; b != nil {
			name = b.Title + " · " + b.ID
		}
		kind := map[string]string{"blocks": "Requires", "related": "Related"}[d.Type]
		if kind == "" {
			kind = d.Type
		}
		link(kind, name)
	}
	for _, note := range append(slices.Clone(n.Notes), n.NoteBacklinks...) {
		link("Note", note)
	}
	if n.Card != nil {
		for _, file := range n.Card.Attachments {
			link("Attachment", file.Filename)
		}
	}
	if comments == 0 {
		return p.lines
	}
	discussion := &p
	if split {
		discussion = &beadPage{width: min(72, width-p.width-9)}
	}
	discussion.section(fmt.Sprintf("Comments · %d", comments))
	comment := func(author string, at time.Time, body string) {
		if !at.IsZero() {
			author += "  ·  " + at.Local().Format("Jan 2, 2006  3:04 PM")
		}
		discussion.write(dueStyle, author)
		discussion.markdown(body)
		discussion.space()
	}
	if n.Card != nil {
		for _, c := range n.Card.Comments {
			comment(c.Author, c.CreatedAt, c.Body)
		}
	}
	for _, c := range n.Comments {
		at, _ := time.Parse(time.RFC3339, c.At)
		comment(c.Author, at, c.Text)
	}
	if !split {
		return p.lines
	}
	// Both columns share one scrollbar. Never clip the longer discussion.
	for i, right := range discussion.lines {
		if i == len(p.lines) {
			p.lines = append(p.lines, "")
		}
		pad := max(0, p.width-ansi.StringWidth(p.lines[i]))
		p.lines[i] += strings.Repeat(" ", pad) + dimStyle.Render("  │  ") + right
	}
	return p.lines
}
