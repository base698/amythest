package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/strand/store"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// AreaHandler exposes only area operations, never the owner or note tools.
// A grant is checked on each request by the private middleware.
func AreaHandler(c *area.Catalog, actor string) http.Handler {
	s := sdk.NewServer(&sdk.Implementation{Name: "amythest-strand", Version: "1"}, nil)
	result := func(v area.View, err error) (*sdk.CallToolResult, any, error) {
		if err != nil {
			if errors.Is(err, area.ErrInvalid) || errors.Is(err, store.ErrStale) || errors.Is(err, store.ErrNotReady) {
				return nil, nil, err
			}
			return nil, nil, errors.New("Strand operation failed. Refresh before retrying")
		}
		data, err := json.Marshal(v)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: string(data)}}}, nil, err
	}
	sdk.AddTool(s, &sdk.Tool{Name: "strand_list", Description: "List area beads, their IDs, dependencies and current revision."}, func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		return result(c.Read())
	})
	sdk.AddTool(s, &sdk.Tool{Name: "strand_write", Description: "Use revision from strand_list. For independent writes also send expected from versions.content for edit, versions.discussion for comment, or the parent’s versions.relationships for a new child. Actions new, edit, status, move, comment, link, unlink, claim, release, restart, ask, withdraw, receive. Ask with text, options and session. Receive a decided request once with its request ID and original session. Only the signed-in reviewer can acknowledge or decide. Claim and restart require a session. Supply bead except for new. A project accepts a strand or task. Status done submits for Review, close finishes. A review_only task may be submitted for Review but cannot be claimed or closed until its prerequisites close. Link kinds blocks, related, note, repository, reference or import. Repository links relate projects, strands and tasks without copying them. Manual close, reopen and delete require a person. Never retry stale writes automatically."}, func(ctx context.Context, _ *sdk.CallToolRequest, in area.Change) (*sdk.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		return result(c.Apply(ctx, actor, in))
	})
	return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{Stateless: true})
}
