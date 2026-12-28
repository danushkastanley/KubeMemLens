package incident

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
)

func pressuredNodeFixture(t *testing.T) NodeBundle {
	t.Helper()
	b := nodeFixture(t)
	value := func(v float64) *float64 { return &v }
	at := b.Evidence.Analysis.EvaluatedAt
	b.Evidence.Analysis.Severity = nodeanalysis.Critical
	b.Evidence.Analysis.Caveats = append(b.Evidence.Analysis.Caveats, nodeanalysis.ContributionIsCorrelation)
	b.Evidence.Analysis.Signals = append(b.Evidence.Analysis.Signals,
		nodeanalysis.Signal{Code: "node-cpu-some-stall-10s", Source: capability.Cgroup, CapturedAt: at, Severity: nodeanalysis.Warning, Value: value(40), Unit: "percent"},
		nodeanalysis.Signal{Code: "node-io-full-stall-10s", Source: capability.Cgroup, CapturedAt: at, Severity: nodeanalysis.Critical, Value: value(12), Unit: "percent"},
		nodeanalysis.Signal{Code: "node-some-stall-10s", Source: capability.Cgroup, CapturedAt: at, Severity: nodeanalysis.Warning, Value: value(11), Unit: "percent"})
	b.Evidence.Analysis.Pressure = []nodeanalysis.ResourcePressure{
		{Resource: nodeanalysis.CPUResource, Severity: nodeanalysis.Warning, Source: capability.Cgroup, CapturedAt: at, SomeAvg10: 40, OrderedBy: nodeanalysis.OrderedByUse, UseFormula: "formula", CoveredUsePercent: value(90),
			Contributors: []nodeanalysis.PressureContributor{{Namespace: "private-namespace", Name: "private-pod", UID: "private-pod-uid", UsePercent: value(60), StalledSomeAvg10: value(5)},
				{Namespace: "private-other", Name: "private-second", UID: "private-second-uid", UsePercent: value(30)}}},
		{Resource: nodeanalysis.IOResource, Severity: nodeanalysis.Critical, Source: capability.Cgroup, CapturedAt: at, SomeAvg10: 30, FullAvg10: value(12), FullAvg60: value(1), OrderedBy: nodeanalysis.OrderedByStall,
			Contributors: []nodeanalysis.PressureContributor{{Namespace: "private-namespace", Name: "private-pod", UID: "private-pod-uid", StalledSomeAvg10: value(50), StalledFullAvg10: value(45)}}}}
	if err := ValidateNode(b); err != nil {
		t.Fatalf("a Node incident with resource pressure was refused: %v", err)
	}
	return b
}

// A redacted Node incident keeps the pressure and its numbers and none of
// the Pod identities in the contributor lists.
func TestNodeIncidentRedactsPressureContributors(t *testing.T) {
	b := pressuredNodeFixture(t)
	redacted, err := NewNode(b.Evidence, b.History, b.ToolVersion, b.CapturedAt, false)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(redacted)
	for _, private := range []string{"private-pod", "private-namespace", "private-other", "private-second", "private-pod-uid"} {
		if bytes.Contains(body, []byte(private)) {
			t.Fatalf("a redacted Node incident kept %q", private)
		}
	}
	cpu, io := redacted.Evidence.Analysis.Pressure[0], redacted.Evidence.Analysis.Pressure[1]
	if len(cpu.Contributors) != 2 || cpu.Contributors[0].Name != "pod-1" || cpu.Contributors[1].Name != "pod-2" || cpu.Contributors[0].Namespace == cpu.Contributors[1].Namespace ||
		*cpu.Contributors[0].UsePercent != 60 || *cpu.Contributors[0].StalledSomeAvg10 != 5 || cpu.SomeAvg10 != 40 {
		t.Fatalf("redacted CPU pressure = %+v", cpu)
	}
	// The same namespace keeps one alias across the document.
	if io.Contributors[0].Namespace != cpu.Contributors[0].Namespace || io.Contributors[0].Name != "pod-1" || !strings.HasPrefix(io.Contributors[0].Namespace, "namespace-") {
		t.Fatalf("redacted I/O contributor = %+v against %+v", io.Contributors[0], cpu.Contributors[0])
	}
	if err := ValidateNode(redacted); err != nil {
		t.Fatalf("the redacted incident does not validate: %v", err)
	}
	raw, err := NewNode(b.Evidence, b.History, b.ToolVersion, b.CapturedAt, true)
	if err != nil || raw.Evidence.Analysis.Pressure[0].Contributors[0].Name != "private-pod" {
		t.Fatalf("an unredacted capture changed its contributors: %v", err)
	}
	if b.Evidence.Analysis.Pressure[0].Contributors[0].Name != "private-pod" {
		t.Fatal("redaction modified the caller's evidence")
	}
}

