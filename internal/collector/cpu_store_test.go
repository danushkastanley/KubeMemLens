package collector

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

func cpuReading(periods, throttled uint64) model.CPU {
	return model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, UsageKnown: true, UsageMicros: periods * 10000,
		ThrottlingKnown: true, Periods: periods, ThrottledPeriods: throttled, ThrottledMicros: throttled * 90000}
}

func cpuSnapshot(at time.Time, schema int, container, pod model.CPU) api.AgentSnapshot {
	return api.AgentSnapshot{SchemaVersion: schema, NodeName: "node-a", CapturedAt: at, Containers: []api.ContainerSnapshot{{
		Namespace: "shop", PodName: "checkout", PodUID: "uid-checkout", ContainerName: "app", ContainerID: "id-app", NodeName: "node-a", CapturedAt: at,
		Memory: model.MemoryBreakdown{TotalBytes: 64 << 20, CPU: container}, PodCgroup: model.PodCgroupMemory{CurrentKnown: true, CurrentBytes: 64 << 20, CPU: pod},
		Context: api.ContainerContext{CPU: api.CPUResources{LimitKnown: true, LimitMillis: 100}}}}}
}

// The collector, not the agent, sets the deltas: the first reading of a
// container has none, the next has exactly the difference, and a reader below
// schema 12 is given none of it.
func TestTheStoreSetsCPUDeltasBetweenTwoSnapshots(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := newStore(DefaultHistoryOptions(), StoreLimits{})
	store.now = func() time.Time { return now }
	opts := defaultHandlerOptions(HandlerOptions{})
	read := func(schema int) api.PodSnapshot {
		t.Helper()
		pod, found, err := store.GetPodBounded("shop", "checkout", now, time.Minute, 1<<20, schema)
		if err != nil || !found || len(pod.Containers) != 1 {
			t.Fatalf("read at schema %d: found=%v, err=%v, %d containers", schema, found, err, len(pod.Containers))
		}
		return pod
	}
	accept := func(snapshot api.AgentSnapshot) {
		t.Helper()
		if err := ValidateSnapshot(snapshot, now, opts); err != nil {
			t.Fatalf("a schema 12 snapshot with CPU evidence was refused: %v", err)
		}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
	}

	accept(cpuSnapshot(now, api.CurrentSnapshotSchemaVersion, cpuReading(124, 124), cpuReading(124, 100)))
	first := read(api.CurrentSnapshotSchemaVersion)
	if cpu := first.Containers[0].Memory.CPU; cpu.DeltaKnown || cpu.PeriodsDelta != 0 || cpu.Periods != 124 || !cpu.ThrottlingKnown {
		t.Fatalf("the first reading has deltas, or lost its counters: %+v", cpu)
	}
	if first.Memory.CPU != (model.CPU{}) {
		t.Fatalf("the Pod's summed memory carries a container's CPU: %+v", first.Memory.CPU)
	}

	now = now.Add(5 * time.Second)
	accept(cpuSnapshot(now, api.CurrentSnapshotSchemaVersion, cpuReading(174, 173), cpuReading(174, 110)))
	second := read(api.CurrentSnapshotSchemaVersion)
	container := second.Containers[0].Memory.CPU
	if share, ok := container.ThrottledShare(); !ok || share != 0.98 || container.PeriodsDelta != 50 || container.ThrottledPeriodsDelta != 49 ||
		container.ThrottledMicrosDelta != 49*90000 || container.UsageMicrosDelta != 500000 {
		t.Fatalf("the container's interval = %+v, share %v (known %t); want 49 of 50 periods", container, share, ok)
	}
	if pod := second.PodCgroup.CPU; !pod.DeltaKnown || pod.PeriodsDelta != 50 || pod.ThrottledPeriodsDelta != 10 || second.Containers[0].PodCgroup.CPU != pod {
		t.Fatalf("the Pod cgroup's interval = %+v, on the container %+v; want 10 of 50 periods on both", pod, second.Containers[0].PodCgroup.CPU)
	}
	if limit := second.Containers[0].Context.CPU; !limit.LimitKnown || limit.LimitMillis != 100 {
		t.Fatalf("the CPU limit is %+v", limit)
	}

	// The read handler projects what the store returns for the reader's schema.
	older := api.SnapshotView(second, api.PodDisruptionSnapshotSchemaVersion).(api.PodSnapshot)
	if api.PodHasCPU(older) || older.Containers[0].Memory.TotalBytes != 64<<20 || !older.PodCgroup.CurrentKnown {
		t.Fatalf("a schema 11 reader is given CPU evidence, or lost memory evidence: %+v", older.Containers[0])
	}

	// A cgroup created again starts its counters over: no interval is claimed.
	now = now.Add(5 * time.Second)
	accept(cpuSnapshot(now, api.CurrentSnapshotSchemaVersion, cpuReading(3, 1), cpuReading(3, 0)))
	if cpu := read(api.CurrentSnapshotSchemaVersion).Containers[0].Memory.CPU; cpu.DeltaKnown || cpu.PeriodsDelta != 0 || cpu.Periods != 3 {
		t.Fatalf("after the counters went backwards the reading is %+v", cpu)
	}
}

