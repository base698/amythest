// Package gcs keeps Strand objects in Google Cloud Storage, copies retained
// revisions between independent stores, and reports what nothing reaches.
// It can create and read objects. It has no way to replace or delete one.
package gcs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
)

const host = "storage.googleapis.com"

var location = regexp.MustCompile(`^gs://([a-z0-9][a-z0-9_.-]{1,220}[a-z0-9])((?:/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*)$`)

// Store uses a verified local cache for reads. Has always probes the bucket.
type Store struct {
	cache  *storage.Local
	bucket string
	prefix string // ends in sha256/
	client *http.Client
}

var _ storage.Store = (*Store)(nil)

// New performs no I/O. The base is gs://bucket or gs://bucket/prefix and comes
// from the local operator, never from a manifest. The transport supplies
// credentials, for example through Bearer.
func New(cache *storage.Local, base string, transport http.RoundTripper) (*Store, error) {
	if cache == nil {
		return nil, errors.New("GCS requires a local cache")
	}
	if transport == nil {
		return nil, errors.New("GCS requires an authenticated transport")
	}
	m := location.FindStringSubmatch(base)
	if m == nil {
		return nil, errors.New("GCS requires a gs://bucket/prefix location")
	}
	return &Store{
		cache: cache, bucket: m[1], prefix: strings.TrimPrefix(m[2]+"/sha256/", "/"),
		client: &http.Client{
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Bearer adds an access token to Cloud Storage requests and refuses to send
// any other request. Token is called each time, so it should cache and refresh.
type Bearer struct {
	Token func(context.Context) (string, error)
	Base  http.RoundTripper // nil selects http.DefaultTransport
}

func (b Bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := "", error(nil)
	if r.URL.Scheme != "https" || r.URL.Host != host {
		err = errors.New("refusing to send a token outside Cloud Storage")
	} else if b.Token == nil {
		err = errors.New("missing token source")
	} else if token, err = b.Token(r.Context()); err == nil && token == "" {
		err = errors.New("empty access token")
	}
	if err != nil {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	if b.Base == nil {
		return http.DefaultTransport.RoundTrip(r)
	}
	return b.Base.RoundTrip(r)
}

// Error omits the response, URL and cause from its text because they can hold
// operator details. Cause is not unwrapped: a missing token file must never
// look like a missing object.
type Error struct {
	Op     string
	Status int // zero if there was no response
	Cause  error
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "GCS " + e.Op + " failed without a response"
	}
	return fmt.Sprintf("GCS %s failed with HTTP %d", e.Op, e.Status)
}

func (s *Store) do(r *http.Request, op string) (*http.Response, error) {
	resp, err := s.client.Do(r)
	if err != nil {
		if ctxErr := r.Context().Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &Error{Op: op, Cause: err}
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return nil, &Error{Op: op, Status: resp.StatusCode}
	}
	return resp, nil
}

func (s *Store) url(service, object string, query url.Values) string {
	u := "https://" + host + service + "/storage/v1/b/" + url.PathEscape(s.bucket) + "/o"
	if object != "" {
		u += "/" + url.PathEscape(object)
	}
	return u + "?" + query.Encode()
}

// Only a validated digest ever becomes part of an object name.
func (s *Store) name(ctx context.Context, p artifact.Pointer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := p.Validate(); err != nil {
		return "", err
	}
	return s.prefix + strings.TrimPrefix(p.OID, "sha256:"), nil
}

// open returns nil for a 404, which can also mean that the bucket is gone.
func (s *Store) open(ctx context.Context, p artifact.Pointer) (io.ReadCloser, error) {
	name, err := s.name(ctx, p)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url("", name, url.Values{"alt": {"media"}}), nil)
	if err != nil {
		return nil, err
	}
	// Otherwise net/http negotiates gzip and hides the length.
	r.Header.Set("Accept-Encoding", "identity")
	resp, err := s.do(r, "read")
	var failed *Error
	if errors.As(err, &failed) && failed.Status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if resp.ContentLength >= 0 && resp.ContentLength != p.Size {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: expected size %d for %s", storage.ErrIntegrity, p.Size, p.OID)
	}
	return resp.Body, nil
}

// absent confirms a 404 with a successful listing of the same name.
func (s *Store) absent(ctx context.Context, p artifact.Pointer) error {
	name, err := s.name(ctx, p)
	if err != nil {
		return err
	}
	page, err := s.page(ctx, name, "")
	if err != nil {
		return err
	}
	if len(page.Items) > 0 {
		return fmt.Errorf("%s appeared during the read, try again", p.OID)
	}
	return nil
}

// probe hashes the live object without touching the cache.
func (s *Store) probe(ctx context.Context, p artifact.Pointer) (bool, error) {
	body, err := s.open(ctx, p)
	if body == nil {
		return false, err
	}
	defer body.Close()
	h := sha256.New()
	n, err := io.Copy(h, body)
	if err != nil {
		return false, errors.Join(ctx.Err(), &Error{Op: "read", Cause: err})
	}
	if n != p.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != p.OID {
		return false, fmt.Errorf("%w: content does not match %s", storage.ErrIntegrity, p.OID)
	}
	return true, nil
}

func (s *Store) Has(ctx context.Context, p artifact.Pointer) (bool, error) {
	ok, err := s.probe(ctx, p)
	if ok || err != nil {
		return ok, err
	}
	return false, s.absent(ctx, p)
}

func (s *Store) Get(ctx context.Context, p artifact.Pointer) (io.ReadCloser, error) {
	r, cacheErr := s.cache.Get(ctx, p)
	if !errors.Is(cacheErr, fs.ErrNotExist) && !errors.Is(cacheErr, storage.ErrIntegrity) {
		return r, cacheErr
	}
	if err := s.fill(ctx, p); err != nil {
		if errors.Is(cacheErr, storage.ErrIntegrity) {
			// Only the bucket's answer is wrapped. A bad cache isn't lost data.
			err = fmt.Errorf("%w (the cached copy is corrupt)", err)
		}
		return nil, err
	}
	r, err := s.cache.Get(ctx, p)
	return r, cacheError(err)
}

func (s *Store) fill(ctx context.Context, p artifact.Pointer) error {
	body, err := s.open(ctx, p)
	if err != nil {
		return err
	}
	if body == nil {
		if err := s.absent(ctx, p); err != nil {
			return err
		}
		return fmt.Errorf("%s: %w", p.OID, fs.ErrNotExist)
	}
	defer body.Close()
	return cacheError(s.cache.Put(ctx, p, body))
}

// A deleted cache directory says nothing about the bucket. Hide fs.ErrNotExist
// so that callers can't take it for a missing object.
func cacheError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("artifact cache unavailable: %v", err)
	}
	return err
}

