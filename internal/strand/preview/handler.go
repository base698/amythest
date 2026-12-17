// Package preview serves one published Strand file or one of its declared
// assets. The handler is deliberately independent of routing and store setup.
package preview

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
)

// Handler belongs on an exact private route. Keep Policy, its published
// manifests and Stores immutable during use. Swap snapshots to update grants
// or publications. The verifier checks the actual secret on every request.
type Handler struct {
	Policy        *access.Policy
	Stores        map[string]storage.Store // keyed by verified project ID
	SessionCookie string                   // empty disables browser sessions
	// Goal is an explicitly trusted HTML pin for this single-bead handler.
	// Ordinary HTML previews remain inert even for the same file.
	Goal *artifact.Pointer
	// Publication constrains links from a review to this immutable snapshot.
	Publication string
}

const (
	restrictions = "; default-src 'none'; script-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
	locked       = "sandbox" + restrictions
	plain        = "text/plain; charset=utf-8"
	private      = "private, no-store"
)

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("Cache-Control", private)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", locked)

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		header.Set("Allow", "GET, HEAD")
		fail(w, r, http.StatusMethodNotAllowed)
		return
	}
	q, ok := parse(r.URL.RawQuery)
	if !ok {
		fail(w, r, http.StatusBadRequest)
		return
	}
	if h.Policy == nil {
		fail(w, r, http.StatusServiceUnavailable)
		return
	}

	pin, err := h.authorize(h.proof(r), q)
	if err != nil {
		switch {
		case errors.Is(err, access.ErrUnauthenticated):
			header.Set("WWW-Authenticate", `Bearer realm="amythest"`)
			fail(w, r, http.StatusUnauthorized)
		case errors.Is(err, access.ErrUnknown):
			fail(w, r, http.StatusNotFound)
		default:
			fail(w, r, http.StatusForbidden)
		}
		return
	}

	if q.publication != "" && q.publication != h.Publication {
		fail(w, r, http.StatusConflict)
		return
	}
	store := h.Stores[q.ref.Project]
	if store == nil {
		fail(w, r, http.StatusServiceUnavailable)
		return
	}
	if q.view == "goal" {
		if h.Goal == nil || q.asset != "" || pin.Path != h.Goal.Path || pin.OID != h.Goal.OID ||
			pin.Size != h.Goal.Size || extension(pin.Path) != ".html" {
			fail(w, r, http.StatusNotFound)
			return
		}
		if pin.Size > 12<<20 {
			fail(w, r, http.StatusRequestEntityTooLarge)
			return
		}
	}
	render := q.view == "preview" && document(pin.Path)
	if render && pin.Size > maxDocument {
		fail(w, r, http.StatusRequestEntityTooLarge)
		return
	}
	src, err := open(r.Context(), store, pin)
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrIntegrity):
			fail(w, r, http.StatusBadGateway)
		case errors.Is(err, fs.ErrNotExist):
			fail(w, r, http.StatusNotFound)
		default:
			fail(w, r, http.StatusServiceUnavailable)
		}
		return
	}
	defer src.Close()
	if q.view == "goal" {
		// Isolate interactive reports from the session, same-origin storage
		// and network. Only the report's embedded resources are available.
		header.Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		header.Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, r, "", time.Time{}, src)
		return
	}
	if render {
		serveDocument(w, r, q.ref, pin, src)
		return
	}
	serveBytes(w, r, q.view, pin, src)
}

// An Authorization header, even an empty or ambiguous one, precludes
// falling back to an ambient session. Never look for credentials in the URL.
func (h Handler) proof(r *http.Request) access.Proof {
	if fields := r.Header.Values("Authorization"); len(fields) != 0 {
		scheme, token, _ := strings.Cut(fields[0], " ")
		if len(fields) == 1 && strings.EqualFold(scheme, "Bearer") && !strings.ContainsAny(token, " \t\r\n,") {
			return access.Proof{Bearer: token}
		}
		return access.Proof{}
	}
	if h.SessionCookie != "" {
		if cookies := r.CookiesNamed(h.SessionCookie); len(cookies) == 1 {
			return access.Proof{Cookie: cookies[0].Value}
		}
	}
	return access.Proof{}
}

type request struct {
	ref                            strand.BeadRef
	name, asset, view, publication string
}

func parse(raw string) (request, bool) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return request{}, false
	}
	for k, v := range values {
		switch k {
		case "project", "bead", "path", "view", "asset", "publication":
		default:
			return request{}, false
		}
		if len(v) != 1 || !ValidName(v[0]) {
			return request{}, false
		}
	}
	q := request{
		ref:         strand.BeadRef{Project: values.Get("project"), Bead: values.Get("bead")},
		publication: values.Get("publication"), name: values.Get("path"), asset: values.Get("asset"), view: values.Get("view"),
	}
	return q, q.ref.Project != "" && q.ref.Bead != "" && q.name != "" &&
		(q.view == "raw" || q.view == "preview" || q.view == "goal")
}

// ValidName checks a decoded project, bead or path. Disallow ambiguous URL
// syntax, including residual escapes, even for a literal manifest filename.
func ValidName(s string) bool {
	return s != "." && strings.TrimSpace(s) != "" && utf8.ValidString(s) && fs.ValidPath(s) &&
		!strings.ContainsAny(s, `\:%?#`) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (h Handler) authorize(proof access.Proof, q request) (artifact.Pointer, error) {
	now := time.Now()
	parent, err := h.Policy.Artifact(proof, q.ref, q.name, now)
	if err != nil || q.asset == "" {
		return parent, err
	}
	if !slices.Contains(parent.Assets, q.asset) {
		return artifact.Pointer{}, access.ErrUnknown
	}
	// Both paths are already valid. Never clean an untrusted path into a hit.
	target := path.Join(path.Dir(parent.Path), q.asset)
	return h.Policy.Artifact(proof, q.ref, target, now)
}

// Do not expose storage errors, paths, hashes or authentication details.
func fail(w http.ResponseWriter, r *http.Request, status int) {
	w.Header().Set("Content-Type", plain)
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		io.WriteString(w, http.StatusText(status)+"\n")
	}
}
