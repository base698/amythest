package migration

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/work"
	"gopkg.in/yaml.v3"
)

// Target holds boards outside their files, as JSON. It proves that the mapping is
// complete and reversible without needing bd. Project does the same in Beads.
type Target struct {
	Boards map[string]board.Board `json:"boards"` // settings by board ref
	Cards  map[string]Record      `json:"cards"`  // by card ref
}

// Record keeps the card's old ID, home, column and place beside its content.
type Record struct {
	Board string `json:"board"`
	placed
}

// Import adds boards and cards that aren't there yet and returns how many it
// created. A ref that already holds something different is an error, and then
// nothing is added: an importer must never overwrite or duplicate a card.
func (t *Target) Import(boards []content) (int, error) {
	next := Target{Boards: maps.Clone(t.Boards), Cards: maps.Clone(t.Cards)}
	if next.Boards == nil {
		next.Boards, next.Cards = map[string]board.Board{}, map[string]Record{}
	}
	created := 0
	for _, b := range boards {
		ref := Ref("board", b.settings.Name)
		if old, ok := next.Boards[ref]; !ok {
			next.Boards[ref] = b.settings
			created++
		} else if digest(old) != digest(b.settings) {
			return 0, fmt.Errorf("%s already exists with different settings", ref)
		}
		for _, c := range b.cards {
			ref, r := Ref("card", c.Card.ID), Record{b.settings.Name, c}
			if old, ok := next.Cards[ref]; !ok {
				next.Cards[ref] = r
				created++
			} else if digest(old) != digest(r) {
				return 0, fmt.Errorf("%s already exists with different content or placement", ref)
			}
		}
	}
	*t = next
	return created, nil
}

// Keep direct board reads and rollback exports in the same column order.
func placementOrder() func(a, b placed) int {
	rank := map[board.Status]int{board.Done: len(board.ActiveStatuses)}
	for i, status := range board.ActiveStatuses {
		rank[status] = i
	}
	return func(a, b placed) int {
		return cmp.Or(cmp.Compare(rank[a.Card.Status], rank[b.Card.Status]), cmp.Compare(a.Position, b.Position), cmp.Compare(a.Card.ID, b.Card.ID))
	}
}

// Export rebuilds the board files under root. It writes the v3 format and lets
// the real server code turn that into the v4 notes the vault holds today.
func (t Target) Export(root string) error {
	compare := placementOrder()
	records := slices.SortedFunc(maps.Values(t.Cards), func(a, b Record) int {
		return compare(a.placed, b.placed)
	})
	// A zero clock leaves missing timestamps missing instead of inventing them.
	store := board.NewStore(root, func() time.Time { return time.Time{} })
	for _, settings := range t.Boards {
		dir := filepath.Join(root, settings.Name)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
		for _, file := range []string{activeFile, doneFile} {
			out := settings
			out.Version, out.Cards = 3, []board.Card{}
			for _, r := range records {
				if r.Board == settings.Name && r.File == file {
					out.Cards = append(out.Cards, r.Card)
				}
			}
			data, err := yaml.Marshal(out)
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, strings.TrimSuffix(file, ".md")+".yaml"), data, 0o640); err != nil {
				return err
			}
		}
		if _, err := store.Load(settings.Name); err != nil {
			return err
		}
		// Load only logs a failed conversion.
		for _, file := range []string{activeFile, doneFile} {
			if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
				return fmt.Errorf("board %s was not rendered: %w", settings.Name, err)
			}
		}
	}
	return nil
}

