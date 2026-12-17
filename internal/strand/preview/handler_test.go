package preview_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gcs"
	"github.com/base698/amythest/internal/strand/preview"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/storage"
)

const (
	route    = "/notes/api/strand/artifact"
	cookie   = "browser"
	token    = "herdr"
	doc      = "guide/notes & results.md"
	photo    = "media/one & two.PNG"
	png      = "\x89PNG\r\n\x1a\nsynthetic"
	wav      = "RIFF\x00\x00\x00\x00WAVEfmt "
	video    = "\x1a\x45\xdf\xa3synthetic"
	markdown = "# Results\n\n**Done**\n- *One*\n- Two\n\n1. Check\n> Review\n" +
		"![One & two](./media/one%20%26%20two.PNG)\n" +
		"![[media/sound.wav|Listen]]\n![Film](media/movie.webm)\n" +
		"[Details](report.html)\n"
	report = `<!doctype html><h2 onclick="alert(1)">Result</h2><img src="media/one%20%26%20two.PNG"><script>fetch('/private')</script>`
)

type file struct {
	name, body string
	assets     []string
}

var bundle = []file{
	{doc, markdown, []string{photo, "media/sound.wav", "media/movie.webm", "report.html"}},
	{"guide/" + photo, png, nil},
	{"guide/media/sound.wav", wav, nil},
	{"guide/media/movie.webm", video, nil},
	{"guide/report.html", report, []string{photo}},
	{"guide/other.txt", "unrelated", nil},
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func pin(f file) artifact.Pointer {
	return artifact.Pointer{Path: f.name, Size: int64(len(f.body)), Author: "producer", Assets: f.assets,
		OID: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(f.body)))}
}

func local(t *testing.T, files ...file) *storage.Local {
	t.Helper()
	s, err := storage.NewLocal(t.TempDir())
	must(t, err)
	for _, f := range files {
		must(t, s.Put(t.Context(), pin(f), strings.NewReader(f.body)))
	}
	return s
}

type logins struct {
	revoked bool
	checks  int
}

func (l *logins) Verify(secret string, _ time.Time) (auth.Session, error) {
	l.checks++
	if l.revoked || secret != "test-cookie" {
		return auth.Session{}, auth.ErrInvalidSession
	}
	return auth.Session{User: "reader"}, nil
}

func (l *logins) Credential(secret string, _ time.Time) (auth.Credential, error) {
	l.checks++
	if l.revoked || secret != "test-bearer" {
		return auth.Credential{}, auth.ErrInvalidSession
	}
	return auth.Credential{Kind: "reader", ClientID: "native"}, nil
}

func manifest(files []file) artifact.Manifest {
	m := artifact.Manifest{Version: artifact.Version, Bead: "wg-1", Inputs: []string{files[0].name},
		Stores: map[string]string{"origin": "sftp://ignored.invalid/secret"}}
	for _, f := range files {
		m.Artifacts = append(m.Artifacts, pin(f))
	}
	return m
}

func handler(t *testing.T, store storage.Store, files ...file) (preview.Handler, *logins) {
	t.Helper()
	return published(t, store, manifest(files))
}

func published(t *testing.T, store storage.Store, m artifact.Manifest) (preview.Handler, *logins) {
	t.Helper()
	l := &logins{}
	pol := access.New(l)
	for _, project := range []string{"alpha", "beta"} {
		g := strand.Graph{ProjectID: project, Nodes: []*strand.Node{{ID: m.Bead}}}
		must(t, pol.SetProject(access.Project{Graph: g, Rules: review.New(access.Parents(g)),
			Published: map[string]artifact.Manifest{m.Bead: m}}))
	}
	must(t, pol.SetGrant(access.User("reader"), "alpha", access.Read))
	must(t, pol.SetGrant(access.Client("native"), "alpha", access.Read))
	return preview.Handler{Policy: pol, Stores: map[string]storage.Store{"alpha": store, "beta": store}, SessionCookie: "session"}, l
}

