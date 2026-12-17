// Command rehearse inventories boards, or rehearses their migration and
// rollback on copies. See docs/strand-migration.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/base698/amythest/internal/strand/migration"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "rehearse:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	var src migration.Sources
	flags := flag.NewFlagSet("rehearse", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&src.Vault, "vault", "", "copy of the vault (required)")
	flags.StringVar(&src.Kanban, "kanban", "", "board root, if it is not VAULT/kanban")
	flags.StringVar(&src.WorkDB, "work-db", "", "online backup of work.db")
	flags.StringVar(&src.Canvases, "canvases", "", "copy of DATA_DIR/canvases")
	out := flags.String("out", "", "new directory for a rehearsal; without it, only print the inventory")
	beads := flags.Bool("beads", false, "with -out, also migrate through a disposable bd 1.4 project")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if *beads && *out == "" {
		return errors.New("-beads needs -out")
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if *out != "" {
		report, err := migration.Rehearse(context.Background(), src, *out, *beads, checkReader)
		if len(report.Checks) > 0 {
			if e := enc.Encode(report); e != nil {
				return e
			}
		}
		return err
	}
	inv, err := migration.Take(src)
	if err != nil {
		return err
	}
	if err := enc.Encode(inv); err != nil {
		return err
	}
	if n := len(inv.Blockers()); n > 0 {
		return fmt.Errorf("%d blockers", n)
	}
	return nil
}