// Diff lists what changed between two inventories of the same boards. Run it
// against the pre-cutover inventory to see what a byte restore would discard.
func Diff(before, after []Board) []string {
	type entry struct {
		Card
		board string
	}
	index := func(boards []Board) (map[string]entry, map[string][]string, map[string]Board) {
		cards, columns, all := map[string]entry{}, map[string][]string{}, map[string]Board{}
		for _, b := range boards {
			all[b.ID] = b
			for _, c := range b.Cards {
				cards[c.ID] = entry{c, b.ID}
				column := b.ID + "/" + c.File + "/" + c.Column
				columns[column] = append(columns[column], c.ID)
			}
		}
		return cards, columns, all
	}
	oldCards, oldColumns, oldBoards := index(before)
	newCards, newColumns, newBoards := index(after)
	out := []string{}
	for id, b := range oldBoards {
		n, ok := newBoards[id]
		if !ok {
			out = append(out, "board "+id+" removed")
			continue
		}
		if b.Settings != n.Settings {
			out = append(out, "board "+id+" settings changed")
		}
		if !reflect.DeepEqual(b.Attachments, n.Attachments) {
			out = append(out, "board "+id+" attachments changed")
		}
	}
	for id := range newBoards {
		if _, ok := oldBoards[id]; !ok {
			out = append(out, "board "+id+" added")
		}
	}
	stayed := map[string]bool{} // in the same column on both sides
	for id, c := range oldCards {
		n, ok := newCards[id]
		if !ok {
			out = append(out, "card "+id+" removed")
			continue
		}
		from, to := c.board+"/"+c.File+"/"+c.Column, n.board+"/"+n.File+"/"+n.Column
		stayed[id] = from == to
		if from != to {
			out = append(out, "card "+id+" moved from "+from+" to "+to)
		} else if c.Hash != n.Hash {
			out = append(out, "card "+id+" changed")
		}
	}
	for id := range newCards {
		if _, ok := oldCards[id]; !ok {
			out = append(out, "card "+id+" added")
		}
	}
	for column, ids := range oldColumns {
		drop := func(id string) bool { return !stayed[id] }
		if !slices.Equal(slices.DeleteFunc(slices.Clone(ids), drop), slices.DeleteFunc(slices.Clone(newColumns[column]), drop)) {
			out = append(out, "column "+column+" reordered")
		}
	}
	slices.Sort(out)
	return out
}

// Report records the rehearsal. Every check must pass.
type Report struct {
	Inventory string  `json:"inventory_hash"`
	Checks    []Check `json:"checks"`
	// ExportChanges lists board files whose first rendered export would differ
	// from the source bytes, and so appear in the cutover commit.
	ExportChanges []string `json:"export_changes"`
	// Discarded lists the simulated later edits that a byte restore removed.
	Discarded []string `json:"discarded_by_restore"`
}

type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// RestoredCheck lets a consumer verify the restored native project against
// the copied board files, without importing that consumer into migration.
type RestoredCheck func(ctx context.Context, repo, boards string, inventory Inventory) Check

