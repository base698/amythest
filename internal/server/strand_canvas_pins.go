package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

// Membership is a small, unselected object in the authenticated result.
// Moving or pairing a bead doesn't change its identity. The editable drawing
// stays in the shared Canvas store, with its original placement.
type strandCanvasLink struct {
	strand.BeadRef
	ID string `json:"id"`
}

type strandCanvasPin struct {
	ID       string `json:"id"`
	Rev      int64  `json:"rev"`
	OID      string `json:"oid"`
	Size     int64  `json:"size"`
	Selected bool   `json:"selected"`
}

func (l strandCanvasLink) dir() string { return "strand-canvas/" + l.ID + "/" }

func (l strandCanvasLink) pointer(author string) (artifact.Pointer, []byte) {
	raw, _ := json.Marshal(l)
	return strandCanvasObject(l.dir()+"link.json", author, raw), raw
}

func strandCanvasObject(path, author string, data []byte) artifact.Pointer {
	return artifact.Pointer{Path: path, Author: author, Size: int64(len(data)), OID: fmt.Sprintf("sha256:%x", sha256.Sum256(data))}
}

func (l strandCanvasLink) scenePath(rev int64) string {
	return l.dir() + "r" + strconv.FormatInt(rev, 10) + ".excalidraw"
}

// Derive membership from a verified manifest, never from an arbitrary file
// name, a URL in issue text, a workspace or a caller-supplied object ID.
func strandCanvasIndex(ref strand.BeadRef, m artifact.Manifest) (map[string]bool, []strandCanvasPin, error) {
	linked := map[string]bool{}
	selectedScene := map[string]bool{}
	pins := []strandCanvasPin{}
	if m.Bead != ref.Bead || m.Validate() != nil {
		return nil, nil, store.ErrConflict
	}
	for _, p := range m.Artifacts {
		rest, ok := strings.CutPrefix(p.Path, "strand-canvas/")
		if !ok {
			continue
		}
		id, filename, _ := strings.Cut(rest, "/")
		l := strandCanvasLink{ref, id}
		if !canvas.ValidID(id) || len(p.Assets) != 0 {
			return nil, nil, store.ErrConflict
		}
		selected := slices.Contains(m.Inputs, p.Path)
		if filename == "link.json" {
			expected, _ := l.pointer(p.Author)
			if p.OID != expected.OID || p.Size != expected.Size || selected {
				return nil, nil, store.ErrConflict
			}
			linked[id] = true
			continue
		}
		rev, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(filename, "r"), ".excalidraw"), 10, 64)
		if err != nil || rev < 1 || l.scenePath(rev) != p.Path || p.Size < 1 || p.Size > canvas.MaxSceneBytes {
			return nil, nil, store.ErrConflict
		}
		if selected {
			if selectedScene[id] {
				return nil, nil, store.ErrConflict
			}
			selectedScene[id] = true
		}
		pins = append(pins, strandCanvasPin{id, rev, p.OID, p.Size, selected})
	}
	for _, pin := range pins {
		if !linked[pin.ID] {
			return nil, nil, store.ErrConflict
		}
	}
	return linked, pins, nil
}

// Scene reads metadata and scene separately. Drawing takes the same mutex
// as Save and ApplyOps, so its metadata fences an in-flight save even if the
// native editor has never exported SVG. Never use the rendering as evidence.
func strandCanvasScene(c *canvas.Store, expected canvas.Meta) ([]byte, error) {
	id, rev := expected.ID, expected.Rev
	before, raw, err := c.Scene(id)
	if err != nil || before.ID != id || before.Rev != rev || rev < 1 ||
		len(raw) > canvas.MaxSceneBytes || !json.Valid(raw) {
		return nil, store.ErrStale
	}
	_, after, err := c.Drawing(id, "svg")
	if err != nil && !errors.Is(err, canvas.ErrNotFound) || after.ID != id || after.Rev != rev ||
		after.Created != expected.Created || after.Created != before.Created ||
		after.Card != expected.Card || after.Board != expected.Board || after.Workspace != expected.Workspace {
		return nil, store.ErrStale
	}
	return raw, nil
}

// Append to the existing result. Re-sharing replaces only this drawing's
// selection in place. Earlier bytes and all other inputs remain available.
func (l strandCanvasLink) attach(ctx context.Context, links, objects storage.Store, m artifact.Manifest, author string, rev int64, scene []byte) (artifact.Manifest, error) {
	linked, pins, err := strandCanvasIndex(l.BeadRef, m)
	if err != nil {
		return m, err
	}
	m.Artifacts = slices.Clone(m.Artifacts)
	m.Inputs = slices.Clone(m.Inputs)
	if !linked[l.ID] {
		p, raw := l.pointer(author)
		if err := links.Put(ctx, p, bytes.NewReader(raw)); err != nil {
			return m, err
		}
		m.Artifacts = append(m.Artifacts, p)
	}
	if scene != nil {
		p := strandCanvasObject(l.scenePath(rev), author, scene)
		replaced := false
		for _, old := range pins {
			if old.ID != l.ID {
				continue
			}
			if old.Rev >= rev {
				return m, store.ErrStale
			}
			if old.Selected {
				m.Inputs[slices.Index(m.Inputs, l.scenePath(old.Rev))] = p.Path
				replaced = true
			}
		}
		if !replaced {
			m.Inputs = append(m.Inputs, p.Path)
		}
		m.Artifacts = append(m.Artifacts, p)
		if err := objects.Put(ctx, p, bytes.NewReader(scene)); err != nil {
			return m, err
		}
	}
	return m, m.Validate()
}
