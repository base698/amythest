package area

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/base698/amythest/internal/strand/store"
)

// A record is reachable only through the head in CURRENT. A failed publish
// can leave an unreferenced file, never a history entry for a failed edit.
// Store field groups and fingerprints, not comment, question or draft text.
type ChangeRecord struct {
	Previous string              `json:"previous,omitempty"`
	At       time.Time           `json:"at"`
	Actor    string              `json:"actor"`
	Action   string              `json:"action"`
	Bead     string              `json:"bead,omitempty"`
	Before   string              `json:"before"`
	After    string              `json:"after"`
	Fields   map[string][]string `json:"fields"`
}
type changeEvent struct {
	ChangeRecord
	base map[string]Versions
}

func beginEvent(v View, actor string, in Change) *changeEvent {
	e := &changeEvent{ChangeRecord: ChangeRecord{Previous: v.HistoryHead, Actor: actor, Action: in.Action, Bead: in.Bead, Before: v.Tree}, base: make(map[string]Versions, len(v.Nodes))}
	for _, n := range v.Nodes {
		e.base[n.ID] = n.Versions
	}
	return e
}
func (c *Catalog) writeEvent(e *changeEvent, v View, id string) (string, error) {
	if e.Bead == "" {
		e.Bead = id
	}
	e.At, e.After = time.Now().UTC(), v.Tree
	e.Fields = map[string][]string{}
	for _, n := range v.Nodes {
		old, ok := e.base[n.ID]
		delete(e.base, n.ID)
		if !ok {
			e.Fields[n.ID] = []string{"created"}
			continue
		}
		ver := n.Versions
		var changed []string
		if old.Content != ver.Content {
			changed = append(changed, "content")
		}
		if old.Discussion != ver.Discussion {
			changed = append(changed, "discussion")
		}
		if old.Workflow != ver.Workflow {
			changed = append(changed, "workflow")
		}
		if old.Relationships != ver.Relationships {
			changed = append(changed, "relationships")
		}
		if len(changed) > 0 {
			e.Fields[n.ID] = changed
		}
	}
	for key := range e.base {
		e.Fields[key] = []string{"removed"}
	}
	if e.Action == "reorder" {
		e.Fields[id] = []string{"position"}
	}
	data, err := json.Marshal(e.ChangeRecord)
	if err != nil {
		return "", err
	}
	head := fmt.Sprintf("%x", sha256.Sum256(data))
	f, err := os.CreateTemp(c.dir, ".event-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err = os.Rename(f.Name(), filepath.Join(c.dir, "event-"+head+".json")); err != nil {
		return "", err
	}
	// Persist this directory entry before publishing a reference to it.
	dir, err := os.Open(c.dir)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	return head, dir.Sync()
}

// RecentChanges walks only the chain named by the reviewed snapshot.
func (c *Catalog) RecentChanges(v View) ([]ChangeRecord, error) {
	out := []ChangeRecord{}
	for id := v.HistoryHead; id != "" && len(out) < 50; {
		if _, err := hex.DecodeString(id); len(id) != 64 || err != nil {
			return nil, store.ErrProject
		}
		b, err := os.ReadFile(filepath.Join(c.dir, "event-"+id+".json"))
		if err != nil {
			return nil, err
		}
		var entry ChangeRecord
		if fmt.Sprintf("%x", sha256.Sum256(b)) != id || json.Unmarshal(b, &entry) != nil {
			return nil, store.ErrProject
		}
		out = append(out, entry)
		id = entry.Previous
	}
	return out, nil
}
