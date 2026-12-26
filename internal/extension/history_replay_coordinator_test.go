package extension

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
)

func replayPage(at time.Time) *api.HistoryReplayPage {
	return &api.HistoryReplayPage{Series: []api.PodHistory{{
		Namespace: "default", PodName: "pod-a", PodUID: "workload-pod-uid",
		Points: []api.MemoryHistoryPoint{{CapturedAt: at, TotalBytes: 7}},
	}}}
}

func replayedPoints(store *collector.Store, now time.Time) int {
	series, _ := store.ListPodHistoryWithReliability("default", "pod-a", "", now, api.HistoryReplaySnapshotSchemaVersion)
	count := 0
	for _, item := range series {
		for _, point := range item.Points {
			if point.Replayed {
				count++
			}
		}
	}
	return count
}

func TestCoordinatorTakesAReplayPageOnceBesideAnAcceptedSnapshot(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := collector.NewStore()
	coordinator := testCoordinator(t, store, now, 10)
	claims := testClaims("pod-a", "node-a", "node-uid-a")
	if _, _, err := coordinator.Accept(claims, testRequest(now.Add(-10*time.Second), "epoch-a", 1, "node-a", "node-uid-a")); err != nil {
		t.Fatal(err)
	}
	request := testRequest(now.Add(-5*time.Second), "epoch-a", 2, "node-a", "node-uid-a")
	request.Replay = replayPage(now.Add(-30 * time.Second))
	if _, _, err := coordinator.Accept(claims, request); err != nil {
		t.Fatal(err)
	}
	if got := replayedPoints(store, now); got != 1 {
		t.Fatalf("%d replayed points held after an accepted post with a page of one, want 1", got)
	}
	if _, duplicate, err := coordinator.Accept(claims, request); err != nil || !duplicate || replayedPoints(store, now) != 1 {
		t.Fatalf("the same request again: duplicate=%t err=%v, %d replayed points held; want a duplicate that adds nothing", duplicate, err, replayedPoints(store, now))
	}
	changed := request
	changed.Replay = replayPage(now.Add(-40 * time.Second))
	_, _, err := coordinator.Accept(claims, changed)
	assertIngestionCode(t, err, "sequence_conflict")
}

func TestCoordinatorRefusesAReplayPageThatBreaksTheProtocol(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := collector.NewStore()
	coordinator := testCoordinator(t, store, now, 10)
	claims := testClaims("pod-a", "node-a", "node-uid-a")
	if _, _, err := coordinator.Accept(claims, testRequest(now.Add(-10*time.Second), "epoch-a", 1, "node-a", "node-uid-a")); err != nil {
		t.Fatal(err)
	}
	older := testRequest(now.Add(-5*time.Second), "epoch-a", 2, "node-a", "node-uid-a")
	older.Snapshot.SchemaVersion = api.NotRunningSnapshotSchemaVersion
	older.Replay = replayPage(now.Add(-30 * time.Second))
	_, _, err := coordinator.Accept(claims, older)
	assertIngestionCode(t, err, "invalid_snapshot")
	if got := replayedPoints(store, now); got != 0 {
		t.Fatalf("a page beside a schema 9 snapshot left %d replayed points", got)
	}
	// The refused request did not use its sequence: the same one is accepted.
	if _, _, err := coordinator.Accept(claims, testRequest(now.Add(-5*time.Second), "epoch-a", 2, "node-a", "node-uid-a")); err != nil {
		t.Fatalf("the sequence of a refused request could not be used again: %v", err)
	}
}

func TestCoordinatorRefusesAReplayPageFromTheNodeContextProducer(t *testing.T) {
	now := time.Now().UTC()
	store := collector.NewStore()
	if err := store.ReconcileNodeIdentities(map[string]string{"node-a": "node-uid-a"}, now); err != nil {
		t.Fatal(err)
	}
	coordinator := testCoordinator(t, store, now, 4)
	if _, _, err := coordinator.Accept(testClaims("cgroup-pod", "node-a", "node-uid-a"), testRequest(now, "epoch-a", 1, "node-a", "node-uid-a")); err != nil {
		t.Fatal(err)
	}
	node := testClaims("node-pod", "node-a", "node-uid-a")
	node.Role = NodeContextProducer
	request := nodeRequest(now, 1)
	request.Snapshot.SchemaVersion = api.HistoryReplaySnapshotSchemaVersion
	if _, _, err := coordinator.Accept(node, request); err != nil {
		t.Fatalf("a Node-context request at schema 10 with no page was refused: %v", err)
	}
	request = nodeRequest(now.Add(time.Second), 2)
	request.Snapshot.SchemaVersion = api.HistoryReplaySnapshotSchemaVersion
	request.Replay = replayPage(now.Add(-30 * time.Second))
	_, _, err := coordinator.Accept(node, request)
	assertIngestionCode(t, err, "invalid_snapshot")
	if got := replayedPoints(store, now); got != 0 {
		t.Fatalf("the Node-context producer replayed %d Pod history points", got)
	}
}

func TestCoordinatorDropsAPageForAnotherNodeAndKeepsTheSnapshot(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := collector.NewStore()
	coordinator := testCoordinator(t, store, now, 10)
	claims := testClaims("pod-a", "node-a", "node-uid-a")
	if _, _, err := coordinator.Accept(claims, testRequest(now.Add(-10*time.Second), "epoch-a", 1, "node-a", "node-uid-a")); err != nil {
		t.Fatal(err)
	}
	request := testRequest(now.Add(-5*time.Second), "epoch-a", 2, "node-a", "node-uid-a")
	request.Replay = replayPage(now.Add(-30 * time.Second))
	request.Replay.Series[0].NodeName = "node-b"
	response, _, err := coordinator.Accept(claims, request)
	if err != nil || !response.Accepted {
		t.Fatalf("a snapshot was refused because the page beside it named another node: %v", err)
	}
	if got := replayedPoints(store, now); got != 0 {
		t.Fatalf("node-a replayed %d points for node-b", got)
	}
	if stats := store.HistoryReplayStats(); stats.PointsRejected != 1 || stats.NodesReplayed != 0 {
		t.Fatalf("the dropped point is not counted: %+v", stats)
	}
}
