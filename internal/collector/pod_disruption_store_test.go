package collector

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// An eviction posted by an agent is validated on the way in, shown on the Pod
// while its node lists it, and kept in the removed record after the Pod is
// deleted (ADR 0040). It is the post-mortem issue 310 asks for.
func TestAnEvictionSurvivesTheStoreAndTheRemovalOfItsPod(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := newStore(DefaultHistoryOptions(), StoreLimits{})
	store.now = func() time.Time { return now }
	evicted := api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure, DisruptionReason: "TerminationByKubelet"}
	entry := api.NotRunningContainer{Namespace: "shop", PodName: "checkout", PodUID: "uid-checkout", ContainerName: "app", ContainerID: "id-app", NodeName: "node-a",
		CapturedAt: now, State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Error", ExitCode: 137, FinishedAt: now.Add(-time.Minute)},
		Context: api.ContainerContext{PodPhase: "Failed", NodeMemoryPressure: "True", MemoryLimitKnown: true, MemoryLimitBytes: 64 << 20, PodDisruption: evicted}}
	snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: now, NotRunning: []api.NotRunningContainer{entry}}
	opts := defaultHandlerOptions(HandlerOptions{})
	if err := ValidateSnapshot(snapshot, now, opts); err != nil {
		t.Fatalf("a schema 11 snapshot with an eviction was refused: %v", err)
	}
	older := snapshot
	older.SchemaVersion = api.HistoryReplaySnapshotSchemaVersion
	if err := ValidateSnapshot(older, now, opts); err == nil || !strings.Contains(err.Error(), "podDisruption requires snapshot schema 11") {
		t.Fatalf("a schema 10 snapshot with an eviction gave %v, want a refusal naming schema 11", err)
	}
	invalid := snapshot
	bad := entry
	bad.Context.PodDisruption.EvictionCause = "leak"
	invalid.NotRunning = []api.NotRunningContainer{bad}
	if err := ValidateSnapshot(invalid, now, opts); err == nil {
		t.Fatal("a cause outside the vocabulary was accepted")
	}

	if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	pod, found, err := store.GetPodBounded("shop", "checkout", now, time.Minute, 1<<20, api.CurrentSnapshotSchemaVersion)
	if err != nil || !found || pod.Context.Disruption != evicted {
		t.Fatalf("the listed Pod has disruption %+v (found=%v, err=%v), want %+v", pod.Context.Disruption, found, err, evicted)
	}

	now = now.Add(5 * time.Second)
	if _, err := store.ReplaceNodeSnapshot(api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: now}); err != nil {
		t.Fatal(err)
	}
	removed, held := store.RemovedPod("shop", "checkout", now.Add(30*time.Minute))
	if !held || removed.Pod.Context.Disruption != evicted {
		t.Fatalf("the removed Pod has disruption %+v (held=%v), want %+v", removed.Pod.Context.Disruption, held, evicted)
	}
	if removed.Pod.Context.NodeMemoryPressure != "True" || removed.Pod.Context.MemoryLimitBytes != 64<<20 {
		t.Fatalf("the removed Pod lost its limit or the Node's pressure: %+v", removed.Pod.Context)
	}
}
