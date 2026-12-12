// Package runbooks embeds the runbooks in this directory so that the MCP
// server can serve them as resources without a source checkout
// (ADR 0036, section 5).
package runbooks

import (
	"embed"
	"slices"
	"strings"
)

//go:embed *.md
var files embed.FS

// Names returns the runbooks in name order, without the .md suffix.
func Names() []string {
	listing, err := files.ReadDir(".")
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(listing))
	for _, file := range listing {
		names = append(names, strings.TrimSuffix(file.Name(), ".md"))
	}
	slices.Sort(names)
	return names
}

// Read returns one runbook's Markdown.
func Read(name string) ([]byte, bool) {
	if strings.ContainsAny(name, "/\\") {
		return nil, false
	}
	content, err := files.ReadFile(name + ".md")
	return content, err == nil
}
