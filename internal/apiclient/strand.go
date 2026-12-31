package apiclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
)

// The panel consumes a small display model. Filesystem paths, credentials,
// free-form metadata and executable actions are never part of this contract.
type StrandOutput struct {
	Path string `json:"path"`
	Goal bool   `json:"goal,omitempty"`
}

type strandCardRef struct {
	Board string `json:"board"`
	ID    string `json:"id"`
}

type StrandNode struct {
	RelationshipsVersion string              `json:"relationships_version,omitempty"`
	ManualReason         string              `json:"manual_reason,omitempty"`
	ReviewOnly           bool                `json:"review_only,omitempty"`
	Rank                 int                 `json:"rank,omitempty"`
	Request              *strand.AreaRequest `json:"request,omitempty"`
	Restart              bool                `json:"restart,omitempty"`
	NoteBacklinks        []string            `json:"note_backlinks,omitempty"`
	Repositories         map[string]string   `json:"repositories,omitempty"`
	Level                string              `json:"level,omitempty"`
	Status               string              `json:"status,omitempty"`
	Session              string              `json:"area_session,omitempty"`
	Notes                []string            `json:"notes,omitempty"`
	Claimable            bool                `json:"claimable,omitempty"`
	Active               int                 `json:"active,omitempty"`
	BlockedCount         int                 `json:"blocked_count,omitempty"`
	RemainingTasks       *int                `json:"remaining_tasks,omitempty"`
	ID                   string              `json:"id"`
	Title                string              `json:"title"`
	Parent               string              `json:"parent,omitempty"`
	Column               string              `json:"column"`
	Type                 string              `json:"type"`
	Provider             string              `json:"provider,omitempty"`
	Role                 string              `json:"role,omitempty"`
	ControllerBead       string              `json:"controller_bead,omitempty"`
	Blocked              bool                `json:"blocked,omitempty"`
	Inputs               []string            `json:"inputs,omitempty"`
	Dependencies         []strand.Dependency `json:"dependencies,omitempty"`
	Card                 *strandCardRef      `json:"card,omitempty"`
	Related              []struct {
		Outputs []StrandOutput `json:"outputs,omitempty"`
		Project string         `json:"project"`
		Bead    string         `json:"bead"`
	} `json:"related,omitempty"`
	Waiting []struct {
		Kind string `json:"kind"`
		Bead string `json:"bead,omitempty"`
	} `json:"waiting,omitempty"`
	Outputs []StrandOutput `json:"outputs,omitempty"`
}

