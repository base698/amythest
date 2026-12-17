// Package migration inventories Amythest boards and rehearses a rollback on
// copies. Sources are only ever read as plain files. Opening them through
// board.Store would create locks, replay journals and rewrite older formats.
package migration

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/kanban/board"
	"gopkg.in/yaml.v3"
)

const (
	activeFile = "board.md"
	doneFile   = "done.md"

	// Blocker means the inventory can't vouch for the data, so a cutover must
	// stop. Warning means something exists that no card carries, or a reference
	// that was already broken.
	Blocker = "blocker"
	Warning = "warning"

	Resolved = "ok"
	Moved    = "moved"
	Missing  = "missing"
)

// Sources are local paths. Only Vault is required.
type Sources struct {
	Vault    string // notes are scanned for links to cards
	Kanban   string // board root; defaults to Vault/kanban (KANBAN_ROOT)
	WorkDB   string // a closed backup of work.db, never the database in use
	Canvases string // <data_dir>/canvases
}

// Inventory holds IDs, paths, counts and hashes. It leaves out titles and text,
// though an Issue can quote a line the server can't parse. It has no timestamp,
// so two runs over the same bytes produce the same JSON.
type Inventory struct {
	Hash     string   `json:"hash"`
	Totals   Counts   `json:"totals"`
	Boards   []Board  `json:"boards"`
	Links    []Link   `json:"links"`
	Canvases []Canvas `json:"canvases"`
	Work     *Work    `json:"work,omitempty"`
	Files    []File   `json:"files"`
	Issues   []Issue  `json:"issues"`
}

// Counts covers both files of a board. ActiveCards are in board.md and
// DoneCards in done.md, whether or not the board itself is archived.
type Counts struct {
	ActiveCards     int            `json:"active_cards"`
	DoneCards       int            `json:"done_cards"`
	Columns         map[string]int `json:"columns"`
	Comments        int            `json:"comments"`
	Attachments     int            `json:"attachments"`
	AttachmentBytes int64          `json:"attachment_bytes"`
	Audit           int            `json:"audit"`
}

// Board is keyed by its directory name. DisplayName is only a label: the board
// shown as Library is still "catalog" in every link, audit entry and file.
type Board struct {
	ID          string       `json:"id"`
	Ref         string       `json:"ref"`
	DisplayName string       `json:"display_name"`
	Workspace   string       `json:"workspace,omitempty"`
	Archived    bool         `json:"archived"`
	SortOrder   int          `json:"sort_order"`
	Counts      Counts       `json:"counts"`
	Settings    string       `json:"settings_hash"`
	Hash        string       `json:"hash"`
	Cards       []Card       `json:"cards"`
	Attachments []Attachment `json:"attachments"`
}

// Card carries one old ID to its migration reference and place. Position is the
// zero-based place in its column, because file order is the order people see.
type Card struct {
	ID       string `json:"id"`
	Ref      string `json:"ref"`
	File     string `json:"file"`
	Column   string `json:"column"`
	Position int    `json:"position"`
	Comments int    `json:"comments"`
	Audit    int    `json:"audit"`
	Hash     string `json:"hash"`
}

type Attachment struct {
	Card   string `json:"card"`
	ID     string `json:"id"`
	Ref    string `json:"ref"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Link is one mention of a board or card in a note, in any format the app has
// written. Now names the board holding the card if it has moved since.
type Link struct {
	Source string `json:"source"`
	Line   int    `json:"line"`
	Target string `json:"target"`
	Board  string `json:"board"`
	Card   string `json:"card,omitempty"`
	State  string `json:"state"`
	Now    string `json:"now,omitempty"`
}

type Canvas struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace,omitempty"`
	Board     string `json:"board,omitempty"`
	Card      string `json:"card,omitempty"`
	State     string `json:"state"`
	Now       string `json:"now,omitempty"`
}

type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Issue struct {
	Severity string `json:"severity"`
	Subject  string `json:"subject"`
	Detail   string `json:"detail"`
}

// Ref is the identity an importer must store and look up before creating
// anything. Comment and attachment IDs are only unique within their card.
func Ref(kind string, ids ...string) string { return "amythest:" + kind + ":" + strings.Join(ids, "/") }

func (inv Inventory) Blockers() []Issue {
	return slices.DeleteFunc(slices.Clone(inv.Issues), func(i Issue) bool { return i.Severity != Blocker })
}

// placed is a card with the text the manifest leaves out.
type placed struct {
	File     string     `json:"file"`
	Position int        `json:"position"`
	Card     board.Card `json:"card"`
}

