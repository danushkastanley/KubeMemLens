package output

import (
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/capability"
)

// A cluster without the Metrics API, or a read that runs out of time, is
// "evidence unavailable" (exit 5), not a KubeMemLens fault (exit 1), so a
// script or agent knows to wait or look elsewhere (ADR 0034, section 5).
func TestRestrictedFailuresAreClassifiedAsUnavailableEvidence(t *testing.T) {
	cases := []struct {
		reason    capability.Reason
		code      string
		retryable bool
	}{
		{capability.SourceAbsent, CodeEvidenceUnavailable, false},
		{capability.DiscoveryTimedOut, CodeTimeout, true},
	}
	for _, tc := range cases {
		got := Classify(&capability.SelectionError{Mode: capability.Restricted, Reason: tc.reason})
		if got.Code != tc.code || got.Retryable != tc.retryable || ExitCode(got) != ExitUnavailable {
			t.Errorf("%s: code %s retryable %t exit %d, want %s %t %d", tc.reason, got.Code, got.Retryable, ExitCode(got), tc.code, tc.retryable, ExitUnavailable)
		}
	}
}