// Put keeps a verified local copy even if the bucket is unavailable. When the
// object does not exist yet, create() verifies CRC32C and ifGenerationMatch=0
// on the server so we avoid downloading newly uploaded blobs back over HTTPS.
// If the object already exists or create fails (e.g. racing writer / lost reply),
// probe() verifies the live bytes before returning.
func (s *Store) Put(ctx context.Context, p artifact.Pointer, src io.Reader) error {
	crc := crc32.New(crc32.MakeTable(crc32.Castagnoli))
	if err := s.cache.Put(ctx, p, io.TeeReader(src, crc)); err != nil {
		return cacheError(err)
	}
	name, err := s.name(ctx, p)
	if err != nil {
		return err
	}
	if page, err := s.page(ctx, name, ""); err == nil && len(page.Items) > 0 {
		ok, probeErr := s.probe(ctx, p)
		if ok || probeErr != nil {
			return probeErr
		}
	}
	createErr := s.create(ctx, p, crc.Sum32())
	if createErr == nil {
		return nil
	}
	// A racing writer or a lost reply also fails here. The live bytes decide.
	ok, err := s.probe(ctx, p)
	switch {
	case ok:
		return nil
	case err != nil:
		return errors.Join(err, createErr)
	default:
		return createErr
	}
}

// create never replaces an object: generation 0 matches only an unused name.
// The service checks the CRC before the object becomes visible.
func (s *Store) create(ctx context.Context, p artifact.Pointer, crc uint32) error {
	name, err := s.name(ctx, p)
	if err != nil {
		return err
	}
	src, err := s.cache.Get(ctx, p)
	if err != nil {
		return cacheError(err)
	}
	defer src.Close()
	meta, err := json.Marshal(map[string]string{
		"name": name, "contentType": "application/octet-stream",
		"crc32c": base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint32(nil, crc)),
	})
	if err != nil {
		return err
	}
	// Writes to a bytes.Buffer can't fail.
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, _ := form.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/json; charset=UTF-8"}})
	part.Write(meta)
	form.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/octet-stream"}})
	head := bytes.Clone(buf.Bytes())
	buf.Reset()
	form.Close()

	query := url.Values{"uploadType": {"multipart"}, "ifGenerationMatch": {"0"}}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url("/upload", "", query),
		io.MultiReader(bytes.NewReader(head), src, &buf))
	if err != nil {
		return err
	}
	r.ContentLength = int64(len(head)) + p.Size + int64(buf.Len())
	r.Header.Set("Content-Type", "multipart/related; boundary="+form.Boundary())
	resp, err := s.do(r, "create")
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

type item struct {
	Name           string    `json:"name"`
	Size           int64     `json:"size,string"`
	Generation     int64     `json:"generation,string"`
	Metageneration int64     `json:"metageneration,string"`
	Created        time.Time `json:"timeCreated"`
}

type page struct {
	Items []item `json:"items"`
	Next  string `json:"nextPageToken"`
}

func (s *Store) page(ctx context.Context, prefix, token string) (page, error) {
	query := url.Values{"prefix": {prefix},
		"fields": {"nextPageToken,items(name,size,generation,metageneration,timeCreated)"}}
	if token != "" {
		query.Set("pageToken", token)
	}
	var out page
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url("", "", query), nil)
	if err != nil {
		return out, err
	}
	resp, err := s.do(r, "list")
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, errors.Join(ctx.Err(), &Error{Op: "list", Cause: err})
	}
	return out, nil
}
