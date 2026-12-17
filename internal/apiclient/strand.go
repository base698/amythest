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
)

// The panel consumes a small display model. Filesystem paths, credentials,
// free-form metadata and executable actions are never part of this contract.
type StrandOutput struct {
	Path string `json:"path"`
	Goal bool   `json:"goal,omitempty"`
}

type StrandNode struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Parent         string   `json:"parent,omitempty"`
	Column         string   `json:"column"`
	Type           string   `json:"type"`
	Provider       string   `json:"provider,omitempty"`
	Role           string   `json:"role,omitempty"`
	ControllerBead string   `json:"controller_bead,omitempty"`
	Blocked        bool     `json:"blocked,omitempty"`
	Inputs         []string `json:"inputs,omitempty"`
	Dependencies   []struct {
		ID   string `json:"depends_on_id"`
		Type string `json:"type"`
	} `json:"dependencies,omitempty"`
	Card *struct {
		Board string `json:"board"`
		ID    string `json:"id"`
	} `json:"card,omitempty"`
	Related []struct {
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
type StrandView struct {
	RemoteOnly bool          `json:"remoteOnly,omitempty"`
	Bead       *StrandDetail `json:"bead,omitempty"`
	Viewer     string        `json:"viewer"`
	Base       string        `json:"base,omitempty"`
	Projects   []string      `json:"projects,omitempty"`
	Project    string        `json:"project,omitempty"`
	Nodes      []StrandNode  `json:"nodes,omitempty"`
	// Keys maps each project in this response to an opaque cache key. It is
	// empty when the account behind the response cannot be confirmed.
	Keys map[string]string `json:"keys,omitempty"`
}

// strandKeys separates cached counts by endpoint, signed-in account and
// project. The server names the account: a cached session can outlive a change
// to the configured username. Failure only disables caching.
func strandKeys(ctx context.Context, c *Client, projects ...string) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	sess := c.session
	var account struct {
		User string `json:"user"`
	}
	// A new sign-in here may belong to another account than the data just read.
	if err := c.do(ctx, http.MethodGet, "/kanban/api/session", nil, &account); err != nil || account.User == "" || c.session != sess {
		return nil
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
	if bead != "" && project == "" {
		return StrandView{}, errors.New("specify a project with the bead")
	}
	if cfg.Strand.RemoteOnly && cfg.Strand.Viewer != "amythest" {
		return StrandView{}, errors.New("strand.remote_only requires strand.viewer: amythest")
	}
	switch cfg.Strand.Viewer {
	case "", "local":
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
	if project == "" {
		if err = c.do(ctx, http.MethodGet, path, nil, &view.Projects); err == nil {
			view.Keys = strandKeys(ctx, c, view.Projects...)
		}
	} else if bead != "" {
		var data struct {
			Project string         `json:"project"`
			Nodes   []StrandDetail `json:"nodes"`
		}
		err = c.do(ctx, http.MethodGet, path+"?project="+url.QueryEscape(project), nil, &data)
		if err == nil {
			if data.Project != project {
				return StrandView{}, errors.New("unexpected Strand project response")
			}
			for i := range data.Nodes {
				if data.Nodes[i].ID == bead {
					if view.Bead != nil {
						return StrandView{}, errors.New("ambiguous bead")
					}
					view.Project, view.Bead = data.Project, &data.Nodes[i]
				}
			}
			if view.Bead == nil {
				return StrandView{}, errors.New("bead not found in project")
			}
		}
	} else {
		var data struct {
			Project string       `json:"project"`
			Nodes   []StrandNode `json:"nodes"`
		}
		err = c.do(ctx, http.MethodGet, path+"?project="+url.QueryEscape(project), nil, &data)
		if err == nil && (data.Project != project || data.Nodes == nil) {
			return StrandView{}, errors.New("unexpected Strand project response")
		}
		if err == nil {
			view.Project, view.Nodes = data.Project, data.Nodes
			view.Keys = strandKeys(ctx, c, project)
		}
	}
	if err != nil {
		return StrandView{}, errors.New("Cannot read Strand. Check the endpoint, sign-in and project access.")
	}
	return view, nil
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
