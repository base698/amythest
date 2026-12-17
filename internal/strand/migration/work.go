package migration

import (
	"database/sql"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	_ "modernc.org/sqlite"
)

// Work keeps card IDs without a board, so these rows stay correct only while
// the migration keeps every card ID.
type Work struct {
	Schema int            `json:"schema"`
	Counts map[string]int `json:"counts"`
	Rows   []WorkRow      `json:"rows"`
}

type WorkRow struct {
	Table string `json:"table"`
	ID    string `json:"id"`
	Card  string `json:"card"`
	State string `json:"state"`
	Board string `json:"board,omitempty"`
	Hash  string `json:"hash"`
}

const workSchema = 4 // the newest version internal/work opens

// closedDatabase rejects a database that is open or was not shut down cleanly.
// Its main file alone can be missing committed transactions.
func closedDatabase(file string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(file + suffix); err == nil {
			return fmt.Errorf("%s exists: use a SQLite online backup of the Work database", filepath.Base(file)+suffix)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (b *builder) work(file string) error {
	abs, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	// immutable stops SQLite from creating -shm and -wal files beside the copy.
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&immutable=1"}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	w := Work{Counts: map[string]int{}, Rows: []WorkRow{}}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&w.Schema); err != nil {
		return err
	}
	if w.Schema < 1 || w.Schema > workSchema {
		return fmt.Errorf("unsupported Work schema %d", w.Schema)
	}
	missing := map[string]int{}
	for _, table := range []string{"bindings", "runs", "links"} {
		rows, err := db.Query(`SELECT id,card_id,* FROM ` + table + ` WHERE card_id!='' ORDER BY id`)
		if err != nil {
			return err
		}
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return err
		}
		for rows.Next() {
			values := make([]any, len(columns))
			targets := make([]any, len(columns))
			for i := range values {
				targets[i] = &values[i]
			}
			if err := rows.Scan(targets...); err != nil {
				rows.Close()
				return err
			}
			r := WorkRow{Table: table, ID: fmt.Sprint(values[0]), Card: fmt.Sprint(values[1]), Hash: digest([]any{columns, values})}
			r.State, _ = b.resolve("", r.Card)
			if r.State == Missing {
				missing[r.Card]++
			} else {
				r.Board = b.places[r.Card][0].board
			}
			w.Counts[table]++
			w.Rows = append(w.Rows, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	for _, card := range slices.Sorted(maps.Keys(missing)) {
		b.issue(Warning, "card "+card, "%d Work rows refer to this card, but no board has it", missing[card])
	}
	b.Work = &w
	return nil
}