func query(name, view string) string {
	return "?" + url.Values{"project": {"alpha"}, "bead": {"wg-1"}, "path": {name}, "view": {view}}.Encode()
}

func request(q, client string) *http.Request {
	r := httptest.NewRequest("GET", route+q, nil)
	switch client {
	case cookie:
		r.AddCookie(&http.Cookie{Name: "session", Value: "test-cookie"})
	case token:
		r.Header.Set("Authorization", "Bearer test-bearer")
	}
	return r
}

func send(t *testing.T, h http.Handler, r *http.Request, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d, body %.150q", r.Method, r.URL, w.Code, status, w.Body.String())
	}
	headers := w.Header()
	csp := headers.Get("Content-Security-Policy")
	want := "sandbox; default-src 'none'; script-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
	if status == 200 && r.URL.Query().Get("view") == "preview" && headers.Get("Content-Type") == "text/html; charset=utf-8" {
		want = strings.Replace(want, "sandbox;", "sandbox allow-same-origin;", 1) + "; img-src 'self'; media-src 'self'"
	}
	if csp != want ||
		headers.Get("X-Content-Type-Options") != "nosniff" ||
		headers.Get("Cache-Control") != "private, no-store" || headers.Get("Referrer-Policy") != "no-referrer" ||
		headers.Get("Location") != "" || headers.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unsafe headers: %v", headers)
	}
	if r.Method == "HEAD" && w.Body.Len() != 0 {
		t.Fatal("HEAD returned bytes")
	}
	if status >= 400 && r.Method != "HEAD" && w.Body.String() != http.StatusText(status)+"\n" {
		t.Fatalf("unexpected error body %q", w.Body.String())
	}
	return w
}

func check(t *testing.T, w *httptest.ResponseRecorder, mime, body string) {
	t.Helper()
	if got := w.Header().Get("Content-Type"); got != mime || w.Body.String() != body {
		t.Fatalf("got %s %.250q, want %s %.250q", got, w.Body.String(), mime, body)
	}
}

// Pull the exact query references a client would receive, including escaping.
var link = regexp.MustCompile(` (?:src|href)="([^"]*)"`)

func links(t *testing.T, w *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	body := w.Body.String()
	if w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("wrong preview type %q", w.Header().Get("Content-Type"))
	}
	for _, forbidden := range []string{"ignored.invalid", "storage.googleapis.com", "test-bearer", "test-cookie", "server-secret", "sha256:", "<script", "onclick=", "fetch("} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("unsafe preview with %q: %s", forbidden, body)
		}
	}
	refs := map[string]string{}
	for _, m := range link.FindAllStringSubmatch(body, -1) {
		q := html.UnescapeString(m[1])
		u, err := url.Parse(q)
		must(t, err)
		v := u.Query()
		if !strings.HasPrefix(q, "?") || v.Get("asset") == "" || v.Get("project") != "alpha" ||
			v.Get("bead") != "wg-1" || len(v) != 5 || u.Fragment != "" {
			t.Fatalf("unexpected reference %q", q)
		}
		refs[v.Get("asset")] = q
	}
	return refs
}

// bucket only answers GCS object reads and the listing that confirms a miss.
// There is no listener, default transport or real token source.
type bucket struct {
	t             *testing.T
	data          map[string]string
	calls, status int
}

func remote(t *testing.T, files ...file) (*gcs.Store, *bucket) {
	t.Helper()
	b := &bucket{t: t, data: map[string]string{}}
	for _, f := range files {
		b.data[strings.TrimPrefix(pin(f).OID, "sha256:")] = f.body
	}
	s, err := gcs.New(local(t), "gs://private-bucket/project", gcs.Bearer{
		Token: func(context.Context) (string, error) { return "server-secret", nil }, Base: b,
	})
	must(t, err)
	return s, b
}

