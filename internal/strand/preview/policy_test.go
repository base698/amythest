package preview_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/access"
)

func TestEveryRequestNeedsAccess(t *testing.T) {
	s, b := remote(t, bundle...)
	h, l := handler(t, s, bundle...)
	q := query(doc, "preview")
	for _, view := range []string{"raw", "preview"} {
		root := query(doc, view)
		send(t, h, request(root, ""), 401)
		send(t, h, request(strings.Replace(root, "alpha", "beta", 1), token), 403)
		send(t, h, request(strings.Replace(root, "alpha", "unknown", 1), cookie), 403)
		send(t, h, request(strings.Replace(root, "wg-1", "wg-2", 1), cookie), 404)
		send(t, h, request(query("unpublished.md", view), token), 404)
	}
	for _, header := range []string{"", "Basic test", "Bearer bad", "Bearer ", "Bearer test-bearer, bad"} {
		r := request(q, cookie)
		r.Header.Set("Authorization", header)
		send(t, h, r, 401)
	}
	r := request(q, token)
	r.Header.Add("Authorization", "Bearer test-bearer")
	send(t, h, r, 401)
	r = request(q, cookie)
	r.AddCookie(&http.Cookie{Name: "session", Value: "test-cookie"})
	send(t, h, r, 401)
	r = request(q, cookie)
	r.Method = "POST"
	send(t, h, r, 405)
	if b.calls != 0 {
		t.Fatal("rejected request reached the store")
	}

	page := send(t, h, request(q, cookie), 200)
	asset := links(t, page)[photo]
	if b.calls != 1 {
		t.Fatal("rendering fetched an asset")
	}
	send(t, h, request(asset, ""), 401)
	send(t, h, request(strings.Replace(asset, "alpha", "beta", 1), token), 403)
	send(t, h, request(q+"&asset=other.txt", cookie), 404) // published, but not declared here
	send(t, h, request(q+"&asset=missing.txt", token), 404)
	send(t, h, request(strings.Replace(asset, "wg-1", "missing", 1), cookie), 404)

	must(t, h.Policy.SetGrant(access.User("reader"), "alpha"))
	send(t, h, request(asset, cookie), 403)
	send(t, h, request(q, cookie), 403)
	if b.calls != 1 {
		t.Fatal("denied asset reached the store")
	}
	before := l.checks
	send(t, h, request(asset, token), 200)
	if l.checks-before != 2 {
		t.Fatal("asset needs fresh authorization for both paths")
	}

	// Revoking a secret takes effect even for warm cache hits and ranges.
	l.revoked = true
	for _, client := range []string{cookie, token} {
		for _, endpoint := range []string{q, asset, query("guide/"+photo, "raw")} {
			r := request(endpoint, client)
			r.Header.Set("Range", "bytes=0-1")
			send(t, h, r, 401)
			r.Method = "HEAD"
			send(t, h, r, 401)
		}
	}
	if b.calls != 2 {
		t.Fatal("revoked request reached the store")
	}
}

func TestInvalidPathsAndQuery(t *testing.T) {
	s, b := remote(t, bundle...)
	h, _ := handler(t, s, bundle...)
	q := query(doc, "preview")
	for _, bad := range []string{
		"", ".", "..", "./report.html", "../other.txt", "dir/../other.txt", "a//b", "a/./b", "a/",
		"/absolute", "//host/file", `..\other`, `C:\file`, "bad\nname", "bad\x00name", "\xff",
		"%2e%2e/out", "%252e%252e/out", "media%2fone.png", "x%5cfile", "file://local", "javascript:alert(1)",
		"report.html?path=evil", "report.html#x", pin(bundle[1]).OID,
	} {
		send(t, h, request(query(bad, "raw"), token), 400)
		send(t, h, request(q+"&asset="+url.QueryEscape(bad), cookie), 400)
	}
	for _, suffix := range []string{"&asset=%2e%2E%2Ffile", "&path=other.txt", "&asset=x&asset=y",
		"&project=beta", "&view=raw", "&store=origin", "&oid=any", "&token=secret", "&asset=%xz", "&bead=foo;key=value"} {
		send(t, h, request(q+suffix, cookie), 400)
	}
	for _, malformed := range []string{"", query(doc, "exec"), "?view=raw&project=alpha&bead=wg-1", "?path=a&view=raw"} {
		send(t, h, request(malformed, cookie), 400)
	}
	if b.calls != 0 {
		t.Fatal("invalid input reached the store")
	}
}

