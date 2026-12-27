package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

func throttledSnapshot(throttled uint64) api.PodSnapshot {
	at := time.Unix(1_800_000_000, 0).UTC()
	memory := model.MemoryBreakdown{TotalBytes: 50 << 20, AnonBytes: 10 << 20, FileBytes: 10 << 20}
	container := api.ContainerSnapshot{Namespace: "shop", PodName: "api", PodUID: "uid", ContainerName: "worker", ContainerID: "id", CapturedAt: at, Memory: memory,
		Context: api.ContainerContext{CPU: api.CPUResources{LimitKnown: true, LimitMillis: 100}}}
	container.Memory.CPU = model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, ThrottlingKnown: true, Periods: 1000, ThrottledPeriods: 100,
		DeltaKnown: true, PeriodsDelta: 50, ThrottledPeriodsDelta: throttled, ThrottledMicrosDelta: throttled * 80000}
	return api.PodSnapshot{Namespace: "shop", PodName: "api", PodUID: "uid", CapturedAt: at, Memory: memory, Containers: []api.ContainerSnapshot{container}}
}

// The explanation document carries the throttling as typed values, and leaves
// the object out for a Pod that is not throttled.
func TestTheExplanationDocumentCarriesTypedThrottlingEvidence(t *testing.T) {
	pod := throttledSnapshot(49)
	encoded, err := json.Marshal(podExplanationDocumentAt(pod, pod.CapturedAt).Finding)
	if err != nil {
		t.Fatal(err)
	}
	var finding struct {
		Diagnosis     string
		Severity      string
		CPUThrottling map[string]any `json:"cpuThrottling"`
	}
	if err := json.Unmarshal(encoded, &finding); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"container": "worker", "throttledPercent": 98.0, "periods": 50.0, "throttledPeriods": 49.0, "throttledMillis": 3920.0,
		"throttledPercentSinceStart": 10.0, "quotaMicros": 10000.0, "periodMicros": 100000.0, "limitMillis": 100.0}
	if finding.Diagnosis != "cpu-throttled" || finding.Severity != "high" || len(finding.CPUThrottling) != len(want) {
		t.Fatalf("finding = %s/%s, cpuThrottling %v", finding.Diagnosis, finding.Severity, finding.CPUThrottling)
	}
	for key, value := range want {
		if finding.CPUThrottling[key] != value {
			t.Errorf("cpuThrottling.%s = %v, want %v", key, finding.CPUThrottling[key], value)
		}
	}
	quiet := throttledSnapshot(0)
	if body, _ := json.Marshal(podExplanationDocumentAt(quiet, quiet.CapturedAt).Finding); strings.Contains(string(body), "cpuThrottling") {
		t.Fatalf("a Pod that is not throttled carries the object: %s", body)
	}
}

func TestTriageTextShowsTheThrottledShareAndLimit(t *testing.T) {
	pod := throttledSnapshot(49)
	report := triage.Build([]api.PodSnapshot{pod}, triage.Options{Namespace: "shop", MinSeverity: explain.SeverityMedium, GroupBy: triage.GroupByPod}, pod.CapturedAt).Report
	if len(report.Findings) != 1 {
		t.Fatalf("findings = %d", len(report.Findings))
	}
	if cell := triageNumbersCell(report.Findings[0]); !strings.Contains(cell, "throttled=98%") || !strings.Contains(cell, "cpuLimit=100m") {
		t.Fatalf("numbers cell = %q", cell)
	}
}
