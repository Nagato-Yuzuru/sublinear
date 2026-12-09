// Command gen synchronises the repository's plugin directories.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Nagato-Yuzuru/sublinear/internal/plugin"
)

func main() {
	if err := run(os.Args[1:], os.Stderr); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "gen: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "repository root containing skills/ and .release-please-manifest.json")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	if err := plugin.Sync(*root); err != nil {
		return fmt.Errorf("sync plugins: %w", err)
	}
	return nil
}
