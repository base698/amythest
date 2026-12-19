// Command strand inspects and edits the Beads project explicitly selected by the caller.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/runner"
	"github.com/base698/amythest/internal/strand/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "server" {
		return apiclient.RunAreas(ctx, args[1:], out)
	}
	var c command
	err := c.parse(args)
	switch c.op {
	case "runner":
		return runRunner(ctx, args, out, runner.Herdr{})
	case "pair":
		// An offline CLI has no verified human identity for route overrides.
		return runPair(args, os.Stdin, out, review.Actor{})
	case "remote", "push", "pull":
		return runRemote(ctx, args, out, nil)
	}
	if err == flag.ErrHelp {
		_, err = io.WriteString(out, usage+remoteUsage+pairUsage+runnerUsage)
		return err
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		err = c.execute(ctx, out)
	}
	if err != nil {
		return cliError{err, c.json}
	}
	return nil
}

func (c command) execute(ctx context.Context, out io.Writer) error {
	if path := c.value["snapshot"]; path != "" {
		g, err := strand.ReadSnapshot(path)
		if err != nil {
			return err
		}
		return c.inspect(out, g, "")
	}
	// Resolve the selected directory once so a moved symlink cannot send
	// the project check and recovery to different directories.
	repo, err := filepath.EvalSymlinks(c.value["repo"])
	if err != nil {
		return err
	}
	// Older read-only projects may have no embedded store identity. Choose
	// the reader up front. Never fall back after a failed store operation.
	meta, err := readProject(repo)
	if err != nil {
		return err
	}
	if want := c.value["project"]; want != "" && want != meta.ID {
		return fmt.Errorf("%w: expected project %q, found %q", store.ErrProject, want, meta.ID)
	}
	if c.inspectOnly() && (meta.Mode != "embedded" || meta.ID == "") && c.value["project"] == "" {
		g, err := strand.Read(ctx, repo)
		if err != nil {
			return err
		}
		return c.inspect(out, g, "")
	}
	s, err := store.Open(ctx, repo)
	if err != nil {
		return err
	}
	if c.op == "recover" {
		return c.recover(ctx, out, s, repo)
	}
	v, err := s.Read(ctx)
	if err != nil {
		return err
	}
	if v.ProjectID != meta.ID {
		return store.ErrProject
	}
	switch {
	case c.inspectOnly():
		return c.inspect(out, v.Graph, v.Revision)
	case c.op == "revision":
		if c.json {
			return json.NewEncoder(out).Encode(struct {
				Project  string `json:"project_id"`
				Revision string `json:"revision"`
			}{v.ProjectID, v.Revision})
		}
		_, err := fmt.Fprintf(out, "Project: %s\nRevision: %s\n", v.ProjectID, v.Revision)
		return err
	default:
		return c.write(ctx, out, s, v)
	}
}

func (c command) inspect(out io.Writer, g strand.Graph, revision string) error {
	op := c.op
	if op == "query" {
		op = "graph"
	}
	var id string
	if len(c.args) != 0 {
		id = c.args[0]
	}
	if op == "status" {
		return printStatus(out, g, id, c.json, revision)
	}
	g, err := g.Subtree(id)
	if err != nil {
		return err
	}
	if op == "show" {
		g.Nodes = g.Nodes[:1]
	}
	if op == "tasks" || op == "ready" {
		filtered := make([]*strand.Node, 0, len(g.Nodes))
		for _, n := range g.Nodes {
			if n.Type == "epic" || op == "ready" && (n.BDReady == nil || !*n.BDReady) {
				continue
			}
			filtered = append(filtered, n)
		}
		g.Nodes = filtered
	}
	if c.json {
		return json.NewEncoder(out).Encode(struct {
			strand.Graph
			Revision string `json:"revision,omitempty"`
		}{g, revision})
	}
	if op == "ready" {
		fmt.Fprintln(out, "Native bd candidates only. Check Herdr handoffs and approvals before starting.")
	}
	for _, n := range g.Nodes {
		indent := ""
		if op == "graph" {
			indent = strings.Repeat("  ", n.Depth-g.Nodes[0].Depth)
		}
		fmt.Fprintf(out, "%s%s  %s  [%s]  %s", indent, n.ID, n.Type, n.Status, n.Title)
		if p := n.ChildProgress; p != nil && (op == "graph" || op == "show") {
			fmt.Fprintf(out, "  · child beads %d/%d", p.Completed, p.Total)
		}
		if n.LegacyParent {
			fmt.Fprint(out, "  (legacy parent)")
		}
		if w := n.Workgraph; w != nil {
			if c := w.Controller; c != nil {
				fmt.Fprintf(out, "  · controller %s", c.Provider)
			}
			if m := w.Member; m != nil && m.Provider != "Test" {
				fmt.Fprintf(out, "  · %s", m.Provider)
			}
		}
		if op == "graph" {
			var after []string
			for _, d := range n.Dependencies {
				if d.Type == "blocks" {
					after = append(after, d.Target)
				}
			}
			if len(after) > 0 {
				fmt.Fprint(out, "  · after ", strings.Join(after, ", "))
			}
		}
		if len(n.Handoffs) > 0 {
			fmt.Fprintf(out, "  · check handoffs (%d)", len(n.Handoffs))
		}
		for _, w := range n.HandoffWarnings {
			fmt.Fprintf(out, "  · handoff warning (%s on %s)", w.Reason, w.Scope)
		}
		fmt.Fprintln(out)
		if op == "show" {
			if ref, err := g.Ref(n.ID); err == nil {
				fmt.Fprintln(out, "Project:", ref.Project)
			}
			show(out, n)
		}
	}
	return nil
}

