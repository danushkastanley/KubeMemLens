package cli

import (
	"fmt"
	"io"
)

// Deprecation notices for interfaces that 2.0.0 removes or changes. Each goes
// to stderr, so scripts that read stdout are unaffected, and names the
// replacement. See docs/breaking-changes-2.0.md.
const (
	sortByRSSDeprecation    = "Warning: --sort-by rss is deprecated and will be removed in 2.0.0. Use --sort-by anon."
	replayOutputDeprecation = "Warning: replay -o/--output is deprecated as the legacy export file and will select an output format in 2.0.0. Use --export-file."
)

// warnDeprecated writes the notice for a deprecated top option, if one is set.
func (o topOptions) warnDeprecated(w io.Writer) {
	if o.SortBy == "rss" {
		fmt.Fprintln(w, sortByRSSDeprecation)
	}
}

// legacyExportFile resolves the replay export file from --export-file and the
// deprecated -o/--output, and reports whether the deprecated flag supplied it.
func legacyExportFile(exportFile, deprecatedOutput string) (path string, deprecated bool, err error) {
	if exportFile != "" && deprecatedOutput != "" {
		return "", false, fmt.Errorf("use --export-file only; -o/--output is its deprecated name")
	}
	if deprecatedOutput != "" {
		return deprecatedOutput, true, nil
	}
	return exportFile, false, nil
}
