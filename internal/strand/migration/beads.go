package migration

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

// Project is a local bd 1.4 project that boards can be imported into. Strand's
// store can't create comments, labels or past timestamps, so cards go in through
// bd's own import and export. The store verifies the project and reads it back.
type Project struct {
	*store.Store
	dir, prefix string
}

// customStatuses are the columns bd lacks, as docs/strand-readiness.md sets
// them. None may be "active", or bd ready would offer untriaged work.
const customStatuses = "triage:frozen,backlog:frozen,verify:wip"

// CreateProject makes a disposable project in a directory that doesn't exist.
func CreateProject(ctx context.Context, dir, prefix string) (*Project, error) {
	return initProject(ctx, dir, prefix, customStatuses)
}

// CreateArea initializes a new private store. Existing board projects keep
// their original status configuration until a migration is requested.
func CreateArea(ctx context.Context, dir, prefix string) (*Project, error) {
	return initProject(ctx, dir, prefix, customStatuses+",review:wip,discarded:frozen")
}

func initProject(ctx context.Context, dir, prefix, statuses string) (*Project, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	if _, err := bd(ctx, dir, nil, nil, "init", "--prefix", prefix, "--skip-hooks", "--skip-agents", "--non-interactive"); err != nil {
		return nil, err
	}
	p, err := OpenProject(ctx, dir)
	if err != nil {
		return nil, err
	}
	_, err = p.bd(ctx, nil, nil, "config", "set", "status.custom", statuses)
	return p, err
}

// OpenProject relies on the store to reject redirects, servers, other bd
// versions and anything else that isn't this directory's own database.
func OpenProject(ctx context.Context, dir string) (*Project, error) {
	if dir == "" {
		return nil, store.ErrProject
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return nil, err
	}
	p := &Project{dir: dir}
	if p.Store, err = store.Open(ctx, dir); err != nil {
		return nil, err
	}
	out, err := p.bd(ctx, nil, nil, "--readonly", "config", "get", "issue_prefix")
	if err != nil {
		return nil, err
	}
	var prefix struct{ Value string }
	if err := json.Unmarshal(out, &prefix); err != nil || prefix.Value == "" {
		return nil, errors.Join(err, errors.New("the project has no issue prefix"))
	}
	p.prefix = prefix.Value
	return p, nil
}

func (p *Project) bd(ctx context.Context, lock *os.File, input []byte, args ...string) ([]byte, error) {
	return bd(ctx, p.dir, lock, input, append([]string{"--db", filepath.Join(p.dir, ".beads", "embeddeddolt")}, args...)...)
}

// bd runs with a temporary home and none of the caller's environment, as the
// store does. An inherited BEADS_DIR or Dolt server would select another project.
func bd(ctx context.Context, dir string, lock *os.File, input []byte, args ...string) ([]byte, error) {
	home, err := os.MkdirTemp("", "strand-migration-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(home)
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "bd", append([]string{"--sandbox", "--json"}, args...)...)
	cmd.Dir, cmd.Stdin = dir, bytes.NewReader(input)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "TMPDIR=" + tmp, "HOME=" + home, "XDG_CONFIG_HOME=" + home, "DOLT_ROOT_PATH=" + home,
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "BD_NON_INTERACTIVE=1", "DO_NOT_TRACK=1",
		"DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1", "DOLT_DISABLE_EVENT_FLUSH=1", "BEADS_ACTOR=strand-migration",
	}
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock} // a child that outlives us keeps the lock
	}
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	var detail struct{ Error string }
	var exit *exec.ExitError
	if json.Unmarshal(out, &detail) != nil && errors.As(err, &exit) {
		detail.Error = strings.TrimSpace(string(exit.Stderr))
	}
	if args[0] == "--db" {
		args = args[2:]
	}
	return nil, errors.Join(ctx.Err(), fmt.Errorf("bd %s: %w: %s", strings.Join(args, " "), err, detail.Error))
}

