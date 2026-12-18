package server

import (
	"net/http/httptest"
	"testing"

	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand/access"
)

// A session searches as its user. A reader token has no user; in private
// mode it searches as the one login user, the owner. Nothing else does.
func TestSearchActor(t *testing.T) {
	s := &Server{cfg: config.Config{AuthMode: "private"}, owner: "alice"}
	r := httptest.NewRequest("GET", "/api/search?q=x", nil)
	if got := s.searchActor(r); got != "" {
		t.Fatalf("anonymous: %q", got)
	}
	session := r.WithContext(withVerifiedSession(r.Context(), auth.Session{User: "bob"}))
	if got := s.searchActor(session); got != access.User("bob") {
		t.Fatalf("session: %q", got)
	}
	reader := r.WithContext(withReaderCredential(r.Context()))
	if got := s.searchActor(reader); got != access.User("alice") {
		t.Fatalf("reader: %q", got)
	}
	s.cfg.AuthMode = ""
	if got := s.searchActor(reader); got != "" {
		t.Fatalf("reader outside private mode: %q", got)
	}
}
