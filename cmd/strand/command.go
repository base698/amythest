package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/base698/amythest/internal/strand/store"
)

const usage = `Usage: strand (--repo DIR | --snapshot PATH) [--json] COMMAND [ARGS]

  graph [ID]   Bead tree, including nested epics and closed tasks (alias: query)
  tasks [ID]   All non-epic beads in the tree
  status [ID]  Task columns, blockers and reasons a task cannot be claimed
  ready [ID]   Native bd candidates, excluding epics (--repo only)
  show ID      One bead with its dependencies and session information
  revision     Show project_id and whole-project revision (--repo only)

Reads accept bead IDs or exact Herdr workgraph IDs. Status treats unverified
approvals as pending. A JSONL export or backup directory is read-only.

Local edits: st --repo DIR --project ID --if-revision REV [--json] COMMAND
  create TITLE [--type TYPE] [--parent EPIC] [--external-ref REF] [FIELDS]
  update ID FIELDS
  nest CHILD EPIC
  link ID TARGET --type TYPE   For blocks, TARGET is the prerequisite
  close ID
  reopen ID

FIELDS: --title TEXT, --description TEXT, --acceptance TEXT, --assignee NAME,
        --priority 0..4. Use --title instead of positional TITLE on create.
Use full bead IDs and guards from the same local JSON read. Re-read after edits.
Only plain, unblocked local work is editable. No approval or force options.

Recovery: st --repo DIR --project ID [--json] recover
`

type command struct {
	op       string
	args     []string
	value    map[string]string
	priority *int
	json     bool
}

var editFields = []string{"title", "description", "acceptance", "assignee", "priority"}

func (c command) inspectOnly() bool {
	switch c.op {
	case "graph", "query", "tasks", "status", "ready", "show":
		return true
	}
	return false
}

func (c *command) parse(args []string) error {
	fs := flag.NewFlagSet("strand", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&c.json, "json", false, "")
	c.value = make(map[string]string)
	add := func(names ...string) {
		for _, name := range names {
			fs.Func(name, "", func(s string) error {
				if _, ok := c.value[name]; ok {
					return fmt.Errorf("repeated --%s", name)
				}
				c.value[name] = s
				return nil
			})
		}
	}
	add("repo", "snapshot", "project", "if-revision")
	// The standard flag parser stops at a positional argument. Resume
	// after it so global flags still work on either side of the command.
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if c.op == "" {
			c.op = rest[0]
			if c.op == "create" || c.op == "update" {
				add(editFields...)
			}
			if c.op == "create" {
				add("type", "parent", "external-ref")
			}
			if c.op == "link" {
				add("type")
			}
		} else {
			c.args = append(c.args, rest[0])
		}
		args = rest[1:]
	}
	return c.validate()
}

