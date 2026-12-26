package agent

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/kube"
)

// The agent reports an evicted Pod's containers that have no container ID,
// for its own node only, with the Node's condition at the time (ADR 0040).
func TestTheScanReportsAnEvictedPodsContainersWithoutAnID(t *testing.T) {
	at := time.Unix(1_800_000_000, 0).UTC()
	evicted := api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure}
	state := api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "ContainerStatusUnknown", ExitCode: 137}
	ref := func(pod, node string, state api.ContainerState) kube.PodRef {
		return kube.PodRef{Namespace: "shop", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", NodeName: node, State: state,
			Context: api.ContainerContext{PodPhase: "Failed", PodDisruption: evicted}}
	}
	idx := kube.EmptyPodIndex()
	idx.NodeContext.MemoryPressureStatus = "True"
	idx.EvictedWithoutID = []kube.PodRef{ref("here", "node-a", state), ref("elsewhere", "node-b", state), ref("completed", "node-a", api.ContainerState{Kind: api.ContainerStateTerminated})}
	entries := newNotRunningScan().containers(idx, "node-a", at, nil)
	if len(entries) != 1 {
		t.Fatalf("the scan reports %d entries, want the one evicted Pod on this node: %+v", len(entries), entries)
	}
	entry := entries[0]
	if entry.PodName != "here" || entry.ContainerID != "" || entry.State != state || entry.Context.PodDisruption != evicted ||
		entry.Context.NodeMemoryPressure != "True" || !entry.CapturedAt.Equal(at) || entry.NodeName != "node-a" {
		t.Fatalf("the evicted Pod's container is reported as %+v", entry)
	}
}
