package api

import (
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

func stalledCPU() model.PSIReading {
	return model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 42.5, Avg60: 12, Avg300: 3, TotalMicros: 900100}}
}

// pressureValues is cpuValues with CPU pressure added wherever a schema 13
// value can carry it, so each older schema has something of every kind to
// project out and something it must keep.
func pressureValues() []any {
	pressure := stalledCPU()
	with := func(pod PodSnapshot) PodSnapshot {
		pod.PodCgroup.CPUPressure = pressure
		pod.Containers = append([]ContainerSnapshot(nil), pod.Containers...)
		for index := range pod.Containers {
			pod.Containers[index].Memory.CPUPressure, pod.Containers[index].PodCgroup.CPUPressure = pressure, pressure
		}
		pod.NotRunning = append([]NotRunningContainer(nil), pod.NotRunning...)
		for index := range pod.NotRunning {
			pod.NotRunning[index].PodCgroup.CPUPressure = pressure
		}
		return pod
	}
	pod := with(cpuValues()[3].(PodSnapshot))
	container, entry := pod.Containers[0], pod.NotRunning[0]
	workload := WorkloadSnapshot{Namespace: "tenant-a", Pods: []PodSnapshot{pod}}
	return []any{
		ContainerPage{Items: []ContainerSnapshot{container}, NotRunning: []NotRunningContainer{entry}},
		[]ContainerSnapshot{container}, []PodSnapshot{pod}, pod, []WorkloadSnapshot{workload},
		PodMemory{Snapshot: pod}, PodMemoryList{Items: []PodMemory{{Snapshot: pod}}},
		ContainerMemory{Snapshot: container}, ContainerMemoryList{Items: []ContainerMemory{{Snapshot: container}}, NotRunning: []NotRunningContainer{entry}},
		WorkloadMemory{Snapshot: workload}, WorkloadMemoryList{Items: []WorkloadMemory{{Snapshot: workload}}},
		WorkloadVolumeContext{Workload: workload}, RemovedPodMemory{Snapshot: pod}, RemovedPodMemoryList{Items: []RemovedPodMemory{{Snapshot: pod}}},
	}
}

func carriesPressure(body string) bool {
	return strings.Contains(body, "cpuPressure") || strings.Contains(body, "nodePressure") || strings.Contains(body, "42.5")
}

// Nothing served below schema 13 may carry CPU pressure, schema 13 carries all
// of it, and schema 12 keeps the quota and throttling it does represent.
func TestCPUPressureIsProjectedForEveryOlderReader(t *testing.T) {
	for index, value := range pressureValues() {
		before := encoded(t, value)
		if !carriesPressure(before) || !carriesCPU(before) {
			t.Fatalf("value %d (%T) carries no pressure or no CPU evidence to project", index, value)
		}
		for version := LegacySchemaVersion; version < PressureSnapshotSchemaVersion; version++ {
			if body := encoded(t, SnapshotView(value, version)); carriesPressure(body) {
				t.Fatalf("value %d (%T) at schema %d still carries CPU pressure: %s", index, value, version, body)
			}
		}
		if after := encoded(t, value); after != before {
			t.Fatalf("value %d (%T) was modified by a projection", index, value)
		}
		if body := encoded(t, SnapshotView(value, PressureSnapshotSchemaVersion)); body != before {
			t.Fatalf("value %d (%T) at schema %d lost evidence: %s", index, value, PressureSnapshotSchemaVersion, body)
		}
		at12 := encoded(t, SnapshotView(value, CPUSnapshotSchemaVersion))
		for _, kept := range []string{`"quotaMicros":10000`, `"limitMillis":100`, `"evicted":true`, `"currentBytes":7`} {
			if strings.Count(at12, kept) != strings.Count(before, kept) {
				t.Fatalf("value %d (%T) at schema 12 lost %s, which schema 12 represents: %s", index, value, kept, at12)
			}
		}
		if at11 := encoded(t, SnapshotView(value, PodDisruptionSnapshotSchemaVersion)); carriesCPU(at11) || strings.Count(at11, `"evicted":true`) != strings.Count(before, `"evicted":true`) {
			t.Fatalf("value %d (%T) at schema 11 carries CPU evidence or lost the eviction: %s", index, value, at11)
		}
	}
}

