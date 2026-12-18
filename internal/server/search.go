package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/search"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/notelinks"
)

// Strand records are rebuilt from verified publications under the vault
// lock. Typing in a search box sends a request per keystroke, so keep each
// identity's readable records for a moment. A revoked grant stops appearing
// within this window.
const searchRecordsTTL = 2 * time.Second

type searchCache struct {
	mu   sync.Mutex
	by   map[access.Identity]cachedRecords
	busy map[access.Identity]*sync.Mutex
}
type cachedRecords struct {
	at      time.Time
	records []notelinks.Record
}

func (c *searchCache) get(who access.Identity, load func() ([]notelinks.Record, error)) ([]notelinks.Record, error) {
	c.mu.Lock()
	if c.by == nil {
		c.by, c.busy = map[access.Identity]cachedRecords{}, map[access.Identity]*sync.Mutex{}
	}
	if e, ok := c.by[who]; ok && time.Since(e.at) < searchRecordsTTL {
		c.mu.Unlock()
		return e.records, nil
	}
	lock := c.busy[who]
	if lock == nil {
		lock = &sync.Mutex{}
		c.busy[who] = lock
	}
	c.mu.Unlock()
	// One rebuild per identity at a time; the others reuse its result.
	lock.Lock()
	defer lock.Unlock()
	c.mu.Lock()
	if e, ok := c.by[who]; ok && time.Since(e.at) < searchRecordsTTL {
		c.mu.Unlock()
		return e.records, nil
	}
	c.mu.Unlock()
	records, err := load()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.by[who] = cachedRecords{time.Now(), records}
	c.mu.Unlock()
	return records, nil
}

// searchActor is the identity whose Strand grants apply. A browser session
// searches as its user. A reader token has no user of its own; in private
// mode there is one login user, the owner, and a reader token searches with
// the owner's read grants. Search results confer no other permission.
func (s *Server) searchActor(r *http.Request) access.Identity {
	if session, ok := r.Context().Value(verifiedSessionKey{}).(auth.Session); ok && session.User != "" {
		return access.User(session.User)
	}
	if ok, _ := r.Context().Value(readerCredentialKey{}).(bool); ok && s.cfg.AuthMode == "private" && s.owner != "" {
		return access.User(s.owner)
	}
	return ""
}

// GlobalSearch is the one search behind /api/search, the Strand endpoint,
// MCP and every client. Results are what the caller can open: every vault
// note, task, card and file and all Work for the owner (the same access as
// /api/search and /api/work/search), and only the beads, published Work and
// messages who's Strand grants allow.
func (s *Server) GlobalSearch(ctx context.Context, who access.Identity, q string, o search.Options, slugs map[string]bool) ([]search.Hit, error) {
	var records func() ([]notelinks.Record, error)
	if who != "" && s.strandAPI != nil {
		records = func() ([]notelinks.Record, error) {
			return s.searchCache.get(who, func() ([]notelinks.Record, error) {
				records, err := s.strandAPI.SearchRecords(ctx, who)
				if errors.Is(err, notelinks.ErrInvalid) {
					// A missing or unreadable publication hides its records;
					// it does not fail the search.
					slog.Warn("search: strand records unavailable", "err", err)
					records, err = nil, nil
				}
				if err != nil {
					return nil, err
				}
				return append(records, s.strandAPI.ViewRecords()...), nil
			})
		}
	}
	return s.search(q, o, slugs, records)
}

func (s *Server) search(q string, o search.Options, slugs map[string]bool, records func() ([]notelinks.Record, error)) ([]search.Hit, error) {
	var sources []search.Source
	if s.db != nil {
		sources = append(sources, search.Vault{Vault: s.vault.Load(), DB: s.db, Slugs: slugs}.Source())
	}
	// Strand before work.db, so a published Work document keeps its own page.
	if records != nil {
		sources = append(sources, search.Strand(records))
	}
	// A slug scope restricts the vault only; clients scope beads and Work
	// with the project filter.
	if s.work != nil {
		sources = append(sources, search.Work(s.work.Search))
	}
	return search.Search(q, o, sources...)
}

// searchRequest reads the query parameters shared by /api/search and the
// Strand endpoint.
func searchRequest(r *http.Request) (string, search.Options, map[string]bool, error) {
	v := r.URL.Query()
	o := search.Options{Kind: v.Get("kind"), Project: v.Get("project"), After: v.Get("start_date"), Before: v.Get("end_date"),
		IncludeArchived: parseBoolParam(v.Get("include_archived"))}
	for _, p := range []struct {
		name string
		into *int
	}{{"limit", &o.Limit}, {"offset", &o.Offset}} {
		if raw := v.Get(p.name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return "", o, nil, errors.New("Invalid " + p.name)
			}
			*p.into = n
		}
	}
	var slugs map[string]bool
	if v.Has("scope_slugs") {
		var list []string
		if err := json.Unmarshal([]byte(v.Get("scope_slugs")), &list); err != nil || list == nil || len(list) > 10000 {
			return "", o, nil, errors.New("Invalid search scope")
		}
		slugs = make(map[string]bool, len(list))
		for _, slug := range list {
			slugs[slug] = true
		}
	}
	return v.Get("q"), o, slugs, nil
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q, o, slugs, err := searchRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	hits, err := s.GlobalSearch(r.Context(), s.searchActor(r), q, o, slugs)
	if err != nil {
		slog.Warn("search", "err", err)
		http.Error(w, "Search failed: check date and source filters", http.StatusBadRequest)
		return
	}
	for i := range hits {
		hits[i].Excerpt = snippetHTML(hits[i].Excerpt)
	}
	s.writeJSON(w, hits)
}

// strandSearch answers the Strand endpoint's ?q= with the same engine,
// over the Strand snapshot that endpoint already loaded and checked.
func (s *Server) strandSearch(r *http.Request, who access.Identity, records []notelinks.Record) ([]search.Hit, error) {
	q, o, _, err := searchRequest(r)
	if err != nil {
		return nil, search.ErrQuery
	}
	return s.search(q, o, nil, func() ([]notelinks.Record, error) {
		return append(slices.Clip(records), s.strandAPI.ViewRecords()...), nil
	})
}
