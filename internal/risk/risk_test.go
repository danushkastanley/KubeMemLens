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

// A reason that raises the score replaces the stand-in that says only severity
// orders the Pod; showing both would contradict itself.
func TestPodDropsTheSeverityOnlyReasonOnceARealOneIsKnown(t *testing.T) {
	captured := time.Date(2026, time.March, 2, 9, 30, 0, 0, time.UTC)
	pod := api.PodSnapshot{
		Namespace: "payments", PodName: "api-7f9c4", CapturedAt: captured,
		Context: api.PodContext{NodeMemoryPressure: "True"},
		Memory:  model.MemoryBreakdown{TotalBytes: 100 << 20, AnonBytes: 20 << 20},
	}

	got := Pod(pod, captured, time.Minute)

	for _, reason := range got.Reasons {
		if reason == severityOnlyReason {
			t.Fatalf("reasons = %v, want no %q beside a real reason", got.Reasons, severityOnlyReason)
		}
	}
}

// A crash-looping Pod with no measured container ranks above a quiet measured
// Pod, says why, and does not claim a missing counter window: it has none.
func TestPodRanksAContainerThatIsNotRunning(t *testing.T) {
	captured := time.Date(2026, time.March, 2, 9, 30, 0, 0, time.UTC)
	crashing := api.PodSnapshot{
		Namespace: "payments", PodName: "worker-5d8f", CapturedAt: captured,
		Context:    api.PodContext{RestartCount: 6},
		NotRunning: []api.NotRunningContainer{{ContainerName: "worker", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}},
	}
	quiet := api.PodSnapshot{
		Namespace: "payments", PodName: "api-7f9c4", CapturedAt: captured,
		Containers: []api.ContainerSnapshot{{ContainerName: "api", CapturedAt: captured, DeltaWindowKnown: true, DeltaStartedAt: captured.Add(-time.Minute)}},
		Memory:     model.MemoryBreakdown{TotalBytes: 100 << 20, AnonBytes: 20 << 20},
	}

	got, baseline := Pod(crashing, captured, time.Minute), Pod(quiet, captured, time.Minute)

	if got.Severity != explain.SeverityMedium || got.Score <= baseline.Score {
		t.Fatalf("not-running Pod: %s score %d; quiet Pod: %s score %d", got.Severity, got.Score, baseline.Severity, baseline.Score)
	}
	want := []string{"a container is not running"}
	if len(got.Reasons) != len(want) || got.Reasons[0] != want[0] {
		t.Fatalf("reasons = %q, want %q", got.Reasons, want)
	}
}
