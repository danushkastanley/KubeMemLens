package collector

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

func stalled(total uint64) model.PSIReading {
	return model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 40, Avg60: 10, Avg300: 2, TotalMicros: total}}
}

func pressureSnapshot(at time.Time, schema int, container, pod model.PSIReading, node model.NodePressure) api.AgentSnapshot {
	snapshot := cpuSnapshot(at, schema, model.CPU{}, model.CPU{})
	snapshot.Containers[0].Context.CPU = api.CPUResources{}
	snapshot.Containers[0].Memory.CPUPressure, snapshot.Containers[0].PodCgroup.CPUPressure = container, pod
	snapshot.NodePressure = node
	return snapshot
}

// The store keeps a Node's pressure with its snapshot and sets the change in
// a cgroup's stall time between two snapshots. An agent's own deltas are
// refused, and a reader below schema 13 is given none of it.
func TestTheStoreKeepsNodePressureAndSetsCPUPressureDeltas(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := newStore(DefaultHistoryOptions(), StoreLimits{})
	store.now = func() time.Time { return now }
	opts := defaultHandlerOptions(HandlerOptions{})
	accept := func(snapshot api.AgentSnapshot) {
		t.Helper()
		if err := ValidateSnapshot(snapshot, now, opts); err != nil {
			t.Fatalf("a schema 13 snapshot with pressure was refused: %v", err)
		}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
	}
	read := func() api.PodSnapshot {
		t.Helper()
		pod, found, err := store.GetPodBounded("shop", "checkout", now, time.Minute, 1<<20, api.CurrentSnapshotSchemaVersion)
		if err != nil || !found || len(pod.Containers) != 1 {
			t.Fatalf("read: found=%v, err=%v", found, err)
		}
		return pod
	}
	if _, _, found := store.NodePressure("node-a", now, time.Minute); found {
		t.Fatal("pressure was found for a Node with no snapshot")
	}

	node := model.NodePressure{Memory: model.PSIReading{State: model.IOUnreported}, CPU: stalled(5000), IO: stalled(70)}
	accept(pressureSnapshot(now, api.CurrentSnapshotSchemaVersion, stalled(1000), stalled(3000), node))
	if got, at, found := store.NodePressure("node-a", now, time.Minute); !found || got != node || !at.Equal(now) {
		t.Fatalf("Node pressure = %+v at %s (found %t)", got, at, found)
	}
	if first := read().Containers[0].Memory.CPUPressure; first.DeltaKnown || first.SomeDeltaMicros != 0 || first.Some.TotalMicros != 1000 {
		t.Fatalf("the first reading has a delta: %+v", first)
	}

	now = now.Add(5 * time.Second)
	later := model.NodePressure{Memory: stalled(1), CPU: stalled(9000), IO: stalled(80)}
	accept(pressureSnapshot(now, api.CurrentSnapshotSchemaVersion, stalled(1750), stalled(3400), later))
	second := read()
	if got := second.Containers[0].Memory.CPUPressure; !got.DeltaKnown || got.SomeDeltaMicros != 750 || got.Some.Avg10 != 40 {
		t.Fatalf("the container's interval = %+v, want 750 microseconds stalled", got)
	}
	if got := second.PodCgroup.CPUPressure; !got.DeltaKnown || got.SomeDeltaMicros != 400 || second.Containers[0].PodCgroup.CPUPressure != got {
		t.Fatalf("the Pod cgroup's interval = %+v, on the container %+v", got, second.Containers[0].PodCgroup.CPUPressure)
	}
	if got, at, found := store.NodePressure("node-a", now, time.Minute); !found || got != later || !at.Equal(now) {
		t.Fatalf("the latest Node pressure = %+v at %s (found %t)", got, at, found)
	}
	if older := api.SnapshotView(second, api.CPUSnapshotSchemaVersion).(api.PodSnapshot); api.PodHasCPUPressure(older) || older.Containers[0].Memory.TotalBytes != 64<<20 {
		t.Fatalf("a schema 12 reader is given CPU pressure, or lost memory evidence: %+v", older.Containers[0].Memory.CPUPressure)
	}

	// A stale snapshot's pressure is not served as current.
	if _, _, found := store.NodePressure("node-a", now.Add(2*time.Minute), time.Minute); found {
		t.Fatal("Node pressure older than the TTL was served")
	}
	// A snapshot with none of the three files read replaces the earlier reading with nothing.
	now = now.Add(5 * time.Second)
	accept(pressureSnapshot(now, api.CurrentSnapshotSchemaVersion, model.PSIReading{}, model.PSIReading{}, model.NodePressure{}))
	if got, _, found := store.NodePressure("node-a", now, time.Minute); found {
		t.Fatalf("Node pressure survived a snapshot that read none: %+v", got)
	}
}

