package strand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type issue struct {
	Node
	Metadata json.RawMessage `json:"metadata"`
}

func projectIssues(rows []issue, ready map[string]bool) (Graph, error) {
	nodes := make([]*Node, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		n := &row.Node
		// Only bd's result set can supply a readiness signal.
		n.BDReady = nil
		if ready != nil {
			v := ready[n.ID]
			n.BDReady = &v
		}
		raw := row.Metadata
		// Dolt table backups encode the metadata JSON as a string.
		if len(raw) > 0 && raw[0] == '"' {
			var s string
			if err := json.Unmarshal(raw, &s); err != nil {
				return Graph{}, err
			}
			raw = []byte(s)
		}
		if len(raw) > 0 {
			var meta struct {
				Workgraph *struct {
					Workgraph
					Archive json.RawMessage `json:"archived"`
				} `json:"workgraph"`
			}
			if err := json.Unmarshal(raw, &meta); err != nil {
				return Graph{}, fmt.Errorf("metadata for %q: %w", n.ID, err)
			}
			if w := meta.Workgraph; w != nil {
				// Removed graphs keep a flag. Detached members keep the
				// original session object here instead. Never expose it.
				switch string(w.Archive) {
				case "", "null", "false":
					w.Archived = false
				default:
					w.Archived = true
				}
				n.Workgraph = &w.Workgraph
			} else {
				n.Workgraph = nil
			}
		}
		nodes = append(nodes, n)
	}
	return Project(nodes)
}

// Read queries an explicitly selected local project using only bd's read
// commands. bd can still update its internal Dolt locks and journal.
func Read(ctx context.Context, repo string) (Graph, error) {
	if repo == "" {
		return Graph{}, errors.New("a Beads repository is required")
	}
	dir, err := filepath.Abs(repo)
	if err != nil {
		return Graph{}, err
	}
	meta, err := os.ReadFile(filepath.Join(dir, ".beads", "metadata.json"))
	if err != nil {
		return Graph{}, fmt.Errorf("expected an initialized Beads project at %s (use --snapshot for backups): %w", dir, err)
	}
	var project struct {
		ID string `json:"project_id"`
	}
	if err := json.Unmarshal(meta, &project); err != nil {
		return Graph{}, fmt.Errorf("invalid Beads project metadata: %w", err)
	}
	home, err := os.MkdirTemp("", "strand-bd-")
	if err != nil {
		return Graph{}, err
	}
	defer os.RemoveAll(home)

	read := func(out any, args ...string) error {
		cmd := exec.CommandContext(ctx, "bd", append([]string{"--readonly", "--sandbox", "--json"}, args...)...)
		cmd.Dir = dir
		// An enclosing Herdr pane may export an unrelated Gas Town database,
		// remote server, worktree, or Dolt home. No inherited repository routing.
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + home, "DOLT_ROOT_PATH=" + home,
			"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_CONFIG_NOSYSTEM=1",
			"BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "DO_NOT_TRACK=1",
			"DOLT_DISABLE_VERSION_CHECK=1",
		}
		b, err := cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if e, ok := err.(*exec.ExitError); ok && len(e.Stderr) > 0 {
				return fmt.Errorf("bd %s: %w: %s", args[0], err, strings.TrimSpace(string(e.Stderr)))
			}
			return fmt.Errorf("bd %s: %w", args[0], err)
		}
		if err = json.Unmarshal(b, out); err != nil {
			return fmt.Errorf("bd %s JSON: %w", args[0], err)
		}
		return nil
	}
	var rows []issue
	if err = read(&rows, "list", "--all", "--include-gates", "--limit", "0"); err != nil {
		return Graph{}, err
	}
	var candidates []struct {
		ID string `json:"id"`
	}
	if err = read(&candidates, "ready", "--brief", "--limit", "0"); err != nil {
		return Graph{}, err
	}
	ready := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		ready[candidate.ID] = true
	}
	graph, err := projectIssues(rows, ready)
	if err != nil {
		return Graph{}, err
	}
	graph.ProjectID = project.ID
	return graph, nil
}

func scanRowsReader[T any](name string, r io.Reader, apply func(T) error) error {
	dec := json.NewDecoder(r)
	for i := 1; ; i++ {
		var row T
		err := dec.Decode(&row)
		if err == io.EOF {
			return nil
		}
		if err == nil {
			err = apply(row)
		}
		if err != nil {
			return fmt.Errorf("%s row %d: %w", name, i, err)
		}
	}
}

func scanRows[T any](path string, apply func(T) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return scanRowsReader(path, f, apply)
}

// ReadSnapshotReader projects a self-contained JSONL issue stream in memory
// without touching the filesystem.
func ReadSnapshotReader(r io.Reader) (Graph, error) {
	var rows []issue
	err := scanRowsReader("issues.jsonl", r, func(row issue) error {
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return Graph{}, err
	}
	return projectIssues(rows, nil)
}

type dependencyRow struct {
	IssueID string `json:"issue_id"`
	Dependency
}

type labelRow struct {
	IssueID string `json:"issue_id"`
	Label   string `json:"label"`
}

// ReadSnapshot reads either a self-contained JSONL file or a bd backup
// directory with separate edge and label tables. Never silently consult a
// snapshot when a selected live database is unavailable.
func ReadSnapshot(path string) (Graph, error) {
	st, err := os.Stat(path)
	if err != nil {
		return Graph{}, err
	}
	issues := path
	if st.IsDir() {
		issues = filepath.Join(path, "issues.jsonl")
	}
	var rows []issue
	index := map[string]int{}
	err = scanRows(issues, func(row issue) error {
		index[row.ID] = len(rows)
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return Graph{}, err
	}
	if st.IsDir() {
		err = scanRows(filepath.Join(path, "dependencies.jsonl"), func(r dependencyRow) error {
			i, ok := index[r.IssueID]
			if !ok {
				return fmt.Errorf("unknown source %q", r.IssueID)
			}
			rows[i].Dependencies = append(rows[i].Dependencies, r.Dependency)
			return nil
		})
		if err != nil {
			return Graph{}, err
		}
		err = scanRows(filepath.Join(path, "labels.jsonl"), func(r labelRow) error {
			i, ok := index[r.IssueID]
			if !ok {
				return fmt.Errorf("unknown issue %q", r.IssueID)
			}
			rows[i].Labels = append(rows[i].Labels, r.Label)
			return nil
		})
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Graph{}, err
		}
	}
	return projectIssues(rows, nil)
}
