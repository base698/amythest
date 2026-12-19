package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/base698/amythest/internal/apiclient"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func runReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	config := fs.String("config", "", "path to cli.yaml")
	browser := fs.Bool("open", false, "also open the signed-in page in the system browser")
	machine := fs.Bool("json", false, "print the preview path, report ID and web URL as JSON")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "amy report [-open] [-json] FILE.html uploads one self-contained HTML file to your private Amythest server")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || !strings.EqualFold(filepath.Ext(fs.Arg(0)), ".html") {
		return errors.New("usage: amy report [-open] [-json] FILE.html")
	}
	path, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("choose a regular HTML file")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	const limit = 12 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > limit || !utf8.Valid(data) {
		return errors.New("choose a UTF-8 report up to 12 MiB")
	}
	cfg, err := apiclient.LoadConfig([]string{"-config", *config})
	if err != nil {
		return err
	}
	id, err := apiclient.PublishReport(context.Background(), cfg, data)
	if err != nil {
		return err
	}
	link := cfg.KanbanBase() + "/_report/" + id + ".html"
	if *machine {
		if err = json.NewEncoder(os.Stdout).Encode(map[string]string{"preview": path, "id": id, "url": link}); err != nil {
			return err
		}
	} else {
		fmt.Println(link)
	}
	if *browser {
		return openURL(link)
	}
	return nil
}
