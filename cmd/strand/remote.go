package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/remote"
	"github.com/base698/amythest/internal/strand/store"
)

const remoteUsage = `
Sync content with st --repo DIR [--json] COMMAND
  remote add NAME URL --project ID    Verify a matching server and record the base
  remote list                         Show pinned remotes
  remote status [NAME]                Compare local edits with the cached server
  remote check [NAME]                 Fetch the current server view without editing
  push [NAME]                         Send local field changes
  pull [NAME]                         Apply incoming field changes locally
  remote resolve NAME ID local|server --if-revision LOCAL --server-revision SERVER
Names default to origin. Online commands read STRAND_TOKEN_<UPPERCASE_NAME>.
Only title, description, acceptance and priority sync. See docs/strand-push.md.
`

// Parse the full argument list again for this command family. The original
// command parser owns the other commands and rejects remote-specific flags.
func parseRemote(args []string) (remote.Options, bool, error) {
	o := remote.Options{Name: "origin"}
	var asJSON bool
	fs := flag.NewFlagSet("st", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&asJSON, "json", false, "")
	for key, dst := range map[string]*string{"repo": &o.Repo, "project": &o.ProjectID,
		"if-revision": &o.LocalRevision, "server-revision": &o.ServerRevision} {
		fs.Func(key, "", func(value string) error {
			if *dst != "" || strings.TrimSpace(value) == "" {
				return fmt.Errorf("empty or repeated --%s", key)
			}
			*dst = value
			return nil
		})
	}
	var rest []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return o, asJSON, err
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		rest = append(rest, args[0])
		args = args[1:]
	}
	if o.Repo == "" {
		return o, asJSON, errors.New("remote commands require --repo DIR")
	}
	switch {
	case len(rest) > 0 && len(rest) <= 2 && (rest[0] == "push" || rest[0] == "pull"):
		o.Operation = rest[0]
		if len(rest) == 2 {
			o.Name = rest[1]
		}
	case len(rest) == 4 && rest[0] == "remote" && rest[1] == "add":
		o.Operation, o.Name, o.URL = "add", rest[2], rest[3]
	case len(rest) == 2 && rest[0] == "remote" && rest[1] == "list":
		o.Operation = "list"
	case len(rest) >= 2 && len(rest) <= 3 && rest[0] == "remote" && (rest[1] == "status" || rest[1] == "check"):
		o.Operation = rest[1]
		if len(rest) == 3 {
			o.Name = rest[2]
		}
	case len(rest) == 5 && rest[0] == "remote" && rest[1] == "resolve":
		o.Operation, o.Name, o.ID, o.Choice = "resolve", rest[2], rest[3], rest[4]
	default:
		return o, asJSON, errors.New(remoteUsage)
	}
	if o.Operation != "resolve" && (o.LocalRevision != "" || o.ServerRevision != "") {
		return o, asJSON, errors.New("revision flags apply only to remote resolve")
	}
	return o, asJSON, nil
}

func runRemote(ctx context.Context, args []string, out io.Writer, transport http.RoundTripper) error {
	o, asJSON, err := parseRemote(args)
	if errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(out, remoteUsage)
		return err
	}
	if err != nil {
		return cliError{err, asJSON}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if o.Operation == "list" {
		if err := listRemotes(ctx, o, out, asJSON); err != nil {
			return cliError{err, asJSON}
		}
		return nil
	}
	client := remote.Client{Transport: transport}
	key := "STRAND_TOKEN_" + strings.ToUpper(o.Name)
	if o.Operation != "status" {
		client.Bearer = os.Getenv(key)
	}
	report, err := client.Sync(ctx, o)
	if err != nil {
		if errors.Is(err, access.ErrUnauthenticated) {
			err = fmt.Errorf("%w, check %s", err, key)
		}
		return remoteFailure{err, report, asJSON}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(report)
	}
	_, err = io.WriteString(out, formatReport(report))
	return err
}

