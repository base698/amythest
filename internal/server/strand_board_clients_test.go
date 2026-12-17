package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/mcp"
	"github.com/base698/amythest/internal/strand/boardstore"
	"github.com/base698/amythest/internal/work"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type strandMCPTransport struct {
	http.RoundTripper
	token string
}

func (a strandMCPTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+a.token)
	return a.RoundTripper.RoundTrip(r)
}

// Exercise the clients against the same real embedded project. The server's
// legacy root is empty, so a client falling back to Markdown cannot pass.
func TestStrandBoardClients(t *testing.T) {
	if testing.Short() {
		t.Skip("needs real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
	ctx := t.Context()
	root := t.TempDir()
	dir := filepath.Join(root, "managed")
	legacy := t.TempDir()
	seed := board.NewStore(t.TempDir(), time.Now)
	var boards []board.Board
	for _, name := range []string{"source", "destination"} {
		b, err := seed.CreateBoard(name)
		if err != nil {
			t.Fatal(err)
		}
		boards = append(boards, b)
	}
	if err := boardstore.Initialize(ctx, dir, boards, ""); err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{
		"USERNAME", "PASSWORD", "SESSION_SECRET", "MCP_TOKEN",
		"STRAND_LIBRARY", "STRAND_SNAPSHOT", "STRAND_EDITS", "STRAND_ARTIFACTS",
		"STRAND_INBOX", "STRAND_LINKS", "STRAND_PAIRING", "STRAND_HISTORY", "STRAND_NOTES",
		"STRAND_SHARED_DIR", "STRAND_IDENTITY", "STRAND_ENROLL", "STRAND_PASSKEYS",
	} {
		t.Setenv("AMYTHEST_"+key, "")
	}
	t.Setenv("KANBAN_ROOT", legacy)
	t.Setenv("KANBAN_USERNAME", "owner")
	t.Setenv("KANBAN_PASSWORD", "fixture password")
	t.Setenv("KANBAN_SESSION_SECRET", "01234567890123456789012345678901")
	t.Setenv("AMYTHEST_STRAND_BOARDS", dir)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Source":"board:source","Destination":"board:destination"}`)
	s := hardenedServer(t, func(c *config.Config) {
		c.AuthMode = "private"
		c.AuthAllowHTTP = true
		c.Listen = "127.0.0.1:0"
		c.Work.Enabled = true
	})
	ts := httptest.NewServer(s)
	defer ts.Close()
	cfg := apiclient.Config{
		Endpoint: ts.URL, SessionFile: filepath.Join(root, "session.json"), EnvFile: filepath.Join(root, "env"),
		Timeout: time.Minute, Strand: apiclient.StrandConfig{Viewer: "amythest", RemoteOnly: true},
	}
	amy := apiclient.New(cfg)
	card, err := amy.CreateCard(ctx, "source", "Client fixture", board.Ready)
	if err != nil {
		t.Fatal(err)
	}
	token, session, err := s.kanbanAuth.NewSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body, csrf string, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	path := "/kanban/api/boards/source/cards/" + card.ID
	const edit = `{"description":"Web edit","expectedDescription":"","agent":"agent-a"}`
	request("PUT", path, edit, "", 403)
	request("PUT", path, edit, session.CSRF, 200)
	request("PUT", path, `{"description":"Stale","expectedDescription":""}`, session.CSRF, 409)

	if _, err := s.work.Stream("collector", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.work.Ingest("collector", work.Batch{Generation: "first", Events: []work.Event{
		{Seq: 1, Kind: "slot.seen", Pane: "pane", Session: "session", At: time.Now()},
	}}); err != nil {
		t.Fatal(err)
	}
	bind := fmt.Sprintf(`{"request_id":"bind","collector":"collector","session_id":"session","card_id":%q}`, card.ID)
	var binding work.Binding
	if err := json.Unmarshal(request("POST", "/api/work/bindings", bind, session.CSRF, 200), &binding); err != nil || binding.Card != card.ID {
		t.Fatalf("work binding: %+v, %v", binding, err)
	}
	start := work.Event{Seq: 2, Kind: "run.start", Run: "job", Session: "session", Pane: "pane",
		Binding: binding.ID, BindingVersion: binding.Version, At: time.Now()}
	finish := start
	finish.Seq, finish.Kind, finish.Outcome = 3, "run.finish", "success"
	if _, err := s.work.Ingest("collector", work.Batch{Generation: "first", Events: []work.Event{start, finish}}); err != nil {
		t.Fatal(err)
	}

	// Private reader credentials must stay read-only. Exercise writes through
	// a separate static-token MCP handler mounted only in this test.
	connect := func(endpoint, bearer string) *sdk.ClientSession {
		t.Helper()
		client := sdk.NewClient(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
		cs, err := client.Connect(ctx, &sdk.StreamableClientTransport{
			Endpoint: endpoint, DisableStandaloneSSE: true,
			HTTPClient: &http.Client{Transport: strandMCPTransport{http.DefaultTransport, bearer}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return cs
	}
	reader, _, err := s.kanbanAuth.CreateCredential("reader", "reader", time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	read := connect(ts.URL+"/mcp", reader)
	defer read.Close()
	comment := &sdk.CallToolParams{Name: "kanban_comment", Arguments: map[string]any{"board": "source", "card": card.ID, "body": "MCP note"}}
	if result, err := read.CallTool(ctx, comment); err == nil && !result.IsError {
		t.Fatal("private reader wrote a comment")
	}
	t.Setenv("AMYTHEST_MCP_TOKEN", "fixture-token")
	mcpServer := httptest.NewServer(mcp.Handler(mcp.Deps{Kanban: s.kanban}))
	defer mcpServer.Close()
	write := connect(mcpServer.URL, "fixture-token")
	defer write.Close()
	if result, err := write.CallTool(ctx, comment); err != nil || result.IsError {
		t.Fatalf("MCP comment: %v, %v", result, err)
	}
	if err := amy.MoveCardToBoard(ctx, "source", card.ID, "destination"); err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/work/bindings", bind, session.CSRF, 200)
	result, err := read.CallTool(ctx, &sdk.CallToolParams{Name: "kanban_list_cards", Arguments: map[string]any{"board": "destination"}})
	if err != nil || result.IsError {
		t.Fatalf("MCP list: %v, %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Cards []board.Card `json:"cards"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil || len(listed.Cards) != 1 {
		t.Fatalf("MCP cards: %s, %v", raw, err)
	}
	got := listed.Cards[0]
	if got.ID != card.ID || got.Agent != "agent-a" || got.Description != "Web edit" ||
		len(got.Comments) != 1 || got.Comments[0].Author != "mcp" || got.Comments[0].Body != "MCP note" ||
		len(got.Audit) != 1 || got.Audit[0].FromBoard != "source" || got.Audit[0].ToBoard != "destination" {
		t.Fatalf("MCP card after transfer: %+v", got)
	}
	if err := amy.MoveCard(ctx, "destination", card.ID, board.Done, ""); err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/work/bindings", bind, session.CSRF, 404)
	view, err := apiclient.ReadStrand(ctx, cfg, "Destination", "am-"+card.ID)
	if err != nil || view.Bead == nil || view.Bead.Column != "done" || view.Bead.Card == nil ||
		view.Bead.Card.ID != card.ID || len(view.Bead.Card.Comments) != 1 || view.Bead.Card.Comments[0].Body != "MCP note" {
		t.Fatalf("remote Strand archive: %+v, %v", view.Bead, err)
	}
	if err := amy.RestoreCard(ctx, "destination", card.ID, board.Ready); err != nil {
		t.Fatal(err)
	}
	request("POST", "/api/work/bindings", bind, session.CSRF, 200)
	snapshot := request("GET", "/api/work/snapshot?card_id="+card.ID, "", session.CSRF, 200)
	var data work.CardData
	if err := json.Unmarshal(snapshot, &data); err != nil || len(data.Runs) != 1 || data.Runs[0].Card != card.ID ||
		data.Runs[0].Session != "session" || data.Runs[0].ID != "job" || data.Runs[0].Outcome != "success" {
		t.Fatalf("work history after restore: %s, %v", snapshot, err)
	}
	if files, err := os.ReadDir(legacy); err != nil || len(files) != 0 {
		t.Fatalf("legacy root touched: %v, %v", files, err)
	}
}