type content struct {
	settings board.Board
	cards    []placed
}

// Take reads the sources without writing to them. It reads everything twice
// and fails if a file changed in between.
func Take(src Sources) (Inventory, error) {
	inv, _, err := read(src)
	return inv, err
}

func read(src Sources) (Inventory, []content, error) {
	if src.Vault == "" {
		return Inventory{}, nil, errors.New("a vault path is required")
	}
	if src.Kanban == "" {
		src.Kanban = filepath.Join(src.Vault, "kanban")
	}
	if src.WorkDB != "" {
		if err := closedDatabase(src.WorkDB); err != nil {
			return Inventory{}, nil, err
		}
	}
	before, err := scan(src)
	if err != nil {
		return Inventory{}, nil, err
	}
	b := builder{scanned: before, claimed: map[string]bool{}, places: map[string][]place{}}
	b.Issues = append([]Issue{}, before.issues...)
	b.Boards, b.Links, b.Canvases = []Board{}, []Link{}, []Canvas{}
	if err := b.boards(); err != nil {
		return Inventory{}, nil, err
	}
	b.references()
	if err := b.canvases(); err != nil {
		return Inventory{}, nil, err
	}
	if src.WorkDB != "" {
		if err := b.work(src.WorkDB); err != nil {
			return Inventory{}, nil, err
		}
	}
	after, err := scan(src)
	if err != nil {
		return Inventory{}, nil, err
	}
	if !reflect.DeepEqual(before, after) {
		return Inventory{}, nil, errors.New("the sources changed during the inventory; stop the writers or use a copy")
	}
	b.Files = slices.SortedFunc(maps.Values(before.files), func(x, y File) int { return cmp.Compare(x.Path, y.Path) })
	slices.SortFunc(b.Issues, func(x, y Issue) int {
		return cmp.Or(cmp.Compare(x.Severity, y.Severity), cmp.Compare(x.Subject, y.Subject), cmp.Compare(x.Detail, y.Detail))
	})
	b.Hash = digest(b.Inventory)
	return b.Inventory, b.contents, nil
}

// scanned lists every file the migration depends on. Keys are portable paths
// ("kanban/catalog/board.md", "notes/Plan.md", "work.db"), which double as
// the layout of a backup.
type scanned struct {
	files  map[string]File
	disk   map[string]string
	links  []Link
	issues []Issue
}

func scan(src Sources) (scanned, error) {
	s := scanned{files: map[string]File{}, disk: map[string]string{}}
	kanban, err := filepath.EvalSymlinks(src.Kanban)
	if err != nil {
		return s, err
	}
	walk := func(root, prefix string, visit func(name, file string) error) error {
		root, err := filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		return filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				hidden := strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules"
				if prefix == "notes" && file != root && (hidden || file == kanban) {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(root, file)
			if err != nil {
				return err
			}
			name := path.Join(prefix, filepath.ToSlash(rel))
			if !d.Type().IsRegular() {
				severity := Warning
				if prefix == "kanban" {
					severity = Blocker
				}
				s.issues = append(s.issues, Issue{severity, name, "not a regular file, so it was not read or copied"})
				return nil
			}
			return visit(name, file)
		})
	}
	add := func(name, file string) error {
		f, err := hashFile(name, file)
		s.files[name], s.disk[name] = f, file
		return err
	}
	err = walk(kanban, "kanban", func(name, file string) error {
		if base := path.Base(name); base == ".lock" || base == ".favorites.lock" {
			return nil // the server recreates locks whenever it opens a board
		}
		if strings.HasSuffix(name, ".md") {
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			s.links = append(s.links, findLinks(name, data)...)
		}
		return add(name, file)
	})
	if err != nil {
		return s, err
	}
	err = walk(src.Vault, "notes", func(name, file string) error {
		if strings.HasPrefix(path.Base(name), ".") || !strings.HasSuffix(name, ".md") {
			return nil
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		links := findLinks(name, data)
		if len(links) == 0 {
			return nil
		}
		s.links = append(s.links, links...)
		return add(name, file)
	})
	if err != nil {
		return s, err
	}
	if src.Canvases != "" {
		err = walk(src.Canvases, "canvases", func(name, file string) error {
			if path.Base(name) != "meta.json" {
				return nil // drawings don't name boards or cards
			}
			return add(name, file)
		})
		if err != nil {
			return s, err
		}
	}
	if src.WorkDB != "" {
		err = add("work.db", src.WorkDB)
	}
	return s, err
}

