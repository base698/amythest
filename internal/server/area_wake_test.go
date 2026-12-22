package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/mcp"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Exercise the two-line CLI contract against a signed-in private server and
// actual Beads storage, including an unrelated request and a competing waiter.
func TestAreaApprovalWake(t *testing.T) {
	if testing.Short() {
		t.Skip("bd integration")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("requires bd")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := area.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{areas: c}
	signed := withSessionCSRF(t, s)(httptest.NewRequest("GET", areaPath, nil))
	watching := make(chan string, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != areaPath {
			http.NotFound(w, r)
			return
		}
		if q := r.URL.Query(); q.Get("request") != "" {
			select {
			case watching <- q.Get("request") + q.Get("until"):
			default:
			}
		}
		s.handleAreas(w, r)
	}))
	defer srv.Close()
	// The package deadline covers native store setup and writes under load.
	// Keep separate short deadlines below for the actual notifications.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	session, err := json.Marshal(map[string]any{"cookie": signed.Header.Get("Cookie"), "csrf": signed.Header.Get("X-CSRF-Token"), "base": srv.URL + "/kanban", "exp": time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "session")
	if err := os.WriteFile(file, session, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KANBAN_SESSION_FILE", file)
	t.Setenv("AMYTHEST_ENDPOINT", srv.URL)
	t.Setenv("HOME", t.TempDir())
	run := func(change area.Change) string {
		t.Helper()
		v, err := c.Read()
		if err != nil {
			t.Fatal(err)
		}
		change.Revision = v.Revision
		got, err := c.Apply(ctx, "test", change)
		if err != nil {
			t.Fatal(err)
		}
		return got.Changed
	}
	root := run(area.Change{Action: "new", Level: "area", Title: "Demo"})
	p := run(area.Change{Action: "new", Level: "project", Parent: root, Title: "Lab"})
	b := run(area.Change{Action: "new", Level: "task", Parent: p, Title: "Compare"})
	other := run(area.Change{Action: "new", Level: "task", Parent: p, Title: "Separate"})
	run(area.Change{Action: "ask", Bead: other, Session: "different", Text: "Other?", Options: []string{"Yes"}})
	v, err := c.Read()
	if err != nil {
		t.Fatal(err)
	}
	otherID := v.Find(other).LatestRequest().ID
	type result struct {
		out string
		err error
	}
	wait := func(args ...string) <-chan result {
		done := make(chan result, 1)
		go func() {
			var out bytes.Buffer
			err := apiclient.RunAreas(ctx, args, &out)
			done <- result{out.String(), err}
		}()
		return done
	}
	await := func(id string) {
		t.Helper()
		select {
		case got := <-watching:
			if got != id {
				t.Fatalf("watch %q, want %q", got, id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no listener", id)
		}
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		err := apiclient.RunAreas(ctx, []string{"ask", "-wait", "-bead", b, "-revision", v.Revision, "-session", "agent-A", "-text", "Proceed?", "-option", "Start"}, writer)
		writer.CloseWithError(err)
	}()
	// Consume the whole ticket line, including its delimiter. If the other
	// waiter wins, the original listener must produce no second line.
	lines := bufio.NewReader(reader)
	line, err := lines.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var ticket struct{ Request, Changed string }
	if err := json.Unmarshal(line, &ticket); err != nil || ticket.Request == "" || ticket.Changed != b {
		t.Fatal(ticket, err)
	}
	await(ticket.Request)
	rival := wait("wait", "-bead", b, "-session", "agent-A", "-request", ticket.Request)
	await(ticket.Request)
	run(area.Change{Action: "decide", Bead: other, Request: otherID, Kind: "approve", Choice: 1})
	run(area.Change{Action: "ack", Bead: b, Request: ticket.Request})
	select {
	case r := <-rival:
		t.Fatal("unrelated wake", r)
	case <-watching:
		t.Fatal("unexpected retry")
	default:
	}
	run(area.Change{Action: "decide", Bead: b, Request: ticket.Request, Kind: "approve", Choice: 1})
	raw, firstErr := io.ReadAll(lines)
	second := <-rival
	if firstErr != nil {
		raw, firstErr, second = []byte(second.out), second.err, result{string(raw), firstErr}
	}
	if firstErr != nil || second.err == nil || !strings.Contains(second.err.Error(), "already delivered") || second.out != "" {
		t.Fatalf("winner error %v, second error %v, second output %q", firstErr, second.err, second.out)
	}
	var reply struct {
		Bead     string
		Response strand.AreaRequest
	}
	if err := json.Unmarshal(raw, &reply); err != nil || reply.Bead != b || reply.Response.ID != ticket.Request || reply.Response.Receipt == "" || reply.Response.Choice != 1 || reply.Response.Question != "Proceed?" {
		t.Fatal(err, reply)
	}
	// The second approval was saved offline. Watch for its receipt before reconnecting.
	viewer := wait("list", "-bead", other, "-request", otherID, "-wait-receipt")
receiptWatch:
	for {
		select {
		case key := <-watching:
			if key == otherID+"receipt" {
				break receiptWatch
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing receipt watch")
		}
	}
	if r := <-wait("wait", "-bead", other, "-request", otherID, "-session", "different"); r.err != nil {
		t.Fatal(r.err)
	}
	select {
	case r := <-viewer:
		if r.err != nil || !strings.Contains(r.out, "received_at") {
			t.Fatal(r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reviewer did not see automatic receipt")
	}

	t.Run("MCP author and session", func(t *testing.T) {
		v, err := c.Read()
		if err != nil {
			t.Fatal(err)
		}
		saved, err := c.Apply(ctx, "agent:test", area.Change{Action: "ask", Bead: b, Session: "mcp-A", Text: "Ready?", Options: []string{"Yes"}, Revision: v.Revision})
		if err != nil {
			t.Fatal(err)
		}
		req := saved.Find(b).LatestRequest().ID
		run(area.Change{Action: "decide", Kind: "changes", Text: "Review again", Bead: b, Request: req})
		check := func(actor, session string, want bool) {
			t.Helper()
			server := httptest.NewServer(mcp.AreaHandler(c, actor))
			defer server.Close()
			client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "0"}, nil)
			conn, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: server.URL}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			reply, err := conn.CallTool(ctx, &sdk.CallToolParams{Name: "strand_wait", Arguments: map[string]string{"bead": b, "request": req, "session": session}})
			if err != nil || reply.IsError == want {
				t.Fatal(reply, err)
			}
			if want {
				data, err := json.Marshal(reply.StructuredContent)
				if err != nil || !bytes.Contains(data, []byte("Review again")) || !bytes.Contains(data, []byte("received_at")) {
					t.Fatal(string(data), err)
				}
			}
		}
		check("agent:other", "mcp-A", false)
		check("agent:test", "wrong", false)
		check("agent:test", "mcp-A", true)
		check("agent:test", "mcp-A", false)
	})
}
