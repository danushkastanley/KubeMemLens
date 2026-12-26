package agent

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

func nodeSnapshotOf(at time.Time, pods ...string) api.AgentSnapshot {
	snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: at}
	for _, pod := range pods {
		snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
			Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", ContainerID: "id-" + pod,
		})
	}
	return snapshot
}

func removedPods(page []api.ReplayedRemoval) []string {
	names := []string{}
	for _, removal := range page {
		names = append(names, removal.Container.PodName)
	}
	return names
}

func TestRemovedBufferKeepsWhatTheNodeStoppedListing(t *testing.T) {
	start := time.Unix(1_800_000_000, 0).UTC()
	buffer := NewRemovedBuffer()
	buffer.Record(nodeSnapshotOf(start, "api", "first-gone", "second-gone", "back"))
	buffer.Record(nodeSnapshotOf(start.Add(5*time.Second), "api", "second-gone", "back"))
	buffer.Record(nodeSnapshotOf(start.Add(10*time.Second), "api"))
	buffer.Record(nodeSnapshotOf(start.Add(15*time.Second), "api", "back"))
	// An older snapshot arriving late must not undo any of that.
	buffer.Record(nodeSnapshotOf(start.Add(12 * time.Second)))
	now := start.Add(20 * time.Second)

	page := buffer.ReplayPage(now, now, map[removedrecords.Key]struct{}{}, 10)
	if got := removedPods(page); len(got) != 2 || got[0] != "first-gone" || got[1] != "second-gone" {
		t.Fatalf("records held for %v, want first-gone then second-gone: api is still listed and back was listed again", got)
	}
	if !page[0].RemovedAt.Equal(start.Add(5*time.Second)) || !page[0].LastSeenAt.Equal(start) {
		t.Fatalf("first-gone removed at %s, last seen %s; want the capture times of the first snapshot without it and the last with it", page[0].RemovedAt, page[0].LastSeenAt)
	}
	if got := removedPods(buffer.ReplayPage(start.Add(10*time.Second), now, map[removedrecords.Key]struct{}{}, 10)); len(got) != 1 || got[0] != "first-gone" {
		t.Fatalf("records removed before the second removal: %v, want first-gone only", got)
	}
	sent := map[removedrecords.Key]struct{}{removalKey(page[0]): {}}
	if got := removedPods(buffer.ReplayPage(now, now, sent, 10)); len(got) != 1 || got[0] != "second-gone" {
		t.Fatalf("after first-gone was sent the page holds %v", got)
	}
	if got := removedPods(buffer.ReplayPage(now, now, map[removedrecords.Key]struct{}{}, 1)); len(got) != 1 || got[0] != "first-gone" {
		t.Fatalf("a page of one holds %v, want the oldest removal", got)
	}
	if got := buffer.ReplayPage(now.Add(2*time.Hour), now.Add(2*time.Hour), map[removedrecords.Key]struct{}{}, 10); len(got) != 0 {
		t.Fatalf("%d records are offered two hours on, past their one-hour retention", len(got))
	}
	if held := buffer.Stats(now).Held; held != 2 {
		t.Fatalf("%d records held, want 2", held)
	}
}
