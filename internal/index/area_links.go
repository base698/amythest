package index

import (
	"context"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var areaAnchor = regexp.MustCompile(`<a\s[^>]*?href="([^"]+)"`)

// AreaLinks reads rendered anchors, avoiding code blocks and Markdown
// examples. Only application routes can name a private area bead.
func (d *DB) AreaLinks(ctx context.Context, bases ...string) (map[string][]string, error) {
	rows, err := d.r.QueryContext(ctx, `SELECT slug, html FROM render_cache WHERE instr(html,'/kanban/_strand?')>0 OR instr(html,'#card-k_')>0 OR instr(html,'?tab=browse')>0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var slug, body string
		if err := rows.Scan(&slug, &body); err != nil {
			return nil, err
		}
		if strings.HasPrefix(slug, "kanban/") {
			continue
		}
		for _, m := range areaAnchor.FindAllStringSubmatch(body, -1) {
			href := html.UnescapeString(m[1])
			u, err := url.Parse(href)
			if err != nil || u.User != nil || u.Opaque != "" {
				continue
			}
			q := u.Query()
			u.RawQuery = ""
			hash := u.Fragment
			u.Fragment = ""
			u.RawFragment = ""
			id := ""
			for _, base := range bases {
				if base == "" {
					continue
				}
				prefix := strings.TrimSuffix(base, "/") + "/"
				if u.String() == prefix+"kanban/_strand" || u.String() == prefix && q.Get("tab") == "browse" {
					id = q.Get("bead")
				}
				if strings.HasPrefix(u.String(), prefix+"kanban/") && strings.HasPrefix(hash, "card-k_") {
					id = strings.TrimPrefix(hash, "card-")
				}
			}
			if id != "" && !slices.Contains(out[id], slug) {
				out[id] = append(out[id], slug)
			}
		}
	}
	return out, rows.Err()
}
