package httpx

import (
	"net/http"
	"strings"
	"sync"
)

type readyCheck struct {
	name string
	fn   func() error
}

// Readiness is a small registry of named checks; the service is ready when
// every check passes.
type Readiness struct {
	mu     sync.RWMutex
	checks []readyCheck
}

// Register adds a named readiness check.
func (r *Readiness) Register(name string, fn func() error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checks = append(r.checks, readyCheck{name: name, fn: fn})
}

// Failed returns the names of failing checks (empty = ready).
func (r *Readiness) Failed() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var failed []string
	for _, c := range r.checks {
		if err := c.fn(); err != nil {
			failed = append(failed, c.name)
		}
	}
	return failed
}

// HandleLiveness is deliberately dependency-free: the process is up and the
// HTTP stack answers.
func HandleLiveness(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// HandleReadiness writes 200 when every check passes, or 503 naming failures.
func (r *Readiness) HandleReadiness(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	failed := r.Failed()
	if len(failed) == 0 {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
		return
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"status":"unavailable","failed":["` + strings.Join(failed, `","`) + `"]}`))
}

// HandleHealthLegacy keeps the historical /health contract (plain "ok", 200)
// while mirroring readiness for orchestrators that still point at it.
func (r *Readiness) HandleHealthLegacy(w http.ResponseWriter, _ *http.Request) {
	if failed := r.Failed(); len(failed) > 0 {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok"))
}
