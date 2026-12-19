package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/strand/store"
)

func Areas(ctx context.Context, cfg Config, change *area.Change) (area.View, error) {
	return fetchAreas(ctx, cfg, change, "")
}

func fetchAreas(ctx context.Context, cfg Config, change *area.Change, watch string) (area.View, error) {
	var out area.View
	path := "/kanban/api/strand/areas"
	if watch != "" && change == nil {
		path += "?watch=" + url.QueryEscape(watch)
	}
	cfg.Timeout = max(cfg.Timeout, 2*time.Minute)
	c, err := strandClient(cfg)
	if err != nil {
		return out, err
	}
	if change == nil {
		err = c.do(ctx, http.MethodGet, path, nil, &out)
	} else {
		if change.Revision == "" {
			return out, errors.New("write requires -revision from the area list")
		}
		session, e := c.ensureSession(ctx, false)
		if e != nil {
			return out, e
		}
		err = c.doWithSession(ctx, http.MethodPost, path, change, &out, session)
	}
	if err == nil && (out.Revision == "" || out.Nodes == nil) {
		err = errors.New("invalid area response")
	}
	return out, err
}

// LocalAreas is available only through an explicit local viewer configuration.
// Never interpret a network error or a server-supplied path as a local source.
func LocalAreas(ctx context.Context, cfg Config, in *area.Change) (area.View, error) {
	dir := cfg.Strand.LocalAreas
	if cfg.Strand.Viewer != "local" || cfg.Strand.RemoteOnly || !filepath.IsAbs(dir) {
		return area.View{}, errors.New("local areas require strand.viewer local and an absolute strand.local_areas directory")
	}
	c, err := area.Open(dir)
	if err != nil {
		return area.View{}, err
	}
	if in == nil {
		return c.Read()
	}
	return c.Apply(ctx, "local", *in)
}

