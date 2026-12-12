package recommend

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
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

// measuredApp is a Pod with one running container and plain composition.
func measuredApp(now time.Time) api.PodSnapshot {
	memory := model.MemoryBreakdown{TotalBytes: 100 << 20, AnonBytes: 55 << 20, FileBytes: 30 << 20, SlabBytes: 5 << 20}
	return api.PodSnapshot{PodName: "app", CapturedAt: now, Memory: memory,
		Containers: []api.ContainerSnapshot{{ContainerName: "app", Memory: memory, CapturedAt: now}}}
}

// refersTo fails when a check sends the operator to a reading the Pod, or the
// container the evidence is about, does not have.
func refersTo(t *testing.T, check Recommendation, why string, readings ...string) {
	t.Helper()
	for _, text := range append([]string{check.Action, check.Rationale}, check.Conditions...) {
		for _, reading := range readings {
			if strings.Contains(text, reading) {
				t.Fatalf("%s, but the check refers to %q: %q", why, reading, text)
			}
		}
	}
}

// The usage, peak and composition measured in a Pod with a running app belong
// to the app. When the OOM-killed container is a sidecar that is not running,
// the check must not present those readings as the killed container's.
func TestOOMCheckForAKilledSidecarDoesNotPointAtTheAppsReadings(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	killed := now.Add(-time.Minute)
	oomKilled := api.ContainerContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationExitCode: 137, LastTerminationFinishedAt: killed}
	for name, sidecar := range map[string]api.NotRunningContainer{
		"terminated":  {ContainerName: "sidecar", State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: killed}},
		"backing off": {ContainerName: "sidecar", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}, Context: oomKilled},
	} {
		pod := measuredApp(now)
		pod.NotRunning = []api.NotRunningContainer{sidecar}
		if sidecar.Context.LastTerminationKnown {
			pod.Context.LastTerminationKnown, pod.Context.LastTerminationReason = true, "OOMKilled"
			pod.Context.LastTerminationExitCode, pod.Context.LastTerminationFinishedAt = 137, killed
		}
		finding := explain.AnalyzePodAt(pod, now)
		check := ForFinding(finding)[0]
		if finding.Diagnosis != explain.DiagnosisOOMRisk || check.ID != "investigate-oom-evidence" {
			t.Fatalf("%s sidecar: diagnosis %s with check %q, want oom-risk with investigate-oom-evidence", name, finding.Diagnosis, check.ID)
		}
		refersTo(t, check, "the OOM-killed sidecar ("+name+") has no measured memory", "dominant bucket", "peak with", "peak,", "event deltas", "current usage can be low")
	}
}

// An app that was OOM-killed and is running again has readings of its own, so
// a sidecar that is down for another reason must not change its check.
func TestOOMCheckForARestartedAppKeepsItsReadings(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	pod := measuredApp(now)
	pod.Context.LastTerminationKnown, pod.Context.LastTerminationReason = true, "OOMKilled"
	pod.Context.LastTerminationFinishedAt = now.Add(-time.Minute)
	pod.NotRunning = []api.NotRunningContainer{{ContainerName: "sidecar", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}}
	check := ForFinding(explain.AnalyzePodAt(pod, now))[0]
	if !strings.Contains(check.Action, "dominant bucket") || !strings.Contains(check.Action, "peak") {
		t.Fatalf("the restarted app has measured memory, but its check dropped the readings: %q", check.Action)
	}
}

// A Pod with no running container on a Node under memory pressure has no PSI
// or memory.high events, so its check must not ask the operator to read them.
func TestNodePressureCheckForAPodWithNothingMeasuredNamesNoReading(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	pod := api.PodSnapshot{PodName: "worker", CapturedAt: now, Context: api.PodContext{NodeMemoryPressure: "True"},
		NotRunning: []api.NotRunningContainer{{State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}}}
	finding := explain.AnalyzePodAt(pod, now)
	check := ForFinding(finding)[0]
	if finding.Diagnosis != explain.DiagnosisPressure || check.ID != "investigate-reclaim-impact" {
		t.Fatalf("diagnosis %s with check %q, want memory-pressure with investigate-reclaim-impact", finding.Diagnosis, check.ID)
	}
	refersTo(t, check, "nothing was measured in this Pod", "Correlate PSI", "memory.high events with", "direct reclaim impact", "composition determines", "persists across multiple points")
	for _, text := range finding.SuggestedChecks {
		if strings.Contains(text, "local composition") {
			t.Fatalf("nothing was measured in this Pod, but explain suggests its composition: %q", text)
		}
	}
}