// Rehearse copies the sources into a new directory and performs the migration,
// rollback and restore there. It never writes to the sources. With beads, it also
// runs the migration through a disposable bd project in that directory.
func Rehearse(ctx context.Context, src Sources, out string, beads bool, readers ...RestoredCheck) (Report, error) {
	var report Report
	if beads {
		if _, err := exec.LookPath("bd"); err != nil {
			return report, err
		}
	}
	if err := separate(src, out); err != nil {
		return report, err
	}
	inv, contents, err := read(src)
	if err != nil {
		return report, err
	}
	if err := os.Mkdir(out, 0o700); err != nil {
		return report, err // also refuses an earlier rehearsal's directory
	}
	if err := writeJSON(filepath.Join(out, "inventory.json"), inv); err != nil {
		return report, err
	}
	report.Inventory = inv.Hash
	if n := len(inv.Blockers()); n > 0 {
		return report, fmt.Errorf("%d blockers; see inventory.json", n)
	}
	failed := false
	check := func(name string, ok bool, detail string) {
		if ok {
			detail = ""
		}
		failed = failed || !ok
		report.Checks = append(report.Checks, Check{name, ok, detail})
	}

	backup, live := filepath.Join(out, "backup"), filepath.Join(out, "live")
	if src.Kanban == "" {
		src.Kanban = filepath.Join(src.Vault, "kanban")
	}
	if err := copySources(src, inv, backup); err != nil {
		return report, err
	}
	saved, err := Take(layout(src, backup))
	if err != nil {
		return report, err
	}
	check("backup matches the source", reflect.DeepEqual(saved, inv), "the backup has a different inventory")

	// Forward, twice, then back through JSON so nothing survives in memory.
	var target Target
	created, err := target.Import(contents)
	if err != nil {
		return report, err
	}
	want := len(inv.Boards) + inv.Totals.ActiveCards + inv.Totals.DoneCards
	check("every board and card maps to one record", created == want, fmt.Sprintf("%d records for %d boards and cards", created, want))
	again, err := target.Import(contents)
	check("importing again creates nothing", err == nil && again == 0, fmt.Sprint(again, " created, ", err))
	targetFile := filepath.Join(out, "target.json")
	if err := writeJSON(targetFile, target); err != nil {
		return report, err
	}
	data, err := os.ReadFile(targetFile)
	if err != nil {
		return report, err
	}
	var stored Target
	if err := json.Unmarshal(data, &stored); err != nil {
		return report, err
	}
	export := func(t Target, name string) (Inventory, error) {
		dir := filepath.Join(out, name)
		if err := t.Export(filepath.Join(dir, "kanban")); err != nil {
			return Inventory{}, err
		}
		for _, b := range inv.Boards { // attachment bytes stay where they are
			for _, a := range b.Attachments {
				if err := copyFile(filepath.Join(backup, a.Path), filepath.Join(dir, a.Path)); err != nil {
					return Inventory{}, err
				}
			}
		}
		return Take(Sources{Vault: dir})
	}
	var exports [2]Inventory
	for i := range exports {
		if exports[i], err = export(stored, fmt.Sprintf("export-%d", i+1)); err != nil {
			return report, err
		}
	}
	changes := Diff(inv.Boards, exports[0].Boards)
	check("the mapping reverses to the same boards", len(changes) == 0 && reflect.DeepEqual(inv.Boards, exports[0].Boards), strings.Join(changes, "; "))
	check("exports are byte-for-byte repeatable", reflect.DeepEqual(exports[0].Files, exports[1].Files), "two exports differ")
	report.ExportChanges = changedBoardFiles(inv, exports[0])
	if beads {
		if err := rehearseBeads(ctx, out, inv, contents, exports[0].Files, export, check); err != nil {
			return report, err
		}
	}

	// Write through the real server code, then discard that by restoring.
	if err := copySources(src, inv, live); err != nil {
		return report, err
	}
	if err := editLive(filepath.Join(live, "kanban"), inv.Boards); err != nil {
		return report, err
	}
	edited, err := Take(layout(src, live))
	if err != nil {
		return report, err
	}
	report.Discarded = Diff(inv.Boards, edited.Boards)
	check("later edits are detected", len(report.Discarded) > 0, "no board accepts new cards")
	if err := os.RemoveAll(live); err != nil {
		return report, err
	}
	if err := copySources(layout(src, backup), inv, live); err != nil {
		return report, err
	}
	restored, err := Take(layout(src, live))
	if err != nil {
		return report, err
	}
	check("restore matches the source", reflect.DeepEqual(restored, inv), strings.Join(Diff(inv.Boards, restored.Boards), "; "))

	// The current binary must serve the restored copy without changing it.
	store := board.NewStore(filepath.Join(live, "kanban"), nil)
	listed, err := store.ListBoards()
	check("the server lists every restored board", err == nil && len(listed) == len(inv.Boards), fmt.Sprint(len(listed), " boards, ", err))
	opened, err := Take(layout(src, live))
	if err != nil {
		return report, err
	}
	check("opening the restored boards changes nothing", reflect.DeepEqual(opened.Boards, inv.Boards), strings.Join(Diff(inv.Boards, opened.Boards), "; "))
	if src.WorkDB != "" {
		db, err := work.Open(work.Config{DB: filepath.Join(live, "work.db"), MediaDir: filepath.Join(live, "work-media")})
		if err == nil {
			err = errors.Join(db.Ping(), db.Close())
		}
		check("the Work store opens the restored database", err == nil, fmt.Sprint(err))
	}

	if beads && !failed {
		for _, reader := range readers {
			result := reader(ctx, filepath.Join(out, "beads-restored"), filepath.Join(live, "kanban"), inv)
			check(result.Name, result.OK, result.Detail)
		}
	}
	if err := writeJSON(filepath.Join(out, "report.json"), report); err != nil {
		return report, err
	}
	if failed {
		return report, errors.New("the rehearsal failed; see report.json")
	}
	return report, nil
}