func listRemotes(ctx context.Context, o remote.Options, out io.Writer, asJSON bool) error {
	s, err := store.Open(ctx, o.Repo)
	if err != nil {
		return err
	}
	v, err := s.Read(ctx)
	if err != nil {
		return err
	}
	if o.ProjectID != "" && o.ProjectID != v.ProjectID {
		return store.ErrProject
	}
	rows, err := remote.List(o.Repo, v.ProjectID)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(rows)
	}
	for _, row := range rows {
		fmt.Fprintf(out, "%s  %s  %s\n", row.Name, row.URL, row.ProjectID)
	}
	return nil
}

func formatReport(r remote.Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  %s\nServer %s as of %s (%s)\nServer revision %s\nLocal revision  %s\n",
		r.Name, r.URL, r.ProjectID, r.Freshness, r.CheckedAt.Format(time.RFC3339), r.Actor, r.ServerRevision, r.LocalRevision)
	for _, id := range r.Applied {
		fmt.Fprintf(&b, "Applied  %s\n", id)
	}
	for _, c := range r.Changes {
		if len(c.Outgoing) > 0 {
			fmt.Fprintf(&b, "Local    %s  %s\n", c.ID, strings.Join(c.Outgoing, ", "))
		}
		if len(c.Incoming) > 0 {
			fmt.Fprintf(&b, "Incoming %s  %s\n", c.ID, strings.Join(c.Incoming, ", "))
		}
		if c.Unsupported != "" {
			fmt.Fprintf(&b, "Unsent   %s  %s\n", c.ID, c.Unsupported)
		}
		if c.Refused != "" {
			fmt.Fprintf(&b, "Refused  %s  %s\n", c.ID, c.Refused)
		}
		if len(c.Conflicts) > 0 {
			fmt.Fprintf(&b, "Conflict %s  %s\n", c.ID, strings.Join(c.Conflicts, ", "))
			show := func(label string, fields *remote.Fields) {
				if fields != nil {
					data, _ := json.Marshal(fields)
					fmt.Fprintf(&b, "  %-6s  %s\n", label, data)
				}
			}
			show("Base", c.Base)
			show("Local", c.Local)
			show("Server", c.Server)
		}
	}
	if len(r.Changes) == 0 {
		fmt.Fprintln(&b, "No pending content changes against this server view.")
	}
	if r.Retry != "" {
		fmt.Fprintln(&b, r.Retry)
	}
	return b.String()
}

type remoteFailure struct {
	err    error
	report remote.Report
	json   bool
}

func (e remoteFailure) Unwrap() error { return e.err }

func (e remoteFailure) Error() string {
	code := "error"
	switch {
	case errors.Is(e.err, remote.ErrConflict):
		code = "conflict"
	case errors.Is(e.err, remote.ErrOffline):
		code = "offline"
	case errors.Is(e.err, remote.ErrUnsupported):
		code = "unsupported"
	case errors.Is(e.err, remote.ErrRefused):
		code = "refused"
	case errors.Is(e.err, access.ErrUnauthenticated):
		code = "unauthenticated"
	case errors.Is(e.err, access.ErrForbidden):
		code = "forbidden"
	case errors.Is(e.err, store.ErrStale):
		code = "stale"
	case errors.Is(e.err, store.ErrProject):
		code = "project"
	case errors.Is(e.err, remote.ErrUnavailable):
		code = "unavailable"
	case errors.Is(e.err, remote.ErrProtocol):
		code = "protocol"
	case errors.Is(e.err, access.ErrUnknown):
		code = "unknown"
	default:
		if e.report.Name == "" {
			return cliError{e.err, e.json}.Error()
		}
	}
	msg := strings.TrimPrefix(e.err.Error(), "strand: ")
	if e.json {
		data := map[string]any{"code": code, "error": msg}
		if e.report.Name != "" {
			data["report"] = e.report
		}
		buf, _ := json.Marshal(data)
		return string(buf)
	}
	if e.report.Name != "" {
		msg = formatReport(e.report) + "strand: " + msg
	} else {
		msg = "strand: " + msg
	}
	return msg
}
