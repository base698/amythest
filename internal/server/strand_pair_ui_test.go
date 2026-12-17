package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The React tree talks to the real private mux through pipes. No listener,
// browser profile, credentials from the environment or network are needed.
func TestStrandPairWorkspaceUI(t *testing.T) {
	dom := os.Getenv("STRAND_PICKER_TEST_DOM")
	if dom == "" {
		t.Skip("set STRAND_PICKER_TEST_DOM to an existing linkedom installation")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	f := makePairFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "../../web/kanban-ui/StrandPicker.integration.mjs", dom)
	cmd.Env = []string{"HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "PATH=" + os.Getenv("PATH")}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(in)
	if err = enc.Encode(map[string]string{"csrf": f.csrf}); err != nil {
		t.Fatal(err)
	}
	scan := bufio.NewScanner(out)
	scan.Buffer(nil, 1<<20)
	var done bool
	for scan.Scan() {
		var msg struct{ Path, Method, CSRF, Body, Action string }
		if err := json.Unmarshal(scan.Bytes(), &msg); err != nil {
			t.Fatal(err)
		}
		switch msg.Action {
		case "done":
			done = true
			continue
		case "revoke":
			f.catalog(t)
			if err = enc.Encode(true); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if !strings.HasPrefix(msg.Path, "/kanban/api/strand") {
			t.Fatalf("unexpected request %q", msg.Path)
		}
		r := httptest.NewRequest(msg.Method, msg.Path, strings.NewReader(msg.Body))
		r.AddCookie(f.cookie)
		r.Header.Set("X-CSRF-Token", msg.CSRF)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.server.handler.ServeHTTP(w, r)
		if err = enc.Encode(map[string]any{"code": w.Code, "body": w.Body.String()}); err != nil {
			t.Fatal(err)
		}
	}
	in.Close()
	if err = cmd.Wait(); err != nil || !done || scan.Err() != nil {
		t.Fatalf("workspace interaction failed: %v %v\n%s", err, scan.Err(), stderr.String())
	}
}