// editLive makes the kinds of change people make after a cutover.
func editLive(root string, boards []Board) error {
	store := board.NewStore(root, nil)
	for _, b := range boards {
		if b.Archived {
			continue
		}
		card, err := store.CreateCard(b.ID, board.CardInput{Title: "Rollback rehearsal", Status: board.Ready})
		if err != nil {
			return err
		}
		if _, err := store.AddComment(b.ID, card.ID, "rehearsal", "Added after the cutover"); err != nil {
			return err
		}
		for _, c := range b.Cards {
			if c.File == activeFile && c.Column != string(board.Done) {
				_, err := store.MoveCard(b.ID, c.ID, board.Done, "")
				return err
			}
		}
	}
	return nil
}

func changedBoardFiles(source, export Inventory) []string {
	old := map[string]string{}
	for _, f := range source.Files {
		old[f.Path] = f.SHA256
	}
	out := []string{}
	for _, f := range export.Files {
		if old[f.Path] != f.SHA256 {
			out = append(out, f.Path)
		}
	}
	return out
}

// separate keeps the output and the sources from containing each other.
func separate(src Sources, out string) error {
	resolve := func(p string) (string, error) {
		p, err := filepath.Abs(p)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	}
	if out == "" {
		return errors.New("an output directory is required")
	}
	parent, err := resolve(filepath.Dir(filepath.Clean(out)))
	if err != nil {
		return err
	}
	dir := filepath.Join(parent, filepath.Base(out))
	for _, p := range []string{src.Vault, src.Kanban, src.Canvases} {
		if p == "" {
			continue
		}
		root, err := resolve(p)
		if err != nil {
			return err
		}
		sep := string(filepath.Separator)
		if strings.HasPrefix(dir+sep, root+sep) || strings.HasPrefix(root+sep, dir+sep) {
			return fmt.Errorf("the output directory must be outside %s", p)
		}
	}
	return nil
}

func layout(src Sources, root string) Sources {
	out := Sources{Vault: filepath.Join(root, "notes"), Kanban: filepath.Join(root, "kanban")}
	if src.Canvases != "" {
		out.Canvases = filepath.Join(root, "canvases")
	}
	if src.WorkDB != "" {
		out.WorkDB = filepath.Join(root, "work.db")
	}
	return out
}

// copySources copies every inventoried file and checks its hash on the way.
func copySources(src Sources, inv Inventory, root string) error {
	s, err := scan(src)
	if err != nil {
		return err
	}
	to := layout(src, root)
	for _, dir := range []string{to.Vault, to.Kanban, to.Canvases} {
		if dir != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
		}
	}
	for _, f := range inv.Files {
		dest := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := copyFile(s.disk[f.Path], dest); err != nil {
			return err
		}
		if got, err := hashFile(f.Path, dest); err != nil || got != f {
			return errors.Join(err, fmt.Errorf("%s changed while it was copied", f.Path))
		}
	}
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	// O_EXCL: a copy never replaces a file.
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func writeJSON(file string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, append(data, '\n'), 0o600)
}
