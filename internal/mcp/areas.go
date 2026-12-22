package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/base698/amythest/internal/strand"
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
	sdk.AddTool(s, &sdk.Tool{Name: "strand_wait", Description: "Wait up to 20 seconds for your exact approval request. Repeat only while pending. A decided reply is collected once for the original session. Check response.state and the approved choice before continuing. Withdrawn requests do not grant approval."}, func(ctx context.Context, _ *sdk.CallToolRequest, in waitInput) (*sdk.CallToolResult, waitOutput, error) {
		return waitForReply(ctx, c, actor, in)
	})
	sdk.AddTool(s, &sdk.Tool{Name: "strand_write", Description: "Use revision from strand_list. For independent writes also send expected from versions.content for edit, versions.discussion for comment, or the parent’s versions.relationships for a new child. Actions new, edit, status, move, comment, link, unlink, claim, release, restart, ask, withdraw, receive. Ask with text, options and session. Receive a decided request once with its request ID and original session. Only the signed-in reviewer can acknowledge or decide. Claim and restart require a session. Supply bead except for new. A project accepts a strand or task. Status done submits for Review, close finishes. A review_only task may be submitted for Review but cannot be claimed or closed until its prerequisites close. Link kinds blocks, related, note, repository, reference or import. Repository links relate projects, strands and tasks without copying them. Manual close, reopen and delete require a person. Never retry stale writes automatically."}, func(ctx context.Context, _ *sdk.CallToolRequest, in area.Change) (*sdk.CallToolResult, any, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		return result(c.Apply(ctx, actor, in))
	})
	return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, &sdk.StreamableHTTPOptions{Stateless: true})
}

type waitInput struct {
	Bead    string `json:"bead"`
	Request string `json:"request"`
	Session string `json:"session"`
}

type waitOutput struct {
	Bead     string              `json:"bead"`
	Revision string              `json:"revision"`
	Response *strand.AreaRequest `json:"response"`
}

func waitForReply(ctx context.Context, c *area.Catalog, actor string, in waitInput) (*sdk.CallToolResult, waitOutput, error) {
	v, err := c.WatchRequest(ctx, in.Bead, in.Request, false)
	b := v.Find(in.Bead)
	q := b.Request(in.Request)
	if err != nil || q == nil || q.Session != in.Session || q.Author != actor {
		return nil, waitOutput{}, errors.New("cannot watch this request for this session")
	}
	if q.ReceivedAt != "" {
		return nil, waitOutput{}, errors.New("response already delivered")
	}
	if q.State == "approved" || q.State == "changes" {
		v, err = c.Apply(ctx, actor, area.Change{Action: "receive", Bead: b.ID, Request: q.ID, Session: q.Session, Revision: v.Revision})
		if err != nil {
			return nil, waitOutput{}, errors.New("could not confirm delivery, inspect the request before retrying")
		}
		q = v.Find(b.ID).Request(in.Request)
	}
	return nil, waitOutput{Bead: b.ID, Revision: v.Revision, Response: q}, nil
}
