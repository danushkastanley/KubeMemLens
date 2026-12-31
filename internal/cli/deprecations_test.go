package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A script that reads stdout must see the same bytes with or without the
// notice, and the notice must name the replacement.
func TestSortByRSSWarnsOnStderrOnly(t *testing.T) {
	var notice bytes.Buffer
	(topOptions{SortBy: "rss"}).warnDeprecated(&notice)
	if !strings.Contains(notice.String(), "--sort-by anon") || !strings.Contains(notice.String(), "2.0.0") {
		t.Fatalf("notice does not name the replacement and the release: %q", notice.String())
	}
	notice.Reset()
	(topOptions{SortBy: "anon"}).warnDeprecated(&notice)
	if notice.Len() != 0 {
		t.Fatalf("--sort-by anon printed a notice: %q", notice.String())
	}
}

func TestReplayLegacyExportFlagAndDeprecatedOutput(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "incident.json")
	cliVolumeIncident(t, source, time.Now().UTC())
	run := func(args ...string) (stdout, stderr string, err error) {
		var out, errOut bytes.Buffer
		cmd := NewRootCommand(&out, &errOut)
		cmd.SetArgs(args)
		err = cmd.Execute()
		return out.String(), errOut.String(), err
	}

	current := filepath.Join(dir, "current.json")
	stdout, stderr, err := run("replay", source, "--export-schema", "1", "--export-file", current)
	if err != nil || stdout != "" || strings.Contains(stderr, "deprecated") {
		t.Fatalf("--export-file: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}

	for _, flag := range []string{"-o", "--output"} {
		old := filepath.Join(dir, "old"+flag+".json")
		stdout, stderr, err = run("replay", source, "--export-schema", "1", flag, old)
		if err != nil || stdout != "" {
			t.Fatalf("%s: err=%v stdout=%q", flag, err, stdout)
		}
		if !strings.Contains(stderr, "--export-file") || !strings.Contains(stderr, "2.0.0") {
			t.Fatalf("%s: notice does not name the replacement and the release: %q", flag, stderr)
		}
		want, _ := os.ReadFile(current)
		got, readErr := os.ReadFile(old)
		if readErr != nil || !bytes.Equal(want, got) {
			t.Fatalf("%s wrote a different export from --export-file (read error %v)", flag, readErr)
		}
	}

	if _, _, err = run("replay", source, "--export-schema", "1", "--export-file", filepath.Join(dir, "a.json"), "-o", filepath.Join(dir, "b.json")); err == nil {
		t.Fatal("both --export-file and -o were accepted")
	}
}
