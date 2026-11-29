package risk

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// A capture read later, by replay or by triage --from, must rank a Pod as it
// stood when captured. A container OOM-killed two minutes before the capture is
// critical at the capture's clock, whatever the wall clock says now.
func TestPodJudgesARecentOOMKillAtTheGivenClock(t *testing.T) {
	captured := time.Date(2026, time.March, 2, 9, 30, 0, 0, time.UTC)
	pod := api.PodSnapshot{
		Namespace:  "payments",
		PodName:    "api-7f9c4",
		CapturedAt: captured,
		Context: api.PodContext{
			LastTerminationKnown:      true,
			LastTerminationReason:     "OOMKilled",
			LastTerminationExitCode:   137,
			LastTerminationFinishedAt: captured.Add(-2 * time.Minute),
		},
		Memory: model.MemoryBreakdown{TotalBytes: 100 << 20, AnonBytes: 20 << 20},
	}

	got := Pod(pod, captured, time.Minute)

	if got.Severity != explain.SeverityCritical {
		t.Fatalf("severity at the capture's clock = %s, want %s; reasons: %v", got.Severity, explain.SeverityCritical, got.Reasons)
	}
	if got.Score < 400 {
		t.Fatalf("score = %d, want at least the critical base of 400", got.Score)
	}
}
