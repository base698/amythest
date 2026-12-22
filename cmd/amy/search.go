package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"os"
	"strings"
	"time"

	"github.com/base698/amythest/internal/apiclient"
)

// `amy search` asks the configured server's global search, the same one
// behind the web Command-K, amy find, MCP and Strand. The Herdr Strand mod
// calls it with -json, so it searches whichever server cli.yaml names,
// remote or 127.0.0.1.
//
//	amy search gait timing            ranked results as text
//	amy search -json -limit 20 gait   JSON for programs
//	amy search type:bead project:Lab-Rover servo
func runSearch(args []string) {
	if err := searchCommand(args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type searchOutput struct {
	Endpoint string            `json:"endpoint"`
	Query    string            `json:"query"`
	Hits     []searchOutputHit `json:"hits"`
}
type searchOutputHit struct {
	apiclient.SearchHit
	Href string `json:"href"` // absolute link under the endpoint
	Text string `json:"text"` // the excerpt as plain text
}

func searchCommand(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	limit := fs.Int("limit", 20, "results to return (max 50)")
	archived := fs.Bool("archived", false, "include archived results")
	endpoint := fs.String("endpoint", "", "amythest server base URL")
	config := fs.String("config", "", "path to cli.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if query == "" {
		return fmt.Errorf("usage: amy search [-json] [-limit N] [-archived] QUERY")
	}
	var pass []string
	if *endpoint != "" {
		pass = append(pass, "-endpoint", *endpoint)
	}
	if *config != "" {
		pass = append(pass, "-config", *config)
	}
	cfg, err := apiclient.LoadConfig(pass)
	if err != nil {
		return err
	}
	client := apiclient.New(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	hits, err := client.SearchWith(ctx, query, apiclient.SearchParams{Limit: *limit, IncludeArchived: *archived})
	if err != nil {
		return err
	}
	base := strings.TrimRight(client.Endpoint(), "/")
	result := searchOutput{Endpoint: base, Query: query, Hits: make([]searchOutputHit, 0, len(hits))}
	for _, h := range hits {
		target := h.URL
		if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "/") || strings.Contains(target, "..") {
			target = h.Slug
		}
		text := strings.Join(strings.Fields(html.UnescapeString(strings.NewReplacer("<b>", "", "</b>", "").Replace(h.Excerpt))), " ")
		result.Hits = append(result.Hits, searchOutputHit{SearchHit: h, Href: base + "/" + target, Text: text})
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		return enc.Encode(result)
	}
	if len(result.Hits) == 0 {
		fmt.Fprintln(out, "Nothing found.")
		return nil
	}
	for _, h := range result.Hits {
		kind := h.Kind
		if h.WorkKind != "" {
			kind += "/" + h.WorkKind
		}
		where := h.Project
		if h.Kind == "bead" {
			where = strings.Trim(h.Project+" / "+h.Bead, " /")
		} else if where == "" {
			where = h.Slug
		}
		fmt.Fprintf(out, "%-12s %s\n", kind, h.Title)
		fmt.Fprintf(out, "%-12s %s · %s\n", "", strings.Trim(where+" · "+h.Match, " ·"), h.Href)
	}
	return nil
}
