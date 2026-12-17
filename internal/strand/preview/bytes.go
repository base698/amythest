package preview

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gcs"
	"github.com/base698/amythest/internal/strand/storage"
)

// Get verifies the entire object before returning the open cache descriptor,
// even for HEAD or a single range. Has would unnecessarily probe a remote.
func open(ctx context.Context, store storage.Store, pin artifact.Pointer) (io.ReadSeekCloser, error) {
	if err := pin.Validate(); err != nil {
		return nil, storage.ErrIntegrity
	}
	rc, err := store.Get(ctx, pin)
	if err != nil {
		return nil, err
	}
	switch store.(type) {
	case *storage.Local, *storage.Shared, *storage.SFTP, *gcs.Store:
		if f, ok := rc.(io.ReadSeekCloser); ok {
			return f, nil
		}
	}
	defer rc.Close()

	// A different adapter may only provide a stream. Snapshot and verify
	// before exposing a single byte, without buffering large media in RAM.
	f, err := os.CreateTemp("", "strand-preview-*")
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	var src io.Reader = rc
	if pin.Size < math.MaxInt64 {
		src = io.LimitReader(src, pin.Size+1)
	}
	n, err := io.Copy(io.MultiWriter(f, h), src)
	if err == nil && (n != pin.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != pin.OID) {
		err = storage.ErrIntegrity
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	tmp := temporary{f}
	if err != nil {
		tmp.Close()
		return nil, err
	}
	return tmp, nil
}

type temporary struct{ *os.File }

func (f temporary) Close() error {
	err := f.File.Close()
	os.Remove(f.Name())
	return err
}

func extension(name string) string { return strings.ToLower(path.Ext(name)) }

// No platform MIME registry. Only passive formats with a matching signature
// may be served as media, regardless of upstream response headers.
var media = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".gif": "image/gif", ".webp": "image/webp",
	".mp3": "audio/mpeg", ".wav": "audio/wave",
	".mp4": "video/mp4", ".webm": "video/webm",
}

func document(name string) bool {
	switch extension(name) {
	case ".md", ".markdown", ".html", ".htm":
		return true
	}
	return false
}

func textFile(name string) bool {
	switch extension(name) {
	case ".txt", ".log", ".json", ".xml", ".svg", ".js", ".css", ".csv":
		return true
	}
	return document(name)
}

func serveBytes(w http.ResponseWriter, r *http.Request, view string, pin artifact.Pointer, src io.ReadSeeker) {
	kind := media[extension(pin.Path)]
	if kind != "" {
		var prefix [512]byte
		n, err := io.ReadFull(src, prefix[:min(pin.Size, 512)])
		if err != nil {
			fail(w, r, http.StatusServiceUnavailable)
			return
		}
		if http.DetectContentType(prefix[:n]) != kind {
			kind = ""
		}
	}
	switch {
	case kind != "":
		// ServeContent rewinds before sending any bytes.
	case textFile(pin.Path):
		kind = plain
	case view == "raw":
		kind = "application/octet-stream"
		w.Header().Set("Content-Disposition", `attachment; filename="artifact.bin"`)
	default:
		fail(w, r, http.StatusUnsupportedMediaType)
		return
	}

	w.Header().Set("Content-Type", kind)
	http.ServeContent(&byteResponse{ResponseWriter: w, request: r}, r, "", time.Time{}, src)
}

// ServeContent clears Cache-Control on range errors and can write a seek
// error to the client. Keep those responses as private as the object.
type byteResponse struct {
	http.ResponseWriter
	request *http.Request
	failed  bool
}

func (w *byteResponse) WriteHeader(status int) {
	if status >= 400 {
		w.failed = true
		w.Header().Set("Cache-Control", private)
		w.Header().Del("Content-Disposition")
		fail(w.ResponseWriter, w.request, status)
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *byteResponse) Write(data []byte) (int, error) {
	if w.failed {
		return len(data), nil
	}
	return w.ResponseWriter.Write(data)
}
