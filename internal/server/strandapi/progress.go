package strandapi

import (
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/base698/amythest/internal/kanban/httpapi"
	"github.com/base698/amythest/internal/strand"
)

// An administrator can supply a standalone JSONL export from the same access
// boundary as this vault. No request parameter selects a project or file.
func Progress(path string, baseURLs ...string) func() map[string]*httpapi.ChildProgress {
	if path == "" {
		return nil
	}
	var mu sync.Mutex
	var last os.FileInfo
	var counts map[string]*httpapi.ChildProgress
	return func() map[string]*httpapi.ChildProgress {
		mu.Lock()
		defer mu.Unlock()
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		if last != nil && os.SameFile(last, info) && last.Size() == info.Size() && last.ModTime().Equal(info.ModTime()) {
			return counts
		}
		last, counts = info, nil
		g, err := strand.ReadSnapshot(path)
		if err != nil {
			slog.Warn("could not read Strand card progress", "error", err)
			return nil
		}
		counts = make(map[string]*httpapi.ChildProgress)
		for _, n := range g.Nodes {
			id := linkedCardID(n.ExternalRef, baseURLs...)
			if id == "" {
				continue
			}
			// Ambiguous links stay hidden even if only one issue has children.
			if _, exists := counts[id]; exists || n.ChildProgress == nil {
				counts[id] = nil
				continue
			}
			p := httpapi.ChildProgress(*n.ChildProgress)
			counts[id] = &p
		}
		return counts
	}
}

// Old Herdr links retain the previous board slug after a move. Match only
// this server's configured URLs and keep the card ID as the stable key.
func linkedCardID(ref string, baseURLs ...string) string {
	if id, ok := strings.CutPrefix(ref, "amythest:card:"); ok {
		return id
	}
	_, id := cardLink(ref, baseURLs...)
	return id
}

func cardLink(ref string, baseURLs ...string) (string, string) {
	for _, baseURL := range baseURLs {
		if baseURL == "" {
			continue
		}
		tail, ok := strings.CutPrefix(ref, strings.TrimRight(baseURL, "/")+"/kanban/")
		slug, id, found := strings.Cut(tail, "#card-")
		if ok && found && slug != "" && !strings.ContainsAny(slug, "/?#") {
			return slug, id
		}
	}
	return "", ""
}
