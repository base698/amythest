package httpx

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGzipMiddleware(t *testing.T) {
	h := GzipMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(strings.Repeat("hello ", 64)))
		case "/image":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png-bytes"))
		case "/mcp":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: hi\n\n"))
		}
	}))

	// Compressible text gets gzipped.
	req := httptest.NewRequest(http.MethodGet, "/text", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip encoding, got %q", rec.Header().Get("Content-Encoding"))
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	body, err := io.ReadAll(gr)
	if err != nil || string(body) != strings.Repeat("hello ", 64) {
		t.Fatalf("decoded body mismatch: %v", err)
	}

	// Images and /mcp are left uncompressed.
	for _, path := range []string{"/image", "/mcp"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s unexpectedly compressed: %q", path, rec.Header().Get("Content-Encoding"))
		}
	}
}

func TestReadinessAndMetrics(t *testing.T) {
	var r Readiness
	r.Register("ok", func() error { return nil })
	rec := httptest.NewRecorder()
	r.HandleReadiness(rec, httptest.NewRequest(http.MethodGet, "/probes/readiness", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ready status = %d", rec.Code)
	}

	r.Register("db", func() error { return errors.New("down") })
	rec = httptest.NewRecorder()
	r.HandleReadiness(rec, httptest.NewRequest(http.MethodGet, "/probes/readiness", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"db"`) {
		t.Fatalf("unready response = %d %s", rec.Code, rec.Body.String())
	}

	var m Metrics
	m.ObserveRequest("BOGUS_METHOD", 404, 15*time.Millisecond)
	rec = httptest.NewRecorder()
	m.WritePrometheus(rec, 12, 3)
	out := rec.Body.String()
	for _, want := range []string{
		"amythest_vault_notes 12",
		"amythest_vault_assets 3",
		`amythest_http_requests_total{method="OTHER",code="404"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics missing %q", want)
		}
	}
}

func TestSanitizeRequestIDAndParseBool(t *testing.T) {
	if SanitizeRequestID("abc-123") != "abc-123" {
		t.Fatal("valid request id rejected")
	}
	if SanitizeRequestID("bad\nid") != "" || SanitizeRequestID(strings.Repeat("a", 129)) != "" {
		t.Fatal("invalid request id accepted")
	}
	if !ParseBoolParam("true") || !ParseBoolParam("1") || ParseBoolParam("false") || ParseBoolParam("") {
		t.Fatal("ParseBoolParam mismatch")
	}
}
