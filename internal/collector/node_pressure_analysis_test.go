package collector

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
)

func psi(some10, full10, full60 float64) model.PSIReading {
	return model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: some10}, Full: model.PSIWindow{Avg10: full10, Avg60: full60}}
}

// On a default install there is no node context component: node analysis
// answers from the pressure the Node's agent posted with its snapshot, and
// lists contributors from that snapshot's containers (ADR 0042).
func TestNodeAnalysisAnswersFromTheAgentsPressure(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := NewStore()
	store.now = func() time.Time { return now }
	if err := store.ReconcileNodeIdentities(map[string]string{"node-a": "uid-a"}, now); err != nil {
		t.Fatal(err)
	}
	container := func(pod string, usage uint64, cpuSome float64) api.ContainerSnapshot {
		return api.ContainerSnapshot{ContainerID: "id-" + pod, Namespace: "shop", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", NodeName: "node-a",
			Memory: model.MemoryBreakdown{TotalBytes: 1 << 20, AnonBytes: 1 << 20, PressureKnown: true, PSISomeAvg10: 3, PSIFullAvg10: 1,
				CPU:         model.CPU{Known: true, UsageKnown: true, ThrottlingKnown: true, UsageMicros: usage},
				CPUPressure: psi(cpuSome, 0, 0), IOPressure: psi(7, 6, 0)}}
	}
	post := func(at time.Time, pressure model.NodePressure, busy, quiet uint64) {
		t.Helper()
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: at, NodePressure: pressure,
			Environment: api.NodeEnvironment{CgroupVersion: "v2", WorkloadContextAvailable: true},
			Containers:  []api.ContainerSnapshot{container("busy", busy, 60), container("quiet", quiet, 2)}}
		if _, err := store.ReplaceAuthenticatedNodeSnapshot(snapshot, "uid-a"); err != nil {
			t.Fatal(err)
		}
	}
	unread := model.PSIReading{State: model.IOUnreported}
	post(now, model.NodePressure{Memory: psi(0, 0, 0), CPU: psi(1, 0, 0), IO: unread}, 1000, 1000)
	calm, found, err := store.AnalyseNode("node-a", nodeanalysis.ClusterPods, nil, "", nodeanalysis.DefaultContributors, now)
	if quiet := store.ListNodes(now, time.Minute); len(quiet) != 1 || quiet[0].Pressure != nil {
		t.Fatalf("a calm Node's status names pressure: %+v", quiet)
	}
	if err != nil || !found || calm.Severity != nodeanalysis.Normal || len(calm.Pressure) != 0 {
		t.Fatalf("a calm Node: found=%t, err=%v, severity %s, pressure %+v", found, err, calm.Severity, calm.Pressure)
	}

	// A memory.pressure the agent could not read is not a reading of zero:
	// the Node is not called normal on the strength of it.
	now = now.Add(5 * time.Second)
	post(now, model.NodePressure{Memory: unread, CPU: psi(1, 0, 0), IO: unread}, 1000, 1000)
	if blind, _, err := store.AnalyseNode("node-a", nodeanalysis.ClusterPods, nil, "", nodeanalysis.DefaultContributors, now); err != nil || blind.Severity != nodeanalysis.Unknown || len(blind.Signals) != 0 {
		t.Fatalf("with memory pressure unread: severity %s, signals %+v (%v)", blind.Severity, blind.Signals, err)
	}

	now = now.Add(5 * time.Second)
	post(now, model.NodePressure{Memory: psi(0, 0, 0), CPU: psi(45, 0, 0), IO: psi(0, 2, 0)}, 1000+9000, 1000+1000)
	a, found, err := store.AnalyseNode("node-a", nodeanalysis.ClusterPods, nil, "", nodeanalysis.DefaultContributors, now)
	if err != nil || !found {
		t.Fatalf("found=%t, err=%v", found, err)
	}
	if a.Severity != nodeanalysis.Warning || a.Confidence != nodeanalysis.Medium || len(a.Pressure) != 2 {
		t.Fatalf("severity %s, confidence %s, pressure %+v", a.Severity, a.Confidence, a.Pressure)
	}
	// The Node's status names the resources and nothing else; a stale
	// snapshot's status names none.
	statuses := store.ListNodes(now, time.Minute)
	if len(statuses) != 1 || len(statuses[0].Pressure) != 2 || statuses[0].Pressure[0] != (nodeanalysis.PressureSummary{Resource: nodeanalysis.CPUResource, Severity: nodeanalysis.Warning}) ||
		statuses[0].Pressure[1] != (nodeanalysis.PressureSummary{Resource: nodeanalysis.IOResource, Severity: nodeanalysis.Warning}) {
		t.Fatalf("Node status = %+v", statuses)
	}
	if old := store.ListNodes(now.Add(5*time.Minute), time.Minute); len(old) != 1 || !old[0].Stale || old[0].Pressure != nil {
		t.Fatalf("stale Node status = %+v", old)
	}
	cpu, io := a.Pressure[0], a.Pressure[1]
	if cpu.Resource != nodeanalysis.CPUResource || cpu.SomeAvg10 != 45 || cpu.Source != capability.Cgroup || !cpu.CapturedAt.Equal(now) || cpu.OrderedBy != nodeanalysis.OrderedByUse ||
		len(cpu.Contributors) != 2 || cpu.Contributors[0].Name != "busy" || *cpu.Contributors[0].UsePercent != 90 || *cpu.Contributors[0].StalledSomeAvg10 != 60 || *cpu.Contributors[1].UsePercent != 10 {
		t.Fatalf("CPU pressure = %+v", cpu)
	}
	if io.Resource != nodeanalysis.IOResource || *io.FullAvg10 != 2 || io.OrderedBy != nodeanalysis.OrderedByStall || len(io.Contributors) != 2 || *io.Contributors[0].StalledSomeAvg10 != 7 || *io.Contributors[0].StalledFullAvg10 != 6 {
		t.Fatalf("I/O pressure = %+v", io)
	}

	// A reader who may not list every Pod sees the Node's pressure only.
	nodeOnly, _, err := store.AnalyseNode("node-a", nodeanalysis.NodeOnly, nil, "", nodeanalysis.DefaultContributors, now)
	if err != nil || len(nodeOnly.Pressure) != 2 || len(nodeOnly.Pressure[0].Contributors) != 0 || nodeOnly.Rankings != nil || nodeOnly.Severity != nodeanalysis.Warning {
		t.Fatalf("node-only: %+v (%v)", nodeOnly.Pressure, err)
	}
	// Once the snapshot is older than a scan or two, its pressure is not current.
	stale, _, err := store.AnalyseNode("node-a", nodeanalysis.NodeOnly, nil, "", nodeanalysis.DefaultContributors, now.Add(2*time.Minute))
	if err != nil || len(stale.Pressure) != 0 || stale.Severity != nodeanalysis.Unknown {
		t.Fatalf("stale: %+v, severity %s (%v)", stale.Pressure, stale.Severity, err)
	}
	// A recreated Node of the same name has none of the old instance's pressure.
	if err := store.ReconcileNodeIdentities(map[string]string{"node-a": "uid-b"}, now); err != nil {
		t.Fatal(err)
	}
	if recreated, found, _ := store.AnalyseNode("node-a", nodeanalysis.ClusterPods, nil, "", nodeanalysis.DefaultContributors, now); !found || len(recreated.Pressure) != 0 {
		t.Fatalf("a recreated Node kept pressure: %+v", recreated.Pressure)
	}
}