func TestNodeValidationRefusesInvalidPressure(t *testing.T) {
	value := func(v float64) *float64 { return &v }
	for name, edit := range map[string]func(*nodeanalysis.Analysis){
		"an unknown resource": func(a *nodeanalysis.Analysis) { a.Pressure[0].Resource = "gpu" },
		"a resource listed twice": func(a *nodeanalysis.Analysis) {
			a.Pressure[1].Resource, a.Pressure[1].FullAvg10, a.Pressure[1].FullAvg60 = "cpu", nil, nil
		},
		"a normal severity":            func(a *nodeanalysis.Analysis) { a.Pressure[0].Severity = nodeanalysis.Normal },
		"CPU from the kubelet":         func(a *nodeanalysis.Analysis) { a.Pressure[0].Source = "kubelet-summary" },
		"an unknown source":            func(a *nodeanalysis.Analysis) { a.Pressure[1].Source = "guess" },
		"no capture time":              func(a *nodeanalysis.Analysis) { a.Pressure[0].CapturedAt = time.Time{} },
		"a capture time in the future": func(a *nodeanalysis.Analysis) { a.Pressure[0].CapturedAt = a.EvaluatedAt.AddDate(0, 0, 1) },
		"some over 100":                func(a *nodeanalysis.Analysis) { a.Pressure[0].SomeAvg10 = 101 },
		"a full average for CPU":       func(a *nodeanalysis.Analysis) { a.Pressure[0].FullAvg10, a.Pressure[0].FullAvg60 = value(1), value(1) },
		"no full average for I/O":      func(a *nodeanalysis.Analysis) { a.Pressure[1].FullAvg10, a.Pressure[1].FullAvg60 = nil, nil },
		"one full average of two":      func(a *nodeanalysis.Analysis) { a.Pressure[1].FullAvg60 = nil },
		"a full average over 100":      func(a *nodeanalysis.Analysis) { a.Pressure[1].FullAvg10 = value(250) },
		"a covered share over 100":     func(a *nodeanalysis.Analysis) { a.Pressure[0].CoveredUsePercent = value(100.5) },
		"an unknown order":             func(a *nodeanalysis.Analysis) { a.Pressure[0].OrderedBy = "score" },
		"a use share below zero":       func(a *nodeanalysis.Analysis) { a.Pressure[0].Contributors[0].UsePercent = value(-1) },
		"a stall over 100":             func(a *nodeanalysis.Analysis) { a.Pressure[1].Contributors[0].StalledFullAvg10 = value(101) },
		"a contributor with no name":   func(a *nodeanalysis.Analysis) { a.Pressure[0].Contributors[0].Name = "" },
		"a contributor listed twice":   func(a *nodeanalysis.Analysis) { a.Pressure[0].Contributors[1] = a.Pressure[0].Contributors[0] },
		"contributors for a Node reader": func(a *nodeanalysis.Analysis) {
			a.ContributorAccess, a.Coverage, a.Rankings, a.ObservedPodCharge = nodeanalysis.NodeOnly, nil, nil, nil
			dropOOMSignal(a)
		},
		"a CPU signal from the kubelet":   func(a *nodeanalysis.Analysis) { signal(a, "node-cpu-some-stall-10s").Source = "kubelet-summary" },
		"an I/O signal with no value":     func(a *nodeanalysis.Analysis) { signal(a, "node-io-full-stall-10s").Value = nil },
		"a normal CPU signal":             func(a *nodeanalysis.Analysis) { signal(a, "node-cpu-some-stall-10s").Severity = nodeanalysis.Normal },
		"a memory signal from elsewhere":  func(a *nodeanalysis.Analysis) { signal(a, "node-some-stall-10s").Source = "guess" },
		"an unknown pressure signal code": func(a *nodeanalysis.Analysis) { signal(a, "node-cpu-some-stall-10s").Code = "node-gpu-stall" },
	} {
		b := pressuredNodeFixture(t)
		edit(&b.Evidence.Analysis)
		if err := ValidateNode(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A reader with Node access only may keep the pressure itself.
	b := pressuredNodeFixture(t)
	a := &b.Evidence.Analysis
	a.ContributorAccess, a.Coverage, a.Rankings, a.ObservedPodCharge = nodeanalysis.NodeOnly, nil, nil, nil
	dropOOMSignal(a)
	for index := range a.Pressure {
		a.Pressure[index].Contributors, a.Pressure[index].CoveredUsePercent = nil, nil
	}
	if err := ValidateNode(b); err != nil {
		t.Fatalf("Node-only pressure was refused: %v", err)
	}
	// A redacted incident may not carry a Pod's name in a contributor list.
	redacted, err := NewNode(pressuredNodeFixture(t).Evidence, nil, "test", b.CapturedAt, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*nodeanalysis.PressureContributor){
		"a real name":      func(c *nodeanalysis.PressureContributor) { c.Name = "checkout" },
		"a real namespace": func(c *nodeanalysis.PressureContributor) { c.Namespace = "shop" },
		"a UID":            func(c *nodeanalysis.PressureContributor) { c.UID = "uid" },
		"a workload alias": func(c *nodeanalysis.PressureContributor) { c.Name = "workload-1" },
	} {
		copied := redacted
		copied.Evidence.Analysis.Pressure = append([]nodeanalysis.ResourcePressure(nil), redacted.Evidence.Analysis.Pressure...)
		copied.Evidence.Analysis.Pressure[0].Contributors = append([]nodeanalysis.PressureContributor(nil), redacted.Evidence.Analysis.Pressure[0].Contributors...)
		edit(&copied.Evidence.Analysis.Pressure[0].Contributors[0])
		if err := ValidateNode(copied); err == nil {
			t.Errorf("a redacted incident with %s in a contributor was accepted", name)
		}
	}
}

func signal(a *nodeanalysis.Analysis, code string) *nodeanalysis.Signal {
	for index := range a.Signals {
		if a.Signals[index].Code == code {
			return &a.Signals[index]
		}
	}
	panic("no signal " + code)
}

func dropOOMSignal(a *nodeanalysis.Analysis) {
	kept := a.Signals[:0]
	for _, s := range a.Signals {
		if s.Code != "observed-pod-oom-kills" {
			kept = append(kept, s)
		}
	}
	a.Signals = kept
}

// A capture ranked by cpu or io is accepted, with each row's CPU and I/O
// averages held to percentages.
func TestNodeValidationAcceptsCPUAndIORankings(t *testing.T) {
	value := func(v float64) *float64 { return &v }
	for _, metric := range []nodeanalysis.Metric{nodeanalysis.CPU, nodeanalysis.IO} {
		b := nodeFixture(t)
		b.Evidence.Analysis.Rankings.Metric = metric
		row := &b.Evidence.Analysis.Rankings.Pods[0]
		row.CPUSomeAvg10, row.IOSomeAvg10, row.IOFullAvg10 = value(9), value(30), value(3)
		if err := ValidateNode(b); err != nil {
			t.Fatalf("a capture ranked by %s was refused: %v", metric, err)
		}
		for name, edit := range map[string]func(){
			"CPU some":   func() { row.CPUSomeAvg10 = value(101) },
			"I/O some":   func() { row.IOSomeAvg10 = value(-1) },
			"I/O full":   func() { row.IOFullAvg10 = value(250) },
			"the metric": func() { b.Evidence.Analysis.Rankings.Metric = "gpu" },
		} {
			row.CPUSomeAvg10, row.IOSomeAvg10, row.IOFullAvg10 = value(9), value(30), value(3)
			b.Evidence.Analysis.Rankings.Metric = metric
			edit()
			if err := ValidateNode(b); err == nil {
				t.Errorf("rank %s: an invalid %s was accepted", metric, name)
			}
		}
	}
}

// A Node incident that carries resource pressure can be read back. The wire
// reader bounds every array by its field name, and an array it has no bound
// for is refused, so the pressure list and its contributors each need one.
func TestNodeIncidentWithPressureReadsBackFromItsFile(t *testing.T) {
	redacted := pressuredNodeFixture(t)
	redactNode(&redacted)
	for name, bundle := range map[string]NodeBundle{"as captured": pressuredNodeFixture(t), "redacted": redacted} {
		data, err := json.Marshal(bundle)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := decodeNode(data)
		if err != nil {
			t.Fatalf("%s: a Node incident with resource pressure could not be read back: %v", name, err)
		}
		if len(decoded.Evidence.Analysis.Pressure) != 2 || len(decoded.Evidence.Analysis.Pressure[0].Contributors) != 2 {
			t.Fatalf("%s: pressure read back as %+v", name, decoded.Evidence.Analysis.Pressure)
		}
	}
	// The bounds hold: a fourth resource and a 101st contributor are refused.
	b := pressuredNodeFixture(t)
	b.Evidence.Analysis.Pressure = append(b.Evidence.Analysis.Pressure, b.Evidence.Analysis.Pressure[0], b.Evidence.Analysis.Pressure[0])
	if data, _ := json.Marshal(b); true {
		if _, err := decodeNode(data); err == nil || !strings.Contains(err.Error(), "pressure array limit exceeded") {
			t.Fatalf("four pressure entries gave %v", err)
		}
	}
	b = pressuredNodeFixture(t)
	for len(b.Evidence.Analysis.Pressure[0].Contributors) <= nodeanalysis.MaxContributors {
		b.Evidence.Analysis.Pressure[0].Contributors = append(b.Evidence.Analysis.Pressure[0].Contributors, b.Evidence.Analysis.Pressure[0].Contributors[0])
	}
	if data, _ := json.Marshal(b); true {
		if _, err := decodeNode(data); err == nil || !strings.Contains(err.Error(), "contributors array limit exceeded") {
			t.Fatalf("101 contributors gave %v", err)
		}
	}
}