func (b *bucket) RoundTrip(r *http.Request) (*http.Response, error) {
	b.calls++
	if r.Method != "GET" || r.URL.Host != "storage.googleapis.com" || r.Header.Get("Authorization") != "Bearer server-secret" || r.Header.Get("Cookie") != "" {
		b.t.Fatalf("unexpected store request %v", r)
	}
	const root = "/storage/v1/b/private-bucket/o"
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "text/html") // untrusted upstream metadata
	switch {
	case b.status == -1:
		return nil, errors.New("private transport detail")
	case b.status != 0:
		w.WriteHeader(b.status)
		io.WriteString(w, "private bucket error")
	case r.URL.Path == root && strings.HasPrefix(r.URL.Query().Get("prefix"), "project/sha256/"):
		io.WriteString(w, `{"items":[]}`)
	case strings.HasPrefix(r.URL.Path, root+"/project/sha256/") && r.URL.Query().Get("alt") == "media":
		key := strings.TrimPrefix(r.URL.Path, root+"/project/sha256/")
		if value, ok := b.data[key]; ok {
			io.WriteString(w, value)
		} else {
			w.WriteHeader(404)
		}
	default:
		b.t.Fatalf("unexpected bucket URL %s", r.URL)
	}
	return w.Result(), nil
}

func TestBundles(t *testing.T) {
	for _, mode := range []string{"offline", "remote"} {
		t.Run(mode, func(t *testing.T) {
			// Open a pinned bundle once on the server. Request handling
			// must not require a live recheck of the whole revision.
			rawManifest, err := json.Marshal(manifest(bundle))
			must(t, err)
			root := file{"manifest.json", string(rawManifest), nil}
			files := append([]file{root}, bundle...)
			var s storage.Store
			var b *bucket
			if mode == "remote" {
				s, b = remote(t, files...)
			} else {
				s = local(t, files...)
			}
			m, err := gcs.Resolve(t.Context(), s, pin(root))
			must(t, err)
			h, _ := published(t, s, m)
			if b != nil {
				b.calls = 0
			}
			var first string
			for _, client := range []string{cookie, token} {
				raw := send(t, h, request(query(doc, "raw"), client), 200)
				check(t, raw, "text/plain; charset=utf-8", markdown)
				page := send(t, h, request(query(doc, "preview"), client), 200)
				if first != "" && page.Body.String() != first {
					t.Fatal("different rendering for the two clients")
				}
				first = page.Body.String()
				for _, want := range []string{"<h1>Results</h1>", "<strong>Done</strong>", "<li><em>One</em></li>",
					"<ol>", "<blockquote>Review</blockquote>", "<img ", `alt="One &amp; two"`, "<audio controls", "<video controls", "<a href="} {
					if !strings.Contains(first, want) {
						t.Fatalf("missing %q in %s", want, first)
					}
				}
				refs := links(t, page)
				if len(refs) != 4 {
					t.Fatalf("references %v", refs)
				}
				img := send(t, h, request(refs[photo], client), 200)
				check(t, img, "image/png", png)
				audio := send(t, h, request(refs["media/sound.wav"], client), 200)
				check(t, audio, "audio/wave", wav)
				movie := request(refs["media/movie.webm"], client)
				movie.Header.Set("Range", "bytes=2-5")
				clip := send(t, h, movie, 206)
				check(t, clip, "video/webm", video[2:6])
				head := request(refs["media/movie.webm"], client)
				head.Method = "HEAD"
				if send(t, h, head, 200).Header().Get("Content-Length") != fmt.Sprint(len(video)) {
					t.Fatal("missing media length")
				}
				details := send(t, h, request(refs["report.html"], client), 200)
				nested := links(t, details)
				if !strings.Contains(details.Body.String(), "<h2>Result</h2>") ||
					len(nested) != 1 || !strings.Contains(nested[photo], "path=guide%2Freport.html") {
					t.Fatalf("bad nested document %s", details.Body)
				}
				check(t, send(t, h, request(nested[photo], client), 200), "image/png", png)
				if b != nil {
					if b.calls != 5 {
						t.Fatalf("unexpected remote reads %d", b.calls)
					}
					b.status = -1 // second pass must use the verified cache
				}
			}
		})
	}
}
