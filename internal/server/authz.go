package server

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
)

type verifiedSessionKey struct{}

// readerCredentialKey marks a request authenticated by a reader bearer token.
type readerCredentialKey struct{}

func withReaderCredential(ctx context.Context) context.Context {
	return context.WithValue(ctx, readerCredentialKey{}, true)
}

func withVerifiedSession(ctx context.Context, session auth.Session) context.Context {
	return context.WithValue(ctx, verifiedSessionKey{}, session)
}

// requireKanbanSession authorizes a request that mutates the vault. Vault
// writes fail closed: without configured kanban credentials there are no
// sessions, so editing is disabled entirely rather than open to anyone who
// can reach the listener.
func (s *Server) requireKanbanSession(w http.ResponseWriter, r *http.Request, action string) bool {
	_, ok := s.verifiedKanbanSession(w, r, action)
	return ok
}

func (s *Server) verifiedKanbanSession(w http.ResponseWriter, r *http.Request, action string) (auth.Session, bool) {
	if s.kanbanAuth == nil {
		http.Error(w, "editing is disabled: kanban credentials are not configured", http.StatusForbidden)
		return auth.Session{}, false
	}
	if session, ok := r.Context().Value(verifiedSessionKey{}).(auth.Session); ok && session.User != "" {
		return session, true
	}
	cookie, err := r.Cookie(kanbanSessionCookie)
	if err != nil {
		http.Error(w, "sign in to the kanban to "+action, http.StatusUnauthorized)
		return auth.Session{}, false
	}
	session, err := s.kanbanAuth.Verify(cookie.Value, time.Now())
	if err != nil {
		http.Error(w, "session expired: sign in to the kanban again", http.StatusUnauthorized)
		return auth.Session{}, false
	}
	return session, true
}

func (s *Server) requireKanbanSessionCSRF(w http.ResponseWriter, r *http.Request, action string) bool {
	session, ok := s.verifiedKanbanSession(w, r, action)
	if !ok {
		return false
	}
	got := r.Header.Get("X-CSRF-Token")
	if session.CSRF == "" || subtle.ConstantTimeCompare([]byte(got), []byte(session.CSRF)) != 1 {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return false
	}
	return true
}
