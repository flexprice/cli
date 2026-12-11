// Command gendocs writes the CLI command reference as Markdown.
package main

import (
	"log"
	"os"
	"path/filepath"

	"github.com/spf13/cobra/doc"

	"github.com/flexprice/cli/internal/cmd"
)

func main() {
	out := "./docs"
	if err := os.MkdirAll(out, 0o755); err != nil {
		log.Fatal(err)
	}
	// Pages of commands that no longer exist (an operation removed from the
	// spec, say) are not overwritten, so every generated page is removed first.
	// Only flexprice*.md: other files under docs/ are not generated.
	stale, err := filepath.Glob(filepath.Join(out, "flexprice*.md"))
	if err != nil {
		log.Fatal(err)
	}
	for _, f := range stale {
		if err := os.Remove(f); err != nil {
			log.Fatal(err)
		}
	}
	root := cmd.NewRootCommand("docs")
	root.DisableAutoGenTag = true
	if err := doc.GenMarkdownTree(root, out); err != nil {
		log.Fatal(err)
	}
}
