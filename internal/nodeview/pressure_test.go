package nodeview

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
)

func TestNodeViewPrintsEachPressuredResourceAndItsContributors(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	value := func(v float64) *float64 { return &v }
	analysis := nodeanalysis.Analysis{NodeName: "node-a", EvaluatedAt: now, Severity: nodeanalysis.Critical, Confidence: nodeanalysis.Medium, ContributorAccess: nodeanalysis.ClusterPods,
		Pressure: []nodeanalysis.ResourcePressure{
			{Resource: nodeanalysis.CPUResource, Severity: nodeanalysis.Warning, Source: capability.Cgroup, CapturedAt: now, SomeAvg10: 42.5, OrderedBy: nodeanalysis.OrderedByUse,
				UseFormula: "cpu formula", CoveredUsePercent: value(93.25), Truncated: true,
				Contributors: []nodeanalysis.PressureContributor{{Namespace: "shop", Name: "busy", UsePercent: value(70.04), StalledSomeAvg10: value(1.5)}, {Namespace: "shop", Name: "waiting", UsePercent: value(23.21)}}},
			{Resource: nodeanalysis.IOResource, Severity: nodeanalysis.Critical, Source: capability.Cgroup, CapturedAt: now, SomeAvg10: 30, FullAvg10: value(12), FullAvg60: value(3), OrderedBy: nodeanalysis.OrderedByStall,
				Contributors: []nodeanalysis.PressureContributor{{Namespace: "data", Name: "writer", StalledSomeAvg10: value(50), StalledFullAvg10: value(45)}}},
			{Resource: nodeanalysis.MemoryResource, Severity: nodeanalysis.Warning, Source: "kubelet-summary", CapturedAt: now, SomeAvg10: 11, FullAvg10: value(0), FullAvg60: value(0)}}}
	text := strings.Join(Lines(api.NodeEvidence{Analysis: analysis}, now, 200), "\n")
	for _, want := range []string{
		"cpu: warning; some avg10 42.50%; source cgroup;",
		"Pods by use; the listed Pods cover 93.2% of mapped use:",
		"Use: cpu formula",
		"1. shop/busy: uses 70.0%; stalled some avg10 1.50%\n",
		"2. shop/waiting: uses 23.2%; stalled some avg10 not known\n",
		"List limited to 2 Pods.",
		"io: critical; some avg10 30.00%; full avg10 12.00%; full avg60 3.00%; source cgroup;",
		"Pods by stall:",
		"1. data/writer: uses not known; stalled some avg10 50.00%; full avg10 45.00%",
		"memory: warning; some avg10 11.00%; full avg10 0.00%; full avg60 0.00%; source kubelet-summary;",
		"No mapped Pod used or stalled on memory.",
		"That does not show which Pod caused it.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Count(text, "cpu: warning") != 1 || strings.Contains(text, "need permission") {
		t.Fatalf("unexpected lines:\n%s", text)
	}

	// A reader with Node access only is told why no Pods are listed, and is
	// not shown the sentence about Pods.
	analysis.ContributorAccess = nodeanalysis.NodeOnly
	for index := range analysis.Pressure {
		analysis.Pressure[index].Contributors, analysis.Pressure[index].CoveredUsePercent, analysis.Pressure[index].Truncated = nil, nil, false
	}
	text = strings.Join(Lines(api.NodeEvidence{Analysis: analysis}, now, 200), "\n")
	if !strings.Contains(text, "Contributors need permission to list Pods in every namespace.") || strings.Contains(text, "caused it") || strings.Contains(text, "No mapped Pod") || !strings.Contains(text, "io: critical") {
		t.Fatalf("node-only view:\n%s", text)
	}
	// A Node under no pressure prints no such section.
	analysis.Pressure = nil
	if text = strings.Join(Lines(api.NodeEvidence{Analysis: analysis}, now, 200), "\n"); strings.Contains(text, "Node under pressure") {
		t.Fatalf("a calm Node printed the section:\n%s", text)
	}
}

// The CPU and I/O numbers of a ranking row are printed only when the list is
// ranked by one of them, so the memory rankings read as they always have.
func TestRankingRowsShowCPUAndIOOnlyWhenRankedByThem(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	value := func(v float64) *float64 { return &v }
	used := uint64(7_250_000)
	rows := []nodeanalysis.Contributor{{Namespace: "shop", Kind: "Pod", Name: "busy", CPUUsageMicros: &used, CPUSomeAvg10: value(9), IOFullAvg10: value(3)}}
	view := func(metric nodeanalysis.Metric) string {
		analysis := nodeanalysis.Analysis{NodeName: "node-a", EvaluatedAt: now, Rankings: &nodeanalysis.Rankings{Metric: metric, Pods: rows, Limit: 20}}
		return strings.Join(Lines(api.NodeEvidence{Analysis: analysis}, now, 200), "\n")
	}
	for _, metric := range []nodeanalysis.Metric{nodeanalysis.CPU, nodeanalysis.IO} {
		text := view(metric)
		if !strings.Contains(text, "CPU time in the last scan 7250 ms; CPU some avg10 9.00%") || !strings.Contains(text, "I/O some avg10 not known; I/O full avg10 3.00%") {
			t.Fatalf("rank %s:\n%s", metric, text)
		}
	}
	if text := view(nodeanalysis.Total); strings.Contains(text, "CPU time") || strings.Contains(text, "I/O some") {
		t.Fatalf("rank total printed CPU or I/O:\n%s", text)
	}
}
