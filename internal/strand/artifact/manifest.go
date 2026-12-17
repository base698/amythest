// Package artifact describes and verifies portable, content-pinned Strand inputs.
package artifact

import (
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const Version = 1

// A Pointer names one file. OID identifies bytes, independently of their name.
// Assets are explicit paths relative to the directory containing Path.
type Pointer struct {
	Path   string   `json:"path"`
	OID    string   `json:"oid"`
	Size   int64    `json:"size"`
	Author string   `json:"author"`
	Assets []string `json:"assets,omitempty"`
}

type Manifest struct {
	Version   int               `json:"version"`
	Graph     string            `json:"graph,omitempty"`
	Bead      string            `json:"bead,omitempty"`
	Artifacts []Pointer         `json:"artifacts"`
	Inputs    []string          `json:"inputs"`           // Ordered, bundle-relative paths.
	Stores    map[string]string `json:"stores,omitempty"` // Remote name to object store base URL.
}

var oidPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func validPath(name string) bool {
	return name != "." && strings.TrimSpace(name) != "" && fs.ValidPath(name) && !strings.ContainsAny(name, `\:`) &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}

func validName(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (p Pointer) Validate() error {
	switch {
	case !validPath(p.Path):
		return fmt.Errorf("invalid artifact path %q", p.Path)
	case !oidPattern.MatchString(p.OID):
		return fmt.Errorf("%q: invalid SHA-256 OID", p.Path)
	case p.Size < 0:
		return fmt.Errorf("%q: invalid size", p.Path)
	case !validName(p.Author):
		return fmt.Errorf("%q: invalid author", p.Path)
	}
	return checkPaths(p.Assets, "asset of "+p.Path)
}

func checkPaths(names []string, kind string) error {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !validPath(name) {
			return fmt.Errorf("invalid %s path %q", kind, name)
		}
		if seen[name] {
			return fmt.Errorf("duplicate %s path %q", kind, name)
		}
		seen[name] = true
	}
	return nil
}

// Validate checks the complete manifest without consulting files or stores.
func (m Manifest) Validate() error {
	_, err := m.index()
	return err
}

func (m Manifest) index() (map[string]Pointer, error) {
	if m.Version != Version {
		return nil, fmt.Errorf("unsupported artifact manifest version %d", m.Version)
	}
	if m.Artifacts == nil || m.Inputs == nil {
		return nil, fmt.Errorf("artifacts and inputs must be arrays")
	}
	if (m.Graph != "" && !validName(m.Graph)) || (m.Bead != "" && !validName(m.Bead)) {
		return nil, fmt.Errorf("invalid graph or bead ID")
	}
	remotes := make(map[string]bool, len(m.Stores))
	for remote, base := range m.Stores {
		key := strings.ToUpper(remote)
		if remotes[key] {
			return nil, fmt.Errorf("ambiguous remote name %q", remote)
		}
		remotes[key] = true
		u, err := url.Parse(base)
		if !validName(remote) || err != nil || !u.IsAbs() || u.Hostname() == "" ||
			u.User != nil || strings.ContainsAny(base, "?#") || !validName(base) {
			return nil, fmt.Errorf("invalid store for remote %q", remote)
		}
	}
	files := make(map[string]Pointer, len(m.Artifacts))
	sizes := make(map[string]int64)
	for _, p := range m.Artifacts {
		if err := p.Validate(); err != nil {
			return nil, err
		}
		if _, ok := files[p.Path]; ok {
			return nil, fmt.Errorf("duplicate artifact path %q", p.Path)
		}
		if size, ok := sizes[p.OID]; ok && size != p.Size {
			return nil, fmt.Errorf("conflicting sizes for %s", p.OID)
		}
		files[p.Path], sizes[p.OID] = p, p.Size
	}
	for _, p := range m.Artifacts {
		for dir := path.Dir(p.Path); dir != "."; dir = path.Dir(dir) {
			if _, ok := files[dir]; ok {
				return nil, fmt.Errorf("%q is both a file and a directory", dir)
			}
		}
		for _, asset := range p.Assets {
			name := path.Join(path.Dir(p.Path), asset)
			if _, ok := files[name]; !ok || name == p.Path {
				return nil, fmt.Errorf("%q: invalid asset reference %q", p.Path, asset)
			}
		}
	}
	if err := checkPaths(m.Inputs, "input"); err != nil {
		return nil, err
	}
	for _, name := range m.Inputs {
		if _, ok := files[name]; !ok {
			return nil, fmt.Errorf("unknown input %q", name)
		}
	}
	return files, nil
}

// Selected returns the explicit inputs followed by their transitive assets,
// once per path in discovery order. An empty selection selects nothing.
func (m Manifest) Selected() ([]Pointer, error) {
	files, err := m.index()
	if err != nil {
		return nil, err
	}
	var selected []Pointer
	add := func(name string) {
		if p, ok := files[name]; ok {
			p.Assets = slices.Clone(p.Assets)
			selected = append(selected, p)
			delete(files, name)
		}
	}
	for _, name := range m.Inputs {
		add(name)
	}
	for i := 0; i < len(selected); i++ {
		p := selected[i]
		for _, asset := range p.Assets {
			add(path.Join(path.Dir(p.Path), asset))
		}
	}
	return selected, nil
}
