package server

import (
	"encoding/base64"
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gcs"
	"github.com/base698/amythest/internal/strand/storage"
)

const (
	artifactQuery  = "?project=lab&bead=wg-test"
	artifactNote   = "review/Results & notes.md"
	artifactText   = "# Run results\n![Trace](plots/trace%201.gif)\n<script>bad()</script>\n"
	artifactReport = `<h1 onclick="bad()">Summary</h1><script>bad()</script><img src="plots/trace%201.gif">`
)

func checkArtifact(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func artifactSettings(t *testing.T, grants ...strandapi.Publication) string {
	t.Helper()
	raw, err := json.Marshal(grants)
	checkArtifact(t, err)
	return string(raw)
}

// Generate a content-addressed bundle, including a file outside the selected
// handoff. Publish to a temporary local store only.
func artifactFixture(t *testing.T, data, bead string) (strandapi.Publication, string) {
	t.Helper()
	root := filepath.Join(data, "strand-objects")
	store, err := storage.NewLocal(root)
	checkArtifact(t, err)
	dir := t.TempDir()
	gif, err := base64.StdEncoding.DecodeString("R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==")
	checkArtifact(t, err)
	m := artifact.Manifest{Version: artifact.Version, Bead: bead,
		Inputs: []string{artifactNote, "review/report.html"},
		Stores: map[string]string{"archive": "sftp://unused.invalid/private"}}
	var media string
	for name, src := range map[string]string{
		artifactNote: artifactText, "review/report.html": artifactReport,
		"review/plots/trace 1.gif": string(gif), "review/other.txt": "unselected",
	} {
		file := filepath.Join(dir, name)
		checkArtifact(t, os.MkdirAll(filepath.Dir(file), 0700))
		checkArtifact(t, os.WriteFile(file, []byte(src), 0600))
		p, err := artifact.Capture(dir, name, "local producer")
		checkArtifact(t, err)
		switch name {
		case artifactNote, "review/report.html":
			p.Assets = []string{"plots/trace 1.gif"}
		case "review/plots/trace 1.gif":
			media = filepath.Join(root, "sha256", strings.TrimPrefix(p.OID, "sha256:"))
		}
		m.Artifacts = append(m.Artifacts, p)
	}
	p, err := gcs.Publish(t.Context(), store, dir, m, "fixture")
	checkArtifact(t, err)
	return strandapi.Publication{Project: "lab", Bead: m.Bead, Reader: "owner", OID: p.OID, Size: p.Size}, media
}

func artifactServer(t *testing.T, data, mode, setting string) (*Server, string) {
	t.Helper()
	for _, key := range []string{"KANBAN_USERNAME", "KANBAN_PASSWORD", "KANBAN_SESSION_SECRET", "AMYTHEST_MCP_TOKEN", "AMYTHEST_STRAND_HISTORY", "AMYTHEST_STRAND_EDITS"} {
		t.Setenv(key, "")
	}
	t.Setenv("KANBAN_ROOT", t.TempDir())
	t.Setenv("AMYTHEST_USERNAME", "owner")
	t.Setenv("AMYTHEST_PASSWORD", "synthetic test password")
	t.Setenv("AMYTHEST_SESSION_SECRET", strings.Repeat("x", 32))
	t.Setenv("AMYTHEST_STRAND_ARTIFACTS", setting)
	snapshot := filepath.Join(t.TempDir(), "fake.jsonl")
	checkArtifact(t, os.WriteFile(snapshot, []byte(`{"id":"wg-test","metadata":{"artifacts":[{"path":"forged.txt","target":"/private/fake","reader":"owner"}]}}`), 0600))
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", snapshot)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"lab":"`+snapshot+`"}`)
	s := hardenedServer(t, func(c *config.Config) { c.DataDir = data; c.AuthMode = mode })
	token, _, err := s.kanbanAuth.NewSession(time.Now())
	checkArtifact(t, err)
	return s, token
}

func artifactGet(t *testing.T, s *Server, token, target string, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", target, nil)
	if token != "" {
		r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s: got %d want %d: %.120s", target, w.Code, status, w.Body.String())
	}
	if status >= 400 {
		for _, bad := range []string{"local producer", "Run results", "sha256:", s.cfg.DataDir, "unused.invalid", artifactNote} {
			if strings.Contains(w.Body.String(), bad) {
				t.Fatalf("leak in %d", status)
			}
		}
	}
	return w
}

func TestStrandArtifactRoutes(t *testing.T) {
	data := t.TempDir()
	grant, media := artifactFixture(t, data, "wg-test")
	sibling, _ := artifactFixture(t, data, "wg-sibling")
	sibling.Reader = "someone-else"
	denied := grant
	denied.Project, denied.Reader = "other", "someone-else"
	s, session := artifactServer(t, data, "private", artifactSettings(t, grant, denied, sibling))
	list := strandapi.ArtifactListPath + artifactQuery
	base := strandapi.ArtifactFilePath + artifactQuery + "&path=" + url.QueryEscape(artifactNote)
	// Optional in-memory replay for the web test. Only synthetic bytes and
	// explicitly selected response headers cross the process boundary.
	type replay struct {
		Body             []byte
		Type, CSP, Frame string
	}
	responses := map[string]replay{}
	get := func(target string) *httptest.ResponseRecorder {
		t.Helper()
		w := artifactGet(t, s, session, target, 200)
		if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
			w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("X-Frame-Options") != "DENY" ||
			strings.Contains(w.Body.String(), session) || strings.Contains(w.Body.String(), "unused.invalid") {
			t.Fatalf("private response expected for %s", target)
		}
		responses[target] = replay{w.Body.Bytes(), w.Header().Get("Content-Type"),
			w.Header().Get("Content-Security-Policy"), w.Header().Get("X-Frame-Options")}
		return w
	}
	catalog := get(list)
	want, _ := json.Marshal([]strandapi.ArtifactEntry{{Path: artifactNote, Size: int64(len(artifactText))}, {Path: "review/report.html", Size: int64(len(artifactReport))}})
	if strings.TrimSpace(catalog.Body.String()) != string(want) {
		t.Fatalf("unexpected list %s", catalog.Body)
	}
	// A link pinned during review must keep its publication when
	// fetching a document’s assets. No grant or object ID is sent.
	bundles := s.strand().Bundles(artifactSettings(t, grant))
	var publication string
	for _, b := range bundles {
		publication = b.Handler.Publication
	}
	if len(publication) != 64 || strings.Contains(grant.OID, publication) {
		t.Fatal("expected opaque version")
	}
	checked := artifactGet(t, s, session, base+"&view=preview&publication="+publication, 200)
	if !strings.Contains(checked.Body.String(), "publication="+publication) {
		t.Fatal("asset lost publication")
	}
	artifactGet(t, s, session, base+"&view=raw&publication=stale", 409)
	artifactGet(t, s, session, base+"&view=preview&publication="+publication+"&publication="+publication, 400)
	raw := get(base + "&view=raw")
	if raw.Body.String() != artifactText || raw.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatal("wrong raw document")
	}

	var asset string
	for _, name := range []string{artifactNote, "review/report.html"} {
		u := strandapi.ArtifactFilePath + artifactQuery + "&path=" + url.QueryEscape(name)
		for _, view := range []string{"raw", "preview"} {
			w := get(u + "&view=" + view)
			csp := w.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "script-src 'none'") || strings.Contains(csp, "allow-scripts") {
				t.Fatal(csp)
			}
			if view == "raw" {
				if !strings.HasPrefix(csp, "sandbox;") || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
					t.Fatal("unlocked raw file")
				}
				continue
			}
			if !strings.HasPrefix(csp, "sandbox allow-same-origin;") || !strings.Contains(csp, "img-src 'self'") ||
				!strings.Contains(w.Body.String(), "<h1>") || strings.Contains(w.Body.String(), "<script") || strings.Contains(w.Body.String(), "onclick") {
				t.Fatal("unsafe preview", csp, w.Body)
			}
			match := regexp.MustCompile(`<img src="(\?[^"]+)"`).FindStringSubmatch(w.Body.String())
			if match == nil {
				t.Fatal("missing relative image")
			}
			asset = strandapi.ArtifactFilePath + html.UnescapeString(match[1])
			image := get(asset)
			if image.Header().Get("Content-Type") != "image/gif" || !strings.HasPrefix(image.Header().Get("Content-Security-Policy"), "sandbox;") ||
				!strings.HasPrefix(image.Body.String(), "GIF89a") {
				t.Fatal("incorrect image")
			}
		}
	}
	bearer, _, err := s.kanbanAuth.CreateCredential("synthetic", "reader", time.Now(), time.Hour)
	checkArtifact(t, err)
	for _, target := range []string{list, base + "&view=raw", base + "&view=preview", asset} {
		artifactGet(t, s, "", target, 401)
		artifactGet(t, s, session, strings.Replace(target, "project=lab", "project=other", 1), 403)
		artifactGet(t, s, session, strings.Replace(target, "bead=wg-test", "bead=wg-sibling", 1), 403)
		artifactGet(t, s, session, strings.Replace(target, "bead=wg-test", "bead=unknown", 1), 404)
		artifactGet(t, s, session, target+"&project=lab", 400)
		artifactGet(t, s, session, target+"&oid="+grant.OID, 400)
		for _, tc := range []struct {
			header, value string
			code          int
		}{
			{"Authorization", "Bearer " + bearer, 403}, {"Authorization", "Bearer invalid", 401}, {"Origin", "https://elsewhere.invalid", 403},
		} {
			r := httptest.NewRequest("GET", target, nil)
			r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: session})
			r.Header.Set(tc.header, tc.value)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != tc.code {
				t.Fatalf("%s: %s got %d", target, tc.header, w.Code)
			}
		}
	}
	for _, name := range []string{"forged.txt", "review/other.txt", "manifest.json"} {
		artifactGet(t, s, session, strandapi.ArtifactFilePath+artifactQuery+"&view=raw&path="+name, 404)
	}
	artifactGet(t, s, session, base+"&view=raw&asset=other.txt", 404)
	artifactGet(t, s, session, base+"&view=preview&asset=%252e%252e%252fsecret", 400)
	original, err := os.ReadFile(media)
	checkArtifact(t, err)
	original[0] ^= 1
	checkArtifact(t, os.WriteFile(media, original, 0600))
	artifactGet(t, s, session, asset, 502)
	checkArtifact(t, os.Rename(media, media+".missing"))
	artifactGet(t, s, session, asset, 404)
	get(base + "&view=preview")
	checkArtifact(t, s.kanbanAuth.RevokeSession(session))
	artifactGet(t, s, session, list, 401)
	artifactGet(t, s, session, asset, 401)
	if os.Getenv("STRAND_ARTIFACT_REPLAY") == "1" {
		encoded, err := json.Marshal(responses)
		checkArtifact(t, err)
		t.Logf("ARTIFACT_FIXTURE %s", encoded)
	}
}

