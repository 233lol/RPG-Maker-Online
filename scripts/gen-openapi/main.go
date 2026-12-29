// Command gen-openapi regenerates docs/openapi.json and docs/api.md from
// internal/apidoc. Run from the repository root: go run ./scripts/gen-openapi
package main

import (
	"fmt"
	"os"

	"rpgmaker-online/internal/apidoc"
)

func main() {
	if err := writeDocs(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func writeDocs() error {
	spec, err := apidoc.BuildOpenAPI()
	if err != nil {
		return err
	}
	if err := os.WriteFile("docs/openapi.json", spec, 0o644); err != nil {
		return err
	}
	return os.WriteFile("docs/api.md", []byte(apidoc.BuildMarkdown()), 0o644)
}
