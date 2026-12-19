package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const maxReport = 12 << 20

// Reports are explicitly uploaded, immutable, single-file documents. They
// live outside the vault and cannot address arbitrary local paths.
func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	if _, ok := s.verifiedKanbanSession(w, r, "view reports"); !ok {
		return
	}
	if len(r.CookiesNamed(kanbanSessionCookie)) != 1 || len(r.Header.Values("Authorization")) != 0 || !s.sameOrigin(r) {
		http.Error(w, "invalid session", 403)
		return
	}
	dir := filepath.Join(s.cfg.DataDir, "private-reports")
	file := r.PathValue("file")
	if file == "" {
		if r.Method != "POST" {
			http.Error(w, "POST required", 405)
			return
		}
		if !s.requireKanbanSessionCSRF(w, r, "publish report") {
			return
		}
		if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
			http.Error(w, "JSON required", 415)
			return
		}
		var in struct {
			HTML []byte `json:"html"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 17<<20))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || len(in.HTML) == 0 || len(in.HTML) > maxReport || !utf8.Valid(in.HTML) {
			http.Error(w, "expected a UTF-8 HTML report up to 12 MiB", 400)
			return
		}
		id := fmt.Sprintf("%x", sha256.Sum256(in.HTML))
		if err := storeReport(dir, id+".html", in.HTML); err != nil {
			http.Error(w, "could not store report", 503)
			return
		}
		s.writeJSON(w, map[string]string{"id": id})
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		http.Error(w, "GET required", 405)
		return
	}
	id, ok := strings.CutSuffix(file, ".html")
	if !ok || len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil || len(data) > maxReport || fmt.Sprintf("%x", sha256.Sum256(data)) != id {
		http.NotFound(w, r)
		return
	}
	// Like pinned Strand goals, reports have an opaque origin. A report may
	// use its embedded styles and controls but has no access to the app.
	h.Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; font-src data:; img-src data:; media-src data:; base-uri 'none'; connect-src 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", fmt.Sprint(len(data)))
	if r.Method == "GET" {
		_, _ = w.Write(data)
	}
}

func storeReport(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
