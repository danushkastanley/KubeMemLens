package explain

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// ADR 0037 section 6: a Pod with a container that is not running is
// diagnosed from Kubernetes status. OOM evidence and pressure still win;
// otherwise it is not-running, medium, in place of a byte-based diagnosis.
func TestAnalyzePodDiagnosesContainersThatAreNotRunning(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	crashLoop := api.NotRunningContainer{ContainerName: "app", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}
	errorExit := api.ContainerContext{RestartCount: 4, LastTerminationKnown: true, LastTerminationReason: "Error", LastTerminationExitCode: 3, LastTerminationFinishedAt: now.Add(-time.Minute)}
	measured := api.ContainerSnapshot{ContainerName: "web", CapturedAt: now, Memory: model.MemoryBreakdown{TotalBytes: 100 * mib, AnonBytes: 20 * mib}}
	unmeasured := func(entry api.NotRunningContainer, context api.PodContext) api.PodSnapshot {
		return api.PodSnapshot{PodName: "p", CapturedAt: now, Context: context, NotRunning: []api.NotRunningContainer{entry}}
	}
	podContext := func(c api.ContainerContext) api.PodContext {
		return api.PodContext{RestartCount: c.RestartCount, LastTerminationKnown: c.LastTerminationKnown, LastTerminationReason: c.LastTerminationReason,
			LastTerminationExitCode: c.LastTerminationExitCode, LastTerminationFinishedAt: c.LastTerminationFinishedAt}
	}
	cases := []struct {
		name     string
		pod      api.PodSnapshot
		want     Diagnosis
		severity Severity
		signal   string
	}{
		{"crash loop with an error exit", unmeasured(crashLoop, podContext(errorExit)), DiagnosisNotRunning, SeverityMedium, "waiting in CrashLoopBackOff"},
		{"crash loop straight after an OOM kill", unmeasured(crashLoop, api.PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled",
			LastTerminationExitCode: 137, LastTerminationFinishedAt: now.Add(-time.Minute)}), DiagnosisOOMRisk, SeverityCritical, "last termination was OOMKilled"},
		{"a Job terminated by the OOM killer hours ago", unmeasured(api.NotRunningContainer{State: api.ContainerState{Kind: api.ContainerStateTerminated,
			Reason: "OOMKilled", ExitCode: 137, FinishedAt: now.Add(-3 * time.Hour)}}, api.PodContext{}), DiagnosisOOMRisk, SeverityCritical, "current state is terminated, OOMKilled"},
		{"a measured Pod with a sidecar down", api.PodSnapshot{CapturedAt: now, Memory: measured.Memory, Containers: []api.ContainerSnapshot{measured},
			NotRunning: []api.NotRunningContainer{{State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Error", ExitCode: 2}}}},
			DiagnosisNotRunning, SeverityMedium, "terminated with exit code 2"},
		{"a container near its limit keeps limit-risk", api.PodSnapshot{CapturedAt: now, Containers: []api.ContainerSnapshot{{ContainerName: "web", CapturedAt: now,
			Memory: model.MemoryBreakdown{TotalBytes: 95 * mib, MaxKnown: true, MaxBytes: 100 * mib}}}, Memory: model.MemoryBreakdown{TotalBytes: 95 * mib},
			NotRunning: []api.NotRunningContainer{crashLoop}}, DiagnosisLimitRisk, SeverityMedium, "waiting in CrashLoopBackOff"},
		{"node pressure still wins", unmeasured(crashLoop, api.PodContext{NodeMemoryPressure: "True"}), DiagnosisPressure, SeverityHigh, "waiting in CrashLoopBackOff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := AnalyzePodAt(tc.pod, now)
			if result.Diagnosis != tc.want || result.Severity != tc.severity {
				t.Fatalf("diagnosis %s/%s, want %s/%s: %+v", result.Diagnosis, result.Severity, tc.want, tc.severity, result)
			}
			if !slices.ContainsFunc(result.Signals, func(s string) bool { return strings.Contains(s, tc.signal) }) {
				t.Fatalf("no signal contains %q: %q", tc.signal, result.Signals)
			}
			for _, signal := range result.Signals {
				if strings.Contains(signal, "app") || strings.Contains(signal, "Error") {
					t.Fatalf("signal %q carries a container name or a free-form reason (rule R1)", signal)
				}
			}
			if api.PodIsMeasured(tc.pod) {
				return
			}
			for _, text := range append([]string{result.LikelyExplanation, result.Summary}, result.Signals...) {
				if strings.Contains(text, "bucket") || strings.Contains(text, "container cgroup does not") {
					t.Fatalf("a Pod with no measured memory is described by a cgroup reading: %q", text)
				}
			}
			for _, caveat := range result.Caveats {
				if strings.Contains(caveat, "Counter deltas") || strings.Contains(caveat, "Cgroup composition") {
					t.Fatalf("a Pod with no measured memory has a caveat about measurements: %q", caveat)
				}
			}
			if !slices.Contains(result.Caveats, unmeasuredPodCaveat) {
				t.Fatalf("caveats %q do not say nothing was measured", result.Caveats)
			}
		})
	}
}
