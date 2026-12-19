package cli

import (
	"bytes"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// A quoted command opens a line of a code block or follows a backtick. The
// product named in a sentence does neither.
var guidanceCommand = regexp.MustCompile("(?m)(?:^\\s*|`)(kubectl memlens [^`\\n#]+)")

// The agent skill and the AGENTS.md snippet tell an agent which commands to
// run. A command or flag that does not exist sends every agent that follows
// them into an error, so each one quoted there must parse against the real
// command tree.
func TestCommandsInTheAgentGuidanceExist(t *testing.T) {
	placeholders := strings.NewReplacer("<namespace>", "payments", "<pod>", "api-0", "<node>", "node-a",
		"<kind>/<name>", "deployment/api", "<Kind>", "TriageReport")
	for _, path := range []string{"../../skills/kube-memlens/SKILL.md", "../../docs/agent-skill.md"} {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var found []string
		for _, match := range guidanceCommand.FindAllStringSubmatch(string(text), -1) {
			found = append(found, match[1])
		}
		if len(found) < 4 {
			t.Fatalf("%s quotes %d commands, want at least the four workflow steps", path, len(found))
		}
		for _, quoted := range found {
			line := strings.TrimSpace(placeholders.Replace(quoted))
			if strings.ContainsAny(line, "<>") {
				t.Errorf("%s: %q has a placeholder this test does not know", path, quoted)
				continue
			}
			args := strings.Fields(line)[2:]
			root := NewRootCommand(&bytes.Buffer{}, &bytes.Buffer{})
			command, rest, err := root.Find(args)
			if err != nil || command == root {
				t.Errorf("%s: %q names no command: %v", path, quoted, err)
				continue
			}
			if err := command.ParseFlags(rest); err != nil && !errors.Is(err, pflag.ErrHelp) {
				t.Errorf("%s: %q does not parse: %v", path, quoted, err)
				continue
			}
			if err := command.ValidateArgs(command.Flags().Args()); err != nil {
				t.Errorf("%s: %q has the wrong arguments: %v", path, quoted, err)
			}
		}
	}
}