func hashFile(name, file string) (File, error) {
	f, err := os.Open(file)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return File{Path: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, err
}

func digest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // every caller passes plain data
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

type place struct{ board, file string }

type builder struct {
	Inventory
	scanned
	contents []content
	claimed  map[string]bool
	places   map[string][]place
}

func (b *builder) issue(severity, subject, format string, args ...any) {
	b.Issues = append(b.Issues, Issue{severity, subject, fmt.Sprintf(format, args...)})
}

var boardName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func (b *builder) boards() error {
	names := map[string]bool{}
	for name := range b.files {
		if parts := strings.Split(name, "/"); parts[0] == "kanban" && len(parts) > 2 && boardName.MatchString(parts[1]) {
			names[parts[1]] = true
		}
	}
	b.Totals.Columns = map[string]int{}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if err := b.board(name); err != nil {
			return err
		}
	}
	for _, id := range slices.Sorted(maps.Keys(b.places)) {
		if at := b.places[id]; len(at) > 1 {
			b.issue(Blocker, "card "+id, "the ID is used %d times: %v", len(at), at)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(b.files)) {
		if !strings.HasPrefix(name, "kanban/") || b.claimed[name] {
			continue
		}
		if unfinished.MatchString(name) {
			b.issue(Blocker, name, "an interrupted write is waiting for recovery by the server")
		} else {
			b.issue(Warning, name, "no board or card refers to this file")
		}
	}
	return nil
}

// These names come from the journals and quarantine steps in board.Store.
var unfinished = regexp.MustCompile(`/(\.done-archive\.wal$|\.cross-board-move-[^/]*\.wal$|\.deleting-|\.deleted-board-)`)

func (b *builder) board(id string) error {
	out := Board{ID: id, Ref: Ref("board", id), Cards: []Card{}, Attachments: []Attachment{}}
	out.Counts.Columns = map[string]int{}
	var text content
	found := false
	for _, file := range []string{activeFile, doneFile} {
		name := path.Join("kanban", id, file)
		if b.disk[name] == "" {
			// Same fallback as the server: a v3 file that was never opened.
			name = strings.TrimSuffix(name, ".md") + ".yaml"
		}
		disk := b.disk[name]
		if disk == "" {
			if file == doneFile && found {
				b.issue(Warning, "board "+id, "there is no done archive")
			}
			continue
		}
		b.claimed[name] = true
		if file == doneFile && !found {
			b.issue(Blocker, "board "+id, "done.md has no board.md, so the server does not list its cards")
		}
		found = true
		raw, err := os.ReadFile(disk)
		if err != nil {
			return err
		}
		if conflictMarker.Match(raw) {
			b.issue(Blocker, name, "contains git conflict markers")
		}
		original, rendered, err := board.DryRunConvert(filepath.Join(filepath.Dir(disk), file))
		if err != nil {
			b.issue(Blocker, name, "can't be read and rendered by the server: %v", strings.ReplaceAll(err.Error(), filepath.Dir(disk)+string(filepath.Separator), ""))
			continue
		}
		if original.Name != id {
			b.issue(Blocker, name, "names the board %q, but its ID is the directory name", original.Name)
		}
		if file == activeFile {
			// done.md keeps settings from the last archive write, so board.md wins.
			text.settings = original
			text.settings.Cards = nil
			out.DisplayName, out.Workspace, out.Archived, out.SortOrder = original.DisplayName, original.Workspace, original.Archived, original.SortOrder
		}
		if len(original.Cards) != len(rendered.Cards) {
			b.issue(Blocker, name, "only %d of %d cards survive rendering", len(rendered.Cards), len(original.Cards))
		}
		b.checkDropped(name, raw, original.Cards)
		position := map[board.Status]int{}
		for i, c := range original.Cards {
			c = canonical(c)
			hash := digest(c)
			if len(original.Cards) == len(rendered.Cards) && hash != digest(canonical(rendered.Cards[i])) {
				b.issue(Blocker, "card "+c.ID, "its content changes when %s is rendered", name)
			}
			if !objectID.MatchString(c.ID) {
				b.issue(Blocker, "card "+c.ID, "the ID can't be used in a link or path")
			} else if !bytes.Contains(raw, []byte(c.ID)) {
				b.issue(Blocker, "card "+c.ID, "the ID is computed from the title and position in %s; save the board on the server first", name)
			}
			if c.CreatedAt.IsZero() {
				b.issue(Blocker, "card "+c.ID, "it has no creation date, so the server would invent one; save the board on the server first")
			}
			p := placed{File: file, Position: position[c.Status], Card: c}
			position[c.Status]++
			text.cards = append(text.cards, p)
			b.places[c.ID] = append(b.places[c.ID], place{id, file})
			out.Cards = append(out.Cards, Card{ID: c.ID, Ref: Ref("card", c.ID), File: file, Column: string(c.Status), Position: p.Position,
				Comments: len(c.Comments), Audit: len(c.Audit), Hash: hash})
			if file == activeFile {
				out.Counts.ActiveCards++
			} else {
				out.Counts.DoneCards++
			}
			out.Counts.Columns[string(c.Status)]++
			out.Counts.Comments += len(c.Comments)
			out.Counts.Audit += len(c.Audit)
			b.comments(c, raw)
			b.attachments(&out, c)
		}
	}
	if !found {
		return nil // an empty directory or stray files, reported as unclaimed
	}
	if f := text.settings.FocusCardID; f != "" && !slices.ContainsFunc(out.Cards, func(c Card) bool { return c.ID == f && c.File == activeFile }) {
		b.issue(Warning, "board "+id, "the focus card %s is not active on this board", f)
	}
	out.Settings = digest(text.settings)
	out.Hash = digest([]any{out.Settings, out.Cards, out.Attachments})
	b.Totals.add(out.Counts)
	b.Boards = append(b.Boards, out)
	b.contents = append(b.contents, text)
	return nil
}

func (c *Counts) add(o Counts) {
	c.ActiveCards += o.ActiveCards
	c.DoneCards += o.DoneCards
	c.Comments += o.Comments
	c.Attachments += o.Attachments
	c.AttachmentBytes += o.AttachmentBytes
	c.Audit += o.Audit
	for column, n := range o.Columns {
		c.Columns[column] += n
	}
}

var (
	objectID       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	conflictMarker = regexp.MustCompile(`(?m)^(<{7}|>{7}) `)
)

// canonical removes differences that carry no meaning, so a card hashes the
// same from any file format and after the server rewrites its board.
func canonical(c board.Card) board.Card {
	c.Labels = append([]string{}, c.Labels...)
	c.Comments = append([]board.Comment{}, c.Comments...)
	c.Attachments = append([]board.Attachment{}, c.Attachments...)
	c.Audit = append([]board.AuditEntry{}, c.Audit...)
	for i := range c.Comments {
		c.Comments[i].CreatedAt = c.Comments[i].CreatedAt.UTC()
	}
	for i := range c.Attachments {
		c.Attachments[i].CreatedAt = c.Attachments[i].CreatedAt.UTC()
	}
	for i := range c.Audit {
		c.Audit[i].CreatedAt = c.Audit[i].CreatedAt.UTC()
	}
	c.CreatedAt, c.UpdatedAt = c.CreatedAt.UTC(), c.UpdatedAt.UTC()
	if c.DoneAt != nil {
		at := c.DoneAt.UTC()
		c.DoneAt = &at
	}
	return c
}

func (b *builder) comments(c board.Card, raw []byte) {
	seen := map[string]bool{}
	for _, comment := range c.Comments {
		switch {
		case comment.ID == "" || seen[comment.ID]:
			b.issue(Blocker, "card "+c.ID, "comment ID %q is empty or repeated", comment.ID)
		case !bytes.Contains(raw, []byte(comment.ID)):
			b.issue(Warning, "card "+c.ID, "comment ID %s is computed from its text", comment.ID)
		}
		seen[comment.ID] = true
	}
}

func (b *builder) attachments(out *Board, c board.Card) {
	seen := map[string]bool{}
	for _, a := range c.Attachments {
		if seen[a.ID] {
			b.issue(Blocker, "card "+c.ID, "attachment ID %q is repeated", a.ID)
		}
		seen[a.ID] = true
		name := path.Join("kanban", out.ID, "attachments", c.ID, a.ID+"-"+a.Filename)
		f, ok := b.files[name]
		b.claimed[name] = true
		if !ok {
			b.issue(Blocker, "card "+c.ID, "attachment %s is missing from disk", a.ID)
		} else if f.Size != a.Size {
			b.issue(Blocker, "card "+c.ID, "attachment %s is %d bytes, but the card records %d", a.ID, f.Size, a.Size)
		}
		out.Counts.Attachments++
		out.Counts.AttachmentBytes += f.Size
		out.Attachments = append(out.Attachments, Attachment{Card: c.ID, ID: a.ID, Ref: Ref("attachment", c.ID, a.ID), Path: name, Size: f.Size, SHA256: f.SHA256})
	}
}

// checkDropped finds hand edits the parser ignores and the next server write
// would erase. No card carries them, so an import wouldn't either.
func (b *builder) checkDropped(name string, raw []byte, cards []board.Card) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	head, body, ok := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	if !strings.HasPrefix(text, "---\n") || !ok || strings.Contains(text, "KANBAN_DATA_START") {
		return
	}
	var front struct {
		Meta map[string]struct {
			Comments []yaml.Node `yaml:"comments"`
		} `yaml:"meta"`
	}
	if yaml.Unmarshal([]byte(head), &front) != nil {
		return // DryRunConvert already parsed the same frontmatter
	}
	for _, c := range cards {
		if meta, ok := front.Meta[c.ID]; ok && len(meta.Comments) != len(c.Comments) {
			b.issue(Warning, "card "+c.ID, "%d comments but %d stored comment IDs, which are matched by order", len(c.Comments), len(meta.Comments))
		}
		delete(front.Meta, c.ID)
	}
	for _, id := range slices.Sorted(maps.Keys(front.Meta)) {
		b.issue(Warning, "card "+id, "%s has its history but no card heading", name)
	}
	dropped, inCard, inComments := 0, false, false
	for _, line := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(line, "# "):
			inCard, inComments = false, false
		case strings.HasPrefix(line, "## "):
			inCard, inComments = true, false
		case inCard && strings.HasPrefix(line, "### ") && strings.EqualFold(strings.TrimSpace(line[4:]), "comments"):
			inComments = true
		case strings.TrimSpace(line) == "":
		case !inCard, inComments && !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "  "):
			dropped++
		}
	}
	if dropped > 0 {
		b.issue(Warning, name, "%d lines belong to no card or comment", dropped)
	}
}

