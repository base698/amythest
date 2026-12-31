package apiclient

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/strand/store"
)

func Areas(ctx context.Context, cfg Config, change *area.Change) (area.View, error) {
	return fetchAreas(ctx, cfg, change, "", "", false)
}

func fetchAreas(ctx context.Context, cfg Config, change *area.Change, watch, request string, untilReceipt bool) (area.View, error) {
	var out area.View
	path := "/kanban/api/strand/areas"
	if watch != "" && change == nil {
		path += "?watch=" + url.QueryEscape(watch)
		if request != "" {
			path += "&request=" + url.QueryEscape(request)
			if untilReceipt {
				path += "&until=receipt"
			}
		}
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

// AreaUsage describes the named actions shared by amy strand and st server.
const AreaUsage = `Strand 2.1 areas (amy strand or st server)
  amy strand list
  amy strand list -bead ID
  amy strand ask -wait -bead ID -session SESSION -revision REV -text QUESTION -option CHOICE
  amy strand wait -bead ID -session SESSION -request REQUEST
  amy strand new -compact -revision REV -level task -parent ID -title TITLE -status backlog

Use the project or strand ID as the task parent. Read its current revision
with list, then use the returned changed ID with list -bead to verify creation.
Initial task status can be ready, backlog or triage.

Other actions include edit, move, comment, link, unlink, status and claim.
Use amy strand ACTION -h to see flags.
`

func IsAreaHelp(args []string) bool {
	return len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "-help" || args[0] == "--help")
}

// RunAreas is shared by amy strand and st server. No fallback to an
// unrelated local Beads checkout when the server is down.
func RunAreas(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	if IsAreaHelp(args) {
		_, err := io.WriteString(out, AreaUsage)
		return err
	}
	in := area.Change{Action: args[0]}
	flags := flag.NewFlagSet("areas", flag.ContinueOnError)
	repo := flags.String("repo", "", "absolute path of the local Beads repository for select")
	source := flags.String("source", "", "exact local bead ID or comma-separated import IDs")
	sourceRevision := flags.String("source-revision", "", "local st revision for select")
	local := flags.Bool("local", false, "use the explicitly configured local area catalog")
	flags.BoolVar(&in.Cascade, "cascade", false, "include descendants in the deletion preview")
	flags.StringVar(&in.Confirm, "confirm", "", "confirmation from preview-delete")
	wait := flags.Bool("wait", false, "ask and listen for the exact reply (two JSON lines: ticket then response)")
	receipt := flags.Bool("wait-receipt", false, "list -bead ID -request ID after collection or one server wait interval")
	compact := flags.Bool("compact", false, "print only revision and changed ID on success")
	config := flags.String("config", "", "private cli.yaml")
	flags.StringVar(&in.Expected, "expected", "", "optional content version for edit, discussion for comment, or parent relationships for new")
	flags.StringVar(&in.Revision, "revision", "", "revision returned by list")
	flags.StringVar(&in.Bead, "bead", "", "full bead ID or old card ID")
	flags.StringVar(&in.Level, "level", "", "area, project, strand or task")
	flags.StringVar(&in.Parent, "parent", "", "destination parent ID")
	flags.StringVar(&in.Title, "title", "", "bead title")
	desc := flags.String("description", "", "bead description")
	due := flags.String("due", "", "task due date YYYY-MM-DD, or -due= to clear")
	priority := flags.Int("priority", 2, "priority 0-3")
	flags.StringVar(&in.Status, "status", "", "triage, backlog, ready (also revives an archived area), blocked, archive (open areas only), done (submit for Review), close (finish after prerequisites close), discard or restore")
	flags.StringVar(&in.Session, "session", "", "claiming session")
	flags.StringVar(&in.Text, "text", "", "comment, question or response note")
	flags.StringVar(&in.Request, "request", "", "exact request ID")
	flags.StringVar(&in.Report, "report", "", "immutable HTML report ID")
	flags.IntVar(&in.Choice, "choice", 0, "listed option number, starting at one")
	flags.Func("option", "choice for ask (repeatable)", func(s string) error { in.Options = append(in.Options, s); return nil })
	flags.StringVar(&in.Kind, "kind", "", "blocks, related, note, reference, import, repository, approve or changes")
	flags.StringVar(&in.Target, "target", "", "target bead, note or repository")
	if IsAreaHelp(args[1:]) {
		fmt.Fprint(out, AreaUsage+"\nArea action flags\n")
		flags.SetOutput(out)
		flags.PrintDefaults()
		return nil
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *wait && in.Action != "ask" {
		return errors.New("-wait is only valid with ask")
	}
	if *receipt && (in.Action != "list" || in.Bead == "" || in.Request == "") {
		return errors.New("-wait-receipt requires list -bead ID -request ID")
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected arguments. Use -bead ID and named flags")
	}
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "description":
			in.Description = desc
		case "due":
			in.DueDate = due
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
	case "close", "reopen", "delete", "preview-delete", "ask", "ack", "decide", "withdraw", "receive", "select", "new", "edit", "status", "claim", "restart", "release", "move", "comment", "link", "unlink":
		change = &in
	default:
		return fmt.Errorf("unknown area command %q", in.Action)
	}
	call := Areas
	if *local {
		call = LocalAreas
	} else if *receipt {
		call = func(ctx context.Context, cfg Config, incoming *area.Change) (area.View, error) {
			return fetchAreas(ctx, cfg, incoming, in.Bead, in.Request, true)
		}
	}
	listen := func() error {
		if !*local {
			call = func(ctx context.Context, cfg Config, incoming *area.Change) (area.View, error) {
				return fetchAreas(ctx, cfg, incoming, in.Bead, in.Request, false)
			}
		}
		return waitForDecision(ctx, cfg, call, in, out)
	}
	if in.Action == "wait" {
		return listen()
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
		err = s.SelectTasks(ctx, *sourceRevision, in.Target, strings.Split(*source, ","), in.Kind == "import", func(tasks []store.SelectedTask) (map[string]string, error) {
			sources := make([]area.SourceTask, 0, len(tasks))
			for _, task := range tasks {
				n := task.Node
				src := area.SourceTask{ID: n.ID, Title: n.Title}
				if in.Kind == "import" {
					src.Forwarded = task.Destination
					src.Description = n.Description
					src.Acceptance = n.Acceptance
					src.Priority = n.Priority
					src.Status = n.Status
					src.Comments = task.Comments
					src.Dependencies = n.Dependencies
					src.Labels = n.Labels
				}
				sources = append(sources, src)
			}
			if len(sources) == 1 {
				in.Source = &sources[0]
			} else {
				in.Sources = sources
			}
			result, e := call(ctx, cfg, &in)
			if e != nil {
				return nil, e
			}
			destinations := map[string]string{}
			if in.Kind == "import" {
				for _, task := range sources {
					id := task.ID
					item := result.Sources[in.Target].Items[id]
					if item.Fingerprint != task.Fingerprint() || result.Aliases[id] == "" || item.Destination == "" || (item.Destination != result.Aliases[id] && result.Aliases[item.Destination] != result.Aliases[id]) {
						return nil, store.ErrConflict
					}
					destinations[id] = item.Destination
				}
			}
			v = result
			return destinations, nil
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
	if v.Deletion != nil && *compact {
		return json.NewEncoder(out).Encode(v.Deletion)
	}
	if change != nil && (*compact || *wait) {
		reply := map[string]string{"revision": v.Revision, "changed": v.Changed}
		if in.Action == "ask" {
			for _, b := range v.Nodes {
				if b.ID == v.Changed && b.LatestRequest() != nil {
					reply["request"] = b.LatestRequest().ID
				}
			}
		}
		if err := json.NewEncoder(out).Encode(reply); err != nil {
			return err
		}
		if *wait {
			in.Bead, in.Request = v.Changed, reply["request"]
			return listen()
		}
		return nil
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
			// Hide archived areas in the project picker. Explicit project
			// requests and the full Strand catalog still resolve them.
			if n.Status == "deferred" {
				continue
			}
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
	view.ManualActions = data.ManualActions
	view.AreaRevision = data.Revision

	// The catalog is parent-first. A destination is writable only if its
	// entire path is open, including the area of a migrated board.
	restricted := map[string]bool{}
	for _, n := range data.Nodes {
		if restricted[n.Parent] || n.Status == "discarded" || n.Status == "closed" || n.Status == "deferred" {
			restricted[n.ID] = true
		} else if n.Level != "task" {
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
		x := StrandNode{RelationshipsVersion: n.Versions.Relationships, ManualReason: n.ManualReason, Rank: n.Priority, Request: n.LatestRequest(), ID: n.ID, Title: n.Title, Parent: n.Parent, Level: n.Level, Status: n.Status, Type: n.Type,
			Column: col, Blocked: n.Column == "blocked", ReviewOnly: n.ReviewOnly, Dependencies: n.Dependencies, Session: n.Session, Notes: n.Notes,
			Restart: n.Waiting, Repositories: n.Repositories, NoteBacklinks: n.NoteBacklinks, Claimable: n.Claimable, Active: n.Active, BlockedCount: n.Blocked}
		if n.Level != "task" {
			x.RemainingTasks = &n.Remaining
		}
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
	// This nonce belongs to one running listener. A lost POST response can
	// be reconciled with the saved receipt without delivering to a second waiter.
	receipt := rand.Text()
	pause := func(d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
	for {
		started := time.Now()
		v, err := call(ctx, cfg, nil)
		if retryWait(err) {
			if err := pause(2 * time.Second); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		id := in.Bead
		if alias := v.Aliases[id]; alias != "" {
			id = alias
		}
		q := decisionIn(v, id, in.Request)
		if q == nil || q.Session != in.Session {
			return errors.New("request not found for this bead and session")
		}
		switch q.State {
		case "pending":
			// Local catalogs and older servers do not support long polling.
			if err := pause(time.Second - time.Since(started)); err != nil {
				return err
			}
			continue
		case "changes", "approved":
		default:
			return errors.New("request withdrawn")
		}
		if q.ReceivedAt != "" {
			if q.Receipt != receipt {
				return errors.New("response already delivered, use list to inspect it")
			}
		} else {
			v, err = call(ctx, cfg, &area.Change{Action: "receive", Bead: id, Revision: v.Revision, Request: q.ID, Session: q.Session, Receipt: receipt})
			// Recheck the exact immutable decision after a conflict. Never
			// replay the write against an unseen revision.
			if errors.Is(err, ErrConflict) || errors.Is(err, store.ErrStale) || retryWait(err) {
				if err := pause(time.Second); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			q = decisionIn(v, id, in.Request)
			if q == nil || q.Session != in.Session || q.ReceivedAt == "" || (q.Receipt != "" && q.Receipt != receipt) {
				return errors.New("could not confirm receipt, refresh the bead")
			}
		}
		return json.NewEncoder(out).Encode(map[string]any{"bead": id, "response": q, "revision": v.Revision})
	}
}

func retryWait(err error) bool {
	var api *APIError
	return errors.Is(err, ErrUnavailable) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
		(errors.As(err, &api) && (api.Status == http.StatusTooManyRequests || api.Status == http.StatusRequestTimeout))
}

func decisionIn(v area.View, id, request string) *strand.AreaRequest {
	for _, b := range v.Nodes {
		if b.ID == id {
			return b.Request(request)
		}
	}
	return nil
}
