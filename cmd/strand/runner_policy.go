package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/remote"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/runner"
	"github.com/base698/amythest/internal/strand/store"
)

// runnerPolicy is the owner's permission to run agents on one project. It lives
// in the runner's private folder, never in the project, so that nothing synced
// from elsewhere can opt a project in. Agents run as the same user and could
// edit it. It prevents accidents and isn't a security boundary.
type runnerPolicy struct {
	AreaCatalog bool          `json:"area_catalog,omitempty"`
	Version     int           `json:"version"`
	Repo        string        `json:"repo"`
	Project     string        `json:"project_id"`
	Launch      bool          `json:"launch"`    // false pauses every launch
	Launcher    string        `json:"launcher"`  // fingerprint of the one its owner has tried here
	Providers   []string      `json:"providers"` // codex, claude
	Folders     []string      `json:"folders"`   // agents start and files come from inside these
	Pairing     string        `json:"pairing"`   // private folder of the workspace picker
	Space       routing.Space `json:"space"`     // the only workspace this runner launches in

	dir string
}

var errPolicy = errors.New("not allowed by the runner policy")

func loadRunnerPolicy(dir string) (runnerPolicy, error) {
	var p runnerPolicy
	dir, err := filepath.Abs(dir)
	if err != nil {
		return p, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return p, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "policy.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return p, fmt.Errorf("the runner is off until its owner writes a policy: %w", err)
	}
	defer f.Close()
	for _, stat := range []func() (fs.FileInfo, error){f.Stat, func() (fs.FileInfo, error) { return os.Lstat(dir) }} {
		info, err := stat()
		if err != nil {
			return p, err
		}
		owner, ok := info.Sys().(*syscall.Stat_t)
		if info.Mode().Perm()&0077 != 0 || !ok || int(owner.Uid) != os.Getuid() || !info.IsDir() && !info.Mode().IsRegular() {
			return p, fmt.Errorf("%s must be private to you (chmod go= PATH)", info.Name())
		}
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fmt.Errorf("policy.json: %w", err)
	}
	blank := slices.ContainsFunc([]string{p.Repo, p.Project, p.Pairing, p.Space.Machine, p.Space.ID},
		func(s string) bool { return strings.TrimSpace(s) == "" })
	relative := slices.ContainsFunc(append([]string{p.Repo, p.Pairing}, p.Folders...), func(s string) bool { return !filepath.IsAbs(s) })
	if dec.Decode(new(any)) != io.EOF || p.Version != 1 || blank || relative || len(p.Providers) == 0 || len(p.Folders) == 0 {
		return p, errors.New("policy.json needs version 1, repo, project_id, providers, folders, pairing and space, with absolute paths")
	}
	p.dir = dir
	if p.Repo, err = filepath.EvalSymlinks(p.Repo); err != nil {
		return p, err
	}
	return p, p.separate()
}

// separate keeps this runner away from Herdr's own project and its queue. It
// runs before anything opens the project.
func (p runnerPolicy) separate() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	// Herdr's background runner may not have this shell's setting, so rule out
	// the default as well.
	for _, root := range []string{os.Getenv("HERDR_APP_HOME"), filepath.Join(home, ".config", "herdr-app")} {
		for _, path := range []string{p.Repo, p.dir} {
			if root == "" {
				continue
			}
			if in, err := within(path, root); in || err != nil {
				return errors.Join(fmt.Errorf("%w: %s belongs to Herdr, which has its own runner", errPolicy, path), err)
			}
		}
	}
	if in, err := within(p.dir, p.Repo); in || err != nil {
		return errors.Join(fmt.Errorf("%w: keep the runner folder outside the project", errPolicy), err)
	}
	return nil
}

// within compares folders by identity. A link or different letter case can't
// hide one. Path must already be resolved.
func within(path, root string) (bool, error) {
	want, err := os.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for {
		st, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		if os.SameFile(st, want) {
			return true, nil
		}
		up := filepath.Dir(path)
		if up == path {
			return false, nil
		}
		path = up
	}
}

// caller is the run this command was started from, or zero for a person.
func (p runnerPolicy) caller() (runner.RunRef, error) {
	project, bead, run := os.Getenv("STRAND_PROJECT"), os.Getenv("STRAND_BEAD"), os.Getenv("STRAND_RUN")
	if project == "" && bead == "" && run == "" {
		return runner.RunRef{}, nil
	}
	if project != p.Project || bead == "" || run == "" {
		return runner.RunRef{}, fmt.Errorf("%w: this agent's run belongs to another project", errPolicy)
	}
	return runner.RunRef{Bead: strand.BeadRef{Project: project, Bead: bead}, Key: run}, nil
}

