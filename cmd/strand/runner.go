package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/strand/runner"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

const runnerUsage = `
Local agents (JSON): strand runner ACTION --dir PRIVATE_DIR
  enqueue BEAD --id ID --provider codex|claude --folder DIR --prompt TEXT [--file PATH]...
  sweep     Start the queued work that is ready, once
  inspect   Show orders, runs and why work is waiting. Changes nothing
  report [--outcome success|failed|cancelled|lost] [--session ID] [--bead ID --run KEY]
PRIVATE_DIR/policy.json opts one isolated project in. See docs/strand-runner.md.
Repeat an enqueue with the same --id to retry it. An agent's own run is the default
for report and the parent for enqueue. No action closes or approves a bead.
`

type runnerCommand struct {
	op, bead string
	value    map[string]string
	files    []string
	json     bool // for errors. Results are always JSON
}

// Every flag an action takes. All of them are required for enqueue.
var runnerFlags = map[string][]string{
	"enqueue": {"id", "provider", "folder", "prompt"},
	"sweep":   {},
	"inspect": {},
	"report":  {"outcome", "session", "bead", "run"},
}

func parseRunner(args []string) (runnerCommand, error) {
	c := runnerCommand{value: map[string]string{}}
	fs := flag.NewFlagSet("runner", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&c.json, "json", false, "")
	for _, name := range []string{"dir", "id", "provider", "folder", "prompt", "outcome", "session", "bead", "run"} {
		fs.Func(name, "", func(s string) error {
			if _, ok := c.value[name]; ok || strings.TrimSpace(s) == "" {
				return fmt.Errorf("empty or repeated --%s", name)
			}
			c.value[name] = s
			return nil
		})
	}
	fs.Func("file", "", func(s string) error { c.files = append(c.files, s); return nil })
	var rest []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return c, err
		}
		if args = fs.Args(); len(args) == 0 {
			break
		}
		rest = append(rest, args[0])
		args = args[1:]
	}
	if len(rest) < 2 || rest[0] != "runner" {
		return c, errors.New(runnerUsage)
	}
	c.op = rest[1]
	takes, known := runnerFlags[c.op]
	if !known || len(rest) > 3 || (c.op == "enqueue") != (len(rest) == 3) || c.op != "enqueue" && len(c.files) > 0 {
		return c, errors.New(runnerUsage)
	}
	for name := range c.value {
		if name != "dir" && !slices.Contains(takes, name) {
			return c, fmt.Errorf("runner %s does not take --%s", c.op, name)
		}
	}
	switch c.op {
	case "enqueue":
		c.bead = rest[2]
		for _, name := range takes {
			if c.value[name] == "" {
				return c, fmt.Errorf("runner enqueue requires --%s", name)
			}
		}
	case "report":
		// A turn can't report that its task was completed or approved.
		outcome := c.value["outcome"]
		if outcome != "" && !slices.Contains([]string{"success", "failed", "cancelled", "lost"}, outcome) {
			return c, errors.New("--outcome must be success, failed, cancelled or lost")
		}
		if outcome == "" && c.value["session"] == "" {
			return c, errors.New("runner report requires --outcome or --session")
		}
		if (c.value["bead"] == "") != (c.value["run"] == "") {
			return c, errors.New("use --bead and --run together")
		}
	}
	return c, nil
}

// runRunner takes the full argument list, as runRemote does. Passing a launcher
// enables nothing by itself. The owner's policy must name that exact launcher.
func runRunner(ctx context.Context, args []string, out io.Writer, launcher runner.Launcher) error {
	c, err := parseRunner(args)
	if errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(out, runnerUsage)
		return err
	}
	if err == nil {
		limit := 90 * time.Second
		if c.op == "sweep" {
			limit = 10 * time.Minute // it may launch many agents
		}
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		err = c.execute(ctx, out, launcher)
	}
	if err != nil {
		return cliError{err, c.json}
	}
	return nil
}