func (c *command) validate() error {
	if c.op == "" {
		return errors.New(usage)
	}
	if !c.inspectOnly() {
		switch c.op {
		case "revision", "create", "update", "nest", "link", "close", "reopen", "recover":
		default:
			return fmt.Errorf("unknown command %q, see strand --help", c.op)
		}
	}
	v := c.value
	_, repo := v["repo"]
	_, snapshot := v["snapshot"]
	if repo == snapshot || strings.TrimSpace(v["repo"]+v["snapshot"]) == "" {
		return errors.New("choose exactly one --repo DIR or --snapshot PATH")
	}
	_, project := v["project"]
	_, revision := v["if-revision"]
	if snapshot && (!c.inspectOnly() || c.op == "ready" || project || revision) {
		return fmt.Errorf("snapshots are read-only and have no live identity or readiness, use --repo for %s", c.op)
	}
	write := !c.inspectOnly() && c.op != "revision"
	if (project || write) && strings.TrimSpace(v["project"]) == "" {
		return fmt.Errorf("%s requires --project ID from a local read", c.op)
	}
	if !write || c.op == "recover" {
		if revision {
			return fmt.Errorf("%s does not accept --if-revision", c.op)
		}
	} else if strings.TrimSpace(v["if-revision"]) == "" {
		return fmt.Errorf("%s requires --if-revision REV from a local read", c.op)
	}
	for _, a := range c.args {
		if strings.TrimSpace(a) == "" {
			return fmt.Errorf("%s: empty argument", c.op)
		}
	}
	switch c.op {
	case "revision", "recover":
		if len(c.args) != 0 {
			return fmt.Errorf("%s takes no arguments", c.op)
		}
	case "create":
		_, titled := v["title"]
		if len(c.args) == 1 && !titled {
			v["title"] = c.args[0]
		} else if len(c.args) != 0 || !titled {
			return errors.New("create requires one TITLE or --title TEXT")
		}
		if typ, ok := v["type"]; ok {
			switch typ {
			case "task", "epic", "bug", "feature", "chore", "decision", "spike", "story", "milestone":
			default:
				return fmt.Errorf("unsupported issue type %q, use a core bd issue type", typ)
			}
		}
		if p, ok := v["parent"]; ok && strings.TrimSpace(p) == "" {
			return errors.New("--parent requires a full epic ID")
		}
	case "nest":
		if len(c.args) != 2 {
			return errors.New("nest requires CHILD EPIC")
		}
	case "link":
		if len(c.args) != 2 || strings.TrimSpace(v["type"]) == "" {
			return errors.New("link requires ID TARGET --type TYPE")
		}
		if v["type"] == "parent-child" {
			return errors.New("use nest CHILD EPIC for parent-child links")
		}
	case "show", "close", "reopen", "update":
		if len(c.args) != 1 {
			return fmt.Errorf("%s requires one bead ID", c.op)
		}
		supplied := func(name string) bool { _, ok := v[name]; return ok }
		if c.op == "update" && !slices.ContainsFunc(editFields, supplied) {
			return errors.New("update requires at least one field")
		}
	default:
		if len(c.args) > 1 {
			return fmt.Errorf("%s accepts at most one ID", c.op)
		}
	}
	if title, ok := v["title"]; ok && strings.TrimSpace(title) == "" {
		return errors.New("title must not be empty")
	}
	if raw, ok := v["priority"]; ok {
		p, err := strconv.Atoi(raw)
		if err != nil || p < 0 || p > 4 {
			return errors.New("--priority must be an integer from 0 to 4")
		}
		c.priority = &p
	}
	return nil
}

// The store pins and verifies this identity independently with bd context.
// Recover cannot use Read to check the caller's project while intent is pending.
type project struct {
	ID   string `json:"project_id"`
	Mode string `json:"dolt_mode"`
}

func readProject(repo string) (project, error) {
	var p project
	raw, err := os.ReadFile(filepath.Join(repo, ".beads", "metadata.json"))
	if err != nil {
		return p, fmt.Errorf("expected an initialized Beads project (use --snapshot for backups): %w", err)
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, fmt.Errorf("invalid Beads project metadata: %w", err)
	}
	return p, nil
}

type cliError struct {
	err  error
	json bool
}

func (e cliError) Unwrap() error { return e.err }

func (e cliError) Error() string {
	code := "error"
	msg := strings.TrimPrefix(e.err.Error(), "strand: ")
	switch {
	case errors.Is(e.err, store.ErrConflict):
		code = "conflict"
		msg += ". Preserve the journal and inspect the project before reconciling it"
	case errors.Is(e.err, store.ErrPending):
		code = "pending"
		msg += ". Use recover with the same --repo and --project before retrying"
	case errors.Is(e.err, store.ErrStale):
		code = "stale"
		msg += ". Re-read the project and compare changes before retrying"
	case errors.Is(e.err, store.ErrProject):
		code = "project"
	case errors.Is(e.err, errHeld), errors.Is(e.err, store.ErrNotReady):
		code = "held"
	}
	if e.json {
		b, _ := json.Marshal(map[string]string{"code": code, "error": msg})
		return string(b)
	}
	return "strand: " + msg
}
