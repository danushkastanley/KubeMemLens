package triage

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// A crash-looping Pod with no measured container is a listed finding that
// shows its container's state and restarts, never a byte count or a limit
// percentage that would read as zero (ADR 0037 section 6).
func TestBuildListsAPodWhoseContainersAreNotRunning(t *testing.T) {
	crashing := owned(pod("payments", "worker-5d8f-x2k", model.MemoryBreakdown{}), "Deployment", "worker")
	crashing.Context.RestartCount, crashing.Context.MemoryLimitBytes, crashing.Context.MemoryLimitContainers = 6, 64*mib, 1
	crashing.NotRunning = []api.NotRunningContainer{{Namespace: "payments", PodName: crashing.PodName, ContainerName: "worker",
		State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
		Context: api.ContainerContext{RestartCount: 6, LastTerminationKnown: true, LastTerminationReason: "Error",
			LastTerminationExitCode: 3, LastTerminationFinishedAt: now.Add(-time.Minute)}}}
	idle := pod("payments", "api-0", model.MemoryBreakdown{TotalBytes: 20 * mib, AnonBytes: 5 * mib})
	idle.Containers = []api.ContainerSnapshot{{ContainerName: "api", CapturedAt: now, Memory: idle.Memory}}

	result := Build([]api.PodSnapshot{idle, crashing}, Options{Namespace: "payments", MinSeverity: explain.SeverityMedium, GroupBy: GroupByWorkload}, now)

	if len(result.Report.Findings) != 1 {
		t.Fatalf("findings = %+v, want the crash-looping Pod alone", result.Report.Findings)
	}
	finding := result.Report.Findings[0]
	if finding.Target.Name != crashing.PodName || finding.Diagnosis != explain.DiagnosisNotRunning || finding.Severity != explain.SeverityMedium {
		t.Fatalf("finding = %s %s/%s", finding.Target.Name, finding.Diagnosis, finding.Severity)
	}
	if len(finding.NotRunning) != 1 || finding.NotRunning[0].Name != "worker" || finding.NotRunning[0].Reason != "CrashLoopBackOff" ||
		finding.NotRunning[0].Restarts != 6 || finding.NotRunning[0].LastTerminationExitCode != 3 {
		t.Fatalf("notRunning = %+v", finding.NotRunning)
	}
	n := finding.Numbers
	if n.Restarts == nil || *n.Restarts != 6 {
		t.Fatalf("restarts = %v, want 6", n.Restarts)
	}
	if n.TotalBytes != nil || n.AnonBytes != nil || n.FileCacheBytes != nil || n.ShmemBytes != nil || n.LimitUsedPercent != nil {
		t.Fatalf("numbers carry a measurement for a Pod with none: %+v", n)
	}
}
