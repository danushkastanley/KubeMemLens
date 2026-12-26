package extension

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/agent"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"k8s.io/client-go/rest"
)

// TestANewCollectorGenerationGetsItsNodesRemovedPodsBack runs a real agent
// publisher with both buffers against a real collector handler. Two Pods are
// removed, the collector is replaced by an empty one under a new epoch, and a
// third Pod is removed after that. The new generation must hold the first two
// as the old one did, with the agent's removal times and marked as given
// back, and the third as its own observation (ADR 0039).
func TestANewCollectorGenerationGetsItsNodesRemovedPodsBack(t *testing.T) {
	// The store stamps its own removals with the wall clock, so the scans run
	// in the last minute of real time.
	clock := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	claims := testClaims("agent-pod-a", "node-a", "node-uid-a")
	var current atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current.Load().(http.Handler).ServeHTTP(w, withClaims(r, claims))
	}))
	defer server.Close()
	oldHandler, oldStore := replayGeneration(t, "epoch-old", &clock)
	current.Store(oldHandler)
	publisher, err := agent.NewSnapshotPublisher(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	history, removed := agent.NewHistoryBuffer(agent.DefaultHistoryBufferOptions()), agent.NewRemovedBuffer()
	publisher.ReplayHistoryFrom(history)
	publisher.ReplayRemovedFrom(removed)
	scannedAt := map[int]time.Time{}
	scan := func(step int, pods ...string) {
		clock = clock.Add(5 * time.Second)
		scannedAt[step] = clock
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: clock}
		for _, pod := range pods {
			snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
				Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", ContainerID: "id-" + pod,
				CgroupPath: "/kubepods/" + pod, Memory: model.MemoryBreakdown{TotalBytes: uint64(4096 * (step + 1)), OOMEvents: 2},
			})
		}
		history.Record(snapshot)
		removed.Record(snapshot)
		if err := publisher.Publish(t.Context(), "node-uid-a", snapshot); err != nil {
			t.Fatalf("scan %d: %v", step, err)
		}
	}

	scan(1, "keep", "gone-a", "gone-b", "late")
	scan(2, "keep", "gone-a", "gone-b", "late")
	scan(3, "keep", "gone-b", "late") // gone-a removed
	scan(4, "keep", "late")           // gone-b removed
	oldA, foundA := oldStore.RemovedPod("team-a", "gone-a", clock)
	oldB, foundB := oldStore.RemovedPod("team-a", "gone-b", clock)
	if !foundA || !foundB {
		t.Fatalf("the old generation holds gone-a=%t gone-b=%t", foundA, foundB)
	}

	newHandler, newStore := replayGeneration(t, "epoch-new", &clock)
	current.Store(newHandler)
	scan(5, "keep", "late") // adopts the new epoch; no page yet
	if held := newStore.RemovedStats(clock).Held; held != 0 {
		t.Fatalf("the new generation holds %d removed records before any page was sent", held)
	}
	scan(6, "keep", "late") // carries the page
	scan(7, "keep")         // late removed, seen by the new generation itself
	scan(8, "keep")

	if got := publisher.ReplayedRemovals(); got != 2 {
		t.Fatalf("the agent counts %d removed records replayed, want 2", got)
	}
	for name, old := range map[string]struct {
		pod       api.PodSnapshot
		removedAt time.Time
		lastSeen  time.Time
	}{"gone-a": {oldA.Pod, scannedAt[3], scannedAt[2]}, "gone-b": {oldB.Pod, scannedAt[4], scannedAt[3]}} {
		got, found := newStore.RemovedPod("team-a", name, clock)
		if !found {
			t.Fatalf("%s: the new generation does not hold the removed Pod", name)
		}
		if !got.RemovedAt.Equal(old.removedAt) || !got.LastSeenAt.Equal(old.lastSeen) {
			t.Fatalf("%s: removed at %s, last seen %s; want %s and %s, the agent's own times", name, got.RemovedAt, got.LastSeenAt, old.removedAt, old.lastSeen)
		}
		if !reflect.DeepEqual(got.Pod, old.pod) {
			t.Fatalf("%s: the new generation's last state differs from the old generation's\ngot:  %+v\nwant: %+v", name, got.Pod, old.pod)
		}
	}
	if _, found := newStore.RemovedPod("team-a", "late", clock); !found {
		t.Fatal("the Pod removed after the restart is not held")
	}
	if stats := newStore.RemovedStats(clock); stats.Held != 3 || stats.Replayed != 2 {
		t.Fatalf("the new generation holds %d removed records, %d of them given back; want 3 and 2", stats.Held, stats.Replayed)
	}
	if _, found := newStore.RemovedPod("team-a", "keep", clock); found {
		t.Fatal("a running Pod is held as removed")
	}
}
