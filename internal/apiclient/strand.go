package apiclient

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// The panel consumes a small display model. Filesystem paths, credentials,
// free-form metadata and executable actions are never part of this contract.
type StrandNode struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Parent       string   `json:"parent,omitempty"`
	Column       string   `json:"column"`
	Type         string   `json:"type"`
	Provider     string   `json:"provider,omitempty"`
	Role         string   `json:"role,omitempty"`
	Blocked      bool     `json:"blocked,omitempty"`
	Inputs       []string `json:"inputs,omitempty"`
	Dependencies []struct {
		ID   string `json:"depends_on_id"`
		Type string `json:"type"`
	} `json:"dependencies,omitempty"`
	Card *struct {
		Board string `json:"board"`
		ID    string `json:"id"`
	} `json:"card,omitempty"`
	Related []struct {
		Project string `json:"project"`
		Bead    string `json:"bead"`
	} `json:"related,omitempty"`
	Waiting []struct {
		Kind string `json:"kind"`
		Bead string `json:"bead,omitempty"`
	} `json:"waiting,omitempty"`
	Outputs []struct {
		Path string `json:"path"`
	} `json:"outputs,omitempty"`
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
	Bead     *StrandDetail `json:"bead,omitempty"`
	Viewer   string        `json:"viewer"`
	Base     string        `json:"base,omitempty"`
	Projects []string      `json:"projects,omitempty"`
	Project  string        `json:"project,omitempty"`
	Nodes    []StrandNode  `json:"nodes,omitempty"`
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
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(cfg.Endpoint, "\\?#") ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return StrandView{}, errors.New("Strand requires an HTTPS endpoint or loopback HTTP")
	}
	c := New(cfg)
	c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	const path = "/kanban/api/strand"
	view := StrandView{Viewer: "amythest", Base: cfg.KanbanBase()}
	if project == "" {
		err = c.do(ctx, http.MethodGet, path, nil, &view.Projects)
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
		view.Project, view.Nodes = data.Project, data.Nodes
	}
	if err != nil {
		return StrandView{}, errors.New("Cannot read Strand. Check the endpoint, sign-in and project access.")
	}
	return view, nil
}