func TestValidateCPUOnASnapshot(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	good := cpuReading(10, 2)
	withDelta := good
	withDelta.DeltaKnown, withDelta.PeriodsDelta = true, 5
	notRunning := func(schema int, cpu model.CPU, resources api.CPUResources) api.AgentSnapshot {
		return api.AgentSnapshot{SchemaVersion: schema, NotRunning: []api.NotRunningContainer{{ContainerName: "sidecar", PodCgroup: model.PodCgroupMemory{CPU: cpu}, Context: api.ContainerContext{CPU: resources}}}}
	}
	plain := cpuSnapshot(now, api.PodDisruptionSnapshotSchemaVersion, model.CPU{}, model.CPU{})
	plain.Containers[0].Context.CPU = api.CPUResources{}
	limitOnly := plain
	limitOnly.Containers = []api.ContainerSnapshot{plain.Containers[0]}
	limitOnly.Containers[0].Context.CPU = api.CPUResources{LimitKnown: true, LimitMillis: 100}
	for name, test := range map[string]struct {
		snapshot api.AgentSnapshot
		refusal  string
	}{
		"schema 12 with evidence":        {cpuSnapshot(now, api.CPUSnapshotSchemaVersion, good, good), ""},
		"schema 11 with none":            {plain, ""},
		"a container's CPU at schema 11": {cpuSnapshot(now, api.PodDisruptionSnapshotSchemaVersion, good, model.CPU{}), "containers[0].memory.cpu requires snapshot schema 12"},
		"a Pod cgroup's CPU at schema 11": {func() api.AgentSnapshot {
			s := cpuSnapshot(now, api.PodDisruptionSnapshotSchemaVersion, model.CPU{}, good)
			s.Containers[0].Context.CPU = api.CPUResources{}
			return s
		}(), "containers[0].podCgroup.cpu requires snapshot schema 12"},
		"a CPU limit at schema 11":          {limitOnly, "containers[0].context.cpu requires snapshot schema 12"},
		"a delta from the agent":            {cpuSnapshot(now, api.CPUSnapshotSchemaVersion, withDelta, good), "containers[0].memory.cpu: cpu deltas are set by the collector"},
		"a Pod cgroup delta from the agent": {cpuSnapshot(now, api.CPUSnapshotSchemaVersion, good, withDelta), "containers[0].podCgroup.cpu: cpu deltas are set by the collector"},
		"a negative limit": {func() api.AgentSnapshot {
			s := cpuSnapshot(now, api.CPUSnapshotSchemaVersion, good, good)
			s.Containers[0].Context.CPU.LimitMillis = -5
			return s
		}(), "containers[0].context.cpu"},
		"a not-running Pod cgroup at schema 11": {notRunning(api.PodDisruptionSnapshotSchemaVersion, good, api.CPUResources{}), "notRunning[0].podCgroup.cpu requires snapshot schema 12"},
		"a not-running limit at schema 11":      {notRunning(api.PodDisruptionSnapshotSchemaVersion, model.CPU{}, api.CPUResources{LimitKnown: true, LimitMillis: 100}), "notRunning[0].context.cpu requires snapshot schema 12"},
		"a not-running delta from the agent":    {notRunning(api.CPUSnapshotSchemaVersion, withDelta, api.CPUResources{}), "notRunning[0].podCgroup.cpu: cpu deltas"},
		"a not-running limit that is not known": {notRunning(api.CPUSnapshotSchemaVersion, model.CPU{}, api.CPUResources{LimitMillis: 100}), "notRunning[0].context.cpu"},
		"not running at schema 12":              {notRunning(api.CPUSnapshotSchemaVersion, good, api.CPUResources{LimitKnown: true, LimitMillis: 100}), ""},
	} {
		err := validateCPU(test.snapshot)
		switch {
		case test.refusal == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case test.refusal != "" && (err == nil || !strings.Contains(err.Error(), test.refusal)):
			t.Errorf("%s: got %v, want a refusal containing %q", name, err, test.refusal)
		}
	}
	// The whole-snapshot validation refuses it too, not only the helper.
	if err := ValidateSnapshot(cpuSnapshot(now, api.PodDisruptionSnapshotSchemaVersion, good, good), now, defaultHandlerOptions(HandlerOptions{})); err == nil || !strings.Contains(err.Error(), "requires snapshot schema 12") {
		t.Fatalf("a schema 11 snapshot with CPU evidence gave %v", err)
	}
}
