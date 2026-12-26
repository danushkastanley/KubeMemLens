package collector

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// An evicted Pod's containers usually have no container ID. The collector
// accepts such an entry only for an evicted Pod, and identifies it within its
// Pod by name (ADR 0040).
func TestANotRunningContainerMayLackAnIDOnlyWhenItsPodWasEvicted(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	opts := defaultHandlerOptions(HandlerOptions{})
	evicted := api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCausePodLimit}
	entry := func(pod, container string, disruption api.PodDisruption) api.NotRunningContainer {
		return api.NotRunningContainer{Namespace: "shop", PodName: pod, PodUID: "uid-" + pod, ContainerName: container, NodeName: "node-a", CapturedAt: now,
			State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "ContainerStatusUnknown", ExitCode: 137}, Context: api.ContainerContext{PodPhase: "Failed", PodDisruption: disruption}}
	}
	snapshot := func(entries ...api.NotRunningContainer) api.AgentSnapshot {
		return api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: now, NotRunning: entries}
	}
	for name, test := range map[string]struct {
		snapshot api.AgentSnapshot
		refusal  string
	}{
		"two containers of one evicted Pod":       {snapshot(entry("a", "app", evicted), entry("a", "sidecar", evicted)), ""},
		"the same container name in two Pods":     {snapshot(entry("a", "app", evicted), entry("b", "app", evicted)), ""},
		"a Pod that was not evicted":              {snapshot(entry("a", "app", api.PodDisruption{})), "containerID is required"},
		"a Pod that is only a disruption target":  {snapshot(entry("a", "app", api.PodDisruption{DisruptionReason: "PreemptionByScheduler"})), "containerID is required"},
		"the same container of one Pod twice":     {snapshot(entry("a", "app", evicted), entry("a", "app", evicted)), "containerID is duplicated"},
		"a blank container ID on an evicted Pod":  {snapshot(func() api.NotRunningContainer { e := entry("a", "app", evicted); e.ContainerID = " "; return e }()), "containerID is required"},
		"an evicted Pod's container with no name": {snapshot(entry("a", "", evicted)), "containerName is required"},
	} {
		err := ValidateSnapshot(test.snapshot, now, opts)
		switch {
		case test.refusal == "" && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case test.refusal != "" && (err == nil || !strings.Contains(err.Error(), test.refusal)):
			t.Errorf("%s: got %v, want a refusal containing %q", name, err, test.refusal)
		}
	}

	store := newStore(DefaultHistoryOptions(), StoreLimits{})
	store.now = func() time.Time { return now }
	if _, err := store.ReplaceNodeSnapshot(snapshot(entry("a", "app", evicted), entry("a", "sidecar", evicted))); err != nil {
		t.Fatal(err)
	}
	pod, found, err := store.GetPodBounded("shop", "a", now, time.Minute, 1<<20, api.CurrentSnapshotSchemaVersion)
	if err != nil || !found || len(pod.NotRunning) != 2 || pod.Context.Disruption != evicted {
		t.Fatalf("the evicted Pod is listed with %d not-running containers and disruption %+v (found=%v, err=%v)", len(pod.NotRunning), pod.Context.Disruption, found, err)
	}
	now = now.Add(5 * time.Second)
	if _, err := store.ReplaceNodeSnapshot(snapshot()); err != nil {
		t.Fatal(err)
	}
	removed, held := store.RemovedPod("shop", "a", now.Add(time.Minute))
	if !held || len(removed.Pod.NotRunning) != 2 || removed.Pod.Context.Disruption != evicted {
		t.Fatalf("the removed evicted Pod has %d not-running containers and disruption %+v (held=%v)", len(removed.Pod.NotRunning), removed.Pod.Context.Disruption, held)
	}
}
