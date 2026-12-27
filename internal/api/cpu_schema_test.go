package api

import (
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

func throttledCPU() model.CPU {
	return model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, UsageKnown: true, UsageMicros: 1749788,
		ThrottlingKnown: true, Periods: 174, ThrottledPeriods: 173, ThrottledMicros: 9446361}
}

// cpuValues returns one of every value a reader can be served, carrying CPU
// evidence on a measured container, on its Pod cgroup, in its context, and on
// a not-running container, beside an eviction that schema 11 must keep.
func cpuValues() []any {
	cpu, resources, disruption := throttledCPU(), CPUResources{LimitKnown: true, LimitMillis: 100}, evictedDisruption()
	container := ContainerSnapshot{Namespace: "tenant-a", PodName: "app", PodUID: "uid-app", ContainerName: "worker", ContainerID: "id-worker",
		Memory: model.MemoryBreakdown{CPU: cpu}, PodCgroup: model.PodCgroupMemory{CurrentKnown: true, CurrentBytes: 7, CPU: cpu},
		Context: ContainerContext{CPU: resources, PodDisruption: disruption}}
	entry := NotRunningContainer{Namespace: "tenant-a", PodName: "app", PodUID: "uid-app", ContainerName: "sidecar", ContainerID: "id-sidecar",
		State: ContainerState{Kind: ContainerStateWaiting, Reason: "CrashLoopBackOff"}, PodCgroup: model.PodCgroupMemory{CPU: cpu},
		Context: ContainerContext{CPU: resources, PodDisruption: disruption}}
	pod := PodSnapshot{Namespace: "tenant-a", PodName: "app", PodUID: "uid-app", Containers: []ContainerSnapshot{container},
		NotRunning: []NotRunningContainer{entry}, PodCgroup: model.PodCgroupMemory{CPU: cpu}, Context: PodContext{Disruption: disruption}}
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

func carriesCPU(body string) bool {
	return strings.Contains(body, `"cpu"`) || strings.Contains(body, "quotaMicros") || strings.Contains(body, "hrottled") || strings.Contains(body, "limitMillis")
}

// An older strict reader refuses a field it does not know, so nothing served
// below schema 12 may carry CPU evidence, schema 12 must carry all of it, and
// schema 11 keeps the eviction it does represent.
func TestCPUEvidenceIsProjectedForEveryOlderReader(t *testing.T) {
	for index, value := range cpuValues() {
		before := encoded(t, value)
		if !carriesCPU(before) {
			t.Fatalf("value %d (%T) carries no CPU evidence to project", index, value)
		}
		for version := LegacySchemaVersion; version < CPUSnapshotSchemaVersion; version++ {
			if body := encoded(t, SnapshotView(value, version)); carriesCPU(body) {
				t.Fatalf("value %d (%T) at schema %d still carries CPU evidence: %s", index, value, version, body)
			}
		}
		if after := encoded(t, value); after != before {
			t.Fatalf("value %d (%T) was modified by a projection", index, value)
		}
		if body := encoded(t, SnapshotView(value, CPUSnapshotSchemaVersion)); body != before {
			t.Fatalf("value %d (%T) at schema %d lost evidence: %s", index, value, CPUSnapshotSchemaVersion, body)
		}
		at11 := encoded(t, SnapshotView(value, PodDisruptionSnapshotSchemaVersion))
		if strings.Count(at11, `"evicted":true`) != strings.Count(before, `"evicted":true`) || strings.Count(at11, `"currentBytes":7`) != strings.Count(before, `"currentBytes":7`) {
			t.Fatalf("value %d (%T) at schema 11 lost what schema 11 represents: %s", index, value, at11)
		}
	}
}

// An agent that negotiated down posts nothing the older collector would
// refuse, in its snapshot and in the removed records it replays.
func TestAgentPostsAndReplayPagesLoseCPUBelowSchema12(t *testing.T) {
	values := cpuValues()
	page := values[0].(ContainerPage)
	snapshot := AgentSnapshot{Containers: page.Items, NotRunning: page.NotRunning}
	// An evicted Pod's container with no ID, which only schema 11 and above take.
	withoutID := page.NotRunning[0]
	withoutID.ContainerID, withoutID.ContainerName = "", "no-id"
	replay := &HistoryReplayPage{Removed: []ReplayedRemoval{{Container: &page.Items[0]}, {NotRunning: &page.NotRunning[0]}, {NotRunning: &withoutID}}}
	before := encoded(t, snapshot) + encoded(t, replay)
	for version := NotRunningSnapshotSchemaVersion; version < CPUSnapshotSchemaVersion; version++ {
		posted, replayed := AgentSnapshotForSchema(snapshot, version), ReplayPageForSchema(replay, version)
		if body := encoded(t, posted) + encoded(t, replayed); carriesCPU(body) {
			t.Fatalf("a post at schema %d carries CPU evidence: %s", version, body)
		}
		wantRemoved, wantEvicted := 2, 0
		if version >= PodDisruptionSnapshotSchemaVersion {
			wantRemoved, wantEvicted = 3, 3
		}
		if len(posted.Containers) != 1 || len(posted.NotRunning) != 1 || len(replayed.Removed) != wantRemoved {
			t.Fatalf("a post at schema %d has %d containers, %d not running, %d removed; want 1, 1 and %d", version, len(posted.Containers), len(posted.NotRunning), len(replayed.Removed), wantRemoved)
		}
		if got := strings.Count(encoded(t, replayed), `"evicted":true`); got != wantEvicted {
			t.Fatalf("a replay page at schema %d carries the eviction %d times, want %d", version, got, wantEvicted)
		}
	}
	current := AgentSnapshotForSchema(snapshot, CPUSnapshotSchemaVersion)
	current.SchemaVersion = 0
	if encoded(t, current)+encoded(t, ReplayPageForSchema(replay, CPUSnapshotSchemaVersion)) != before || encoded(t, snapshot)+encoded(t, replay) != before {
		t.Fatal("schema 12 lost evidence, or a projection modified its input")
	}
}

func TestAnIncidentFileDropsCPUEvidenceWithACaveat(t *testing.T) {
	pod := cpuValues()[3].(PodSnapshot)
	bundle := WithoutIOIncident(IncidentBundle{SchemaVersion: 2, Pods: []PodSnapshot{pod}})
	if body := encoded(t, bundle.Pods); carriesCPU(body) {
		t.Fatalf("the incident still carries CPU evidence: %s", body)
	}
	if !bundle.Partial || strings.Count(strings.Join(bundle.Caveats, "\n"), CPUIncidentCaveat) != 1 {
		t.Fatalf("partial=%t, caveats %q; want the CPU caveat once", bundle.Partial, bundle.Caveats)
	}
	// The step itself leaves no CPU evidence on anything under the Pod, whatever
	// the later steps drop.
	if alone := withoutCPUIncident(IncidentBundle{Pods: []PodSnapshot{pod}}); carriesCPU(encoded(t, alone.Pods)) || len(alone.Pods[0].NotRunning) != 1 || !PodHasCPU(pod) {
		t.Fatalf("the CPU step left evidence, dropped an entry, or modified its input: %s", encoded(t, alone.Pods))
	}
	plain := WithoutIOIncident(IncidentBundle{SchemaVersion: 2, Pods: []PodSnapshot{{PodName: "plain"}}})
	if plain.Partial || len(plain.Caveats) != 0 {
		t.Fatalf("a bundle with no CPU evidence gained %q", plain.Caveats)
	}
}

func TestValidateCPU(t *testing.T) {
	change := func(edit func(*model.CPU)) model.CPU { cpu := throttledCPU(); edit(&cpu); return cpu }
	for name, test := range map[string]struct {
		cpu     model.CPU
		refusal string
	}{
		"a throttled cgroup":            {throttledCPU(), ""},
		"nothing read":                  {model.CPU{}, ""},
		"unlimited with usage only":     {model.CPU{Known: true, PeriodMicros: 100000, Unlimited: true, UsageKnown: true, UsageMicros: 9}, ""},
		"counters without cpu.max":      {model.CPU{ThrottlingKnown: true, Periods: 3, ThrottledPeriods: 1, ThrottledMicros: 5}, ""},
		"a quota that is not known":     {model.CPU{QuotaMicros: 10000, PeriodMicros: 100000}, "not known"},
		"no period":                     {change(func(c *model.CPU) { c.PeriodMicros = 0 }), "period"},
		"a quota beside unlimited":      {change(func(c *model.CPU) { c.Unlimited = true }), "unlimited"},
		"neither a quota nor unlimited": {change(func(c *model.CPU) { c.QuotaMicros = 0 }), "unlimited"},
		"usage that is not known":       {change(func(c *model.CPU) { c.UsageKnown = false }), "usage"},
		"counters that are not known":   {change(func(c *model.CPU) { c.ThrottlingKnown = false }), "throttling counters"},
		"more throttled than elapsed":   {change(func(c *model.CPU) { c.ThrottledPeriods = 175 }), "more periods throttled"},
		"a delta flag from the agent":   {change(func(c *model.CPU) { c.DeltaKnown = true }), "set by the collector"},
		"a delta value from the agent":  {change(func(c *model.CPU) { c.ThrottledPeriodsDelta = 50 }), "set by the collector"},
		"a usage delta from the agent":  {change(func(c *model.CPU) { c.UsageMicrosDelta = 1 }), "set by the collector"},
		"a period delta from the agent": {change(func(c *model.CPU) { c.PeriodsDelta = 1 }), "set by the collector"},
		"a time delta from the agent":   {change(func(c *model.CPU) { c.ThrottledMicrosDelta = 1 }), "set by the collector"},
	} {
		err := ValidateCPU(test.cpu)
		if (test.refusal == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), test.refusal) {
			t.Errorf("%s: got %v, want %q", name, err, test.refusal)
		}
	}
	for name, test := range map[string]struct {
		resources CPUResources
		valid     bool
	}{
		"a limit":                     {CPUResources{LimitKnown: true, LimitMillis: 100}, true},
		"a request of zero":           {CPUResources{RequestKnown: true}, true},
		"nothing set":                 {CPUResources{}, true},
		"a negative limit":            {CPUResources{LimitKnown: true, LimitMillis: -1}, false},
		"a negative request":          {CPUResources{RequestKnown: true, RequestMillis: -1}, false},
		"a limit that is not known":   {CPUResources{LimitMillis: 100}, false},
		"a request that is not known": {CPUResources{RequestMillis: 100}, false},
	} {
		if err := test.resources.Validate(); (err == nil) != test.valid {
			t.Errorf("%s: %v", name, err)
		}
	}
}