// blocked says why nothing can launch, whatever is queued.
func (p runnerPolicy) blocked(launcher runner.Launcher) error {
	if launcher == nil {
		return runner.ErrNoLauncher
	}
	if !p.Launch {
		return fmt.Errorf("%w: launch is off in policy.json", errPolicy)
	}
	// A launcher that was never tried on this machine, or was updated since,
	// could lose track of an agent. Only the owner can say that it works.
	id, ok := launcher.(interface{ Fingerprint() (string, error) })
	if !ok {
		return runner.ErrNoLauncher
	}
	found, err := id.Fingerprint()
	if err != nil {
		return fmt.Errorf("launcher: %w", err)
	}
	if p.Launcher != found {
		return fmt.Errorf("%w: launcher %s hasn't been tried on this machine, see docs/strand-runner.md", errPolicy, found)
	}
	if p.AreaCatalog {
		// The runner pins the catalog identity and verifies the live claim
		// under write.lock. There is no local replica to synchronize.
		return nil
	}
	meta, err := readProject(p.Repo)
	if err != nil {
		return err
	}
	if meta.ID != p.Project || meta.Mode != "embedded" {
		return fmt.Errorf("%w: policy.json names %q, found %q (%s)", store.ErrProject, p.Project, meta.ID, meta.Mode)
	}
	if _, err := os.Lstat(filepath.Join(p.Repo, ".beads", "strand-gates")); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: the project enforces reviews, which this command can't check", errPolicy)
	}
	// A claim holds in one database. With a remote, another machine could have
	// claimed the same bead, or could change what an agent is told to do.
	synced, err := remote.List(p.Repo, p.Project)
	if err != nil {
		return err
	}
	states, err := filepath.Glob(filepath.Join(p.Repo, ".beads", "embeddeddolt", "*", ".dolt", "repo_state.json"))
	if err != nil || len(states) != 1 {
		return fmt.Errorf("%w: can't tell whether the project is shared", errPolicy)
	}
	var dolt struct{ Remotes map[string]any }
	raw, err := os.ReadFile(states[0])
	if err == nil {
		err = json.Unmarshal(raw, &dolt)
	}
	if err != nil {
		return err
	}
	if len(synced)+len(dolt.Remotes) > 0 {
		return fmt.Errorf("%w: the project has a remote, so it isn't isolated", errPolicy)
	}
	return nil
}

// allow runs for every order, and again on the revisions that claim and launch.
// The runner itself checks readiness, including holds from the epics above.
func (p runnerPolicy) allow(v store.Snapshot, ref strand.BeadRef, o runner.Order) error {
	if ref.Project != p.Project {
		return store.ErrProject
	}
	if p.AreaCatalog && o.Parent.Bead.Bead != "" {
		child := slices.IndexFunc(v.Nodes, func(n *strand.Node) bool { return n.ID == ref.Bead })
		if child < 0 || v.Nodes[child].Parent != o.Parent.Bead.Bead {
			return fmt.Errorf("%w: coordinators can only delegate their direct children", errPolicy)
		}
	}
	if !slices.Contains(p.Providers, o.Provider) {
		return fmt.Errorf("%w: provider %q", errPolicy, o.Provider)
	}
	if err := p.permits(o.Dir); err != nil {
		return err
	}
	// One bead from Herdr is enough. Its runner could be watching this project,
	// and it launches before it changes a bead.
	for _, n := range v.Nodes {
		if n.Workgraph != nil {
			return fmt.Errorf("%w: %s belongs to a Herdr Strand, so Herdr may run this project", errPolicy, n.ID)
		}
	}
	// Neither the bead, the one delegating it, nor anything above them may
	// carry a review or approval that nobody here can verify.
	c := newChecks(v)
	c.states = nil
	for _, id := range []string{ref.Bead, o.Parent.Bead.Bead} {
		if id == "" {
			continue
		}
		if _, err := c.ref(id); err != nil {
			return err
		}
	}
	return nil
}

func (p runnerPolicy) permits(path string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if real != path {
		return fmt.Errorf("%w: %s is now a link", errPolicy, path)
	}
	for _, root := range p.Folders {
		if in, err := within(real, root); in || err != nil {
			return err
		}
	}
	return fmt.Errorf("%w: %s is outside its folders", errPolicy, path)
}

// route sends a bead where the workspace picker sends it. This runner knows one
// workspace, so anything that belongs elsewhere waits.
func (p runnerPolicy) route(g strand.Graph, runs map[string]routing.Route, q routing.Request) (routing.Route, error) {
	s, err := pairing.Store{Dir: p.Pairing}.Load()
	if err != nil {
		return routing.Route{}, err
	}
	r := s.Router(runs)
	return r.Plan(routing.World{Graphs: map[string]strand.Graph{p.Project: g}, Spaces: map[routing.Space]bool{p.Space: true}}, q)
}