func show(out io.Writer, n *strand.Node) {
	if n.Parent != "" {
		fmt.Fprintln(out, "Parent:", n.Parent)
	}
	if n.BDReady != nil {
		fmt.Fprintln(out, "Native bd ready:", *n.BDReady)
	}
	if w := n.Workgraph; w != nil {
		if w.Controller != nil {
			fmt.Fprintln(out, "Controller:", w.Controller.ID)
		}
		for _, prior := range w.PriorControllers {
			fmt.Fprintln(out, "Previous controller:", prior.ID)
		}
		if w.Member != nil {
			fmt.Fprintln(out, "Member:", w.Member.ID)
		}
	}
	for _, d := range n.Dependencies {
		if d.Type != "parent-child" {
			fmt.Fprintf(out, "Link to %s (%s)\n", d.Target, d.Type)
		}
	}
	for _, f := range n.Handoffs {
		fmt.Fprintf(out, "Check handoff from %s (%s)\n", f.From, f.Gate)
	}
	for _, w := range n.HandoffWarnings {
		fmt.Fprintf(out, "Check routing from %s to %s (%s)\n", w.Flow.From, w.Flow.To, w.Flow.Gate)
	}
	if n.Description != "" {
		fmt.Fprintln(out, "\n"+n.Description)
	}
	if n.Acceptance != "" {
		fmt.Fprintln(out, "\nAcceptance:", n.Acceptance)
	}
}

// Evaluate before selecting a subtree. The owner of an incoming handoff or a
// prerequisite may be a sibling. Approval evidence is unavailable to the CLI.
func printStatus(out io.Writer, graph strand.Graph, id string, asJSON bool, revision string) error {
	tree, err := graph.Subtree(id)
	if err != nil {
		return err
	}
	states := strand.Evaluate(graph, nil)
	type row struct {
		*strand.Node
		Readiness strand.Readiness `json:"readiness"`
	}
	rows := make([]row, 0, len(tree.Nodes))
	for _, n := range tree.Nodes {
		if n.Type != "epic" {
			rows = append(rows, row{n, states[n.ID]})
		}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(struct {
			ProjectID string `json:"project_id,omitempty"`
			Nodes     []row  `json:"nodes"`
			Revision  string `json:"revision,omitempty"`
		}{tree.ProjectID, rows, revision})
	}
	for _, r := range rows {
		stage := string(r.Readiness.Column)
		if r.Readiness.Blocked {
			stage += ", blocked"
		} else if r.Readiness.Claimable {
			stage += ", claimable"
		} else if r.Readiness.Column == strand.ColumnReady {
			stage += ", held"
		}
		fmt.Fprintf(out, "%s  [%s]  %s\n", r.ID, stage, r.Title)
		for _, h := range r.Readiness.Holds {
			if h.Kind != strand.HoldStage {
				fmt.Fprintln(out, "  -", strings.TrimSpace(strings.Join([]string{string(h.Kind), h.Source, h.Detail}, " ")))
			}
		}
	}
	return nil
}
