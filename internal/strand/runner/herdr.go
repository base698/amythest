package runner

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
)

// Herdr starts agents in background terminals through the hc command.
type Herdr struct {
	Command string // hc by default
}

func (h Herdr) command() string { return cmp.Or(h.Command, "hc") }

// Fingerprint identifies the installed hc without running it, so that a caller
// can insist on the one that was tried.
func (h Herdr) Fingerprint() (string, error) {
	file, err := exec.LookPath(h.command())
	if err != nil {
		return "", err
	}
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	return fmt.Sprintf("hc:sha256:%x", sum.Sum(nil)), err
}

const runLabel = "strand.run="

func (h Herdr) Launch(ctx context.Context, s Spec) (Process, error) {
	// A prior agent may stay interactive long after it reports. Terminal
	// names are global across workspaces, even for unrelated projects.
	name := s.Bead.Bead + "-" + s.Key[:min(10, len(s.Key))]
	args := []string{"run", "--json", "--bg", "--no-parent", "--name", name,
		"--label", runLabel + s.Key}
	if s.Workgraph != "" {
		// Herdr takes a terminal with this label for its own, by bead ID alone.
		args = append(args, "--label", "workgraph.bead="+s.Bead.Bead)
	}
	if s.Space.ID != "" {
		args = append(args, "--label", "herdr.space="+path.Base(s.Space.ID))
	}
	args = append(append(args, "--cwd", s.Dir, "--"), s.Argv...)
	var out struct{ Address string }
	if err := h.call(ctx, &out, args...); err != nil {
		return Process{}, err
	}
	return h.get(ctx, out.Address)
}

func (h Herdr) Find(ctx context.Context, key string) ([]Process, error) {
	var out struct{ Terminals []struct{ Address string } }
	if err := h.call(ctx, &out, "ls", "--all", "--label", runLabel+key, "--json"); err != nil {
		return nil, err
	}
	var found []Process
	for _, t := range out.Terminals {
		p, err := h.get(ctx, t.Address)
		if err != nil {
			return nil, err
		}
		found = append(found, p)
	}
	return found, nil
}

// get includes the creation time in the ID, because Herdr reuses addresses.
func (h Herdr) get(ctx context.Context, address string) (Process, error) {
	var t struct {
		State   string
		Created json.Number `json:"created_ms"`
	}
	if address == "" {
		return Process{}, errors.New("hc: missing terminal address")
	}
	if err := h.call(ctx, &t, "get", address, "--json"); err != nil {
		return Process{}, err
	}
	if t.State == "" || t.Created == "" {
		return Process{}, fmt.Errorf("hc: incomplete details for terminal %s", address)
	}
	return Process{ID: "hc:" + address + ":" + t.Created.String(), Exited: t.State != "live"}, nil
}

func (h Herdr) call(ctx context.Context, out any, args ...string) error {
	b, err := exec.CommandContext(ctx, h.command(), args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return fmt.Errorf("hc %s: %w: %.250s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return fmt.Errorf("hc %s: %w", args[0], err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("hc %s: %w", args[0], err)
	}
	return nil
}
