package triage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

func throttledPod(name string, periods, throttled uint64, limited bool) api.PodSnapshot {
	memory := model.MemoryBreakdown{TotalBytes: 50 * mib, AnonBytes: 10 * mib, FileBytes: 10 * mib}
	container := api.ContainerSnapshot{Namespace: "payments", PodName: name, ContainerName: "app", ContainerID: "id-" + name, CapturedAt: now, Memory: memory}
	container.Memory.CPU = model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, ThrottlingKnown: true, Periods: 900, ThrottledPeriods: 800,
		DeltaKnown: true, PeriodsDelta: periods, ThrottledPeriodsDelta: throttled, ThrottledMicrosDelta: throttled * 80000}
	if limited {
		container.Context.CPU = api.CPUResources{LimitKnown: true, LimitMillis: 100}
	}
	p := pod("payments", name, memory)
	p.Containers = []api.ContainerSnapshot{container}
	return p
}

// The kind fixtures of ADR 0041 as a ranking: a busy Pod under a CPU limit is
// listed with its numbers, an idle one and one below the share are not, and
// the memory findings keep their places above it.
func TestBuildListsAThrottledPodWithItsNumbers(t *testing.T) {
	pods := append(paymentsPods(), throttledPod("busy", 50, 49, true), throttledPod("some", 50, 20, false), throttledPod("quiet", 50, 0, true), throttledPod("light", 50, 5, true))
	report := Build(pods, Options{Namespace: "payments", MinSeverity: explain.SeverityMedium, GroupBy: GroupByPod}, now).Report
	byName := map[string]Finding{}
	for _, finding := range report.Findings {
		byName[finding.Target.Name] = finding
	}
	busy, some := byName["busy"], byName["some"]
	if busy.Diagnosis != explain.DiagnosisCPUThrottled || busy.Severity != explain.SeverityHigh || busy.Numbers.CPUThrottledPercent == nil || *busy.Numbers.CPUThrottledPercent != 98 ||
		busy.Numbers.CPULimitMillis == nil || *busy.Numbers.CPULimitMillis != 100 || busy.Numbers.TotalBytes == nil {
		t.Fatalf("busy = %s/%s, numbers %+v", busy.Diagnosis, busy.Severity, busy.Numbers)
	}
	if !strings.Contains(strings.Join(busy.Reasons, "\n"), "CPU periods were throttled in the last interval") {
		t.Fatalf("busy reasons = %q", busy.Reasons)
	}
	if some.Diagnosis != explain.DiagnosisCPUThrottled || some.Severity != explain.SeverityMedium || *some.Numbers.CPUThrottledPercent != 40 || some.Numbers.CPULimitMillis != nil {
		t.Fatalf("some = %s/%s, numbers %+v; want medium, 40%% and no limit", some.Diagnosis, some.Severity, some.Numbers)
	}
	if _, listed := byName["quiet"]; listed {
		t.Fatal("an idle Pod under a CPU limit is listed")
	}
	if _, listed := byName["light"]; listed {
		t.Fatal("a Pod throttled in 10% of periods is listed")
	}
	if report.Findings[0].Diagnosis != explain.DiagnosisOOMRisk || busy.Rank != 2 || some.Rank <= busy.Rank {
		t.Fatalf("ranks: first %s, busy %d, some %d; want the OOM kill first, then the high-severity throttling", report.Findings[0].Diagnosis, busy.Rank, some.Rank)
	}
	// A memory finding carries no throttling numbers, and an unknown one is absent, not zero.
	encoded, _ := json.Marshal(report.Findings[0].Numbers)
	if strings.Contains(string(encoded), "cpu") {
		t.Fatalf("the OOM finding's numbers carry CPU values: %s", encoded)
	}
}