// locked holds the same file lock as every store writer. bd accepts two beads
// with one external_ref, so looking up and creating must not be interleaved.
func (p *Project) locked(ctx context.Context, fn func(*os.File) error) error {
	f, err := os.OpenFile(filepath.Join(p.dir, ".beads", "strand.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	if _, err := os.Lstat(filepath.Join(p.dir, ".beads", "strand-pending.lock")); err == nil {
		return store.ErrPending
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fn(f)
}

// bead is the part of bd's import and export format that a board needs.
type bead struct {
	ID           string                     `json:"id"`
	Title        string                     `json:"title"`
	Description  string                     `json:"description,omitempty"`
	Acceptance   string                     `json:"acceptance_criteria,omitempty"`
	Type         string                     `json:"issue_type"`
	Status       string                     `json:"status"`
	Priority     int                        `json:"priority"` // bd reads a missing one as 0, the most urgent
	Assignee     string                     `json:"assignee,omitempty"`
	Labels       []string                   `json:"labels,omitempty"`
	ExternalRef  string                     `json:"external_ref,omitempty"`
	CreatedAt    *time.Time                 `json:"created_at,omitempty"`
	UpdatedAt    *time.Time                 `json:"updated_at,omitempty"`
	ClosedAt     *time.Time                 `json:"closed_at,omitempty"`
	DueAt        *time.Time                 `json:"due_at,omitempty"`
	Dependencies []beadLink                 `json:"dependencies,omitempty"`
	Comments     []beadComment              `json:"comments,omitempty"`
	Metadata     map[string]json.RawMessage `json:"metadata,omitempty"`
}

type beadLink struct {
	From      string    `json:"issue_id"`
	To        string    `json:"depends_on_id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
}

type beadComment struct {
	ID        string    `json:"id"`
	Bead      string    `json:"issue_id"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

const metadataKey = "amythest"

// The old ID is part of the bead ID. That is the only uniqueness bd enforces.
func (p *Project) boardID(name string) string { return p.prefix + "-board-" + name }
func (p *Project) cardID(id string) string    { return p.prefix + "-" + id }

// commentID is needed because bd wants comment IDs to be unique across the
// project and at most 36 characters. A board only keeps them unique per card.
func commentID(card, id string) string { return digest(Ref("comment", card, id))[:32] }

// stamp is a time as bd keeps it: whole seconds, and never the zero time, which
// bd would replace with the current one. The exact time stays in the metadata.
func stamp(t time.Time) *time.Time {
	t = t.UTC().Truncate(time.Second)
	if t.Unix() < 0 {
		t = time.Unix(0, 0).UTC()
	}
	return &t
}

// nativeStatus keeps a card that nobody may start out of bd ready. bd ignores
// the state of the parent, so an archived board must hold its own ready cards.
func nativeStatus(c board.Card, archived bool) string {
	switch {
	case c.Status == board.Done:
		return "closed"
	case c.Blocked:
		return "blocked"
	case c.Status == board.Ready && archived:
		return "deferred"
	case c.Status == board.Ready:
		return "open"
	}
	return string(c.Status)
}

// columnFor is where Strand shows a bead whose status changed after the import.
func columnFor(status string) (board.Status, bool) {
	switch status {
	case "open":
		return board.Ready, false
	case "in_progress", "hooked":
		return board.InProgress, false
	case "closed":
		return board.Done, false
	case "backlog", "verify":
		return board.Status(status), false
	case "blocked", "deferred", "pinned":
		return board.Backlog, true
	}
	return board.Triage, false
}

// encode turns boards into beads. The metadata holds the original with every
// text that bd stores itself blanked, so an edit in Strand has one place to go
// and a field added to board.Card later can't be lost.
func (p *Project) encode(boards []content) ([]bead, error) {
	var out []bead
	for _, b := range boards {
		s := b.settings
		epic := bead{ID: p.boardID(s.Name), Title: s.DisplayName, Description: s.Description, Type: "epic", Status: "open", Priority: 2,
			ExternalRef: Ref("board", s.Name), Metadata: map[string]json.RawMessage{}}
		if s.Archived {
			epic.Metadata["workgraph"] = json.RawMessage(`{"archived":true}`) // Strand's own archive flag
		}
		s.DisplayName, s.Description = "", ""
		var err error
		if epic.Metadata[metadataKey], err = json.Marshal(s); err != nil {
			return nil, err
		}
		out = append(out, epic)
		for _, r := range b.cards {
			c := r.Card
			row := bead{ID: p.cardID(c.ID), Title: c.Title, Description: c.Description, Type: "task", Status: nativeStatus(c, s.Archived),
				Assignee: c.Assignee, Labels: c.Labels, ExternalRef: Ref("card", c.ID), CreatedAt: stamp(c.CreatedAt), UpdatedAt: stamp(c.UpdatedAt),
				Dependencies: []beadLink{{p.cardID(c.ID), epic.ID, "parent-child", *stamp(c.CreatedAt)}}}
			if _, err := fmt.Sscanf(string(c.Priority), "p%d", &row.Priority); err != nil {
				return nil, fmt.Errorf("card %s has priority %q", c.ID, c.Priority)
			}
			if c.Status == board.Done && c.DoneAt != nil {
				row.ClosedAt = stamp(*c.DoneAt)
			}
			// New imports keep the date only in bd, so clearing it there
			// cannot resurrect the original value from metadata.
			if c.DueDate != "" {
				due, err := time.Parse(time.DateOnly, c.DueDate)
				if err != nil {
					return nil, fmt.Errorf("card %s: %w", c.ID, err)
				}
				row.DueAt, r.Card.DueDate = &due, ""
			}
			r.Card.Title, r.Card.Description, r.Card.Assignee = "", "", ""
			r.Card.Comments = slices.Clone(c.Comments)
			for i, m := range c.Comments {
				row.Comments = append(row.Comments, beadComment{commentID(c.ID, m.ID), row.ID, m.Author, m.Body, *stamp(m.CreatedAt)})
				r.Card.Comments[i].Author, r.Card.Comments[i].Body = "", ""
			}
			data, err := json.Marshal(r)
			if err != nil {
				return nil, err
			}
			row.Metadata = map[string]json.RawMessage{metadataKey: data}
			out = append(out, row)
		}
	}
	return out, nil
}

// decode rebuilds the boards, with any later edit made in Strand or bd. It
// ignores other work in the project, but refuses to guess about its own beads.
func (p *Project) decode(rows []bead) ([]content, error) {
	var out []content
	boards, holders := map[string]int{}, map[string][]string{}
	for _, r := range rows {
		if r.ExternalRef != "" {
			holders[r.ExternalRef] = append(holders[r.ExternalRef], r.ID)
		}
		name, ok := strings.CutPrefix(r.ExternalRef, Ref("board", ""))
		if !ok {
			continue
		}
		var s board.Board
		if err := json.Unmarshal(r.Metadata[metadataKey], &s); err != nil || s.Name != name ||
			!boardName.MatchString(name) || r.Type != "epic" || len(s.Cards) != 0 {
			return nil, fmt.Errorf("bead %s has no settings for board %s", r.ID, name)
		}
		if raw := r.Metadata["workgraph"]; raw != nil {
			var w struct{ Archived *bool }
			if err := json.Unmarshal(raw, &w); err != nil {
				return nil, fmt.Errorf("board %s archive: %w", name, err)
			}
			if w.Archived != nil {
				s.Archived = *w.Archived
			}
		}
		s.DisplayName, s.Description = r.Title, r.Description
		boards[r.ID] = len(out)
		out = append(out, content{settings: s})
	}
	var problems []string
	for ref, ids := range holders {
		if len(ids) > 1 && strings.HasPrefix(ref, metadataKey+":") {
			slices.Sort(ids)
			problems = append(problems, fmt.Sprintf("%s is on %d beads: %s", ref, len(ids), strings.Join(ids, ", ")))
		}
	}
	for _, r := range rows {
		home, parents := -1, 0
		for _, d := range r.Dependencies {
			if d.Type != "parent-child" {
				continue
			}
			parents++
			if i, ok := boards[d.To]; ok {
				home = i
			}
		}
		id, isCard := strings.CutPrefix(r.ExternalRef, Ref("card", ""))
		_, isBoard := boards[r.ID]
		switch {
		case isCard && parents > 1:
			problems = append(problems, fmt.Sprintf("card %s has multiple parents", id))
		case isCard && home < 0:
			problems = append(problems, fmt.Sprintf("bead %s (card %s) is not on a board", r.ID, id))
		case !isCard && home >= 0:
			problems = append(problems, fmt.Sprintf("bead %s is on board %s but has no card ID", r.ID, out[home].settings.Name))
		case !isCard && !isBoard && r.Metadata[metadataKey] != nil:
			problems = append(problems, fmt.Sprintf("bead %s has board metadata but no board or card reference", r.ID))
		case isCard:
			c, err := decodeCard(id, r, out[home].settings.Archived)
			if err != nil {
				return nil, err
			}
			out[home].cards = append(out[home].cards, c)
		}
	}
	slices.SortFunc(out, func(a, b content) int { return cmp.Compare(a.settings.Name, b.settings.Name) })
	return out, list("the project can't be read as boards", problems)
}

func decodeCard(id string, r bead, archived bool) (placed, error) {
	var out placed
	if err := json.Unmarshal(r.Metadata[metadataKey], &out); err != nil || out.Card.ID != id ||
		!objectID.MatchString(id) || r.CreatedAt == nil || r.UpdatedAt == nil || out.Position < 0 ||
		!board.ValidStatus(out.Card.Status) || out.File != activeFile && out.File != doneFile ||
		(out.Card.Status == board.Done) != (out.File == doneFile) {
		return out, fmt.Errorf("bead %s has no original for card %s", r.ID, id)
	}
	c := &out.Card
	c.Title, c.Description, c.Assignee = r.Title, r.Description, r.Assignee
	if r.DueAt != nil { // older imports have only the date in metadata
		c.DueDate = r.DueAt.UTC().Format(time.DateOnly)
	}
	c.Priority = board.Priority(fmt.Sprintf("p%d", min(r.Priority, 3))) // boards have no P4
	if r.Status != nativeStatus(*c, archived) {
		c.Status, c.Blocked = columnFor(r.Status)
		c.DoneAt = nil
		out.File, out.Position = activeFile, math.MaxInt32 // after the cards that were already there
		if c.Status == board.Done {
			out.File, c.DoneAt = doneFile, r.ClosedAt
		}
	} else if c.DoneAt != nil && r.ClosedAt != nil && !r.ClosedAt.Equal(*stamp(*c.DoneAt)) {
		c.DoneAt = r.ClosedAt
	}
	// Use the exact original unless the value bd holds has moved on from it.
	if !r.CreatedAt.Equal(*stamp(c.CreatedAt)) {
		c.CreatedAt = *r.CreatedAt
	}
	if !r.UpdatedAt.Equal(*stamp(c.UpdatedAt)) {
		c.UpdatedAt = *r.UpdatedAt
	}
	set := func(labels []string) []string { return slices.Compact(slices.Sorted(slices.Values(labels))) }
	if !slices.Equal(set(c.Labels), set(r.Labels)) {
		c.Labels = r.Labels
	}
	native := map[string]beadComment{}
	for _, m := range r.Comments {
		if m.ID == "" || m.Bead != r.ID || native[m.ID].ID != "" {
			return out, fmt.Errorf("card %s has an invalid native comment", id)
		}
		native[m.ID] = m
	}
	var comments []board.Comment
	seen := map[string]bool{}
	for _, m := range c.Comments {
		if m.ID == "" || seen[m.ID] {
			return out, fmt.Errorf("card %s has an invalid original comment ID", id)
		}
		seen[m.ID] = true
		n, ok := native[commentID(id, m.ID)]
		if !ok {
			continue // deleted since
		}
		delete(native, n.ID)
		m.Author, m.Body = n.Author, n.Text
		if !n.CreatedAt.Equal(*stamp(m.CreatedAt)) {
			m.CreatedAt = n.CreatedAt
		}
		comments = append(comments, m)
	}
	for _, m := range r.Comments {
		if _, added := native[m.ID]; added {
			if seen[m.ID] {
				return out, fmt.Errorf("card %s has an ambiguous comment ID", id)
			}
			comments = append(comments, board.Comment{ID: m.ID, Author: m.Author, Body: m.Text, CreatedAt: m.CreatedAt})
		}
	}
	seen = map[string]bool{}
	for _, a := range c.Attachments {
		if a.ID == "" || seen[a.ID] {
			return out, fmt.Errorf("card %s has an invalid attachment ID", id)
		}
		seen[a.ID] = true
	}
	c.Comments = comments
	*c = canonical(*c)
	return out, nil
}

// Boards reads the imported boards back out of Beads.
func (p *Project) Boards(ctx context.Context) ([]content, error) {
	var out []content
	err := p.locked(ctx, func(lock *os.File) error {
		rows, err := p.rows(ctx, lock)
		if err == nil {
			out, err = p.decode(rows)
		}
		return err
	})
	return out, err
}

// BoardModel projects the current native export directly into the Kanban
// model. Done cards follow active cards, as in board.Store.ReadWithArchive.
func (p *Project) BoardModel(ctx context.Context) ([]board.Board, error) {
	contents, err := p.Boards(ctx)
	if err != nil {
		return nil, err
	}
	return boardModel(contents), nil
}

// BoardSnapshot includes a digest of every exported row, including records
// outside the board projection. A managed writer must not discard a change
// it cannot represent. Ignore the order in which bd enumerates the rows.
func (p *Project) BoardSnapshot(ctx context.Context) ([]board.Board, string, error) {
	var boards []board.Board
	var digest string
	err := p.locked(ctx, func(lock *os.File) error {
		data, err := p.bd(ctx, lock, nil, "--readonly", "export", "--all")
		if err != nil {
			return err
		}
		rows, err := parseRows(data)
		if err != nil {
			return err
		}
		contents, err := p.decode(rows)
		if err != nil {
			return err
		}
		boards = boardModel(contents)
		lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
		slices.SortFunc(lines, bytes.Compare)
		digest = fmt.Sprintf("%x", sha256.Sum256(bytes.Join(lines, []byte("\n"))))
		return nil
	})
	return boards, digest, err
}

func boardModel(contents []content) []board.Board {
	compare := placementOrder()
	boards := make([]board.Board, 0, len(contents))
	for _, b := range contents {
		slices.SortFunc(b.cards, compare)
		value := b.settings
		value.Cards = make([]board.Card, 0, len(b.cards))
		for _, r := range b.cards {
			value.Cards = append(value.Cards, r.Card)
		}
		boards = append(boards, value)
	}
	return boards
}

func (p *Project) rows(ctx context.Context, lock *os.File) ([]bead, error) {
	data, err := p.bd(ctx, lock, nil, "--readonly", "export", "--all")
	if err != nil {
		return nil, err
	}
	return parseRows(data)
}

func parseRows(data []byte) ([]bead, error) {
	var rows []bead
	for dec := json.NewDecoder(bytes.NewReader(data)); dec.More(); {
		var row bead
		if err := dec.Decode(&row); err != nil {
			return nil, fmt.Errorf("bd export: %w", err)
		}
		if row.ID != "" { // --all also prints memories
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// Import creates the beads that aren't there yet and returns how many. It never
// updates one: bd import overwrites rows that look older, so anything already
// present is compared here and left out. If bd stops partway, the beads it
// committed stay, and the next Import creates the rest.
func (p *Project) Import(ctx context.Context, boards []content) (created int, err error) {
	want, err := p.encode(boards)
	if err != nil {
		return 0, err
	}
	err = p.locked(ctx, func(lock *os.File) error {
		missing, err := p.missing(ctx, lock, want, boards)
		if err != nil {
			return fmt.Errorf("nothing was imported: %w", err)
		}
		if len(missing) == 0 {
			return nil
		}
		var input bytes.Buffer
		enc := json.NewEncoder(&input)
		for _, row := range missing {
			if err := enc.Encode(row); err != nil {
				return err
			}
		}
		if _, err := p.bd(ctx, lock, input.Bytes(), "import", "-"); err != nil {
			return err
		}
		// bd's own counts call a skipped row created. Read everything instead.
		left, err := p.missing(ctx, lock, want, boards)
		if err == nil && len(left) > 0 {
			err = fmt.Errorf("%d beads are missing, starting with %s", len(left), left[0].ID)
		}
		if err != nil {
			return fmt.Errorf("bd import finished, but the result is wrong: %w", err)
		}
		created = len(missing)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return created, nil
}

// missing returns the wanted beads that don't exist. A bead that does exist
// must still hold what the boards say.
func (p *Project) missing(ctx context.Context, lock *os.File, want []bead, boards []content) ([]bead, error) {
	rows, err := p.rows(ctx, lock)
	if err != nil {
		return nil, err
	}
	have, err := p.decode(rows)
	if err != nil {
		return nil, err
	}
	source, target := flatten(boards), flatten(have)
	ids := map[string]string{}
	for _, r := range rows {
		ids[r.ID] = r.ExternalRef
	}
	var out []bead
	var problems []string
	for _, w := range want {
		now, held := target[w.ExternalRef]
		ref, used := ids[w.ID]
		switch {
		case used && ref != w.ExternalRef:
			problems = append(problems, fmt.Sprintf("%s needs the ID %s, which belongs to other work", w.ExternalRef, w.ID))
		case !held:
			out = append(out, w)
		case !used:
			problems = append(problems, w.ExternalRef+" is on a bead with another ID")
		default:
			if fields := changed(source[w.ExternalRef], now); len(fields) > 0 {
				problems = append(problems, fmt.Sprintf("%s already exists with a different %s", w.ExternalRef, strings.Join(fields, ", ")))
			}
		}
	}
	return out, list("the project and the boards disagree", problems)
}

// list keeps an error readable when every card has the same problem.
func list(what string, problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	slices.Sort(problems)
	text := strings.Join(problems[:min(len(problems), 10)], "; ")
	if n := len(problems) - 10; n > 0 {
		text += fmt.Sprintf("; and %d more", n)
	}
	return fmt.Errorf("%s: %s", what, text)
}

// flatten gives each board and card its fields by name, so a difference can be
// reported without printing any card text.
func flatten(boards []content) map[string]map[string]string {
	out := map[string]map[string]string{}
	add := func(ref string, values ...any) {
		fields := map[string]string{}
		for _, v := range values {
			data, err := json.Marshal(v)
			var raw map[string]json.RawMessage
			if err = errors.Join(err, json.Unmarshal(data, &raw)); err != nil {
				panic(err) // every caller passes plain structs
			}
			for k, v := range raw {
				fields[k] = string(v)
			}
		}
		out[ref] = fields
	}
	for _, b := range boards {
		add(Ref("board", b.settings.Name), b.settings)
		for _, c := range b.cards {
			add(Ref("card", c.Card.ID), c.Card, map[string]any{"board": b.settings.Name, "file": c.File, "position": c.Position})
		}
	}
	return out
}

func changed(a, b map[string]string) []string {
	var out []string
	for k := range a {
		if a[k] != b[k] {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// Backup writes bd's own full backup, history included, into a directory.
func (p *Project) Backup(ctx context.Context, dir string) error {
	return p.locked(ctx, func(lock *os.File) error {
		if _, err := p.bd(ctx, lock, nil, "backup", "init", dir); err != nil {
			return err
		}
		_, err := p.bd(ctx, lock, nil, "backup", "sync")
		return err
	})
}

// RestoreProject makes a new project from a backup. It takes over the project
// ID, so references stored elsewhere stay valid.
func RestoreProject(ctx context.Context, backup, dir string) (*Project, error) {
	p, err := CreateProject(ctx, dir, "restored")
	if err != nil {
		return nil, err
	}
	if err := p.locked(ctx, func(lock *os.File) error {
		_, err := p.bd(ctx, lock, nil, "backup", "restore", backup, "--force")
		return err
	}); err != nil {
		return nil, err
	}
	return OpenProject(ctx, dir)
}

// rehearseBeads repeats the migration with a real bd project in out/beads. The
// result must match the boards and, byte for byte, the export made without bd.
func rehearseBeads(ctx context.Context, out string, inv Inventory, contents []content, plain []File,
	export func(Target, string) (Inventory, error), check func(string, bool, string)) error {
	p, err := CreateProject(ctx, filepath.Join(out, "beads"), "am")
	if err != nil {
		return err
	}
	created, err := p.Import(ctx, contents)
	if err != nil {
		return err
	}
	want := len(inv.Boards) + inv.Totals.ActiveCards + inv.Totals.DoneCards
	check("Beads: every board and card became one bead", created == want, fmt.Sprintf("%d beads for %d boards and cards", created, want))
	again, err := p.Import(ctx, contents)
	check("Beads: importing again creates nothing", err == nil && again == 0, fmt.Sprint(again, " created, ", err))

	back, err := p.Boards(ctx)
	if err != nil {
		return err
	}
	var target Target
	if _, err := target.Import(back); err != nil {
		return err
	}
	exported, err := export(target, "export-beads")
	if err != nil {
		return err
	}
	check("Beads: the boards read back the same", slices.Equal(hashes(inv.Boards), hashes(exported.Boards)), strings.Join(Diff(inv.Boards, exported.Boards), "; "))
	check("Beads: board files match the export made without bd", slices.Equal(plain, exported.Files), "the files differ")

	snapshot, err := p.Read(ctx)
	if err != nil {
		return err
	}
	problems := p.offered(snapshot, contents)
	check("Beads: agents are offered only ready cards on active boards", len(problems) == 0, strings.Join(problems, "; "))

	if err := p.Backup(ctx, filepath.Join(out, "beads-backup")); err != nil {
		return err
	}
	restored, err := RestoreProject(ctx, filepath.Join(out, "beads-backup"), filepath.Join(out, "beads-restored"))
	if err != nil {
		return err
	}
	same, err := restored.Read(ctx)
	if err != nil {
		return err
	}
	again, err = restored.Import(ctx, contents)
	check("Beads: a backup restores the same project", err == nil && again == 0 && same.ProjectID == snapshot.ProjectID,
		fmt.Sprintf("%d beads were missing, project %s became %s, %v", again, snapshot.ProjectID, same.ProjectID, err))
	return nil
}

func hashes(boards []Board) []string {
	var out []string
	for _, b := range boards {
		out = append(out, b.ID+" "+b.Hash)
	}
	return out
}

// offered compares the cards people put in Ready with what bd ready lists and
// what Strand lets an agent claim.
func (p *Project) offered(s store.Snapshot, boards []content) []string {
	want := map[string]bool{}
	for _, b := range boards {
		for _, c := range b.cards {
			want[p.cardID(c.Card.ID)] = c.Card.Status == board.Ready && !c.Card.Blocked && !b.settings.Archived
		}
	}
	claims, native := strand.Evaluate(s.Graph, nil), map[string]bool{}
	for _, n := range s.Nodes {
		native[n.ID] = n.BDReady != nil && *n.BDReady
	}
	var out []string
	for _, id := range slices.Sorted(maps.Keys(want)) {
		if native[id] != want[id] || claims[id].Claimable != want[id] {
			out = append(out, fmt.Sprintf("%s: ready on its board %t, in bd ready %t, claimable in Strand %t", id, want[id], native[id], claims[id].Claimable))
		}
	}
	return out
}
