package api

import "testing"

// An outcome is read from what Kubernetes last reported, and an eviction
// outranks an OOM kill, as it does in the diagnosis.
func TestPodEndedOutcome(t *testing.T) {
	killed := ContainerContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled"}
	evicted := PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: EvictionCauseNodePressure}
	for name, test := range map[string]struct {
		pod  PodSnapshot
		want string
	}{
		"a healthy Pod":                            {PodSnapshot{Containers: []ContainerSnapshot{{}}}, ""},
		"a container last OOM killed":              {PodSnapshot{Containers: []ContainerSnapshot{{}, {Context: killed}}}, RemovedOutcomeOOMKilled},
		"the Pod's own last termination":           {PodSnapshot{Context: PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled"}}, RemovedOutcomeOOMKilled},
		"a reason that is not known":               {PodSnapshot{Context: PodContext{LastTerminationReason: "OOMKilled"}}, ""},
		"a container that exited with Error":       {PodSnapshot{Containers: []ContainerSnapshot{{Context: ContainerContext{LastTerminationKnown: true, LastTerminationReason: "Error"}}}}, ""},
		"a not-running container OOM killed":       {PodSnapshot{NotRunning: []NotRunningContainer{{State: ContainerState{Kind: ContainerStateTerminated, Reason: "OOMKilled"}}}}, RemovedOutcomeOOMKilled},
		"a not-running container last OOM killed":  {PodSnapshot{NotRunning: []NotRunningContainer{{State: ContainerState{Kind: ContainerStateWaiting, Reason: "CrashLoopBackOff"}, Context: killed}}}, RemovedOutcomeOOMKilled},
		"a crash loop that was never killed":       {PodSnapshot{NotRunning: []NotRunningContainer{{State: ContainerState{Kind: ContainerStateWaiting, Reason: "CrashLoopBackOff"}}}}, ""},
		"an evicted Pod":                           {PodSnapshot{Context: PodContext{Disruption: evicted}}, RemovedOutcomeEvicted},
		"an evicted Pod that was OOM killed":       {PodSnapshot{Context: PodContext{Disruption: evicted}, Containers: []ContainerSnapshot{{Context: killed}}}, RemovedOutcomeEvicted},
		"a disruption target that was not evicted": {PodSnapshot{Context: PodContext{Disruption: PodDisruption{DisruptionReason: "PreemptionByScheduler"}}}, ""},
	} {
		if got := PodEndedOutcome(test.pod); got != test.want {
			t.Errorf("%s: outcome %q, want %q", name, got, test.want)
		}
	}
}

// A removed-Pod list is never served below schema 11, but its projection must
// still not carry an eviction to a schema that cannot.
func TestRemovedPodListLosesTheDisruptionBelowSchema11(t *testing.T) {
	evicted := PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: EvictionCauseNodePressure}
	list := RemovedPodMemoryList{NotListed: 2, Items: []RemovedPodMemory{{Snapshot: PodSnapshot{PodName: "gone", Context: PodContext{Disruption: evicted}}}}}
	older := SnapshotView(list, HistoryReplaySnapshotSchemaVersion).(RemovedPodMemoryList)
	if len(older.Items) != 1 || !older.Items[0].Snapshot.Context.Disruption.IsZero() || older.NotListed != 2 {
		t.Fatalf("schema 10 view = %+v", older)
	}
	current := SnapshotView(list, PodDisruptionSnapshotSchemaVersion).(RemovedPodMemoryList)
	if current.Items[0].Snapshot.Context.Disruption != evicted || list.Items[0].Snapshot.Context.Disruption != evicted {
		t.Fatal("the schema 11 view, or the input, lost the disruption")
	}
}
