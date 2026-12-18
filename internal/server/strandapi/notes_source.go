package strandapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/base698/amythest/internal/messages"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/notelinks"
	"github.com/base698/amythest/internal/tasks"
	"github.com/base698/amythest/internal/vault"
	"github.com/base698/amythest/internal/work"
)

var errNotesStale = errors.New("Strand notes publication changed")

type NotesPin struct {
	ProjectID string `json:"project_id"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
}

type notesACL map[access.Identity][]access.Capability

type NotesPublication struct {
	ProjectID string   `json:"project_id"`
	Snapshot  string   `json:"snapshot_sha256"`
	Revision  string   `json:"revision"` // independently recorded Strand store revision
	Grants    notesACL `json:"grants"`
	Notes     []struct {
		Path   string   `json:"path"`
		SHA256 string   `json:"sha256"`
		Grants notesACL `json:"grants"`
	} `json:"notes"`
	Work []struct {
		Document work.Document `json:"document"`
		Grants   notesACL      `json:"grants"`
		Archived bool          `json:"archived"`
	} `json:"work"`
	Messages []struct {
		Message  messages.Message `json:"message"`
		Grants   notesACL         `json:"grants"`
		Archived bool             `json:"archived"`
	} `json:"messages"`
	Cards []notelinks.Card `json:"cards"`
}

// Reject duplicate keys and case aliases at every level. Identity keys
// retain their original case. A missing grant never implies permission.
func DecodeNotesPublication(data []byte, p *NotesPublication) bool {
	if !utf8.Valid(data) || decodeHistory(data, p) != nil {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var check func() bool
	check = func() bool {
		token, err := dec.Token()
		if err != nil || token == nil {
			return false
		}
		if token != json.Delim('{') && token != json.Delim('[') {
			return true
		}
		seen := map[string]bool{}
		for dec.More() {
			if token == json.Delim('{') {
				key, err := dec.Token()
				name, ok := key.(string)
				if err != nil || !ok || seen[name] || !strings.HasPrefix(name, "user:") && strings.ToLower(name) != name {
					return false
				}
				seen[name] = true
			}
			if !check() {
				return false
			}
		}
		_, err = dec.Token()
		return err == nil
	}
	return check() && p.Grants.valid() && notesDigest(p.Snapshot) && strings.TrimSpace(p.Revision) != ""
}

func (acl notesACL) valid() bool {
	for id, caps := range acl {
		user, ok := strings.CutPrefix(string(id), "user:")
		if !ok || strings.TrimSpace(user) != user || user == "" || user == "*" {
			return false
		}
		for _, cap := range caps {
			if cap != access.Read && cap != access.Edit {
				return false
			}
		}
	}
	return true
}

func notesDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && s == strings.ToLower(s)
}

// Resolve the parent once. Recheck it and the file itself at every use.
// Publications, view exports and durable links must stay outside the vault.
func notesPrivatePath(path, root string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", notelinks.ErrInvalid
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, filepath.Base(path))
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsLocal(rel) {
		return "", notelinks.ErrInvalid
	}
	return p, nil
}

type notesFile struct{ path, hash string }

func (f notesFile) read() ([]byte, error) {
	if resolved, err := filepath.EvalSymlinks(f.path); err != nil || resolved != f.path || !notesDigest(f.hash) {
		return nil, errNotesStale
	}
	b, err := pinnedHistoryFile(f.path, f.hash)
	if err != nil {
		return nil, errNotesStale
	}
	return b, nil
}

// Decode the checked bytes, never reopen the path with a different parser.
// Only standalone JSONL is supported. A view cannot assign its own identity.
func NotesGraph(raw []byte, id string) (strand.Graph, error) {
	var nodes []*strand.Node
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var row struct {
			strand.Node
			ProjectID string          `json:"project_id"`
			Metadata  json.RawMessage `json:"metadata"`
		}
		err := dec.Decode(&row)
		if err == io.EOF {
			break
		}
		if err != nil || row.ProjectID != "" && row.ProjectID != id {
			return strand.Graph{}, notelinks.ErrInvalid
		}
		// Match strand.ReadSnapshot on the already verified buffer. A
		// detached archive stores its prior session in place of a flag.
		row.BDReady = nil
		meta := row.Metadata
		if len(meta) > 0 && meta[0] == '"' {
			var encoded string
			if err := json.Unmarshal(meta, &encoded); err != nil {
				return strand.Graph{}, notelinks.ErrInvalid
			}
			meta = []byte(encoded)
		}
		if len(meta) > 0 {
			var fields struct {
				Workgraph *struct {
					strand.Workgraph
					Archive json.RawMessage `json:"archived"`
				} `json:"workgraph"`
			}
			if err := json.Unmarshal(meta, &fields); err != nil {
				return strand.Graph{}, notelinks.ErrInvalid
			}
			row.Workgraph = nil
			if w := fields.Workgraph; w != nil {
				flag := string(w.Archive)
				w.Archived = flag != "" && flag != "null" && flag != "false"
				row.Workgraph = &w.Workgraph
			}
		}
		nodes = append(nodes, &row.Node)
	}
	g, err := strand.Project(nodes)
	g.ProjectID = id
	return g, err
}

type notesBinding struct {
	NotesPin
	alias, view string
	edit        *EditProject
}

// mountStrandNotes is called alongside mountStrandHistory. This occurs
// before the first vault scan, so resolve the current vault at request time.
func (s *Handler) mountStrandNotes(views map[string]string) {
	if s.cfg().AuthMode != "private" || s.kanbanAuth() == nil {
		return
	}
	var pins map[string]NotesPin
	raw := os.Getenv("AMYTHEST_STRAND_NOTES")
	if raw == "" || !DecodeEdit([]byte(raw), &pins) || len(pins) == 0 {
		return
	}
	root, err := filepath.Abs(s.cfg().Vault)
	if err != nil {
		return
	}
	dir, err := notesPrivatePath(filepath.Join(s.cfg().DataDir, "strand-notes"), root)
	if err != nil {
		return
	}
	var edits map[string]EditProject
	if raw := os.Getenv("AMYTHEST_STRAND_EDITS"); raw != "" {
		edits = s.EditProjects(raw, views)
		if edits == nil {
			return
		}
	}
	var bindings []notesBinding
	ids := map[string]bool{}
	for alias, pin := range pins {
		view, err := notesPrivatePath(views[alias], root)
		if err != nil || alias == "" || ids[pin.ProjectID] || strings.TrimSpace(pin.ProjectID) == "" || !notesDigest(pin.SHA256) {
			return
		}
		pin.Path, err = notesPrivatePath(pin.Path, root)
		if err != nil || pin.Path == view {
			return
		}
		// No trusted publication means no registration and no page marker.
		payload, err := (notesFile{pin.Path, pin.SHA256}).read()
		var publication NotesPublication
		if err != nil || !DecodeNotesPublication(payload, &publication) || publication.ProjectID != pin.ProjectID {
			return
		}
		if _, err = (notesFile{view, publication.Snapshot}).read(); err != nil {
			return
		}
		b := notesBinding{NotesPin: pin, alias: alias, view: view}
		// A second export alias must not bypass an enrolled project's ACL.
		for name, edit := range edits {
			if name != alias && edit.ID == pin.ProjectID {
				return
			}
		}
		if edit, ok := edits[alias]; ok {
			if edit.ID != pin.ProjectID {
				return
			}
			b.edit = &edit
		}
		ids[pin.ProjectID] = true
		bindings = append(bindings, b)
	}
	slices.SortFunc(bindings, func(a, b notesBinding) int { return strings.Compare(a.alias, b.alias) })
	load := func(who access.Identity, write bool, check func() error, use func(NotesRead) error) error {
		var files []notesFile
		return tasks.WithVaultWriteLock(root, func() error {
			return notelinks.WithAttachments(dir, write, func(a *notelinks.Attachments, revision string) error {
				if err := check(); err != nil {
					return err
				}
				s.rescanMu().Lock()
				defer s.rescanMu().Unlock()
				v := s.vault()
				if v == nil || s.db() == nil {
					return notelinks.ErrInvalid
				}
				in := notelinks.Snapshot{Vault: v, Files: map[string][]byte{}, SearchNotes: s.db().SearchWithOptions, Archived: map[notelinks.Ref]bool{},
					Base: s.base(), PublicURL: s.cfg().AuthPublicURL, PreviousURL: s.cfg().PreviousPublicURL(), Attachments: a}
				out := NotesRead{Grants: notelinks.Grants{Projects: map[string][]access.Capability{}, Sources: map[notelinks.Ref][]access.Capability{}, Owners: map[notelinks.Ref]string{}},
					Projects: map[string]NotesVersion{}}
				sum := sha256.New()
				sum.Write([]byte(revision))
				for _, b := range bindings {
					if err := b.add(who, &in, &out, &files); err != nil {
						return err
					}
					sum.Write([]byte(b.SHA256))
					sum.Write([]byte(b.alias))
				}
				out.Revision = hex.EncodeToString(sum.Sum(nil))
				c, err := notelinks.New(in)
				if err != nil {
					return err
				}
				out.Catalog = c
				return use(out)
			}, func() error {
				// A changed publication revokes grants even if a reader already
				// had its old bytes. Recheck immediately before rename or reply.
				for _, f := range files {
					if _, err := f.read(); err != nil {
						return err
					}
				}
				return check()
			})
		})
	}
	s.notesLoad = load
	s.mux().Handle(NotesPath, s.NotesHandler(load))
}

func (b notesBinding) add(who access.Identity, in *notelinks.Snapshot, out *NotesRead, files *[]notesFile) error {
	read := func(path, hash string) ([]byte, error) {
		f := notesFile{path, hash}
		*files = append(*files, f)
		return f.read()
	}
	data, err := read(b.Path, b.SHA256)
	if err != nil {
		return err
	}
	var p NotesPublication
	if !DecodeNotesPublication(data, &p) || p.ProjectID != b.ProjectID {
		return notelinks.ErrInvalid
	}
	raw, err := read(b.view, p.Snapshot)
	if err != nil {
		return err
	}
	g, err := NotesGraph(raw, p.ProjectID)
	if err != nil {
		return err
	}
	in.Projects = append(in.Projects, notelinks.Project{ID: p.ProjectID, View: b.alias, Graph: g})
	version := NotesVersion{Alias: b.alias, Revision: p.Revision}
	if b.edit == nil {
		sum := sha256.New()
		encoder := json.NewEncoder(sum)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(projectView(b.alias, g)); err != nil {
			return err
		}
		version.ViewHash = hex.EncodeToString(sum.Sum(nil))
	}
	out.Projects[p.ProjectID] = version
	caps := slices.Clone(p.Grants[who])
	if b.edit != nil {
		allowed := b.edit.Authority.Grants(p.ProjectID)[who]
		caps = slices.DeleteFunc(caps, func(c access.Capability) bool { return !slices.Contains(allowed, c) })
	}
	out.Grants.Projects[p.ProjectID] = caps
	grant := func(ref notelinks.Ref, acl notesACL) bool {
		if !acl.valid() || out.Grants.Owners[ref] != "" {
			return false
		}
		out.Grants.Owners[ref] = p.ProjectID
		out.Grants.Sources[ref] = acl[who]
		return true
	}
	for _, n := range p.Notes {
		ref := notelinks.Note(vault.Slugify(n.Path))
		if !filepath.IsLocal(n.Path) || filepath.Clean(n.Path) != n.Path || !strings.HasSuffix(n.Path, ".md") || !grant(ref, n.Grants) {
			return notelinks.ErrInvalid
		}
		if !slices.Contains(caps, access.Read) || !slices.Contains(n.Grants[who], access.Read) {
			continue
		}
		note, ok := in.Vault.BySlug(ref.Slug)
		if !ok || note.Path != n.Path || note.Hash != n.SHA256 {
			return errNotesStale
		}
		content, err := read(filepath.Join(in.Vault.Root, n.Path), n.SHA256)
		if err != nil {
			return err
		}
		in.Files[n.Path] = content
	}
	for _, m := range p.Messages {
		r := notelinks.Message(m.Message.Conversation, m.Message.ID)
		if !grant(r, m.Grants) {
			return notelinks.ErrInvalid
		}
		in.Messages = append(in.Messages, m.Message)
		in.Archived[r] = m.Archived
	}
	for _, w := range p.Work {
		r := notelinks.Work(w.Document.Run, w.Document.Key)
		if !grant(r, w.Grants) {
			return notelinks.ErrInvalid
		}
		in.Work = append(in.Work, w.Document)
		in.Archived[r] = w.Archived
	}
	for _, c := range p.Cards {
		if c.Target.Project != p.ProjectID {
			return notelinks.ErrInvalid
		}
		in.Cards = append(in.Cards, c)
	}
	return nil
}

// Registration, rather than the mere presence of environment text, enables
// private note hydration. No grant information enters cached note HTML.
func (s *Handler) NoteVersion(hash string) string {
	if s.cfg().AuthMode == "private" && s.mux() != nil {
		req, _ := http.NewRequest(http.MethodGet, NotesPath, nil)
		if _, pattern := s.mux().Handler(req); pattern == NotesPath {
			return hash
		}
	}
	return ""
}

// SearchRecords returns the beads, Work and messages who may read, for the
// global search engine. It loads the same verified publications as the
// Strand endpoint and applies the same grants.
func (s *Handler) SearchRecords(ctx context.Context, who access.Identity, kinds ...string) ([]notelinks.Record, error) {
	if s == nil || s.notesLoad == nil || who == "" {
		return nil, nil
	}
	var out []notelinks.Record
	err := s.notesLoad(who, false, ctx.Err, func(v NotesRead) error {
		if v.Catalog == nil {
			return notelinks.ErrInvalid
		}
		out = v.Catalog.Records(v.Grants, kinds...)
		return nil
	})
	return out, err
}
