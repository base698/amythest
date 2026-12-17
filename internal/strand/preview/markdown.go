package preview

import (
	"html"
	"regexp"
	"strings"
)

// A small, inert Markdown dialect. Unsupported syntax (including inline
// HTML) is text. Never run a second pass over generated tags or code.
func (p *page) markdown(source string) {
	var fence, list string
	endList := func() {
		if list != "" {
			p.WriteString("</" + list + ">\n")
			list = ""
		}
	}
	for line := range strings.Lines(source) {
		if p.Len() > maxRendered {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if fence != "" {
			if strings.TrimSpace(line) == fence {
				p.WriteString("</code></pre>\n")
				fence = ""
			} else {
				p.WriteString(html.EscapeString(line) + "\n")
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			endList()
			fence = line[:3]
			p.WriteString("<pre><code>")
			continue
		}
		if strings.TrimSpace(line) == "" {
			endList()
			continue
		}

		tag, next := "p", ""
		hashes := len(line) - len(strings.TrimLeft(line, "#"))
		digits := len(line) - len(strings.TrimLeft(line, "0123456789"))
		switch {
		case hashes > 0 && hashes <= 6 && strings.HasPrefix(line[hashes:], " "):
			tag, line = "h"+string(rune('0'+hashes)), line[hashes+1:]
		case strings.HasPrefix(line, "- "), strings.HasPrefix(line, "* "), strings.HasPrefix(line, "+ "):
			tag, next, line = "li", "ul", line[2:]
		case digits > 0 && strings.HasPrefix(line[digits:], ". "):
			tag, next, line = "li", "ol", line[digits+2:]
		case strings.HasPrefix(line, "> "):
			tag, line = "blockquote", line[2:]
		}
		if list != next {
			endList()
			list = next
			if list != "" {
				p.WriteString("<" + list + ">\n")
			}
		}
		p.WriteString("<" + tag + ">")
		p.inline(line)
		p.WriteString("</" + tag + ">\n")
	}
	endList()
	if fence != "" {
		p.WriteString("</code></pre>")
	}
}

var token = regexp.MustCompile("`[^`]*`" +
	`|!?\[\[[^\[\]]+\]\]|!?\[[^\[\]]*\]\([^)]+\)|\*\*[^*]+\*\*|\*[^*]+\*`)

var linkTitle = regexp.MustCompile(`[ \t]+("[^"]*"|'[^']*')$`)

func (p *page) inline(line string) {
	for p.Len() <= maxRendered {
		i := token.FindStringIndex(line)
		if i == nil {
			p.WriteString(html.EscapeString(line))
			return
		}
		p.WriteString(html.EscapeString(line[:i[0]]))
		part := line[i[0]:i[1]]
		line = line[i[1]:]
		switch {
		case part[0] == '`':
			p.WriteString("<code>" + html.EscapeString(part[1:len(part)-1]) + "</code>")
		case strings.HasPrefix(part, "**"):
			p.WriteString("<strong>" + html.EscapeString(part[2:len(part)-2]) + "</strong>")
		case part[0] == '*':
			p.WriteString("<em>" + html.EscapeString(part[1:len(part)-1]) + "</em>")
		default:
			link, embed := strings.CutPrefix(part, "!")
			if strings.HasPrefix(link, "[[") {
				name, label, _ := strings.Cut(link[2:len(link)-2], "|")
				p.reference(name, label, embed)
				continue
			}
			label, name, _ := strings.Cut(link[1:len(link)-1], "](")
			if title := linkTitle.FindStringIndex(name); title != nil {
				name = name[:title[0]]
			}
			if strings.HasPrefix(name, "<") && strings.HasSuffix(name, ">") {
				name = name[1 : len(name)-1]
			}
			p.reference(name, label, embed)
		}
	}
}
