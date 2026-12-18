package collect

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Repository is an explicit routing rule. Merely naming a project does not
// opt it in to Git history. History requires both a branch and a start time.
type Repository struct {
	Path    string    `json:"path"`
	Project string    `json:"project"`
	Branch  string    `json:"branch,omitempty"`
	Since   time.Time `json:"since,omitempty"`
}

type Repositories []Repository

func ReadRepositories(path string) (Repositories, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var repos Repositories
	if err = json.Unmarshal(data, &repos); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, r := range repos {
		root := filepath.Clean(r.Path)
		if !filepath.IsAbs(root) || root == "/" || len(root) > 750 || len(filepath.Base(root)) > 190 || seen[root] || strings.TrimSpace(r.Project) == "" || len(r.Project) > 200 ||
			(r.Branch == "") != r.Since.IsZero() || strings.ContainsAny(r.Branch, " ~^:?*[\\\n\r") || strings.Contains(r.Branch, "..") {
			return nil, fmt.Errorf("invalid repository rule %d", i+1)
		}
		seen[root] = true
		repos[i].Path = root
	}
	return repos, nil
}

// Stop at nested repositories. A shell in a submodule must not be filed
// under its parent just because the two paths share a prefix.
func (repos Repositories) ProjectFor(dir string) string {
	if len(repos) == 0 || !filepath.IsAbs(dir) {
		return ""
	}
	for d := filepath.Clean(dir); d != filepath.Dir(d); d = filepath.Dir(d) {
		for _, r := range repos {
			if r.Path == d {
				return r.Project
			}
		}
		if _, err := os.Lstat(filepath.Join(d, ".git")); !os.IsNotExist(err) {
			break
		}
	}
	return ""
}

var objectID = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")

// Changes reads only commit metadata reachable from the configured local
// branch. Pin the tip before walking, so a concurrent commit is seen next time.
func (r Repository) Changes(previous string) (string, []Artifact, error) {
	if r.Branch == "" || r.Since.IsZero() {
		return "", nil, errors.New("missing branch or start time")
	}
	raw, err := boundedOutput(r.Path, "git", "rev-parse", "--show-toplevel", "--verify", "refs/heads/"+r.Branch)
	if err != nil {
		return "", nil, err
	}
	root, tip, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	if root != r.Path || !objectID.MatchString(tip) {
		return "", nil, errors.New("repository root or branch mismatch")
	}
	if previous == tip {
		return tip, nil, nil
	}
	args := []string{"log", "--no-show-signature", "--format=%H%x00%cI%x00%s", "-n", "1001", "--since=" + r.Since.Format(time.RFC3339), tip}
	if previous != "" {
		if !objectID.MatchString(previous) {
			return "", nil, errors.New("invalid commit checkpoint")
		}
		args = append(args, "^"+previous)
	}
	out, err := boundedOutput(r.Path, "git", append(args, "--")...)
	if err != nil {
		return "", nil, err
	}
	var changes []Artifact
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\x00", 3)
		if len(fields) != 3 || !objectID.MatchString(fields[0]) {
			return "", nil, errors.New("invalid commit metadata")
		}
		at, err := time.Parse(time.RFC3339, fields[1])
		if err != nil || at.After(time.Now().Add(23*time.Hour)) {
			return "", nil, errors.New("invalid commit time")
		}
		if at.Before(r.Since) {
			continue
		}
		title := strings.ToValidUTF8(fields[2], "�")
		if len(title) > 1000 {
			title = title[:1000]
			for !utf8.ValidString(title) {
				title = title[:len(title)-1]
			}
		}
		changes = append(changes, Artifact{Kind: "commit", Ref: fields[0], Title: title, Time: at})
	}
	if len(changes) > 1000 {
		return "", nil, errors.New("too many commits in one sync, narrow the starting window")
	}
	return tip, changes, nil
}