// Every form the app has written: the wikilink left by a task move
// (kanban/b/board#^card-ID), the board URL (kanban/b#card-ID), the archive
// search result (kanban/b/done#ID), and plain board or label links.
var linkPattern = regexp.MustCompile("(?:^|[^A-Za-z0-9_-])(kanban/([a-z0-9][a-z0-9-]{0,63})(?:/[^\\s#|\\]()<>\"'`]*)?(?:#(\\^?card-|\\^)?([A-Za-z0-9_-]+))?)")

func findLinks(source string, data []byte) []Link {
	var out []Link
	for i, line := range strings.Split(string(data), "\n") {
		for _, m := range linkPattern.FindAllStringSubmatch(line, -1) {
			if m[2] == "api" {
				continue // the HTTP API, not a board
			}
			l := Link{Source: source, Line: i + 1, Target: m[1], Board: m[2], Card: m[4]}
			if l.Card != "" && m[3] == "" && !strings.HasPrefix(l.Card, "k_") {
				l.Card = "" // an ordinary heading link
			}
			out = append(out, l)
		}
	}
	return out
}

// resolve finds a card by ID first. IDs survive board moves; the board named in
// an old link may not be where the card lives now.
func (b *builder) resolve(boardID, card string) (state, now string) {
	if card == "" {
		if slices.ContainsFunc(b.Boards, func(x Board) bool { return x.ID == boardID }) {
			return Resolved, ""
		}
		return Missing, ""
	}
	at := b.places[card]
	switch {
	case len(at) == 0:
		return Missing, ""
	case boardID == "" || slices.ContainsFunc(at, func(p place) bool { return p.board == boardID }):
		return Resolved, ""
	}
	return Moved, at[0].board
}

