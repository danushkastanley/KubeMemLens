package triage

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
)

func TestBuildNodePressure(t *testing.T) {
	value := func(v float64) *float64 { return &v }
	many := nodeanalysis.ResourcePressure{Resource: nodeanalysis.MemoryResource, Severity: nodeanalysis.Critical, SomeAvg10: 30, FullAvg10: value(12), FullAvg60: value(2), OrderedBy: nodeanalysis.OrderedByUse}
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		many.Contributors = append(many.Contributors, nodeanalysis.PressureContributor{Namespace: "shop", Name: name, UID: "uid-" + name, UsePercent: value(10), StalledSomeAvg10: value(3), StalledFullAvg10: value(1)})
	}
	io := nodeanalysis.ResourcePressure{Resource: nodeanalysis.IOResource, Severity: nodeanalysis.Warning, SomeAvg10: 20, FullAvg10: value(0), Truncated: true, OrderedBy: nodeanalysis.OrderedByStall,
		Contributors: []nodeanalysis.PressureContributor{{Namespace: "data", Name: "writer", StalledSomeAvg10: value(50)}}}
	bare := nodeanalysis.ResourcePressure{Resource: nodeanalysis.CPUResource, Severity: nodeanalysis.Warning, SomeAvg10: 15, OrderedBy: nodeanalysis.OrderedByUse}
	summary := []nodeanalysis.PressureSummary{{Resource: nodeanalysis.CPUResource, Severity: nodeanalysis.Warning}}

	section := BuildNodePressure([]NodePressureInput{
		{Node: "node-b", Summary: summary, Analysis: &nodeanalysis.Analysis{Pressure: []nodeanalysis.ResourcePressure{io, bare}}},
		{Node: "node-c", Summary: summary},
		{Node: "recovered", Summary: summary, Analysis: &nodeanalysis.Analysis{}},
		{Node: "node-a", Summary: summary, Analysis: &nodeanalysis.Analysis{Pressure: []nodeanalysis.ResourcePressure{many}}},
	}, 2)
	if len(section.Nodes) != 3 || section.Nodes[0].Node != "node-a" || section.Nodes[1].Node != "node-b" || section.Nodes[2].Node != "node-c" || section.NodesNotListed != 2 ||
		section.Caveat != "contribution-is-correlation" {
		t.Fatalf("section = %+v", section)
	}
	memory := section.Nodes[0].Resources[0]
	if memory.Resource != "memory" || memory.Severity != "critical" || *memory.SomeAvg10 != 30 || *memory.FullAvg10 != 12 || memory.OrderedBy != "use" ||
		len(memory.Contributors) != MaxPressureContributors || !memory.ContributorsTruncated || memory.Contributors[4].Name != "e" ||
		*memory.Contributors[0].UsePercent != 10 || *memory.Contributors[0].StalledSomeAvg10 != 3 || *memory.Contributors[0].StalledFullAvg10 != 1 {
		t.Fatalf("memory = %+v", memory)
	}
	nodeB := section.Nodes[1].Resources
	if len(nodeB) != 2 || nodeB[0].Resource != "io" || !nodeB[0].ContributorsTruncated || nodeB[0].OrderedBy != "stall" || nodeB[0].Contributors[0].UsePercent != nil ||
		nodeB[1].Resource != "cpu" || nodeB[1].FullAvg10 != nil || nodeB[1].OrderedBy != "" || nodeB[1].ContributorsTruncated || len(nodeB[1].Contributors) != 0 {
		t.Fatalf("node-b = %+v", nodeB)
	}
	if only := section.Nodes[2].Resources; len(only) != 1 || only[0].Resource != "cpu" || only[0].Severity != "warning" || only[0].SomeAvg10 != nil {
		t.Fatalf("a Node known from its status only = %+v", only)
	}
	// No Pod UID leaves node analysis for the triage document.
	if body, _ := json.Marshal(section); strings.Contains(string(body), "uid-") {
		t.Fatalf("the section carries a Pod UID: %s", body)
	}

	if BuildNodePressure(nil, 0) != nil || BuildNodePressure([]NodePressureInput{{Node: "recovered", Analysis: &nodeanalysis.Analysis{}}}, 0) != nil {
		t.Fatal("a scope with no Node under pressure has a section")
	}
	if counted := BuildNodePressure(nil, 3); counted == nil || len(counted.Nodes) != 0 || counted.NodesNotListed != 3 || counted.Caveat != "" {
		t.Fatalf("Nodes not listed only = %+v", counted)
	}
	// Without contributors the caveat about them is not shown.
	if quiet := BuildNodePressure([]NodePressureInput{{Node: "n", Analysis: &nodeanalysis.Analysis{Pressure: []nodeanalysis.ResourcePressure{bare}}}}, 0); quiet.Caveat != "" {
		t.Fatalf("caveat with no contributor: %q", quiet.Caveat)
	}
}