func TestStrandArtifactsRequirePrivateGrant(t *testing.T) {
	for _, mode := range []string{"off", "unset", "duplicate", "ambiguous reader", "wrong bead", "wrong hash", "untrusted path", "missing reader"} {
		t.Run(mode, func(t *testing.T) {
			data := t.TempDir()
			g, _ := artifactFixture(t, data, "wg-test")
			setting := artifactSettings(t, g)
			auth := "private"
			switch mode {
			case "off":
				auth = "off"
			case "unset":
				setting = ""
			case "duplicate":
				setting = artifactSettings(t, g, g)
			case "ambiguous reader":
				setting = strings.Replace(setting, "{", `{"reader":"other",`, 1)
			case "wrong bead":
				g.Bead = "wg-2"
				setting = artifactSettings(t, g)
			case "wrong hash":
				g.OID = "sha256:" + strings.Repeat("1", 64)
				setting = artifactSettings(t, g)
			case "untrusted path":
				setting = strings.Replace(setting, "{", `{"path":"/tmp/forged",`, 1)
			case "missing reader":
				g.Reader = ""
				setting = artifactSettings(t, g)
			}
			s, session := artifactServer(t, data, auth, setting)
			artifactGet(t, s, session, strandapi.ArtifactListPath+"?project=lab&bead="+g.Bead, 404)
			artifactGet(t, s, session, strandapi.ArtifactFilePath+artifactQuery+"&path="+url.QueryEscape(artifactNote)+"&view=raw", 404)
		})
	}
}

