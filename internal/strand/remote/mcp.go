package remote

import (
	"context"
	"errors"
	"net/http"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPHandler is a dedicated, stateless allowlist. Do not expose the ordinary
// Amythest tool registry to a Strand bearer.
func (s Server) MCPHandler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "strand", Version: "1"}, nil)
	type readInput struct {
		Project string `json:"project"`
	}
	type editInput struct {
		Project string `json:"project"`
		Edit    Patch  `json:"edit"`
	}
	call := func(ctx context.Context, req *mcp.CallToolRequest, project string, edit *Patch) (*mcp.CallToolResult, View, error) {
		p := access.Proof{MCP: true}
		if req.Extra != nil {
			p.Bearer = bearer(req.Extra.Header)
		}
		v, err := s.sync(ctx, project, p, edit)
		if err != nil {
			return nil, View{}, errors.New(http.StatusText(status(err)))
		}
		return nil, v, nil
	}
	mcp.AddTool(server, &mcp.Tool{Name: "strand_read"}, func(ctx context.Context, req *mcp.CallToolRequest, in readInput) (*mcp.CallToolResult, View, error) {
		return call(ctx, req, in.Project, nil)
	})
	mcp.AddTool(server, &mcp.Tool{Name: "strand_edit"}, func(ctx context.Context, req *mcp.CallToolRequest, in editInput) (*mcp.CallToolResult, View, error) {
		return call(ctx, req, in.Project, &in.Edit)
	})
	inner := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		proof := access.Proof{Bearer: bearer(r.Header), MCP: true}
		if err := s.preflight(proof, s.ProjectID); err != nil {
			fail(w, err)
			return
		}
		inner.ServeHTTP(w, r)
	})
}
