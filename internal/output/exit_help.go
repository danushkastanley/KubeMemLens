package output

import (
	"fmt"
	"strings"
)

// ExitInterrupted is 128 plus SIGINT, as a shell reports a command ended by
// Ctrl+C. A termination signal exits with it too until 2.0.0 (ADR 0034).
const ExitInterrupted = 130

// helpCodes is the order --help lists the error codes in: by exit status,
// then as the ADR 0034 table has them.
var helpCodes = []string{
	CodeInternal,
	CodeInvalidArgument,
	CodeKubeconfig, CodeUnauthenticated, CodeForbidden,
	CodeNotFound,
	CodeAPINotInstalled, CodeCollectorUnavailable, CodeTimeout, CodeResponseTooLarge, CodeEvidenceUnavailable,
}

// exitMeanings says what each exit status of a classified error tells a
// script (ADR 0034, section 5).
var exitMeanings = []struct {
	exit    int
	meaning string
}{
	{ExitInternal, "an internal failure"},
	{ExitUsage, "invalid flags, arguments or input"},
	{ExitAccess, "access is not configured or was refused"},
	{ExitNotFound, "the target was not found in the authorised scope"},
	{ExitUnavailable, "evidence could not be read"},
}

// ExitStatusHelp is the exit status section of --help for a command on the
// ADR 0034 contract. success says what exit status 0 means for that command.
// Each failing status is followed by the data.code values that exit with it,
// taken from the same table Classify and ExitCode use.
func ExitStatusHelp(success string) string {
	var b strings.Builder
	b.WriteString("Exit status:\n")
	fmt.Fprintf(&b, "  %-4d %s\n", 0, success)
	for _, status := range exitMeanings {
		var codes []string
		for _, code := range helpCodes {
			if classes[code].exit == status.exit {
				codes = append(codes, code)
			}
		}
		fmt.Fprintf(&b, "  %-4d %s (%s)\n", status.exit, status.meaning, strings.Join(codes, ", "))
	}
	fmt.Fprintf(&b, "  %-4d interrupted by Ctrl+C or a termination signal", ExitInterrupted)
	return b.String()
}
