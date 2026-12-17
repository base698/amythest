package preview

import (
	"bytes"
	"encoding/xml"
	"html"
	"io"
	"strings"
)

// Treat the decoder only as a tokenizer. Never serialize a source token.
// Emit a fixed vocabulary of inert elements, escaping all text and rebuilding
// references just as for Markdown. Malformed input may have no preview.
func (p *page) report(data []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	var skip string
	for p.Len() <= maxRendered {
		t, err := d.RawToken()
		if err != nil {
			return err == io.EOF
		}
		if skip != "" {
			if end, ok := t.(xml.EndElement); ok && strings.EqualFold(end.Name.Local, skip) {
				skip = ""
			}
			continue
		}
		switch v := t.(type) {
		case xml.CharData:
			p.WriteString(html.EscapeString(string(v)))
		case xml.StartElement:
			name := strings.ToLower(v.Name.Local)
			switch name {
			case "title", "script", "style", "iframe", "object", "svg", "template":
				skip = name
			case "img", "video", "audio", "source":
				if src := attr(v, "src"); src != "" {
					p.reference(src, attr(v, "alt"), true)
				}
			case "a":
				if href, _ := p.destination(attr(v, "href")); href != "" {
					p.WriteString(`<a href="` + href + `">`)
				} else {
					p.WriteString("<a>")
				}
			case "br", "hr":
				p.WriteString("<" + name + ">")
			default:
				if structural(name) {
					p.WriteString("<" + name + ">")
				}
			}
		case xml.EndElement:
			name := strings.ToLower(v.Name.Local)
			if name == "a" || structural(name) {
				p.WriteString("</" + name + ">")
			}
		}
	}
	return true // caller checks the output limit
}

func structural(name string) bool {
	switch name {
	case "p", "div", "span", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6",
		"strong", "em", "b", "i", "code", "pre", "blockquote", "ul", "ol", "li",
		"table", "thead", "tbody", "tr", "th", "td", "figure", "figcaption":
		return true
	}
	return false
}

func attr(t xml.StartElement, key string) string {
	for _, a := range t.Attr {
		if a.Name.Space == "" && strings.EqualFold(a.Name.Local, key) {
			return a.Value
		}
	}
	return ""
}
