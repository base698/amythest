// Command strand-areas imports an offline copy of the board and Browse files.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/base698/amythest/internal/strand/area"
)

func main() {
	source := flag.String("source", "", "absolute path of a private kanban copy")
	home := flag.String("home", "", "copy of the owner's Browse JSON")
	out := flag.String("out", "", "new private area directory")
	bases := flag.String("bases", "", "comma-separated trusted Kanban base URLs for Requires links")
	flag.Parse()
	if err := run(*source, *home, *out, *bases); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(source, home, out, bases string) error {
	if !filepath.IsAbs(source) || !filepath.IsAbs(out) || strings.HasPrefix(filepath.Clean(out)+"/", filepath.Clean(source)+"/") {
		return fmt.Errorf("supply separate absolute -source and -out paths")
	}
	var h area.Home
	if home != "" {
		data, err := os.ReadFile(home)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(data, &h); err != nil {
			return err
		}
	}
	if err := os.Mkdir(out, 0700); err != nil {
		return err
	}
	c, err := area.Open(out)
	if err != nil {
		return err
	}
	return c.Import(context.Background(), source, h, strings.Split(bases, ","), func(line string) { fmt.Println(line) })
}