// Extra text and comments are returned only on an exact bead lookup.
type StrandDetail struct {
	StrandNode
	Description string   `json:"description,omitempty"`
	Acceptance  string   `json:"acceptance,omitempty"`
	Assignee    string   `json:"assignee,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	Priority    int      `json:"priority"`
	Card        *struct {
		Board    string `json:"board"`
		ID       string `json:"id"`
		Comments []struct {
			Author    string `json:"author"`
			Body      string `json:"body"`
			CreatedAt string `json:"createdAt"`
		} `json:"comments,omitempty"`
	} `json:"card,omitempty"`
}
type StrandArea struct {
	Name     string           `json:"name"`
	Projects []string         `json:"projects"`
	Items    []StrandAreaItem `json:"items"`
}

type StrandAreaItem struct {
	Key       string `json:"key"`
	Title     string `json:"title"`
	Placement string `json:"placement,omitempty"`
	Pinned    bool   `json:"pinned,omitempty"`
}

type StrandDestination struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Level  string `json:"level"`
	Parent string `json:"parent,omitempty"`
}
type StrandView struct {
	ManualActions                 bool                `json:"manual_actions,omitempty"`
	Discarded                     []StrandDestination `json:"discarded,omitempty"`
	Destinations                  []StrandDestination `json:"destinations,omitempty"`
	AreaRoot                      string              `json:"area_root,omitempty"`
	AreaRevision                  string              `json:"area_revision,omitempty"`
	canvasProject, canvasRevision string
	Areas                         []StrandArea  `json:"areas,omitempty"`
	RemoteOnly                    bool          `json:"remoteOnly,omitempty"`
	Bead                          *StrandDetail `json:"bead,omitempty"`
	Viewer                        string        `json:"viewer"`
	Base                          string        `json:"base,omitempty"`
	Projects                      []string      `json:"projects,omitempty"`
	Project                       string        `json:"project,omitempty"`
	Nodes                         []StrandNode  `json:"nodes,omitempty"`
	// Keys maps each project in this response to an opaque cache key. It is
	// empty when the account behind the response cannot be confirmed.
	Keys map[string]string `json:"keys,omitempty"`
}

// strandKeys separates cached counts by endpoint, signed-in account and
// project. The server names the account: a cached session can outlive a change
// to the configured username. Failure only disables caching.
func strandKeys(ctx context.Context, c *Client, projects ...string) map[string]string {
	return strandAccountKeys(ctx, c, nil, projects...)
}

func strandAccountKeys(ctx context.Context, c *Client, hasAreas *bool, projects ...string) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sess := c.session
	var account struct {
		User  string `json:"user"`
		Areas bool   `json:"areas"`
	}
	// A new sign-in here may belong to another account than the data just read.
	if err := c.do(ctx, http.MethodGet, "/kanban/api/session", nil, &account); err != nil || account.User == "" || c.session != sess {
		return nil
	}
	if hasAreas != nil {
		*hasAreas = account.Areas
	}
	keys := make(map[string]string, len(projects))
	for _, project := range projects {
		raw, err := json.Marshal([]string{"strand-counts", c.cfg.KanbanBase(), account.User, project})
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(raw)
		keys[project] = hex.EncodeToString(sum[:16])
	}
	return keys
}

// StrandViewer never logs in or makes requests in local mode. A server
// response cannot redirect the panel to another host or override its source.
func StrandViewer(ctx context.Context, cfg Config, project string) (StrandView, error) {
	return ReadStrand(ctx, cfg, project, "")
}

func ReadStrand(ctx context.Context, cfg Config, project, bead string) (StrandView, error) {
	return readStrand(ctx, cfg, project, bead, false)
}

func ReadStrandAreas(ctx context.Context, cfg Config) (StrandView, error) {
	return readStrand(ctx, cfg, "", "", true)
}

func readStrand(ctx context.Context, cfg Config, project, bead string, areas bool) (StrandView, error) {
	if bead != "" && project == "" {
		return StrandView{}, errors.New("specify a project with the bead")
	}
	if cfg.Strand.RemoteOnly && cfg.Strand.Viewer != "amythest" {
		return StrandView{}, errors.New("strand.remote_only requires strand.viewer: amythest")
	}
	switch cfg.Strand.Viewer {
	case "", "local":
		if cfg.Strand.LocalAreas != "" {
			data, err := LocalAreas(ctx, cfg, nil)
			if err != nil {
				return StrandView{}, err
			}
			return projectAreas(StrandView{Viewer: "areas"}, data, project, bead)
		}
		if project != "" {
			return StrandView{}, errors.New("Strand is local. Choose amythest in strand.viewer for a server project.")
		}
		return StrandView{Viewer: "local"}, nil
	case "amythest":
	default:
		return StrandView{}, errors.New("strand.viewer must be local or amythest")
	}
	c, err := strandClient(cfg)
	if err != nil {
		return StrandView{}, err
	}
	const path = "/kanban/api/strand"
	view := StrandView{Viewer: "amythest", Base: cfg.KanbanBase(), RemoteOnly: cfg.Strand.RemoteOnly}
	if strings.HasPrefix(project, areaPrefix) {
		return c.areaPanel(ctx, view, project, bead)
	}
	if project == "" {
		err = c.do(ctx, http.MethodGet, path, nil, &view.Projects)
		if err == nil || areas {
			var enabled bool
			view.Keys = strandAccountKeys(ctx, c, &enabled, view.Projects...)
			if enabled && areas {
				return c.areaPanel(ctx, view, "", "")
			}
			if err == nil && areas && view.Keys != nil {
				view.Areas = strandAreas(ctx, c, view.Projects)
			}
		}
	} else {
		return c.strandProject(ctx, view, project, bead)
	}
	if err != nil {
		return StrandView{}, errors.New("Cannot read Strand. Check the endpoint, sign-in and project access.")
	}
	return view, nil
}

func (c *Client) strandProject(ctx context.Context, view StrandView, project, bead string) (StrandView, error) {
	var data struct {
		Project       string         `json:"project"`
		Nodes         []StrandDetail `json:"nodes"`
		CanvasProject string         `json:"canvas_project_id"`
		Revision      string         `json:"revision"`
	}
	err := c.do(ctx, http.MethodGet, "/kanban/api/strand?project="+url.QueryEscape(project), nil, &data)
	if err != nil {
		return StrandView{}, errors.New("Cannot read Strand. Check the endpoint, sign-in and project access.")
	}
	if data.Project != project || data.Nodes == nil {
		return StrandView{}, errors.New("unexpected Strand project response")
	}
	view.Project = project
	if bead == "" {
		view.Nodes = make([]StrandNode, 0, len(data.Nodes))
	}
	// Older servers return board cards without their explicit prerequisites.
	// Resolve those in the same read, keeping descriptions out of the panel.
	boards := make(map[string]map[string]bool)
	for i := range data.Nodes {
		n := &data.Nodes[i]
		if card := n.Card; card != nil && card.Board != "" && card.ID != "" {
			if boards[card.Board] == nil {
				boards[card.Board] = make(map[string]bool)
			}
			boards[card.Board][n.ID] = true
		}
	}
	for i := range data.Nodes {
		n := &data.Nodes[i]
		if card := n.Card; card != nil {
			if len(n.Dependencies) == 0 {
				n.Dependencies = strand.BoardRequirements(project, n.ID, n.Description, boards[card.Board], view.Base)
			}
			n.StrandNode.Card = &strandCardRef{Board: card.Board, ID: card.ID}
		}
		if bead == "" {
			view.Nodes = append(view.Nodes, n.StrandNode)
		} else if n.ID == bead {
			if view.Bead != nil {
				return StrandView{}, errors.New("ambiguous bead")
			}
			view.Bead = n
			view.canvasProject, view.canvasRevision = data.CanvasProject, data.Revision
		}
	}
	if bead == "" {
		view.Keys = strandKeys(ctx, c, project)
	} else if view.Bead == nil {
		return StrandView{}, errors.New("bead not found in project")
	}
	return view, nil
}

// Browse is optional. Never combine a different login's private preferences
// with this catalog, or pass through URLs, paths, notes or workspace hints.
func strandAreas(ctx context.Context, c *Client, projects []string) []StrandArea {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sess := c.session
	var home struct {
		Pins  []string
		Areas []struct {
			Name, Board string
			Items       []struct {
				Key, Title, Placement string
				Links                 []struct{ Project string }
			}
		}
	}
	if err := c.do(ctx, http.MethodGet, "/kanban/api/strand/home", nil, &home); err != nil || c.session != sess || len(home.Areas) == 0 {
		return nil
	}
	var bindings map[string]string
	if err := c.do(ctx, http.MethodGet, "/kanban/api/strand?bindings", nil, &bindings); err != nil || c.session != sess {
		return nil
	}
	pinned := make(map[string]bool)
	for _, key := range home.Pins {
		pinned[key] = true
	}
	// An explicit board binding wins over cross-links from another area.
	owner := make(map[string]string)
	for _, area := range home.Areas {
		if area.Board != "" {
			owner[area.Board] = area.Name
		}
	}
	var result []StrandArea
	for _, a := range home.Areas {
		area := StrandArea{Name: a.Name, Projects: []string{}, Items: []StrandAreaItem{}}
		linked := make(map[string]bool)
		for _, item := range a.Items {
			area.Items = append(area.Items, StrandAreaItem{Key: item.Key, Title: item.Title, Placement: item.Placement, Pinned: pinned[item.Key]})
			for _, ref := range item.Links {
				linked[ref.Project] = true
			}
		}
		for _, name := range projects {
			boardArea := owner[bindings[name]]
			if boardArea == a.Name || boardArea == "" && linked[name] {
				area.Projects = append(area.Projects, name)
			}
		}
		result = append(result, area)
	}
	return result
}

func strandClient(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(cfg.Endpoint, "\\?#") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("Strand requires an HTTPS endpoint or loopback HTTP")
	}
	c := New(cfg)
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return c, nil
}

// Keep the panel read-only. Passkeys, confirmation prompts and review writes
// belong in the signed-in web origin, never in a CLI subprocess.
type StrandRoutes struct {
	Project      string `json:"project"`
	Revision     string `json:"revision"`
	CanConfigure bool   `json:"canConfigure"`
	CanConfirm   bool   `json:"canConfirm"`
	Routes       []struct {
		ID            string   `json:"id"`
		Scope         string   `json:"scope"`
		Source        string   `json:"source"`
		SourceTitle   string   `json:"sourceTitle"`
		Receiver      string   `json:"receiver"`
		ReceiverTitle string   `json:"receiverTitle"`
		Gate          string   `json:"gate"`
		Beads         []string `json:"beads"`
		Editable      bool     `json:"editable"`
		Tasks         []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Done  bool   `json:"done"`
		} `json:"tasks"`
	} `json:"routes"`
}

func ReadStrandRoutes(ctx context.Context, cfg Config, project string) (StrandRoutes, error) {
	var out StrandRoutes
	if project == "" || cfg.Strand.Viewer != "amythest" {
		return out, errors.New("select an Amythest project to read handoffs")
	}
	c, err := strandClient(cfg)
	if err != nil {
		return out, err
	}
	if err = c.do(ctx, http.MethodGet, "/kanban/api/strand/routes?project="+url.QueryEscape(project), nil, &out); err != nil || out.Project != project || out.Revision == "" || out.Routes == nil {
		return StrandRoutes{}, errors.New("cannot read handoffs for this project and sign-in")
	}
	return out, nil
}