func TestValidatePressureOnASnapshot(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	good, none, noNode := stalled(10), model.PSIReading{}, model.NodePressure{}
	withDelta := good
	withDelta.DeltaKnown, withDelta.SomeDeltaMicros = true, 5
	over := good
	over.Some.Avg10 = 140
	notRunning := func(schema int, reading model.PSIReading) api.AgentSnapshot {
		return api.AgentSnapshot{SchemaVersion: schema, NotRunning: []api.NotRunningContainer{{ContainerName: "sidecar", PodCgroup: model.PodCgroupMemory{CPUPressure: reading}}}}
	}
	twelve, thirteen := api.CPUSnapshotSchemaVersion, api.PressureSnapshotSchemaVersion
	for name, test := range map[string]struct {
		snapshot api.AgentSnapshot
		refusal  string
	}{
		"schema 13 with evidence":              {pressureSnapshot(now, thirteen, good, good, model.NodePressure{Memory: good, CPU: good, IO: good}), ""},
		"schema 12 with none":                  {pressureSnapshot(now, twelve, none, none, noNode), ""},
		"a container's pressure at schema 12":  {pressureSnapshot(now, twelve, good, none, noNode), "containers[0].memory.cpuPressure requires snapshot schema 13"},
		"a Pod cgroup's pressure at schema 12": {pressureSnapshot(now, twelve, none, good, noNode), "containers[0].podCgroup.cpuPressure requires snapshot schema 13"},
		"Node memory pressure at schema 12":    {pressureSnapshot(now, twelve, none, none, model.NodePressure{Memory: good}), "nodePressure.memory requires snapshot schema 13"},
		"Node CPU pressure at schema 12":       {pressureSnapshot(now, twelve, none, none, model.NodePressure{CPU: good}), "nodePressure.cpu requires snapshot schema 13"},
		"Node I/O pressure at schema 12":       {pressureSnapshot(now, twelve, none, none, model.NodePressure{IO: model.PSIReading{State: model.IOUnreported}}), "nodePressure.io requires snapshot schema 13"},
		"a container delta from the agent":     {pressureSnapshot(now, thirteen, withDelta, none, noNode), "containers[0].memory.cpuPressure: pressure deltas are set by the collector"},
		"a Pod cgroup delta from the agent":    {pressureSnapshot(now, thirteen, none, withDelta, noNode), "containers[0].podCgroup.cpuPressure: pressure deltas"},
		"a Node delta from the agent":          {pressureSnapshot(now, thirteen, none, none, model.NodePressure{IO: withDelta}), "nodePressure.io: pressure deltas"},
		"a Node average over 100":              {pressureSnapshot(now, thirteen, none, none, model.NodePressure{CPU: over}), "nodePressure.cpu: pressure has a value no cgroup file reports"},
		"a container average over 100":         {pressureSnapshot(now, thirteen, over, none, noNode), "containers[0].memory.cpuPressure: pressure has a value"},
		"not running at schema 12":             {notRunning(twelve, good), "notRunning[0].podCgroup.cpuPressure requires snapshot schema 13"},
		"not running, a delta":                 {notRunning(thirteen, withDelta), "notRunning[0].podCgroup.cpuPressure: pressure deltas"},
		"not running at schema 13":             {notRunning(thirteen, good), ""},
	} {
		err := validatePressure(test.snapshot)
		switch {
		case test.refusal == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case test.refusal != "" && (err == nil || !strings.Contains(err.Error(), test.refusal)):
			t.Errorf("%s: got %v, want a refusal containing %q", name, err, test.refusal)
		}
	}
	if err := ValidateSnapshot(pressureSnapshot(now, twelve, good, good, noNode), now, defaultHandlerOptions(HandlerOptions{})); err == nil || !strings.Contains(err.Error(), "requires snapshot schema 13") {
		t.Fatalf("a schema 12 snapshot with CPU pressure gave %v", err)
	}
}
