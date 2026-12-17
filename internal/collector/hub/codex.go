package hub

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// CodexWatch is explicitly opted in per chat; it never scans other transcripts.
// The rollout format is a local Codex implementation detail, tested with 0.166.
// Lifecycle-only capture remains the default. CaptureInputs additionally opts
// this one chat into user messages and attached images; tools and assistant
// bodies are never collected here.
type CodexWatch struct {
	Session       string `json:"session_id"`
	Path          string `json:"path"`
	Project       string `json:"project"`
	Title         string `json:"title"`
	CaptureInputs bool   `json:"capture_inputs,omitempty"`
}
type codexRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type    string          `json:"type"`
		ID      string          `json:"id"`
		Turn    string          `json:"turn_id"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"payload"`
}

func (q *Queue) PollCodex(config string) error {
	b, e := os.ReadFile(config)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if len(b) > 65536 {
		return errors.New("Codex watch config too large")
	}
	var watches []CodexWatch
	if e = json.Unmarshal(b, &watches); e != nil {
		return e
	}
	for _, w := range watches {
		if w.Session == "" || len(w.Session) > 200 || !filepath.IsAbs(w.Path) || len(w.Project) > 200 || len(w.Title) > 100 {
			return errors.New("invalid Codex watch")
		}
		if e = q.pollCodex(w); e != nil {
			return fmt.Errorf("Codex lifecycle: %w", e)
		}
	}
	return nil
}
func readCodexLine(r *bufio.Reader) ([]byte, error) {
	// A partial record must not advance the checkpoint. Bound memory even for a
	// corrupt file, and never include record contents in diagnostics.
	var line []byte
	for {
		part, e := r.ReadSlice('\n')
		if len(line)+len(part) > 64<<20 {
			return nil, errors.New("Codex record exceeds size limit")
		}
		line = append(line, part...)
		if e != bufio.ErrBufferFull {
			return line, e
		}
	}
}
func (q *Queue) pollCodex(w CodexWatch) error {
	f, e := os.Open(w.Path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	defer f.Close()
	r := bufio.NewReader(f)
	first, e := readCodexLine(r)
	if e == io.EOF {
		return nil
	}
	if e != nil {
		return e
	}
	var meta codexRecord
	if json.Unmarshal(first, &meta) != nil || meta.Type != "session_meta" || meta.Payload.ID != w.Session {
		return errors.New("Codex watch session does not match file")
	}
	key := hookKey(w.Session, w.Path)
	offset := q.Snapshot().CodexOffsets[key]
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if offset > info.Size() {
		offset = 0
	} // replay is inert after truncate/restore
	if offset == 0 {
		offset = int64(len(first))
	}
	if _, e = f.Seek(offset, io.SeekStart); e != nil {
		return e
	}
	r.Reset(f)
	initial := offset
	snap := q.Snapshot()
	type codexOp struct {
		lifecycle *Lifecycle
		input     *stagedCodexInput
	}
	var ops []codexOp
	// Track whether a run will be active for this Codex session while scanning
	// this batch so user inputs arriving after task_started in the same poll
	// batch are staged cleanly, without writing hub.json per JSONL line.
	runActive := false
	for _, session := range snap.Sessions {
		if session.Pane.Agent == "codex" && session.Pane.Provider == w.Session && session.Run != "" {
			runActive = true
			break
		}
	}
	for count := 0; count < 1000; count++ {
		line, e := readCodexLine(r)
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		var record codexRecord
		if json.Unmarshal(line, &record) != nil {
			return errors.New("invalid Codex record")
		}
		if record.Type == "event_msg" {
			phase, outcome := "", ""
			switch record.Payload.Type {
			case "task_started":
				phase = "start"
			case "task_complete":
				phase = "finish"
				outcome = "success"
			case "turn_aborted":
				phase = "finish"
				outcome = "cancelled"
			}
			if phase != "" {
				if record.Payload.Turn == "" {
					return errors.New("Codex lifecycle missing turn identity")
				}
				h := Lifecycle{Agent: "codex", ID: "codex:" + hookKey(w.Session, record.Payload.Turn+":"+record.Payload.Type), At: record.Timestamp, Phase: phase, Provider: w.Session, Turn: record.Payload.Turn, Project: w.Project, Platform: w.Title, Outcome: outcome}
				if e = normalizeLifecycle(&h); e != nil {
					return e
				}
				ops = append(ops, codexOp{lifecycle: &h})
				if phase == "start" {
					runActive = true
				} else if phase == "finish" {
					runActive = false
				}
			}
		}
		if w.CaptureInputs && runActive && record.Type == "response_item" && record.Payload.Role == "user" && !record.Timestamp.IsZero() {
			in, err := q.prepareCodexInput(w, record, line, snap.HookEvents)
			if err != nil {
				return err
			}
			if in != nil {
				ops = append(ops, codexOp{input: in})
			}
		}
		offset += int64(len(line))
	}
	if offset == initial {
		return nil
	}
	// Commit all parsed events, receipts, and the new offset atomically in one
	// state save instead of rewriting and fsyncing hub.json per JSONL line.
	return q.Update(func(s *State) error {
		for _, op := range ops {
			if op.lifecycle != nil {
				applyLifecycle(s, *op.lifecycle)
			}
			if op.input != nil {
				applyCodexInput(s, op.input)
			}
		}
		if s.CodexOffsets == nil {
			s.CodexOffsets = map[string]int64{}
		}
		s.CodexOffsets[key] = offset
		return nil
	})
}
