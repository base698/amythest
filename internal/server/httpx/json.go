package httpx

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"log/slog"
	"net/http"
	"strings"
)

// WriteJSON encodes v as JSON with Content-Type: application/json.
func WriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("write json", "err", err)
	}
}

// DecodeJSON decodes up to 1 MiB of JSON from r.Body and closes it.
func DecodeJSON(r *http.Request, into any) error {
	return DecodeJSONLimit(r, into, 1<<20)
}

// DecodeJSONLimit decodes up to limit bytes of JSON from r.Body and closes it.
func DecodeJSONLimit(r *http.Request, into any, limit int64) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	return dec.Decode(into)
}

// WeakETag returns a quoted 64-bit SHA-256 content tag.
func WeakETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

// ParseBoolParam accepts the common truthy query-string spellings; anything
// else (including empty/absent) is false.
func ParseBoolParam(v string) bool {
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// SanitizeRequestID validates an inbound correlation header (1..128 visible ASCII bytes).
func SanitizeRequestID(v string) string {
	if len(v) == 0 || len(v) > 128 {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return ""
		}
	}
	return v
}

// SnippetHTML escapes raw FTS excerpts and turns control-character highlight
// markers into <b>...</b> tags.
func SnippetHTML(excerpt string) string {
	escaped := html.EscapeString(excerpt)
	escaped = strings.ReplaceAll(escaped, "\x02", "<b>")
	return strings.ReplaceAll(escaped, "\x03", "</b>")
}
