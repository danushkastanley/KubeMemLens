package explain

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// ADR 0040: an evicted Pod is diagnosed as evicted, whatever else is true of
// it, and what was found before the eviction stays listed as signals.
func TestAnalyzePodDiagnosesAnEvictedPod(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	killed := api.NotRunningContainer{ContainerName: "app", State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Error", ExitCode: 137, FinishedAt: now.Add(-time.Minute)}}
	oomKilled := api.NotRunningContainer{ContainerName: "app", State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: now.Add(-time.Minute)}}
	nodePressure := api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure, DisruptionReason: "TerminationByKubelet"}
	storageLimit := api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCausePodLimit}
	unclassified := api.PodDisruption{Evicted: true, EvictionResource: api.EvictionResourceUnknown, EvictionCause: api.EvictionCauseUnknown}
	pod := func(entry api.NotRunningContainer, disruption api.PodDisruption, pressure string) api.PodSnapshot {
		return api.PodSnapshot{PodName: "p", CapturedAt: now, NotRunning: []api.NotRunningContainer{entry},
			Context: api.PodContext{Phase: "Failed", Disruption: disruption, NodeMemoryPressure: pressure}}
	}
	cases := []struct {
		name    string
		pod     api.PodSnapshot
		cause   string
		signals []string
		explain string
	}{
		{"memory under node pressure", pod(killed, nodePressure, "True"), api.EvictionCauseNodePressure,
			[]string{"status reason as Evicted", "node was low on memory", "MemoryPressure=True when the Pod was last seen", "terminated with exit code 137"},
			"before the kernel's OOM killer"},
		{"its own storage limit", pod(killed, storageLimit, "False"), api.EvictionCausePodLimit,
			[]string{"status reason as Evicted", "exceeded its own limit on local ephemeral storage", "MemoryPressure=False when the Pod was last seen"},
			"not node pressure"},
		{"an unrecognised message after an OOM kill", pod(oomKilled, unclassified, ""), api.EvictionCauseUnknown,
			[]string{"status reason as Evicted", "was not recognised", "current state is terminated, OOMKilled"},
			"not classified"},
	}
	for _, test := range cases {
		result := AnalyzePodAt(test.pod, now)
		if result.Diagnosis != DiagnosisEvicted || result.Severity != SeverityHigh || result.Confidence != ConfidenceHigh || result.EvictionCause != test.cause {
			t.Errorf("%s: got %s, %s, %s, cause %q; want evicted, high, high, cause %q", test.name, result.Diagnosis, result.Severity, result.Confidence, result.EvictionCause, test.cause)
		}
		for _, want := range test.signals {
			if !slices.ContainsFunc(result.Signals, func(signal string) bool { return strings.Contains(signal, want) }) {
				t.Errorf("%s: no signal contains %q in %q", test.name, want, result.Signals)
			}
		}
		if result.Signals[0] != "Kubernetes reports the Pod's status reason as Evicted" {
			t.Errorf("%s: the eviction is not the first signal: %q", test.name, result.Signals)
		}
		if !strings.Contains(result.LikelyExplanation, test.explain) {
			t.Errorf("%s: explanation %q lacks %q", test.name, result.LikelyExplanation, test.explain)
		}
		if !result.NothingMeasured || !slices.Contains(result.Caveats, evictedCaveat) {
			t.Errorf("%s: nothingMeasured=%v caveats=%q; want nothing measured and the eviction caveat", test.name, result.NothingMeasured, result.Caveats)
		}
	}
	nodeStorage := api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCauseNodePressure}
	for name, disruption := range map[string]api.PodDisruption{"the Pod's storage limit": storageLimit, "node storage pressure": nodeStorage} {
		if strings.Contains(AnalyzePodAt(pod(killed, disruption, "False"), now).LikelyExplanation, "OOM killer") {
			t.Errorf("an eviction for %s is explained with the OOM killer", name)
		}
	}
}

// A resource name KubeMemLens does not know stays in the typed field and out
// of every sentence (agent output threat model, rule R1).
func TestAnUnknownEvictionResourceStaysOutOfSentences(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	pod := api.PodSnapshot{PodName: "p", CapturedAt: now, NotRunning: []api.NotRunningContainer{{State: api.ContainerState{Kind: api.ContainerStateTerminated, ExitCode: 137}}},
		Context: api.PodContext{Disruption: api.PodDisruption{Evicted: true, EvictionResource: "example.com/widgets", EvictionCause: api.EvictionCauseNodePressure}}}
	result := AnalyzePodAt(pod, now)
	text := strings.Join(append(append([]string{result.Summary, result.LikelyExplanation}, result.Signals...), result.SuggestedChecks...), "\n")
	if strings.Contains(text, "example.com") || strings.Contains(text, "widgets") {
		t.Fatalf("the reported resource name appears in a sentence: %s", text)
	}
}

// Without an eviction nothing changes: the same Pods keep the diagnosis they
// had, including one that only carries a disruption reason.
func TestAPodThatWasNotEvictedKeepsItsDiagnosis(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	oomKilled := api.PodSnapshot{PodName: "p", CapturedAt: now, NotRunning: []api.NotRunningContainer{{State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: now.Add(-time.Minute)}}}}
	crashed := api.PodSnapshot{PodName: "p", CapturedAt: now, NotRunning: []api.NotRunningContainer{{State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}}}
	healthy := api.PodSnapshot{PodName: "p", CapturedAt: now, Memory: model.MemoryBreakdown{TotalBytes: 100 * mib, AnonBytes: 20 * mib},
		Containers: []api.ContainerSnapshot{{ContainerName: "web", CapturedAt: now, Memory: model.MemoryBreakdown{TotalBytes: 100 * mib, AnonBytes: 20 * mib}}}}
	for name, pod := range map[string]api.PodSnapshot{"OOM-killed": oomKilled, "crash loop": crashed, "healthy": healthy} {
		want := analyzePodMemoryAt(pod, now)
		pod.Context.Disruption = api.PodDisruption{DisruptionReason: "PreemptionByScheduler"}
		got := AnalyzePodAt(pod, now)
		if got.Diagnosis != want.Diagnosis || got.Severity != want.Severity || got.EvictionCause != "" || !slices.Equal(got.Signals, want.Signals) {
			t.Errorf("%s: a disruption reason alone changed the result from %s %q to %s %q", name, want.Diagnosis, want.Signals, got.Diagnosis, got.Signals)
		}
	}
	if got := AnalyzePodAt(oomKilled, now).Diagnosis; got != DiagnosisOOMRisk {
		t.Errorf("an OOM-killed Pod that was not evicted is %s, want oom-risk", got)
	}
	if !slices.Contains(Diagnoses(), DiagnosisEvicted) {
		t.Error("Diagnoses() does not list evicted")
	}
}
