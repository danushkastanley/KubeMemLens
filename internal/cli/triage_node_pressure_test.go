package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// nodeReader serves a Node list and, per Node, an analysis or an error. It
// records which analyses were asked for and with what limit.
type nodeReader struct {
	client.SnapshotReader
	nodes    []api.NodeSnapshotStatus
	nodesErr error
	analyses map[string]nodeanalysis.Analysis
	asked    []string
	limits   []int
}

func (r *nodeReader) Nodes(context.Context) ([]api.NodeSnapshotStatus, error) {
	return r.nodes, r.nodesErr
}

func (r *nodeReader) NodeAnalysis(_ context.Context, name string, _ nodeanalysis.Metric, limit int) (nodeanalysis.Analysis, error) {
	r.asked, r.limits = append(r.asked, name), append(r.limits, limit)
	analysis, ok := r.analyses[name]
	if !ok {
		return nodeanalysis.Analysis{}, errors.New("forbidden")
	}
	return analysis, nil
}

// statusOnly is a connection that can list Nodes and read no analysis.
type statusOnly struct {
	client.SnapshotReader
	nodes []api.NodeSnapshotStatus
}

func (r statusOnly) Nodes(context.Context) ([]api.NodeSnapshotStatus, error) { return r.nodes, nil }

func status(name string, stale bool, pressure ...nodeanalysis.PressureSummary) api.NodeSnapshotStatus {
	return api.NodeSnapshotStatus{NodeName: name, Stale: stale, Pressure: pressure}
}

func cpuAnalysis(contributors int) nodeanalysis.Analysis {
	value := func(v float64) *float64 { return &v }
	entry := nodeanalysis.ResourcePressure{Resource: nodeanalysis.CPUResource, Severity: nodeanalysis.Warning, SomeAvg10: 46.4, OrderedBy: nodeanalysis.OrderedByUse}
	for index := range contributors {
		entry.Contributors = append(entry.Contributors, nodeanalysis.PressureContributor{Namespace: "shop", Name: fmt.Sprintf("busy-%d", index), UID: "private-uid",
			UsePercent: value(float64(40 - index)), StalledSomeAvg10: value(24.5)})
	}
	return nodeanalysis.Analysis{Pressure: []nodeanalysis.ResourcePressure{entry}}
}

var (
	cpuWarning     = nodeanalysis.PressureSummary{Resource: nodeanalysis.CPUResource, Severity: nodeanalysis.Warning}
	memoryCritical = nodeanalysis.PressureSummary{Resource: nodeanalysis.MemoryResource, Severity: nodeanalysis.Critical}
)

// A namespace scope reads no Node and has no section. A Node scope reads
// only that Node; an all-namespaces scope reads every Node under pressure,
// critical first, and never a calm or stale one.
func TestTriageReadsNodePressureOnlyForNodeAndAllNamespaceScopes(t *testing.T) {
	build := func() *nodeReader {
		return &nodeReader{nodes: []api.NodeSnapshotStatus{status("calm", false), status("node-b", false, cpuWarning), status("node-a", false, cpuWarning),
			status("old", true, memoryCritical), status("node-z", false, memoryCritical)},
			analyses: map[string]nodeanalysis.Analysis{"node-a": cpuAnalysis(2), "node-b": cpuAnalysis(1), "node-z": cpuAnalysis(1)}}
	}
	reader := build()
	if section := nodePressureSection(context.Background(), reader, triage.Options{Namespace: "shop"}); section != nil || len(reader.asked) != 0 {
		t.Fatalf("a namespace scope got %+v after asking for %v", section, reader.asked)
	}
	reader = build()
	section := nodePressureSection(context.Background(), reader, triage.Options{Namespace: "shop", Node: "node-b"})
	if section == nil || len(section.Nodes) != 1 || section.Nodes[0].Node != "node-b" || !slices.Equal(reader.asked, []string{"node-b"}) || reader.limits[0] != triage.MaxPressureContributors {
		t.Fatalf("a Node scope got %+v after asking for %v with limits %v", section, reader.asked, reader.limits)
	}
	reader = build()
	section = nodePressureSection(context.Background(), reader, triage.Options{AllNamespaces: true})
	if got := nodeNames(section); !slices.Equal(reader.asked, []string{"node-z", "node-a", "node-b"}) || !slices.Equal(got, []string{"node-a", "node-b", "node-z"}) || section.NodesNotListed != 0 {
		t.Fatalf("all namespaces asked for %v and listed %v", reader.asked, got)
	}
	// A Node scope whose Node is calm, and a caller who may not list Nodes, have no section.
	reader = build()
	if section := nodePressureSection(context.Background(), reader, triage.Options{Node: "calm"}); section != nil || len(reader.asked) != 0 {
		t.Fatalf("a calm Node got %+v", section)
	}
	reader = build()
	reader.nodesErr = errors.New("forbidden")
	if section := nodePressureSection(context.Background(), reader, triage.Options{AllNamespaces: true}); section != nil || len(reader.asked) != 0 {
		t.Fatalf("a caller who may not list Nodes got %+v", section)
	}
}

