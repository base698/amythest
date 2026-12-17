package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/base698/amythest/internal/apiclient"
)

// amy strand is the read-only bridge used by Herdr. Keep agent credentials
// and writes separate from the interactive user's private session.
func runStrand(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("amy strand", flag.ContinueOnError)
	path := fs.String("config", "", "private cli.yaml")
	bead := fs.String("bead", "", "exact bead ID, including description, acceptance and board comments")
	drawings := fs.Bool("canvases", false, "list live drawings on the exact bead")
	project := fs.String("project", "", "exact Strand project to view")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: amy strand [-config PATH] [-project NAME [-bead ID [-canvases]]]")
	}
	cfg, err := apiclient.LoadConfig([]string{"-config", *path})
	if err != nil {
		return fmt.Errorf("cannot load Amythest configuration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if *drawings {
		items, err := apiclient.ReadStrandCanvases(ctx, cfg, *project, *bead)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(items)
	}
	result, err := apiclient.ReadStrand(ctx, cfg, *project, *bead)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
