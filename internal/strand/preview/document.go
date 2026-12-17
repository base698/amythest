package preview

import (
	"bytes"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/artifact"
)

const (
	maxDocument = 1 << 20
	maxRendered = 8 << 20
)

type page struct {
	strings.Builder
	ref         strand.BeadRef
	name        string
	assets      map[string]bool
	publication string
}

func serveDocument(w http.ResponseWriter, r *http.Request, ref strand.BeadRef, pin artifact.Pointer, src io.Reader) {
	data, err := io.ReadAll(io.LimitReader(src, maxDocument+1))
	if err != nil || int64(len(data)) != pin.Size {
		fail(w, r, http.StatusBadGateway)
		return
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		fail(w, r, http.StatusUnsupportedMediaType)
		return
	}
	p := page{ref: ref, publication: r.URL.Query().Get("publication"), name: pin.Path, assets: make(map[string]bool, len(pin.Assets))}
	for _, name := range pin.Assets {
		p.assets[name] = true
	}
	p.WriteString(`<!doctype html><meta charset="utf-8"><title>` + html.EscapeString(pin.Path) + "</title>\n")
	switch extension(pin.Path) {
	case ".html", ".htm":
		if !p.report(data) {
			fail(w, r, http.StatusUnsupportedMediaType)
			return
		}
	default:
		p.markdown(string(data))
	}
	if p.Len() > maxRendered {
		fail(w, r, http.StatusRequestEntityTooLarge)
		return
	}

	// Only regenerated, scriptless documents may keep their origin. An
	// opaque origin loses SameSite=Lax cookies on authenticated media reads.
	w.Header().Set("Content-Security-Policy", "sandbox allow-same-origin"+restrictions+"; img-src 'self'; media-src 'self'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(p.Len()))
	if r.Method != http.MethodHead {
		io.WriteString(w, p.String())
	}
}

// Resolve a document destination, never a filesystem path or a URL base.
// Decode individual components once. Encoded separators must not introduce
// new components. A literal initial ./ is just Markdown shorthand.
func relative(raw string) (string, bool) {
	raw = strings.TrimPrefix(raw, "./")
	parts := strings.Split(raw, "/")
	for i, part := range parts {
		name, err := url.PathUnescape(part)
		if err != nil || strings.Contains(name, "/") || !ValidName(name) {
			return "", false
		}
		parts[i] = name
	}
	return strings.Join(parts, "/"), true
}

// Query-only URLs preserve the private mount point, including a proxy prefix.
// The document cannot supply an origin, route, grant, store or digest.
func (p *page) destination(raw string) (href, kind string) {
	name, ok := relative(raw)
	if !ok || !p.assets[name] {
		return "", ""
	}
	kind = media[extension(name)]
	view := "preview"
	if kind == "" && !textFile(name) {
		view = "raw"
	}
	q := url.Values{"project": {p.ref.Project}, "bead": {p.ref.Bead}, "path": {p.name},
		"asset": {name}, "view": {view}}
	if p.publication != "" {
		q.Set("publication", p.publication)
	}
	return html.EscapeString("?" + q.Encode()), kind
}

// All generated attributes are quoted. Only passive media can be embedded.
// Other declared references become links, never nested browsing contexts.
func (p *page) reference(raw, label string, embed bool) {
	href, kind := p.destination(raw)
	if href == "" {
		p.WriteString(`<span>Unavailable asset</span>`)
		return
	}
	if label == "" {
		label = raw
	}
	label = html.EscapeString(label)
	switch {
	case embed && strings.HasPrefix(kind, "image/"):
		p.WriteString(`<img src="` + href + `" alt="` + label + `">`)
	case embed && strings.HasPrefix(kind, "audio/"):
		p.WriteString(`<audio controls preload="none" src="` + href + `" aria-label="` + label + `"></audio>`)
	case embed && strings.HasPrefix(kind, "video/"):
		p.WriteString(`<video controls preload="none" src="` + href + `" aria-label="` + label + `"></video>`)
	default:
		p.WriteString(`<a href="` + href + `">` + label + `</a>`)
	}
}
