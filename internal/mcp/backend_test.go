package mcp

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type otherBackend struct{ board.Backend }

func (b otherBackend) ListBoards() ([]board.BoardSummary, error) {
	return []board.BoardSummary{{Name: "from-backend", Counts: map[board.Status]int{}}}, nil
}

func TestKanbanToolsFollowTheBackend(t *testing.T) {
	var missing *board.Store
	for name, c := range map[string]struct {
		kanban board.Backend
		want   bool
	}{
		"nil": {nil, false}, "typed nil": {missing, false},
		"store": {board.NewStore(t.TempDir(), time.Now), true}, "another backend": {otherBackend{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(HandlerNoAuth(Deps{Kanban: c.kanban}))
			defer srv.Close()
			client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
			session, err := client.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: srv.URL}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			tools, err := session.ListTools(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			got := slices.ContainsFunc(tools.Tools, func(tool *sdk.Tool) bool { return tool.Name == "kanban_list_boards" })
			if got != c.want {
				t.Fatalf("kanban tools = %v, want %v", got, c.want)
			}
			if name != "another backend" {
				return
			}
			res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "kanban_list_boards", Arguments: map[string]any{}})
			if err != nil || res.IsError || len(res.Content) == 0 {
				t.Fatal(res, err)
			}
			if text, ok := res.Content[0].(*sdk.TextContent); !ok || !strings.Contains(text.Text, "from-backend") {
				t.Fatal(res.Content[0])
			}
		})
	}
}