func nodeNames(section *triage.NodePressure) []string {
	names := []string{}
	for _, node := range section.Nodes {
		names = append(names, node.Node)
	}
	return names
}

// At most ten Nodes are read, the critical ones first, and the rest are
// counted. A Node whose analysis cannot be read keeps its resource and
// severity from the status, with no numbers and no Pods.
func TestTriageNodePressureIsBoundedAndDegradesToTheStatus(t *testing.T) {
	reader := &nodeReader{analyses: map[string]nodeanalysis.Analysis{}}
	for index := range 14 {
		summary := cpuWarning
		if index >= 12 {
			summary = memoryCritical
		}
		reader.nodes = append(reader.nodes, status(fmt.Sprintf("node-%02d", index), false, summary))
	}
	section := nodePressureSection(context.Background(), reader, triage.Options{AllNamespaces: true})
	if len(reader.asked) != triage.MaxPressureNodes || section.NodesNotListed != 4 || len(section.Nodes) != triage.MaxPressureNodes ||
		!slices.Equal(reader.asked[:3], []string{"node-12", "node-13", "node-00"}) || section.Nodes[0].Node != "node-12" {
		t.Fatalf("asked for %v, listed %v, not listed %d", reader.asked, nodeNames(section), section.NodesNotListed)
	}
	first := section.Nodes[0].Resources
	if len(first) != 1 || first[0].Resource != "memory" || first[0].Severity != "critical" || first[0].SomeAvg10 != nil || len(first[0].Contributors) != 0 || section.Caveat != "" {
		t.Fatalf("a Node whose analysis was refused = %+v, caveat %q", first, section.Caveat)
	}
	plain := nodePressureSection(context.Background(), statusOnly{nodes: []api.NodeSnapshotStatus{status("node-a", false, cpuWarning)}}, triage.Options{AllNamespaces: true})
	if plain == nil || plain.Nodes[0].Resources[0].Resource != "cpu" || plain.Nodes[0].Resources[0].SomeAvg10 != nil {
		t.Fatalf("a connection with no analysis read = %+v", plain)
	}
}

func TestTriageTextPrintsNodePressureApartFromTheFindings(t *testing.T) {
	reader := &nodeReader{nodes: []api.NodeSnapshotStatus{status("node-a", false, cpuWarning), status("node-b", false, memoryCritical)},
		analyses: map[string]nodeanalysis.Analysis{"node-a": cpuAnalysis(7)}}
	section := nodePressureSection(context.Background(), reader, triage.Options{AllNamespaces: true})
	section.NodesNotListed = 3
	var out bytes.Buffer
	printNodePressure(&out, section)
	text := out.String()
	for _, want := range []string{
		"Nodes under pressure (not ranked; PSI is the share of time tasks waited):",
		"  node-b: memory critical\n",
		"  node-a: cpu warning, some avg10 46.4%\n",
		"    shop/busy-0: uses 40.0%, stalled 24.5%\n",
		"    shop/busy-4: uses 36.0%, stalled 24.5%\n",
		"    More Pods are not listed; see: kubectl memlens explain node node-a\n",
		"  3 more Nodes under pressure are not listed.\n",
		"That does not show which Pod caused the pressure.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "busy-5") || strings.Contains(text, "private-uid") || strings.Index(text, "node-b") > strings.Index(text, "node-a") {
		t.Fatalf("unexpected text:\n%s", text)
	}
	out.Reset()
	printNodePressure(&out, nil)
	if out.Len() != 0 {
		t.Fatalf("no section printed %q", out.String())
	}
}

// The whole text report carries the section, after the coverage line.
func TestTriageTextReportIncludesTheNodePressureSection(t *testing.T) {
	report := triage.Report{Findings: []triage.Finding{}, NodePressure: triage.BuildNodePressure([]triage.NodePressureInput{{Node: "node-a", Summary: []nodeanalysis.PressureSummary{cpuWarning}}}, 0)}
	var out bytes.Buffer
	if err := printTriage(&out, output.Document{}, report, time.Now()); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if coverage, section := strings.Index(text, "Coverage:"), strings.Index(text, "  node-a: cpu warning\n"); coverage < 0 || section < coverage {
		t.Fatalf("the report does not carry the section after its coverage line:\n%s", text)
	}
}