func TestMarkdownResolutionAndEscaping(t *testing.T) {
	bad := []string{"../ok.png", "sub/../ok.png", "sub//ok.png", "././ok.png", "%2e/ok.png",
		"%2e%2e/ok.png", "%252e%252e%252fok.png", "%2fok.png", "sub%2fok.png", "sub%5cok.png",
		"//bad.invalid/ok.png", "https://bad.invalid/", "/api/auth/session", "javascript:alert", "data:image/png,bad",
		"file:///tmp/ok.png", "other.png", "ok.png?x", "ok.png#x", "ok.png%00", "ok.png%", "ok.png%3fx"}
	var md strings.Builder
	for _, name := range bad {
		md.WriteString("![reject](" + name + ")\n")
	}
	md.WriteString("<img src=x onerror=bad>\n<script>unsafe()</script>\n" +
		"`![code](ok.png)`\n```html\n![code](ok.png)\n<iframe>\n```\n" +
		"![a\" onerror=\"b & <x>](ok.png)\n" +
		"![ok](<sub/ok.png> \"Chart\")\n![x](caf%C3%A9%2B%26.png)\n" +
		"[Read](page.md)\n![[file.pdf|Data]]\n")
	files := []file{
		{"dir/p.md", md.String(), []string{"ok.png", "sub/ok.png", "café+&.png", "page.md", "file.pdf"}},
		{"dir/ok.png", png, nil}, {"dir/sub/ok.png", png, nil}, {"dir/café+&.png", png, nil},
		{"dir/page.md", "# Inner", nil}, {"dir/file.pdf", "%PDF-", nil}, {"dir/other.png", png, nil},
	}
	h, _ := handler(t, local(t, files...), files...)
	w := send(t, h, request(query(files[0].name, "preview"), cookie), 200)
	body := w.Body.String()
	refs := links(t, w)
	if strings.Count(body, "<img ") != 3 || strings.Count(body, "Unavailable asset") != len(bad) ||
		strings.Contains(body, "<iframe") || strings.Contains(body, "bad.invalid") ||
		!strings.Contains(body, "&lt;script&gt;") || !strings.Contains(body, `alt="a&#34; onerror=&#34;b &amp; &lt;x&gt;"`) ||
		len(refs) != 5 || !strings.Contains(refs["file.pdf"], "view=raw") {
		t.Fatalf("unexpected preview: %s", body)
	}
	for _, name := range []string{"ok.png", "sub/ok.png", "café+&.png"} {
		check(t, send(t, h, request(refs[name], token), 200), "image/png", png)
	}
	if nested := send(t, h, request(refs["page.md"], token), 200); !strings.Contains(nested.Body.String(), "<h1>Inner</h1>") {
		t.Fatal("missing nested Markdown")
	}
}

func TestStaticReport(t *testing.T) {
	const body = `<!doctype html><html><head><base href="https://bad.invalid/">
	<meta http-equiv="refresh" content="0;url=https://bad.invalid/">
	<style>body { background: url(https://bad.invalid/) }</style></head><body onload="steal()">
	<h1>Report &amp; chart</h1><table><tr><td>35</td></tr></table>
	<form action="/api"><input name="p"></form>
	<SCRIPT src="/x">steal()</SCRIPT><iframe srcdoc="evil"></iframe>
	<svg onload="steal()"><script>evil</script></svg>
	<object data="bad"></object><a href="javascript:steal()">link</a>
	<img src="x.png" srcset="//bad.invalid" onerror="steal()" alt="&quot;&gt;&lt;script&gt;">
	<img src="../x.png"><audio src="file:///tmp/private"></audio>
	&lt;script&gt;</body></html>`
	files := []file{{"r.HTML", body, []string{"x.png"}}, {"x.png", png, nil}}
	h, _ := handler(t, local(t, files...), files...)
	check(t, send(t, h, request(query("r.HTML", "raw"), cookie), 200), "text/plain; charset=utf-8", body)
	w := send(t, h, request(query("r.HTML", "preview"), token), 200)
	got := w.Body.String()
	for _, bad := range []string{"<base", "http-equiv", "<style", "onload", "steal", "<form", "<input", "<iframe", "<svg", "<object", "javascript:", "srcset", "onerror", "bad.invalid", "file://"} {
		if strings.Contains(got, bad) {
			t.Errorf("report contains %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "<h1>Report &amp; chart</h1>") || !strings.Contains(got, "<td>35</td>") ||
		!strings.Contains(got, "&lt;script&gt;") || len(links(t, w)) != 1 {
		t.Fatalf("bad static report: %s", got)
	}
}

// A replacement publication can remove a previously issued asset link.
func TestPublicationRefresh(t *testing.T) {
	s := local(t, bundle...)
	h, _ := handler(t, s, bundle...)
	q := links(t, send(t, h, request(query(doc, "preview"), token), 200))[photo]
	updated := append([]file(nil), bundle...)
	updated[0].assets = nil
	next, _ := handler(t, s, updated...)
	send(t, next, request(q, token), 404)
	check(t, send(t, next, request(query("guide/"+photo, "raw"), token), 200), "image/png", png)
}
