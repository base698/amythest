package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/sessionview"
)

// A view key is only an alias. The administrator independently authorizes
// an exact history export for a known Beads project. The export in turn
// identifies the precise standalone view snapshot it was published with.
type strandHistorySource struct {
	ProjectID string `json:"project_id"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	WorkLinks bool   `json:"work_links,omitempty"`
}

type strandHistoryResponse struct {
	Project   string           `json:"project"`
	ProjectID string           `json:"project_id"`
	History   sessionview.View `json:"history"`
	WorkLinks bool             `json:"work_links,omitempty"`
}

func (s *Server) mountStrandHistory(views map[string]string) {
	raw := os.Getenv("AMYTHEST_STRAND_HISTORY")
	if raw == "" || s.cfg.AuthMode != "private" || s.kanbanAuth == nil {
		return
	}
	var sources map[string]strandHistorySource
	if decodeHistory([]byte(raw), &sources) != nil || len(sources) == 0 {
		slog.Warn("Strand history disabled: invalid source map")
		return
	}
	for key, src := range sources {
		digest, err := hex.DecodeString(src.SHA256)
		if views[key] == "" || !filepath.IsAbs(src.Path) || src.Path == views[key] ||
			src.ProjectID == "" || strings.TrimSpace(src.ProjectID) != src.ProjectID ||
			err != nil || len(digest) != sha256.Size || src.SHA256 != strings.ToLower(src.SHA256) {
			slog.Warn("Strand history disabled: invalid project or export pin")
			return
		}
	}
	s.mux.HandleFunc("/kanban/api/strand/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !s.requireKanbanSession(w, r, "read Strand history") {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "GET required", http.StatusMethodNotAllowed)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		key, bead := q.Get("project"), q.Get("bead")
		src, allowed := sources[key]
		if err != nil || !allowed || len(q) != 2 || len(q["project"]) != 1 || len(q["bead"]) != 1 || strings.TrimSpace(bead) == "" {
			http.NotFound(w, r)
			return
		}
		v, err := src.read(views[key], bead)
		switch {
		case errors.Is(err, errHistoryMissing):
			http.NotFound(w, r)
		case err != nil:
			// Never include private paths, decoder errors, or record IDs.
			http.Error(w, "Strand history unavailable", http.StatusServiceUnavailable)
		default:
			s.writeJSON(w, strandHistoryResponse{
				Project: key, ProjectID: src.ProjectID, History: v, WorkLinks: src.WorkLinks && s.work != nil,
			})
		}
	})
}

var (
	errHistoryMissing = errors.New("bead unavailable")
	errHistoryInvalid = errors.New("invalid history export")
)

func decodeHistory(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errHistoryInvalid
	}
	return nil
}

// Check and decode the same bounded bytes, even during file replacement.
func pinnedHistoryFile(path, expected string) ([]byte, error) {
	const limit = 16 << 20
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errHistoryInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errHistoryInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return nil, errHistoryInvalid
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != expected {
		return nil, errHistoryInvalid
	}
	return data, nil
}

type strandHistoryExport struct {
	ProjectID      string               `json:"project_id"`
	SnapshotSHA256 string               `json:"snapshot_sha256"`
	Beads          []strandHistoryBead  `json:"beads"`
	Sessions       []history.Session    `json:"sessions"`
	Bindings       []history.Binding    `json:"bindings"`
	Runs           []strandHistoryRun   `json:"runs"`
	Evidence       []history.Evidence   `json:"evidence"`
	Suggested      []history.Evidence   `json:"suggested"`
	Filings        []history.Filing     `json:"filings"`
	Assignments    []history.Assignment `json:"assignments"`
}

type strandHistoryBead struct {
	ID         string           `json:"id"`
	Parent     string           `json:"parent,omitempty"`
	GraphID    string           `json:"graph_id,omitempty"`
	Controller *strand.Session  `json:"controller,omitempty"`
	Prior      []strand.Session `json:"prior_controllers,omitempty"`
	Member     *strand.Session  `json:"member,omitempty"`
}

type strandHistoryRun struct {
	history.Run
	Started  time.Time      `json:"started_at,omitempty"`
	Finished time.Time      `json:"finished_at,omitempty"`
	Route    *routing.Route `json:"route,omitempty"`
}

func (src strandHistorySource) read(snapshot, bead string) (sessionview.View, error) {
	data, err := pinnedHistoryFile(src.Path, src.SHA256)
	if err != nil {
		return sessionview.View{}, err
	}
	var export strandHistoryExport
	if err := decodeHistory(data, &export); err != nil || export.ProjectID != src.ProjectID {
		return sessionview.View{}, errHistoryInvalid
	}
	rows, err := pinnedHistoryFile(snapshot, export.SnapshotSHA256)
	if err != nil {
		return sessionview.View{}, err
	}
	g, err := export.graph(rows)
	if err != nil {
		return sessionview.View{}, err
	}
	ref, err := g.Ref(bead)
	if err != nil {
		return sessionview.View{}, errHistoryMissing
	}
	h := history.New()
	d, err := export.replay(g, h)
	if err != nil {
		return sessionview.View{}, err
	}
	return sessionview.Build(g, ref, h, d)
}

// The view snapshot can confirm membership only. Neither its arbitrary
// metadata nor card links, parents or session IDs confer any history access.
func (e *strandHistoryExport) graph(snapshot []byte) (strand.Graph, error) {
	ids := map[string]bool{}
	dec := json.NewDecoder(bytes.NewReader(snapshot))
	for {
		var row struct {
			ID string `json:"id"`
		}
		err := dec.Decode(&row)
		if err == io.EOF {
			break
		}
		if err != nil || strings.TrimSpace(row.ID) == "" || ids[row.ID] {
			return strand.Graph{}, errHistoryInvalid
		}
		ids[row.ID] = true
	}
	nodes := make([]*strand.Node, 0, len(e.Beads))
	for _, b := range e.Beads {
		if !ids[b.ID] {
			return strand.Graph{}, errHistoryInvalid
		}
		n := &strand.Node{ID: b.ID, Parent: b.Parent, Workgraph: &strand.Workgraph{
			ID: b.GraphID, Controller: b.Controller, PriorControllers: b.Prior, Member: b.Member,
		}}
		if b.GraphID != "" {
			n.Type = "epic"
		}
		nodes = append(nodes, n)
	}
	g, err := strand.Project(nodes)
	g.ProjectID = e.ProjectID
	return g, err
}

// Replay typed references through the same conflict and ownership checks
// as an in-memory import. No Work lookup, route planning or media resolution.
func (e *strandHistoryExport) replay(g strand.Graph, h *history.History) (sessionview.Details, error) {
	d := sessionview.Details{Times: map[string]sessionview.Timing{}}
	for _, s := range e.Sessions {
		if err := h.AddSession(s); err != nil {
			return d, err
		}
	}
	bound := map[string]strand.BeadRef{}
	for _, b := range e.Bindings {
		if err := h.Bind(g, b); err != nil {
			return d, err
		}
		bound[b.ID] = b.Bead
	}
	var router routing.Router
	for _, r := range e.Runs {
		if err := h.AddRun(r.Run); err != nil {
			return d, err
		}
		t := d.Times[r.ID]
		if !r.Started.IsZero() {
			if !t.Started.IsZero() && !t.Started.Equal(r.Started) {
				return d, errHistoryInvalid
			}
			t.Started = r.Started
		}
		if !r.Finished.IsZero() {
			if !t.Finished.IsZero() && !t.Finished.Equal(r.Finished) {
				return d, errHistoryInvalid
			}
			t.Finished = r.Finished
		}
		d.Times[r.ID] = t
		if route := r.Route; route != nil {
			if route.Bead != bound[r.Binding] || route.Session != r.Session || route.Strand.Project != g.ProjectID {
				return d, errHistoryInvalid
			}
			if err := router.Record(r.ID, *route); err != nil {
				return d, err
			}
		}
	}
	d.Routes = router.Runs
	for _, item := range e.Evidence {
		if err := h.AddEvidence(item, true); err != nil {
			return d, err
		}
	}
	for _, item := range e.Suggested {
		if err := h.AddEvidence(item, false); err != nil {
			return d, err
		}
	}
	for _, f := range e.Filings {
		if err := h.File(g, f); err != nil {
			return d, err
		}
	}
	for _, a := range e.Assignments {
		if err := h.Assign(a); err != nil {
			return d, err
		}
	}
	return d, nil
}
