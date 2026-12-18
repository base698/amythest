package server

import (
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/base698/amythest/internal/bases"
)

var baseBlockRe = regexp.MustCompile(`<div class="base-block" data-base-src="([A-Za-z0-9+/=]*)"></div>`)

// expandBaseBlocks substitutes inline ```base``` placeholders with rendered
// first views.
func (s *Server) expandBaseBlocks(html string) string {
	if !strings.Contains(html, `class="base-block"`) {
		return html
	}
	rowCache := map[string][]*bases.Row{}
	return baseBlockRe.ReplaceAllStringFunc(html, func(m string) string {
		sub := baseBlockRe.FindStringSubmatch(m)
		raw, err := base64.StdEncoding.DecodeString(sub[1])
		if err != nil {
			return m
		}
		b, err := bases.ParseBase(raw)
		if err != nil {
			return baseError(err.Error())
		}
		rows, ok := rowCache[b.Source]
		if !ok {
			rows, err = s.db.RowsForSource(b.Source)
			if err != nil {
				return baseError(err.Error())
			}
			rowCache[b.Source] = rows
		}
		return b.Render(rows, bases.RenderContext{BaseURL: s.base()})
	})
}

func baseError(msg string) string {
	return `<div class="callout" data-callout="warning"><div class="callout-title">Base error</div><div class="callout-content"><p>` +
		template.HTMLEscapeString(msg) + `</p></div></div>`
}

// handleBases serves /bases/ (list) and /bases/{name}?view=N.
func (s *Server) handleBases(w http.ResponseWriter, r *http.Request) {
	v := s.vault.Load()
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/bases"), "/")
	if dec, err := url.PathUnescape(name); err == nil {
		name = dec
	}

	if name == "" {
		var b strings.Builder
		names := make([]string, 0, len(v.Bases))
		for n := range v.Bases {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) == 0 {
			b.WriteString(`<p>No <code>.base</code> files in the vault yet. Create one (YAML: filters, formulas, views) and it appears here.</p>`)
		} else {
			b.WriteString(`<ul class="listing">`)
			for _, n := range names {
				b.WriteString(`<li><a class="internal" href="` + template.HTMLEscapeString(s.base()+"bases/"+n) + `">` +
					template.HTMLEscapeString(n) + `</a></li>`)
			}
			b.WriteString(`</ul>`)
		}
		s.renderPage(w, pageData{
			SiteName: s.cfg.SiteName, Base: s.base(), Title: "Bases",
			HTML: template.HTML(b.String()), Tree: s.tree.Load(),
			Breadcrumbs: []crumb{{Name: "Home", URL: s.base()}},
		})
		return
	}

	rel, ok := v.Bases[name]
	if !ok {
		s.notFound(w, r)
		return
	}
	abs, ok := v.AssetPath(rel)
	if !ok {
		s.notFound(w, r)
		return
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	b, err := bases.ParseBase(raw)
	var html string
	if err != nil {
		html = baseError(err.Error())
	} else {
		rows, rerr := s.db.RowsForSource(b.Source)
		if rerr != nil {
			http.Error(w, rerr.Error(), http.StatusInternalServerError)
			return
		}
		q := r.URL.Query()
		viewIdx, _ := strconv.Atoi(q.Get("view"))
		var cols []string
		for _, v := range q["cols"] {
			for _, c := range strings.Split(v, ",") {
				if c = strings.TrimSpace(c); c != "" {
					cols = append(cols, c)
				}
			}
		}
		html = b.Render(rows, bases.RenderContext{
			BaseURL: s.base(),
			SelfURL: s.base() + "bases/" + name,
			ViewIdx: viewIdx,
			Cols:    cols,
			Picker:  true,
		})
	}

	s.renderPage(w, pageData{
		SiteName: s.cfg.SiteName, Base: s.base(),
		Title: strings.TrimSuffix(filepath.Base(rel), ".base"),
		HTML:  template.HTML(html), Tree: s.tree.Load(),
		Breadcrumbs: []crumb{{Name: "Home", URL: s.base()}, {Name: "Bases", URL: s.base() + "bases/"}},
		Slug:        "bases/" + name,
	})
}