func (c runnerCommand) execute(ctx context.Context, out io.Writer, launcher runner.Launcher) error {
	dir := c.value["dir"]
	if dir == "" {
		dir = os.Getenv("STRAND_RUNNER") // set for agents this command launched
	}
	if dir == "" {
		return errors.New("choose a --dir that holds policy.json")
	}
	p, err := loadRunnerPolicy(dir)
	if err != nil {
		return err
	}
	me, err := p.caller()
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	config := runner.Config{Dir: filepath.Join(p.dir, "runs"), Name: p.Space.Machine}

	if c.op == "report" {
		// This must work while the project is busy or damaged, so don't open it.
		ref := me
		if c.value["run"] != "" {
			ref = runner.RunRef{Bead: strand.BeadRef{Project: p.Project, Bead: c.value["bead"]}, Key: c.value["run"]}
		}
		if ref == (runner.RunRef{}) {
			return errors.New("runner report requires --bead ID --run KEY outside an agent")
		}
		if me != (runner.RunRef{}) && ref != me {
			return errors.New("an agent can only report its own run")
		}
		r, err := runner.New(config)
		if err != nil {
			return err
		}
		if err := r.Report(ctx, ref, c.value["session"], c.value["outcome"]); err != nil {
			return err
		}
		return enc.Encode(struct {
			runner.RunRef
			Session string `json:"session,omitempty"`
			Outcome string `json:"outcome,omitempty"`
		}{ref, c.value["session"], c.value["outcome"]})
	}

	// Decide whether launches are possible before bd touches the project.
	blocked := p.blocked(launcher)
	if c.op == "sweep" {
		if me != (runner.RunRef{}) {
			return errors.New("an agent can queue work, but only the owner can sweep")
		}
		if blocked != nil {
			return blocked
		}
	}
	var s runner.Store
	if p.AreaCatalog {
		c, err := area.Open(p.Repo)
		if err != nil {
			return err
		}
		s = area.RunnerStore{Catalog: c, Project: p.Project}
	} else {
		s, err = store.Open(ctx, p.Repo)
		if err != nil {
			return err
		}
	}
	objects, err := storage.NewLocal(filepath.Join(p.dir, "objects"))
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	config.Store, config.Objects, config.Allow, config.Route = s, objects, p.allow, p.route
	config.Env = []string{"STRAND_RUNNER=" + p.dir}
	config.Note = func(ref runner.RunRef) string { return runInstructions(exe, p.dir, ref) }
	if c.op == "sweep" {
		config.Launcher = launcher
	}
	r, err := runner.New(config)
	if err != nil {
		return err
	}

	switch c.op {
	case "enqueue":
		return c.enqueue(ctx, enc, r, p, me)
	case "inspect":
		items, err := r.Inspect(ctx)
		if err != nil {
			return err
		}
		view := struct {
			Project  string        `json:"project_id"`
			Launches bool          `json:"launches"`
			Reason   string        `json:"reason,omitempty"`
			Items    []runner.Item `json:"items"`
		}{p.Project, blocked == nil, "", items}
		if blocked != nil {
			view.Reason = blocked.Error()
		}
		return enc.Encode(view)
	default:
		done, err := r.Sweep(ctx)
		type wait struct {
			Bead   strand.BeadRef `json:"bead"`
			Reason string         `json:"reason"`
		}
		view := struct {
			Launched []runner.Run `json:"launched"`
			Waiting  []wait       `json:"waiting"`
		}{append([]runner.Run{}, done.Launched...), []wait{}}
		for _, w := range done.Waiting {
			view.Waiting = append(view.Waiting, wait{w.Bead, w.Err.Error()})
		}
		// An interrupted sweep may already have launched something.
		return errors.Join(err, enc.Encode(view))
	}
}

func (c runnerCommand) enqueue(ctx context.Context, enc *json.Encoder, r *runner.Runner, p runnerPolicy, me runner.RunRef) error {
	// Keep the real path. The policy refuses it if it later becomes a link.
	resolve := func(path string) (string, error) {
		path, err := filepath.Abs(path)
		if err == nil {
			path, err = filepath.EvalSymlinks(path)
		}
		if err == nil {
			err = p.permits(path)
		}
		return path, err
	}
	order := runner.Order{ID: c.value["id"], Provider: c.value["provider"], Prompt: c.value["prompt"], Parent: me}
	var err error
	if order.Dir, err = resolve(c.value["folder"]); err != nil {
		return err
	}
	source := c.bead
	if me.Bead.Bead != "" {
		source = me.Bead.Bead
	}
	var files []string
	for _, f := range c.files {
		path, err := resolve(f)
		if err != nil {
			return err
		}
		files = append(files, path)
	}
	if order.Files, err = r.Attach(ctx, source, files...); err != nil {
		return err
	}
	ref := strand.BeadRef{Project: p.Project, Bead: c.bead}
	if err := r.Enqueue(ctx, ref, order); err != nil {
		return err
	}
	return enc.Encode(struct {
		Bead  strand.BeadRef `json:"bead"`
		Order runner.Order   `json:"order"`
	}{ref, order})
}

// Agent tools may start a clean login shell. Supply the same scoped identity
// as the launch environment so reports and child orders retain their parent.
func runInstructions(exe, dir string, ref runner.RunRef) string {
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
	command := fmt.Sprintf("STRAND_RUNNER=%s STRAND_PROJECT=%s STRAND_BEAD=%s STRAND_RUN=%s %s",
		quote(dir), quote(ref.Bead.Project), quote(ref.Bead.Bead), quote(ref.Key), quote(exe))
	return "As your last step, run this exact command, including the variable assignments:\n" +
		command + " runner report --outcome success\nUse failed instead if the turn failed. " +
		"This records your turn. It doesn't complete the task. For delegated orders use the same prefix before runner enqueue."
}
