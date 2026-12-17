package gcs

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
)

var day0 = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

type object struct {
	data    string
	created time.Time
}

// bucket answers the few JSON API calls that Store makes, without a socket.
// Any method other than GET and POST fails the test.
type bucket struct {
	t        *testing.T
	name     string
	mu       sync.Mutex
	objects  map[string]object
	now      time.Time
	creates  int
	requests int
	fault    string
}

func newBucket(t *testing.T, name string) *bucket {
	return &bucket{t: t, name: name, objects: map[string]object{}, now: day0}
}

func (b *bucket) RoundTrip(r *http.Request) (*http.Response, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.requests++
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		r.Body.Close()
	}
	if r.URL.Scheme != "https" || r.URL.Host != "storage.googleapis.com" {
		b.t.Errorf("request to %s", r.URL)
	}
	if int64(len(body)) != r.ContentLength {
		b.t.Errorf("sent %d bytes, declared %d", len(body), r.ContentLength)
	}
	switch {
	case b.fault == "offline":
		return nil, errors.New("secret dial detail")
	case b.fault == "forbidden create" && r.Method == http.MethodPost:
		return response(http.StatusForbidden, "secret body"), nil
	case b.fault == "redirect":
		resp := response(http.StatusFound, "")
		resp.Header.Set("Location", "https://elsewhere.invalid/")
		return resp, nil
	}
	root := "/storage/v1/b/" + b.name + "/o"
	path, query := r.URL.EscapedPath(), r.URL.Query()
	switch {
	case r.Method == http.MethodPost && path == "/upload"+root:
		if b.fault == "racing writer" {
			b.create(r.Header.Get("Content-Type"), query, body)
		}
		resp := b.create(r.Header.Get("Content-Type"), query, body)
		if b.fault == "lost reply" {
			return nil, errors.New("connection reset")
		}
		return resp, nil
	case r.Method == http.MethodGet && path == root:
		return b.list(query), nil
	case r.Method == http.MethodGet && strings.HasPrefix(path, root+"/"):
		name, err := url.PathUnescape(strings.TrimPrefix(path, root+"/"))
		if err != nil || strings.Contains(strings.TrimPrefix(path, root+"/"), "/") {
			b.t.Errorf("object name is not escaped: %s", path)
		}
		o, ok := b.objects[name]
		if !ok || query.Get("alt") != "media" {
			return response(http.StatusNotFound, "No such object"), nil
		}
		resp := response(http.StatusOK, o.data)
		if b.fault == "short read" {
			resp.Body = io.NopCloser(io.MultiReader(strings.NewReader(o.data[:1]), iotest.ErrReader(io.ErrUnexpectedEOF)))
		}
		return resp, nil
	case r.Method != http.MethodGet && r.Method != http.MethodPost:
		b.t.Errorf("mutating request: %s %s", r.Method, path)
	}
	return response(http.StatusNotFound, "The specified bucket does not exist."), nil
}

func response(status int, body string) *http.Response {
	w := httptest.NewRecorder()
	w.WriteHeader(status)
	w.WriteString(body)
	resp := w.Result()
	resp.ContentLength = int64(len(body))
	return resp
}

func (b *bucket) create(contentType string, query url.Values, body []byte) *http.Response {
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil || kind != "multipart/related" || query.Get("uploadType") != "multipart" {
		b.t.Errorf("upload type %q: %v", contentType, err)
	}
	if query.Get("ifGenerationMatch") != "0" {
		b.t.Error("upload could replace an object")
	}
	form := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var parts [][]byte
	for {
		p, err := form.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			b.t.Fatal(err)
		}
		data, _ := io.ReadAll(p)
		parts = append(parts, data)
	}
	var meta struct{ Name, CRC32C, ContentType string }
	if len(parts) != 2 || json.Unmarshal(parts[0], &meta) != nil {
		b.t.Fatalf("upload has %d parts", len(parts))
	}
	data := parts[1]
	if b.fault == "corrupt upload" {
		data = append([]byte("!"), data...)
	}
	sum := binary.BigEndian.AppendUint32(nil, crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli)))
	if meta.CRC32C != base64.StdEncoding.EncodeToString(sum) {
		return response(http.StatusBadRequest, "checksum mismatch")
	}
	if _, ok := b.objects[meta.Name]; ok {
		return response(http.StatusPreconditionFailed, "conditionNotMet")
	}
	b.creates++
	b.objects[meta.Name] = object{string(data), b.now}
	return response(http.StatusOK, "{}")
}

// list returns two objects per page, so every larger listing is paged.
func (b *bucket) list(query url.Values) *http.Response {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(b.objects)) {
		if strings.HasPrefix(name, query.Get("prefix")) && name > query.Get("pageToken") {
			names = append(names, name)
		}
	}
	out := map[string]any{}
	if len(names) > 2 {
		names = names[:2]
		out["nextPageToken"] = names[1]
	}
	items := []map[string]string{}
	for _, name := range names {
		o := b.objects[name]
		item := map[string]string{"name": name, "size": strconv.Itoa(len(o.data)), "generation": "7", "metageneration": "1"}
		if b.fault != "no dates" {
			item["timeCreated"] = o.created.Format(time.RFC3339Nano)
		}
		items = append(items, item)
	}
	if len(items) > 0 {
		out["items"] = items
	}
	if b.fault == "repeated page" {
		out["nextPageToken"] = "again"
	}
	raw, _ := json.Marshal(out)
	return response(http.StatusOK, string(raw))
}

func (b *bucket) set(p artifact.Pointer, data string) {
	b.objects[key(p)] = object{data, b.now}
}

func key(p artifact.Pointer) string { return "team/sha256/" + strings.TrimPrefix(p.OID, "sha256:") }

func local(t *testing.T) (*storage.Local, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "cache")
	l, err := storage.NewLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	return l, dir
}

// open returns a store with a new, empty cache.
func open(t *testing.T, b *bucket) *Store {
	t.Helper()
	l, _ := local(t)
	s, err := New(l, "gs://"+b.name+"/team", b)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func pin(t *testing.T, data string) artifact.Pointer {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, map[string]string{"sample": data})
	p, err := artifact.Capture(dir, "sample", "test")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func checkRead(t *testing.T, s storage.Store, p artifact.Pointer, want string) {
	t.Helper()
	r, err := s.Get(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := io.ReadAll(r); err != nil || string(got) != want {
		t.Fatalf("read %q, %v", got, err)
	}
}
