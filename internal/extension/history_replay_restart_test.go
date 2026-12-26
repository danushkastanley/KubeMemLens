package extension

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/agent"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"k8s.io/client-go/rest"
)

// replayGeneration is one collector process: a store, its ingestion epoch and
// the handler in front of them.
func replayGeneration(t *testing.T, epoch string, clock *time.Time) (http.Handler, *collector.Store) {
	t.Helper()
	store := collector.NewStore()
	coordinator, err := NewCoordinator(store, CoordinatorOptions{
		Handler: collector.DefaultHandlerOptions(time.Minute), MaxAgents: 10, MaxRetired: 40,
		Now: func() time.Time { return *clock }, Epoch: epoch,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(coordinator, HandlerOptions{
		AgentUsername:    "system:serviceaccount:kube-memlens:kube-memlens-agent",
		MaxSnapshotBytes: 8 << 20, MaxConcurrent: 2, RequestsPerSec: 1000, Burst: 1000, MaxIdentities: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := newTestRouteMux()
	handler.Register(mux)
	return mux, store
}

// TestANewCollectorGenerationGetsItsNodesHistoryBack runs a real agent
// publisher and history buffer against a real collector handler, replaces the
// collector with an empty one under a new epoch, and requires the new
// generation to end up holding, for every Pod, the points the old generation
// held followed by its own, with the old ones marked as replayed (ADR 0039).
func TestANewCollectorGenerationGetsItsNodesHistoryBack(t *testing.T) {
	const pods, scansBefore, scansAfter = 45, 12, 6
	clock := time.Unix(1_800_000_000, 0).UTC()
	claims := testClaims("agent-pod-a", "node-a", "node-uid-a")
	var current atomic.Value
	var pages []int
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
	buffer := agent.NewHistoryBuffer(agent.DefaultHistoryBufferOptions())
	publisher.ReplayHistoryFrom(buffer)
	scan := func(step int) {
		clock = clock.Add(5 * time.Second)
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: clock}
		for pod := range pods {
			snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
				Namespace: "team-a", PodName: fmt.Sprintf("pod-%02d", pod), PodUID: fmt.Sprintf("uid-%02d", pod),
				ContainerName: "app", ContainerID: fmt.Sprintf("id-%02d", pod), CgroupPath: fmt.Sprintf("/kubepods/%02d", pod),
				Memory: model.MemoryBreakdown{TotalBytes: uint64(1000*pod + step), AnonBytes: uint64(step), OOMEvents: uint64(step / 3)},
			})
		}
		buffer.Record(snapshot)
		before := publisher.ReplayedSeries()
		if err := publisher.Publish(t.Context(), "node-uid-a", snapshot); err != nil {
			t.Fatalf("scan %d: %v", step, err)
		}
		pages = append(pages, int(publisher.ReplayedSeries()-before))
	}
	history := func(store *collector.Store, pod, schema int) []api.MemoryHistoryPoint {
		series, _ := store.ListPodHistoryWithReliability("team-a", fmt.Sprintf("pod-%02d", pod), "", clock, schema)
		if len(series) != 1 {
			t.Fatalf("pod-%02d has %d series at schema %d, want 1", pod, len(series), schema)
		}
		return series[0].Points
	}

	for step := range scansBefore {
		scan(step)
	}
	old := make([][]api.MemoryHistoryPoint, pods)
	for pod := range pods {
		old[pod] = history(oldStore, pod, api.HistoryReplaySnapshotSchemaVersion)
	}
	pages = nil

	newHandler, newStore := replayGeneration(t, "epoch-new", &clock)
	current.Store(newHandler)
	for step := scansBefore; step < scansBefore+scansAfter; step++ {
		scan(step)
	}

	// The first post in the new epoch carries no page; then 20, 20 and 5 Pods.
	if want := []int{0, 20, 20, 5, 0, 0}; !reflect.DeepEqual(pages, want) {
		t.Fatalf("Pod series sent beside each post were %v, want %v", pages, want)
	}
	for pod := range pods {
		live := history(newStore, pod, api.NotRunningSnapshotSchemaVersion)
		all := history(newStore, pod, api.HistoryReplaySnapshotSchemaVersion)
		if len(live) != scansAfter || len(all) != scansBefore+scansAfter {
			t.Fatalf("pod-%02d: the new generation holds %d live and %d total points, want %d and %d", pod, len(live), len(all), scansAfter, scansBefore+scansAfter)
		}
		for index := range all {
			if all[index].Replayed != (index < scansBefore) {
				t.Fatalf("pod-%02d: point %d has replayed=%t", pod, index, all[index].Replayed)
			}
			all[index].Replayed = false
		}
		if want := append(append([]api.MemoryHistoryPoint{}, old[pod]...), live...); !reflect.DeepEqual(all, want) {
			t.Fatalf("pod-%02d: the new generation's history is not the old generation's points followed by its own\ngot: %+v\nwant: %+v", pod, all, want)
		}
	}
	want := collector.HistoryReplayStats{NodesReplayed: 1, NodesExpected: 1, PointsAccepted: pods * scansBefore}
	if stats := newStore.HistoryReplayStats(); stats != want {
		t.Fatalf("replay stats %+v, want %+v", stats, want)
	}
}