// RunAreas is shared by amy strand and st server. No fallback to an
// unrelated local Beads checkout when the server is down.
func RunAreas(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	in := area.Change{Action: args[0]}
	flags := flag.NewFlagSet("areas", flag.ContinueOnError)
	repo := flags.String("repo", "", "absolute path of the local Beads repository for select")
	source := flags.String("source", "", "exact local bead ID to select")
	sourceRevision := flags.String("source-revision", "", "local st revision for select")
	local := flags.Bool("local", false, "use the explicitly configured local area catalog")
	compact := flags.Bool("compact", false, "print only revision and changed ID on success")
	config := flags.String("config", "", "private cli.yaml")
	flags.StringVar(&in.Revision, "revision", "", "revision returned by list")
	flags.StringVar(&in.Bead, "bead", "", "full bead ID or old card ID")
	flags.StringVar(&in.Level, "level", "", "area, project, strand or task")
	flags.StringVar(&in.Parent, "parent", "", "destination parent ID")
	flags.StringVar(&in.Title, "title", "", "bead title")
	desc := flags.String("description", "", "bead description")
	priority := flags.Int("priority", 2, "priority 0-3")
	flags.StringVar(&in.Status, "status", "", "triage, backlog, ready, blocked, done, close, discard or restore")
	flags.StringVar(&in.Session, "session", "", "claiming session")
	flags.StringVar(&in.Text, "text", "", "comment, question or response note")
	flags.StringVar(&in.Request, "request", "", "exact request ID")
	flags.StringVar(&in.Report, "report", "", "immutable HTML report ID")
	flags.IntVar(&in.Choice, "choice", 0, "listed option number, starting at one")
	flags.Func("option", "choice for ask (repeatable)", func(s string) error { in.Options = append(in.Options, s); return nil })
	flags.StringVar(&in.Kind, "kind", "", "blocks, related, note, reference, import, repository, approve or changes")
	flags.StringVar(&in.Target, "target", "", "target bead, note or repository")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected arguments. Use -bead ID and named flags")
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "description":
			in.Description = desc
		case "priority":
			in.Priority = priority
		}
	})
	cfg, err := LoadConfig([]string{"-config", *config})
	if err != nil {
		return err
	}
	var change *area.Change
	switch in.Action {
	case "list", "areas", "wait":
	case "ask", "ack", "decide", "withdraw", "receive", "select", "new", "edit", "status", "claim", "restart", "release", "move", "comment", "link", "unlink":
		change = &in
	default:
		return fmt.Errorf("unknown area command %q", in.Action)
	}
	call := Areas
	if *local {
		call = LocalAreas
	}
	if in.Action == "wait" {
		if !*local {
			call = func(ctx context.Context, cfg Config, incoming *area.Change) (area.View, error) {
				return fetchAreas(ctx, cfg, incoming, in.Bead)
			}
		}
		return waitForDecision(ctx, cfg, call, in, out)
	}
	var v area.View
	if in.Action == "select" {
		if *repo == "" || *source == "" || *sourceRevision == "" || in.Target == "" || (in.Kind != "import" && in.Kind != "reference") {
			return errors.New("select requires -repo, -source, -source-revision, -target repository ID and -kind reference or import")
		}
		s, errOpen := store.Open(ctx, *repo)
		if errOpen != nil {
			return errOpen
		}
		err = s.SelectTask(ctx, *sourceRevision, strand.BeadRef{Project: in.Target, Bead: *source}, in.Kind == "import", func(n strand.Node, comments []strand.AreaComment) (string, error) {
			in.Source = &area.SourceTask{ID: n.ID, Title: n.Title}
			if in.Kind == "import" {
				in.Source.Description = n.Description
				in.Source.Acceptance = n.Acceptance
				in.Source.Priority = n.Priority
				in.Source.Status = n.Status
				in.Source.Comments = comments
			}
			result, e := call(ctx, cfg, &in)
			if e != nil {
				return "", e
			}
			if in.Kind == "import" && (result.Changed == "" || result.Aliases[n.ID] != result.Changed) {
				return "", store.ErrConflict
			}
			v = result
			return v.Changed, nil
		})
	} else {
		v, err = call(ctx, cfg, change)
	}
	if err != nil {
		return err
	}
	if in.Bead != "" && change == nil {
		id := in.Bead
		if v.Aliases[id] != "" {
			id = v.Aliases[id]
		}
		for _, b := range v.Nodes {
			if b.ID == id {
				return json.NewEncoder(out).Encode(map[string]any{"bead": b, "revision": v.Revision})
			}
		}
		return errors.New("unknown bead")
	}
	if change != nil && *compact {
		reply := map[string]string{"revision": v.Revision, "changed": v.Changed}
		if in.Action == "ask" {
			for _, b := range v.Nodes {
				if b.ID == v.Changed && b.LatestRequest() != nil {
					reply["request"] = b.LatestRequest().ID
				}
			}
		}
		return json.NewEncoder(out).Encode(reply)
	}
	return json.NewEncoder(out).Encode(v)
}

// Herdr uses a small display projection. Preserve access to independent
// snapshots and omit bodies, comments and raw metadata in graph reads.
const areaPrefix = "Area · "