func TestStrandGraphOutputVisibility(t *testing.T) {
	for _, reader := range []string{"owner", "other"} {
		t.Run(reader, func(t *testing.T) {
			data := t.TempDir()
			grant, _ := artifactFixture(t, data, "wg-test")
			grant.Reader = reader
			s, token := artifactServer(t, data, "private", artifactSettings(t, grant))
			res := artifactGet(t, s, token, strandURL+"?project=lab", 200)
			var view strandapi.View
			checkArtifact(t, json.Unmarshal(res.Body.Bytes(), &view))
			if len(view.Nodes) != 1 || (len(view.Nodes[0].Outputs) > 0) != (reader == "owner") {
				t.Fatal("wrong output scope")
			}
			for _, bad := range []string{"forged.txt", "sha256:", "local producer", "review/other.txt"} {
				if strings.Contains(res.Body.String(), bad) {
					t.Fatal("exposed unselected data")
				}
			}
			req := httptest.NewRequest("GET", strandURL+"?project=lab", nil)
			req.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
			req.Header.Set("Authorization", "Bearer test")
			if s.strand().Outputs(req, "lab", "wg-test") != nil {
				t.Fatal("mixed credentials reveal files")
			}
		})
	}
}

func TestStrandExplicitGoal(t *testing.T) {
	data := t.TempDir()
	g, _ := artifactFixture(t, data, "wg-test")
	target := strandapi.ArtifactFilePath + artifactQuery + "&path=review/report.html&view=goal"
	s, cookie := artifactServer(t, data, "private", artifactSettings(t, g))
	artifactGet(t, s, cookie, target, 404)
	g.Goal = "review/report.html"
	s, cookie = artifactServer(t, data, "private", artifactSettings(t, g))
	artifactGet(t, s, "", target, 401)
	artifactGet(t, s, cookie, target+"&view=goal", 400)
	artifactGet(t, s, cookie, target+"&asset=plots/trace+1.gif", 404)
	artifactGet(t, s, cookie, strandapi.ArtifactFilePath+artifactQuery+"&path="+url.QueryEscape(artifactNote)+"&view=goal", 404)
	res := artifactGet(t, s, cookie, target, 200)
	csp := res.Header().Get("Content-Security-Policy")
	if !strings.HasPrefix(csp, "sandbox allow-scripts; default-src 'none'") || strings.Contains(csp, "allow-same-origin") || res.Body.String() != artifactReport {
		t.Fatalf("expected isolated HTML, got %s", csp)
	}
	list := artifactGet(t, s, cookie, strandapi.ArtifactListPath+artifactQuery, 200)
	if strings.Count(list.Body.String(), `"goal":true`) != 1 {
		t.Fatal(list.Body.String())
	}
	g.Goal = "other.html"
	if s.strand().Bundles(artifactSettings(t, g)) != nil {
		t.Fatal("accepted unselected goal")
	}
}
