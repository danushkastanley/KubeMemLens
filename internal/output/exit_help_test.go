package output

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// --help is where a script author looks up what an exit status means. A code
// added to the table without a place in the help, or an exit status with no
// line there, would leave a status a command really returns undocumented.
func TestExitStatusHelpNamesEveryCodeUnderTheStatusItExitsWith(t *testing.T) {
	listed := map[int][]string{}
	for _, line := range strings.Split(ExitStatusHelp("success"), "\n") {
		fields := strings.Fields(line)
		open := strings.LastIndex(line, "(")
		if len(fields) == 0 || open < 0 {
			continue
		}
		status, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		listed[status] = strings.Split(strings.TrimSuffix(line[open+1:], ")"), ", ")
	}
	for code, class := range classes {
		codes, ok := listed[class.exit]
		if !ok {
			t.Errorf("%s exits %d, which --help has no line for: add the status to exitMeanings", code, class.exit)
			continue
		}
		if !slices.Contains(codes, code) {
			t.Errorf("--help does not list %s under exit status %d (it lists %v): add it to helpCodes", code, class.exit, codes)
		}
	}
	for _, code := range helpCodes {
		if _, ok := classes[code]; !ok {
			t.Errorf("--help lists %s, which is not an error code", code)
		}
	}
}
