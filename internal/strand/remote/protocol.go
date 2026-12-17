// Package remote synchronizes proposed content changes between an independent
// embedded Beads checkout and a private, authoritative Strand writer.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/store"
)

const (
	SyncPath     = "/api/strand/sync"
	ArtifactPath = "/api/strand/artifact"
	maxView      = 32 << 20
	maxPatch     = 1 << 20
)

var (
	ErrOffline     = errors.New("server unreachable, retry after reconnecting")
	ErrUnavailable = errors.New("server unavailable, check the writer before retrying")
	ErrProtocol    = errors.New("invalid Strand sync request or response")
	ErrConflict    = errors.New("conflicting edits, compare both versions before resolving")
	ErrUnsupported = errors.New("changes outside content sync remain, inspect remote status")
	ErrRefused     = errors.New("server refused edits to some beads, inspect the report before retrying")
)

// Fields is the complete sync surface. In particular, accepting a replica's
// assignee or status would let an offline edit masquerade as a claim.
type Fields struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Acceptance  string `json:"acceptance_criteria"`
	Priority    int    `json:"priority"`
}

// A truncated or incompatible projection must never look like a request to
// clear a description, acceptance criteria or priority during pull.
func (f *Fields) UnmarshalJSON(data []byte) error {
	var row struct {
		Title       *string `json:"title"`
		Description *string `json:"description"`
		Acceptance  *string `json:"acceptance_criteria"`
		Priority    *int    `json:"priority"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&row) != nil || row.Title == nil || row.Description == nil ||
		row.Acceptance == nil || row.Priority == nil || strings.TrimSpace(*row.Title) == "" ||
		*row.Priority < 0 || *row.Priority > 4 {
		return ErrProtocol
	}
	*f = Fields{*row.Title, *row.Description, *row.Acceptance, *row.Priority}
	return nil
}

type View struct {
	ProjectID string            `json:"project_id"`
	Revision  string            `json:"revision"`
	Actor     access.Identity   `json:"actor"`
	Beads     map[string]Fields `json:"beads"`
}

// Patch has no extension map, metadata, identity or review fields. A nil
// field preserves the value at exactly Revision.
type Patch struct {
	Revision    string  `json:"revision"`
	ID          string  `json:"id"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	Acceptance  *string `json:"acceptance_criteria,omitempty"`
	Priority    *int    `json:"priority,omitempty"`
}

func (p Patch) edit() store.Edit {
	return store.Edit{Title: p.Title, Description: p.Description, Acceptance: p.Acceptance, Priority: p.Priority}
}

func (p Patch) valid() bool {
	return p.ID != "" && p.Revision != "" && p.editable() &&
		(p.Title == nil || strings.TrimSpace(*p.Title) != "" && !strings.ContainsAny(*p.Title, "\x00\r\n")) &&
		(p.Description == nil || !strings.ContainsRune(*p.Description, 0)) &&
		(p.Acceptance == nil || !strings.ContainsRune(*p.Acceptance, 0)) &&
		(p.Priority == nil || *p.Priority >= 0 && *p.Priority <= 4)
}

func (p Patch) editable() bool {
	return p.Title != nil || p.Description != nil || p.Acceptance != nil || p.Priority != nil
}

func (p Patch) matches(f Fields) bool {
	return (p.Title == nil || *p.Title == f.Title) && (p.Priority == nil || *p.Priority == f.Priority) &&
		(p.Description == nil || *p.Description == f.Description) && (p.Acceptance == nil || *p.Acceptance == f.Acceptance)
}

func decode(r io.Reader, limit int64, dst any) error {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return ErrProtocol
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return ErrProtocol
	}
	return nil
}

func endpoint(base, project string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return "", errors.New("use a credential-free HTTPS base URL or numeric loopback HTTP URL")
	}
	u = u.JoinPath(SyncPath)
	u.RawQuery = url.Values{"project": {project}}.Encode()
	return u.String(), nil
}

// No ambient cookie jar, proxy, redirect following, or automatic write retry.
var direct = &http.Transport{IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 10 * time.Second}

type Client struct {
	Transport http.RoundTripper // optional, e.g. an in-process test endpoint
	Bearer    string            `json:"-"`
}

func (c Client) exchange(ctx context.Context, base, project string, patch *Patch) (View, error) {
	var zero View
	address, err := endpoint(base, project)
	if err != nil {
		return zero, err
	}
	if c.Bearer == "" || strings.ContainsAny(c.Bearer, " \t\r\n,") {
		return zero, access.ErrUnauthenticated
	}
	method := http.MethodGet
	var body io.Reader
	if patch != nil {
		buf, err := json.Marshal(patch)
		if err != nil || len(buf) > maxPatch || !patch.valid() {
			return zero, ErrProtocol
		}
		body, method = bytes.NewReader(buf), http.MethodPatch
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return zero, ErrProtocol
	}
	req.Header.Set("Authorization", "Bearer "+c.Bearer)
	req.Header.Set("Cache-Control", "no-cache")
	if patch != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	transport := c.Transport
	if transport == nil {
		transport = direct
	}
	client := http.Client{Transport: transport, Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return zero, ErrOffline
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return zero, access.ErrUnauthenticated
	case http.StatusForbidden:
		return zero, access.ErrForbidden
	case http.StatusNotFound:
		return zero, access.ErrUnknown
	case http.StatusConflict:
		return zero, store.ErrStale
	default:
		if res.StatusCode >= 500 || res.StatusCode == 429 {
			return zero, ErrUnavailable
		}
		return zero, ErrProtocol
	}
	var v View
	if decode(res.Body, maxView, &v) != nil || v.Revision == "" || v.Actor == "" || v.Beads == nil {
		return zero, ErrProtocol
	}
	if v.ProjectID != project {
		return zero, store.ErrProject
	}
	if _, ok := v.Beads[""]; ok {
		return zero, ErrProtocol
	}
	return v, nil
}