// An agent that negotiated down posts nothing the older collector would
// refuse: no Node pressure, and no CPU pressure in its snapshot or in the
// removed records it replays.
func TestAgentPostsAndReplayPagesLosePressureBelowSchema13(t *testing.T) {
	page := pressureValues()[0].(ContainerPage)
	node := model.NodePressure{Memory: stalledCPU(), CPU: stalledCPU(), IO: model.PSIReading{State: model.IOUnreported}}
	snapshot := AgentSnapshot{Containers: page.Items, NotRunning: page.NotRunning, NodePressure: node}
	replay := &HistoryReplayPage{Removed: []ReplayedRemoval{{Container: &page.Items[0]}, {NotRunning: &page.NotRunning[0]}}}
	before := encoded(t, snapshot) + encoded(t, replay)
	for version := NotRunningSnapshotSchemaVersion; version < PressureSnapshotSchemaVersion; version++ {
		posted, replayed := AgentSnapshotForSchema(snapshot, version), ReplayPageForSchema(replay, version)
		body := encoded(t, posted) + encoded(t, replayed)
		if carriesPressure(body) || posted.NodePressure != (model.NodePressure{}) {
			t.Fatalf("a post at schema %d carries pressure: %s", version, body)
		}
		if len(posted.Containers) != 1 || len(posted.NotRunning) != 1 || len(replayed.Removed) != 2 {
			t.Fatalf("a post at schema %d lost entries", version)
		}
		// Each part keeps every CPU limit at schema 12 and none below it.
		for part, text := range map[string][2]string{"snapshot": {encoded(t, posted), encoded(t, snapshot)}, "replay page": {encoded(t, replayed), encoded(t, replay)}} {
			want := 0
			if version >= CPUSnapshotSchemaVersion {
				want = strings.Count(text[1], `"limitMillis":100`)
			}
			if got := strings.Count(text[0], `"limitMillis":100`); got != want || want == 0 && carriesCPU(text[0]) {
				t.Fatalf("the %s at schema %d carries %d CPU limits, want %d: %s", part, version, got, want, text[0])
			}
		}
		if strings.Contains(encoded(t, replayed), `"evicted":true`) != (version >= PodDisruptionSnapshotSchemaVersion) {
			t.Fatalf("a replay page at schema %d has the wrong eviction evidence", version)
		}
	}
	current := AgentSnapshotForSchema(snapshot, PressureSnapshotSchemaVersion)
	current.SchemaVersion = 0
	if encoded(t, current)+encoded(t, ReplayPageForSchema(replay, PressureSnapshotSchemaVersion)) != before || encoded(t, snapshot)+encoded(t, replay) != before {
		t.Fatal("schema 13 lost evidence, or a projection modified its input")
	}
}

func TestAnIncidentFileDropsCPUPressureWithACaveat(t *testing.T) {
	pod := pressureValues()[3].(PodSnapshot)
	bundle := WithoutIOIncident(IncidentBundle{SchemaVersion: 2, Pods: []PodSnapshot{pod}})
	caveats := strings.Join(bundle.Caveats, "\n")
	if carriesPressure(encoded(t, bundle.Pods)) || !bundle.Partial || strings.Count(caveats, PressureIncidentCaveat) != 1 || strings.Count(caveats, CPUIncidentCaveat) != 1 {
		t.Fatalf("partial=%t, caveats %q, pods %s", bundle.Partial, bundle.Caveats, encoded(t, bundle.Pods))
	}
	if alone := withoutCPUPressureIncident(IncidentBundle{Pods: []PodSnapshot{pod}}); carriesPressure(encoded(t, alone.Pods)) || !carriesCPU(encoded(t, alone.Pods)) ||
		len(alone.Pods[0].NotRunning) != 1 || !PodHasCPUPressure(pod) {
		t.Fatalf("the pressure step left evidence, dropped other evidence, or modified its input: %s", encoded(t, alone.Pods))
	}
	// CPU quota evidence alone gets the CPU caveat and not this one.
	quotaOnly := WithoutIOIncident(IncidentBundle{SchemaVersion: 2, Pods: []PodSnapshot{cpuValues()[3].(PodSnapshot)}})
	if strings.Contains(strings.Join(quotaOnly.Caveats, "\n"), PressureIncidentCaveat) {
		t.Fatalf("a bundle with no CPU pressure gained its caveat: %q", quotaOnly.Caveats)
	}
}

func TestValidatePressure(t *testing.T) {
	change := func(edit func(*model.PSIReading)) model.PSIReading {
		reading := stalledCPU()
		edit(&reading)
		return reading
	}
	for name, test := range map[string]struct {
		reading model.PSIReading
		refusal string
	}{
		"a stalled cgroup":        {stalledCPU(), ""},
		"nothing read":            {model.PSIReading{}, ""},
		"a file that was missing": {model.PSIReading{State: model.IOUnreported}, ""},
		"an average over 100":     {change(func(r *model.PSIReading) { r.Some.Avg60 = 100.5 }), "no cgroup file reports"},
		"a negative average":      {change(func(r *model.PSIReading) { r.Full.Avg10 = -1 }), "no cgroup file reports"},
		"an unknown state":        {model.PSIReading{State: "guessed"}, "no cgroup file reports"},
		"values with no state":    {model.PSIReading{Some: model.PSIWindow{Avg10: 1}}, "no cgroup file reports"},
		"values beside unread":    {model.PSIReading{State: model.IOInvalid, Some: model.PSIWindow{Avg10: 1}}, "no cgroup file reports"},
		"a delta flag":            {change(func(r *model.PSIReading) { r.DeltaKnown = true }), "set by the collector"},
		"a some delta":            {change(func(r *model.PSIReading) { r.DeltaKnown, r.SomeDeltaMicros = true, 5 }), "set by the collector"},
		"a full delta":            {change(func(r *model.PSIReading) { r.Full.TotalMicros, r.DeltaKnown, r.FullDeltaMicros = 9, true, 5 }), "set by the collector"},
		"a counter reset flag":    {change(func(r *model.PSIReading) { r.CounterReset = true }), "set by the collector"},
	} {
		err := ValidatePressure(test.reading)
		if (test.refusal == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), test.refusal) {
			t.Errorf("%s: got %v, want %q", name, err, test.refusal)
		}
	}
	bad := model.PSIReading{State: "guessed"}
	for name, pressure := range map[string]model.NodePressure{"memory": {Memory: bad}, "cpu": {CPU: bad}, "io": {IO: bad}} {
		if ValidateNodePressure(pressure) == nil {
			t.Errorf("Node pressure with an invalid %s reading was accepted", name)
		}
	}
	if err := ValidateNodePressure(model.NodePressure{Memory: stalledCPU(), CPU: stalledCPU(), IO: model.PSIReading{State: model.IOUnavailable}}); err != nil {
		t.Fatal(err)
	}
}