func (b *builder) references() {
	for _, l := range b.links {
		l.State, l.Now = b.resolve(l.Board, l.Card)
		if l.State == Missing {
			b.issue(Warning, l.Source, "line %d links to %s, which does not exist", l.Line, l.Target)
		}
		b.Links = append(b.Links, l)
	}
}

func (b *builder) canvases() error {
	for _, name := range slices.Sorted(maps.Keys(b.files)) {
		if !strings.HasPrefix(name, "canvases/") {
			continue
		}
		data, err := os.ReadFile(b.disk[name])
		if err != nil {
			return err
		}
		var m struct{ ID, Workspace, Board, Card string }
		if err := json.Unmarshal(data, &m); err != nil {
			b.issue(Blocker, name, "unreadable canvas placement: %v", err)
			continue
		}
		if m.Board == "" && m.Card == "" {
			continue
		}
		c := Canvas{ID: m.ID, Workspace: m.Workspace, Board: m.Board, Card: m.Card}
		c.State, c.Now = b.resolve(strings.ToLower(strings.TrimSpace(m.Board)), m.Card)
		if c.State == Missing {
			b.issue(Warning, "canvas "+m.ID, "is filed under a missing board or card")
		}
		b.Canvases = append(b.Canvases, c)
	}
	return nil
}
