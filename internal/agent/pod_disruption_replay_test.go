package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

// A schema 10 collector decodes strictly, so a removed record replayed to it
// must not carry the eviction; a schema 11 collector gets it (ADR 0040).
func TestAReplayPageCarriesTheEvictionOnlyToASchema11Collector(t *testing.T) {
	start := time.Unix(1_800_000_000, 0).UTC()
	evicted := api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure}
	entry := api.NotRunningContainer{Namespace: "shop", PodName: "checkout", PodUID: "uid-checkout", ContainerName: "app", ContainerID: "id-app", NodeName: "node-a",
		CapturedAt: start, State: api.ContainerState{Kind: api.ContainerStateTerminated, ExitCode: 137}, Context: api.ContainerContext{PodDisruption: evicted}}
	for _, schema := range []int{api.HistoryReplaySnapshotSchemaVersion, api.PodDisruptionSnapshotSchemaVersion} {
		buffer := NewRemovedBuffer()
		buffer.Record(api.AgentSnapshot{NodeName: "node-a", CapturedAt: start, NotRunning: []api.NotRunningContainer{entry}})
		buffer.Record(api.AgentSnapshot{NodeName: "node-a", CapturedAt: start.Add(5 * time.Second)})
		replay := historyReplay{removed: buffer, active: true, before: start.Add(time.Minute), sent: map[string]struct{}{}, sentRemoved: map[removedrecords.Key]struct{}{}}
		page := replay.page(schema, start.Add(time.Minute))
		if page == nil || len(page.Removed) != 1 || page.Removed[0].NotRunning == nil {
			t.Fatalf("schema %d: the page does not carry the removed record: %+v", schema, page)
		}
		body, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		carries := strings.Contains(string(body), "podDisruption")
		if want := schema >= api.PodDisruptionSnapshotSchemaVersion; carries != want {
			t.Fatalf("schema %d: page carries the eviction = %v, want %v: %s", schema, carries, want, body)
		}
	}
}