func (c *Client) areaPanel(ctx context.Context, view StrandView, project, bead string) (StrandView, error) {
	var data area.View
	session, err := c.ensureSession(ctx, false)
	if err != nil {
		return StrandView{}, err
	}
	if err = c.doWithSession(ctx, http.MethodGet, "/kanban/api/strand/areas", nil, &data, session); err != nil {
		return StrandView{}, err
	}
	panel, err := projectAreas(view, data, project, bead)
	if err == nil {
		if project == "" {
			panel.Keys = strandKeys(ctx, c, panel.Projects...)
		} else {
			panel.Keys = strandKeys(ctx, c, project)
		}
	}
	return panel, err
}
func projectAreas(view StrandView, data area.View, project, bead string) (StrandView, error) {
	var root *area.Bead
	for _, n := range data.Nodes {
		if n.Level != "area" || n.Status == "discarded" {
			continue
		}
		name := areaPrefix + n.Title
		if project == "" {
			view.Projects = append(view.Projects, name)
			view.Areas = append(view.Areas, StrandArea{Name: n.Title, Projects: []string{name}, Items: []StrandAreaItem{}})
		} else if project == name {
			if root != nil {
				return StrandView{}, errors.New("ambiguous area")
			}
			root = n
		}
	}
	if project == "" {
		view.AreaRevision = data.Revision

		return view, nil
	}
	if root == nil {
		return StrandView{}, errors.New("area not found")
	}
	view.Project = project
	view.AreaRoot = root.ID
	view.AreaRevision = data.Revision

	for _, n := range data.Nodes {
		if n.Level != "task" && n.Status != "discarded" && n.Status != "closed" && n.Status != "deferred" {
			view.Destinations = append(view.Destinations, StrandDestination{ID: n.ID, Level: n.Level, Title: n.Title, Parent: n.Parent})
		}
	}
	if alias := data.Aliases[bead]; alias != "" {
		bead = alias
	}
	hidden := map[string]bool{}
	for _, n := range data.Nodes {
		if n.Area != root.Area {
			continue
		}
		if n.Status == "discarded" && !hidden[n.Parent] {
			view.Discarded = append(view.Discarded, StrandDestination{ID: n.ID, Parent: n.Parent, Title: n.Title, Level: n.Level})
		}
		if n.Status == "discarded" || hidden[n.Parent] {
			hidden[n.ID] = true
			continue
		}
		col := map[string]string{"working": "in_progress", "review": "verify", "done": "done"}[n.Column]
		if col == "" {
			col = n.Schedule
			if col == "" {
				col = "ready"
			}
		}
		x := StrandNode{Request: n.LatestRequest(), ID: n.ID, Title: n.Title, Parent: n.Parent, Level: n.Level, Status: n.Status, Type: n.Type,
			Column: col, Blocked: n.Column == "blocked", Dependencies: n.Dependencies, Session: n.Session, Notes: n.Notes,
			Restart: n.Waiting, Repositories: n.Repositories, NoteBacklinks: n.NoteBacklinks, Claimable: n.Claimable, Active: n.Active, BlockedCount: n.Blocked}
		if bead == "" {
			view.Nodes = append(view.Nodes, x)
		} else if bead == n.ID {
			view.Bead = &StrandDetail{StrandNode: x, Description: n.Description, Assignee: n.Assignee, Priority: n.Priority, Labels: n.Labels}
		}
	}
	if bead != "" && view.Bead == nil {
		return StrandView{}, errors.New("bead not found in area")
	}
	return view, nil
}

// Wait only on one version. Competing consumers cannot both commit its
// receipt. The original response is still readable if the client disconnects.
func waitForDecision(ctx context.Context, cfg Config, call func(context.Context, Config, *area.Change) (area.View, error), in area.Change, out io.Writer) error {
	if in.Request == "" || in.Bead == "" || in.Session == "" {
		return errors.New("wait requires -bead, -request and -session")
	}
	for {
		v, err := call(ctx, cfg, nil)
		if err != nil {
			return err
		}
		id := in.Bead
		if other := v.Aliases[id]; other != "" {
			id = other
		}
		var q *strand.AreaRequest
		for _, b := range v.Nodes {
			if b.ID == id {
				for i := range b.Requests {
					if b.Requests[i].ID == in.Request {
						q = &b.Requests[i]
					}
				}
				break
			}
		}
		if q == nil || q.Session != in.Session {
			return errors.New("request not found for this bead and session")
		}
		switch q.State {
		case "pending":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
			}
		case "changes", "approved":
			if q.ReceivedAt != "" {
				return errors.New("response already delivered, use list to inspect it")
			}
			got, err := call(ctx, cfg, &area.Change{Action: "receive", Bead: id, Revision: v.Revision, Request: q.ID, Session: q.Session})
			if err != nil {
				return err
			}
			for _, b := range got.Nodes {
				if b.ID == id {
					for _, answer := range b.Requests {
						if answer.ID == q.ID && answer.ReceivedAt != "" {
							return json.NewEncoder(out).Encode(map[string]any{"bead": id, "response": answer, "revision": got.Revision})
						}
					}
				}
			}
			return errors.New("could not confirm receipt, refresh the bead")
		default:
			return errors.New("request withdrawn")
		}
	}
}
