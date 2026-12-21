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

// Named actions target the area API. Flag-only calls retain the Herdr snapshot protocol.
func runStrand(args []string, out io.Writer) error {
	if !apiclient.IsAreaHelp(args) && len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		return apiclient.RunAreas(context.Background(), args, out)
	}
	fs := flag.NewFlagSet("amy strand", flag.ContinueOnError)
	path := fs.String("config", "", "private cli.yaml")
	bead := fs.String("bead", "", "exact bead ID, including description, acceptance and board comments")
	drawings := fs.Bool("canvases", false, "list live drawings on the exact bead")
	routes := fs.Bool("routes", false, "list remote Strand handoffs and milestone choices")
	areas := fs.Bool("areas", false, "include private Browse groups and pins in the project list")
	project := fs.String("project", "", "exact Strand project to view")
	if apiclient.IsAreaHelp(args) {
		fmt.Fprintln(out, apiclient.AreaUsage+"\nProject and snapshot flags for amy strand")
		fs.SetOutput(out)
		fs.PrintDefaults()
		return nil
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *areas && (*project != "" || *bead != "" || *drawings || *routes) ||
		*routes && (*project == "" || *bead != "" || *drawings) {
		return fmt.Errorf("usage: amy strand [-config PATH] [-areas | -project NAME [-routes | -bead ID [-canvases]]]")
	}
	cfg, err := apiclient.LoadConfig([]string{"-config", *path})
	if err != nil {
		return fmt.Errorf("cannot load Amythest configuration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if *routes {
		v, err := apiclient.ReadStrandRoutes(ctx, cfg, *project)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(v)
	}
	if *drawings {
		items, err := apiclient.ReadStrandCanvases(ctx, cfg, *project, *bead)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(items)
	}
	var result apiclient.StrandView
	if *areas {
		result, err = apiclient.ReadStrandAreas(ctx, cfg)
	} else {
		result, err = apiclient.ReadStrand(ctx, cfg, *project, *bead)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
