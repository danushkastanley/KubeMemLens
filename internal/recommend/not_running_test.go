package recommend

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
)

// A Pod whose only container was OOM-killed has no usage, peak or composition,
// so its next check must not send the operator to readings that do not exist.
func TestOOMCheckForAPodWithNothingMeasuredNamesNoReading(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	pod := api.PodSnapshot{PodName: "job", CapturedAt: now, NotRunning: []api.NotRunningContainer{{
		State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: now.Add(-time.Hour)}}}}
	finding := explain.AnalyzePodAt(pod, now)
	if finding.Diagnosis != explain.DiagnosisOOMRisk {
		t.Fatalf("diagnosis %s, want oom-risk", finding.Diagnosis)
	}
	check := ForFinding(finding)[0]
	if check.ID != "investigate-oom-evidence" {
		t.Fatalf("check %q, want investigate-oom-evidence", check.ID)
	}
	for _, text := range append([]string{check.Action, check.Rationale}, check.Conditions...) {
		for _, reading := range []string{"dominant bucket", "peak with", "peak,", "event deltas", "current usage can be low"} {
			if strings.Contains(text, reading) {
				t.Fatalf("nothing was measured, but the check refers to %q: %q", reading, text)
			}
		}
	}
}
