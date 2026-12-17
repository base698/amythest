package preview_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
)

func TestMissingAndCorrupt(t *testing.T) {
	for _, mode := range []string{"local", "remote"} {
		for _, tc := range []struct {
			name, body string
			status     int
		}{
			{"absent", "", 404},
			{"wrong digest", png[:len(png)-1] + "!", 502},
			{"too short", png[:8], 502},
			{"too long", png + "!", 502},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				// Publish both pointers, then change the stored bytes under
				// the *correct* key. The parent stays readable in all cases.
				docFile, imgFile := bundle[0], bundle[1]
				key := strings.TrimPrefix(pin(imgFile).OID, "sha256:")
				var s storage.Store
				if mode == "local" {
					root := t.TempDir()
					disk, err := storage.NewLocal(root)
					must(t, err)
					must(t, disk.Put(t.Context(), pin(docFile), strings.NewReader(docFile.body)))
					if tc.body != "" {
						must(t, os.WriteFile(filepath.Join(root, "sha256", key), []byte(tc.body), 0600))
					}
					s = disk
				} else {
					g, b := remote(t, docFile)
					if tc.body != "" {
						b.data[key] = tc.body
					}
					s = g
				}
				h, _ := handler(t, s, bundle...)
				parent := send(t, h, request(query(doc, "preview"), cookie), 200)
				q := links(t, parent)[photo]
				send(t, h, request(q, cookie), tc.status)
				for _, view := range []string{"preview", "raw"} {
					r := request(query(imgFile.name, view), token)
					r.Header.Set("Range", "bytes=0-2")
					send(t, h, r, tc.status)
					r.Method = "HEAD"
					send(t, h, r, tc.status)
				}
			})
		}
	}
}

func TestRemoteFailures(t *testing.T) {
	s, b := remote(t, bundle...)
	h, _ := handler(t, s, bundle...)
	for _, status := range []int{-1, 403, 302, 500} {
		b.status = status
		send(t, h, request(query(doc, "preview"), cookie), 503)
	}
	b.status = 0
	key := strings.TrimPrefix(pin(bundle[0]).OID, "sha256:")
	delete(b.data, key)
	send(t, h, request(query(doc, "preview"), cookie), 404)
	b.data[key] = strings.Repeat("x", len(markdown))
	send(t, h, request(query(doc, "raw"), token), 502)
	send(t, h, request(query(doc, "preview"), token), 502)
	b.data[key] = markdown
	check(t, send(t, h, request(query(doc, "raw"), token), 200), "text/plain; charset=utf-8", markdown)
}

func TestMediaAndActiveTypes(t *testing.T) {
	const active = "<script>bad()</script>"
	files := []file{
		{"x.svg", `<svg onload="bad()"/>`, nil}, {"x.js", active, nil}, {"x.xml", active, nil},
		{"x.css", "body{background:url(https://bad.invalid)}", nil},
		{"x.txt", active, nil}, {"x.json", active, nil},
		{"x.png", active, nil}, {"x.mp4", png, nil}, {"x.jpg", png, nil},
		{"x.pdf", "%PDF-1.6", nil}, {"x", active, nil}, {"x.xhtml", active, nil},
	}
	h, _ := handler(t, local(t, files...), files...)
	for _, f := range files {
		r := send(t, h, request(query(f.name, "raw"), cookie), 200)
		switch f.name {
		case "x.svg", "x.js", "x.xml", "x.css", "x.txt", "x.json":
			check(t, r, "text/plain; charset=utf-8", f.body)
			check(t, send(t, h, request(query(f.name, "preview"), token), 200), "text/plain; charset=utf-8", f.body)
		default:
			check(t, r, "application/octet-stream", f.body)
			if !strings.HasPrefix(r.Header().Get("Content-Disposition"), "attachment;") {
				t.Errorf("inline unknown content %s", f.name)
			}
			send(t, h, request(query(f.name, "preview"), token), 415)
		}
	}
}

// A synthetic streaming adapter can violate the normal storage.Store contract.
type stream struct {
	storage.Store
	value  string
	got    artifact.Pointer
	closed bool
}

type reader struct {
	io.Reader
	s *stream
}

func (r reader) Close() error { r.s.closed = true; return nil }

func (s *stream) Get(ctx context.Context, p artifact.Pointer) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.got = p
	s.closed = false
	return reader{strings.NewReader(s.value), s}, nil
}

func TestStreamChecksBeforeResponse(t *testing.T) {
	s := &stream{}
	h, _ := handler(t, s, bundle...)
	for _, value := range []string{"", markdown + "extra", strings.Repeat("x", len(markdown)), markdown} {
		s.value = value
		r := request(query(doc, "raw"), token)
		r.Header.Set("Range", "bytes=0-1")
		if value != markdown {
			send(t, h, r, 502)
		} else {
			check(t, send(t, h, r, 206), "text/plain; charset=utf-8", markdown[:2])
		}
		if !s.closed || s.got.OID != pin(bundle[0]).OID || s.got.Path != doc {
			t.Fatalf("bad reader lifecycle or pin: %+v", s)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	send(t, h, request(query(doc, "raw"), cookie).WithContext(ctx), 503)
}

func TestInvalidRange(t *testing.T) {
	h, _ := handler(t, local(t, bundle...), bundle...)
	r := request(query("guide/"+photo, "preview"), cookie)
	r.Header.Set("Range", "bytes=5000-6000")
	w := send(t, h, r, 416)
	if !strings.HasPrefix(w.Header().Get("Content-Range"), "bytes */") {
		t.Fatal("missing range size")
	}
	r.Method = "HEAD"
	send(t, h, r, 416)
}

func TestDocumentLimits(t *testing.T) {
	files := []file{
		{"large.md", strings.Repeat("a", 1<<20+1), nil},
		{"invalid.md", "\xff", nil}, {"binary.html", "\x00\x01", nil},
		{"empty.md", "", nil}, {"bad.html", "<div a=\"", nil},
	}
	h, _ := handler(t, local(t, files...), files...)
	send(t, h, request(query("large.md", "preview"), token), 413)
	check(t, send(t, h, request(query("large.md", "raw"), cookie), 200), "text/plain; charset=utf-8", files[0].body)
	for _, name := range []string{"invalid.md", "binary.html", "bad.html"} {
		send(t, h, request(query(name, "preview"), cookie), 415)
	}
	send(t, h, request(query("empty.md", "preview"), token), 200)
	check(t, send(t, h, request(query("empty.md", "raw"), cookie), 200), "text/plain; charset=utf-8", "")
}

func TestExpandedPreviewLimit(t *testing.T) {
	// A short embed can expand into a long query containing the source path.
	// Neither renderer should return a partial document.
	for _, tc := range []struct{ ext, embed string }{
		{".md", "![a](a.png)\n"},
		{".html", `<img src="a.png">`},
	} {
		name := strings.Repeat("x", 1024) + tc.ext
		body := strings.Repeat(tc.embed, 8192)
		files := []file{{name, body, []string{"a.png"}}, {"a.png", png, nil}}
		h, _ := handler(t, local(t, files...), files...)
		send(t, h, request(query(name, "preview"), cookie), 413)
		check(t, send(t, h, request(query(name, "raw"), token), 200), "text/plain; charset=utf-8", body)
	}
}
