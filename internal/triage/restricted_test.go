package triage

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/observation"
)

func workingSet(bytes uint64) observation.WorkingSet {
	return observation.WorkingSet{Bytes: &bytes}
}

func restrictedContainer(name string, used, limit uint64) observation.Container {
	container := observation.Container{Name: name, WorkingSet: workingSet(used)}
	if limit > 0 {
		container.Context.MemoryLimitKnown, container.Context.MemoryLimitBytes = true, limit
	}
	return container
}

func restrictedPod(name, node string, containers ...observation.Container) observation.Pod {
	var total uint64
	for _, container := range containers {
		total += *container.WorkingSet.Bytes
	}
	return observation.Pod{Namespace: "payments", Name: name, NodeName: node, WorkingSet: workingSet(total), Containers: containers}
}

// Restricted evidence makes only the three claims it can support, and a deep
// consumer must not mistake them for deep findings (ADR 0035, section 6).
func TestBuildRestrictedMakesOnlyTheThreeClaimsItCanSupport(t *testing.T) {
	oom := restrictedPod("worker-0", "node-a", restrictedContainer("app", 40*mib, 64*mib))
	oom.Containers[0].Context.LastTerminationKnown = true
	oom.Containers[0].Context.LastTerminationReason = "OOMKilled"
	oom.Containers[0].Context.LastTerminationFinishedAt = now.Add(-3 * time.Minute)
	batch := observation.Batch{
		Nodes: []observation.Node{{Name: "node-a", MemoryPressure: "False"}, {Name: "node-b", MemoryPressure: "True"}},
		Pods: []observation.Pod{
			oom,
			restrictedPod("squeezed", "node-b", restrictedContainer("app", 10*mib, 0)),
			restrictedPod("tight", "node-a", restrictedContainer("app", 58*mib, 64*mib), restrictedContainer("sidecar", 1*mib, 64*mib)),
			restrictedPod("unbounded", "node-a", restrictedContainer("app", 900*mib, 0)),
			restrictedPod("idle", "node-a", restrictedContainer("app", 5*mib, 64*mib)),
		},
	}

	result := BuildRestricted(batch, Options{Namespace: "payments", MinSeverity: explain.SeverityMedium, GroupBy: GroupByPod}, now)

	if result.Report.SchemaVersion != RestrictedSchemaVersion {
		t.Fatalf("schema = %d, want %d", result.Report.SchemaVersion, RestrictedSchemaVersion)
	}
	want := []struct {
		name      string
		diagnosis explain.Diagnosis
		severity  explain.Severity
	}{
		{"worker-0", DiagnosisOOMKilled, explain.SeverityCritical},
		{"squeezed", DiagnosisNodeMemoryPressure, explain.SeverityHigh},
		{"tight", DiagnosisWorkingSetNearLimit, explain.SeverityMedium},
	}
	if len(result.Report.Findings) != len(want) {
		t.Fatalf("findings = %+v, want %d", result.Report.Findings, len(want))
	}
	for index, expected := range want {
		got := result.Report.Findings[index]
		if got.Target.Name != expected.name || got.Diagnosis != expected.diagnosis || got.Severity != expected.severity {
			t.Errorf("rank %d = %s %s %s, want %s %s %s", index+1, got.Target.Name, got.Diagnosis, got.Severity,
				expected.name, expected.diagnosis, expected.severity)
		}
	}
	tight := result.Report.Findings[2]
	if tight.ClosestContainer == nil || tight.ClosestContainer.Name != "app" || len(tight.Caveats) != 1 {
		t.Errorf("near-limit finding = %+v, want container app named and the working-set caveat", tight)
	}
	// A container with no limit cannot be near it, however large its working set.
	if got := result.Report.Summary.NotListedByDiagnosis[string(DiagnosisNone)]; got != 2 {
		t.Errorf("not listed none = %d, want 2 (unbounded and idle)", got)
	}
}

// A capture read later is judged at the capture's clock: an OOM kill three
// minutes before the capture is recent, whenever the capture is read.
func TestBuildRestrictedJudgesTerminationsAtTheGivenClock(t *testing.T) {
	pod := restrictedPod("worker-0", "node-a", restrictedContainer("app", 40*mib, 64*mib))
	pod.Context = api.PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationFinishedAt: now.Add(-3 * time.Minute)}
	batch := observation.Batch{Pods: []observation.Pod{pod}}

	atCapture := BuildRestricted(batch, Options{Namespace: "payments", MinSeverity: explain.SeverityMedium}, now)
	anHourLater := BuildRestricted(batch, Options{Namespace: "payments", MinSeverity: explain.SeverityMedium}, now.Add(time.Hour))

	if len(atCapture.Report.Findings) != 1 || atCapture.Report.Findings[0].Diagnosis != DiagnosisOOMKilled {
		t.Fatalf("at the capture's clock = %+v, want oom-killed", atCapture.Report.Findings)
	}
	if len(anHourLater.Report.Findings) != 0 {
		t.Fatalf("an hour later = %+v, want no finding", anHourLater.Report.Findings)
	}
}
