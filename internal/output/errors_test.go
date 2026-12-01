package output

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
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

// A call that runs out of its own time is worth trying again, so it is a
// timeout and not an internal fault that an agent would report and stop on.
func TestACallPastItsDeadlineIsARetryableTimeout(t *testing.T) {
	got := Classify(fmt.Errorf("wait for a free slot: %w", context.DeadlineExceeded))
	if got.Code != CodeTimeout || !got.Retryable || ExitCode(got) != ExitUnavailable {
		t.Fatalf("code %s retryable %t exit %d, want %s true %d", got.Code, got.Retryable, ExitCode(got), CodeTimeout, ExitUnavailable)
	}
}

// A read the collector cannot fit in a response is a 5xx, but it is not an
// outage: the same call fails the same way, so a script or agent must be told
// to narrow the scope and not to retry (ADR 0034, section 4).
func TestResponseTooLargeIsNotReportedAsARetryableOutage(t *testing.T) {
	got := Classify(&client.ReadError{Kind: client.ReadErrorUnavailable, Operation: "list pods", StatusCode: http.StatusInsufficientStorage})
	if got.Code != CodeResponseTooLarge || got.Retryable || ExitCode(got) != ExitUnavailable {
		t.Fatalf("code %s retryable %t exit %d, want %s false %d", got.Code, got.Retryable, ExitCode(got), CodeResponseTooLarge, ExitUnavailable)
	}
}
