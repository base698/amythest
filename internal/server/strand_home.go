package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The home page saves navigation preferences only. It never accepts paths,
// board statuses or graph contents, and cannot grant access to a source.
type strandHome struct {
	Revision string     `json:"revision,omitempty"`
	Areas    []homeArea `json:"areas"`
	Pins     []string   `json:"pins"`
}
type homeArea struct {
	Name  string     `json:"name"`
	Board string     `json:"board,omitempty"`
	Items []homeItem `json:"items"`
}
type homeItem struct {
	Key       string     `json:"key"`
	Title     string     `json:"title"`
	Kind      string     `json:"kind,omitempty"`
	Summary   string     `json:"summary,omitempty"`
	Workspace string     `json:"workspace,omitempty"`
	Placement string     `json:"placement,omitempty"`
	Links     []homeLink `json:"links"`
}
type homeLink struct {
	URL     string `json:"url,omitempty"`
	Title   string `json:"title,omitempty"`
	Card    string `json:"card,omitempty"`
	Note    string `json:"note,omitempty"`
	Project string `json:"project,omitempty"`
	Bead    string `json:"bead,omitempty"`
	Depth   int    `json:"depth,omitempty"`
}

func (v strandHome) valid() bool {
	if v.Areas == nil || v.Pins == nil {
		return false
	}
	unique := func(seen map[string]bool, k string) bool {
		if strings.TrimSpace(k) == "" || seen[k] {
			return false
		}
		seen[k] = true
		return true
	}
	names, keys, pins := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, k := range v.Pins {
		if !unique(pins, k) {
			return false
		}
	}
	for _, a := range v.Areas {
		if !unique(names, a.Name) || a.Items == nil {
			return false
		}
		for _, item := range a.Items {
			if !unique(keys, item.Key) || strings.TrimSpace(item.Title) == "" || item.Links == nil {
				return false
			}
			switch item.Placement {
			case "", "decision", "followup", "parked":
			default:
				return false
			}
			for _, link := range item.Links {
				n := 0
				for _, value := range []string{link.Note, link.Card, link.Project, link.URL} {
					if value != "" {
						n++
					}
				}
				if n != 1 || (link.Bead != "" && link.Project == "") || link.Depth < 0 || link.Depth > 8 {
					return false
				}
				if link.URL != "" {
					u, err := url.Parse(link.URL)
					if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
						return false
					}
				}
				if link.Note != "" {
					for _, segment := range strings.Split(link.Note, "/") {
						if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, "\\") {
							return false
						}
					}
				}
			}
		}
	}
	return true
}

const maxHomeBytes = 256 << 10

func decodeHome(input []byte) (strandHome, error) {
	var home strandHome
	dec := json.NewDecoder(bytes.NewReader(input))
	dec.DisallowUnknownFields()
	if len(input) > maxHomeBytes || dec.Decode(&home) != nil || dec.Decode(new(any)) != io.EOF || !home.valid() {
		return strandHome{}, errors.New("invalid Strand home")
	}
	return home, nil
}

func loadHome(path string) (strandHome, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return strandHome{Revision: "new", Areas: []homeArea{}, Pins: []string{}}, nil
	}
	if err != nil {
		return strandHome{}, err
	}
	home, err := decodeHome(data)
	home.Revision = fmt.Sprintf("%x", sha256.Sum256(data))
	return home, err
}

func saveHome(path string, home strandHome) error {
	home.Revision = ""
	data, err := json.Marshal(home)
	if err != nil || len(data) > maxHomeBytes {
		return errors.New("invalid home size")
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".home-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s *Server) strandHomeHandler() http.HandlerFunc {
	var mu sync.Mutex
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		session, ok := s.verifiedKanbanSession(w, r, "use Strand home")
		if !ok {
			return
		}
		if s.cfg.DataDir == "" || len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) {
			http.Error(w, "Strand home unavailable", http.StatusForbidden)
			return
		}
		path := filepath.Join(s.cfg.DataDir, "strand-home", fmt.Sprintf("%x.json", sha256.Sum256([]byte(session.User))))
		var next strandHome
		switch r.Method {
		case http.MethodGet:
		case http.MethodPut:
			if !s.requireKanbanSessionCSRF(w, r, "save Strand home") {
				return
			}
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHomeBytes))
			if err != nil {
				http.Error(w, "Cannot read preferences", 400)
				return
			}
			next, err = decodeHome(data)
			if err != nil {
				http.Error(w, "Invalid preferences", 400)
				return
			}
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "GET or PUT required", http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		current, err := loadHome(path)
		if err != nil {
			http.Error(w, "Cannot load preferences", 500)
			return
		}
		if r.Method == http.MethodPut {
			if next.Revision != current.Revision {
				http.Error(w, "Refresh before saving", 409)
				return
			}
			if saveHome(path, next) != nil {
				http.Error(w, "Cannot save preferences", 500)
				return
			}
			current, err = loadHome(path)
			if err != nil {
				http.Error(w, "Cannot verify preferences", 500)
				return
			}
		}
		s.writeJSON(w, current)
	}
}
