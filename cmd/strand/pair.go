package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/routing"
)

const pairUsage = `
Workspace picker (JSON): strand pair ACTION --dir PRIVATE_DIR --machine ID --space ID
  list [--catalog FILE]
  select --project ID --graph ID [--bead ID]
  save --project ID --graph ID --bead ID   Read private draft text from stdin
  pin | unpin | prefer | unprefer | unpair --project ID --graph ID
  plan --project ID --graph ID --bead ID [--here] [--once-machine ID --once-space ID]
Except list, pass --if-revision REV from list. Supply --catalog FILE with whole
verified projects and known spaces except for offline save, unpair or list.
Plan never launches. A one-off destination requires an authenticated host.
`

// The CLI is offline. A trusted caller supplies the verified project IDs and
// entire graphs, not an unverified JSONL export or a project guessed from cwd.
func pairWorld(path string) (routing.World, error) {
	w := routing.World{Graphs: map[string]strand.Graph{}, Spaces: map[routing.Space]bool{}}
	if path == "" {
		return w, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return w, err
	}
	defer f.Close()
	var input struct {
		Graphs map[string]strand.Graph `json:"graphs"`
		Spaces []pairing.Destination   `json:"spaces"`
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Graphs == nil || input.Spaces == nil {
		return w, errors.New("invalid picker catalog")
	}
	for project, g := range input.Graphs {
		if project == "" || project != g.ProjectID {
			return w, errors.New("picker catalog project mismatch")
		}
		whole, err := strand.Project(g.Nodes)
		if err != nil {
			return w, err
		}
		whole.ProjectID = project
		w.Graphs[project] = whole
	}
	for _, dest := range input.Spaces {
		if _, seen := w.Spaces[dest.Space]; seen {
			return w, errors.New("duplicate workspace in picker catalog")
		}
		w.Spaces[dest.Space] = dest.Online
	}
	return w, nil
}

// runPair takes the full argument list, as runRemote does. No flag, environment
// variable or catalog field can assert a verified human.
func runPair(args []string, in io.Reader, out io.Writer, actor review.Actor) error {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	v := map[string]string{}
	for _, key := range []string{"dir", "machine", "space", "catalog", "if-revision", "project", "graph", "bead", "once-machine", "once-space"} {
		fs.Func(key, "", func(s string) error {
			if v[key] != "" || strings.TrimSpace(s) == "" {
				return fmt.Errorf("empty or repeated --%s", key)
			}
			v[key] = s
			return nil
		})
	}
	here := fs.Bool("here", false, "")
	fs.Bool("json", true, "") // output always uses the same wire types as the picker
	var rest []string
	for len(args) > 0 {
		err := fs.Parse(args)
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(out, pairUsage)
			return err
		}
		if err != nil {
			return err
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		rest = append(rest, args[0])
		args = args[1:]
	}
	if len(rest) != 2 || rest[0] != "pair" || v["dir"] == "" || v["machine"] == "" || v["space"] == "" {
		return errors.New(pairUsage)
	}
	op := rest[1]
	once := v["once-machine"] != "" || v["once-space"] != ""
	if (once || *here) && op != "plan" {
		return errors.New(pairUsage)
	}
	if once && (v["once-machine"] == "" || v["once-space"] == "") {
		return errors.New(pairUsage)
	}
	if op == "list" {
		if v["project"] != "" || v["graph"] != "" || v["bead"] != "" || v["if-revision"] != "" {
			return errors.New(pairUsage)
		}
	} else if v["if-revision"] == "" || v["project"] == "" || v["graph"] == "" {
		return errors.New(pairUsage)
	}
	if v["catalog"] == "" && op != "list" && op != "save" && op != "unpair" {
		return errors.New(pairUsage)
	}
	needsBead := op == "save" || op == "plan"
	if op != "select" && needsBead != (v["bead"] != "") {
		return errors.New(pairUsage)
	}
	space := routing.Space{Machine: v["machine"], ID: v["space"]}
	graph := strand.BeadRef{Project: v["project"], Bead: v["graph"]}
	bead := strand.BeadRef{Project: v["project"], Bead: v["bead"]}
	st := pairing.Store{Dir: v["dir"]}
	w, err := pairWorld(v["catalog"])
	if err != nil {
		return err
	}
	s, err := st.Load()
	if err != nil {
		return err
	}
	view, err := s.Pick(w, space)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	c := pairing.Change{Op: op, Space: space, Graph: graph, Revision: v["if-revision"]}
	switch op {
	case "list":
		return enc.Encode(view)
	case "plan":
		req := pairing.Intent{Selection: pairing.Selection{Revision: c.Revision, Space: space, Graph: graph, Bead: bead}}
		if once {
			req.Override = &routing.Space{Machine: v["once-machine"], ID: v["once-space"]}
		}
		p, err := s.Preview(w, req, *here, actor)
		if err != nil && p.Problem == "" {
			return err
		}
		return errors.Join(err, enc.Encode(p))
	case "save":
		const limit = 16 << 20
		b, err := io.ReadAll(io.LimitReader(in, limit+1))
		if err != nil || len(b) > limit || !utf8.Valid(b) {
			return errors.New("cannot read draft as UTF-8 within 16 MiB")
		}
		c.Save = &pairing.Draft{Graph: graph, Bead: bead, Text: string(b)}
	case "select":
		if v["bead"] != "" {
			c.Bead = &bead
		}
	case "pin", "unpin", "prefer", "unprefer", "unpair":
	default:
		return errors.New(pairUsage)
	}
	s, err = st.Update(w, c)
	if err != nil {
		return err
	}
	view, err = s.Pick(w, space)
	if err != nil {
		return err
	}
	return enc.Encode(view)
}
