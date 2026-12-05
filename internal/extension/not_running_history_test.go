package extension

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
)

// A Pod whose containers are all not running has no history, because nothing
// is measured, but it exists: a schema 9 reader gets an empty series, not
// "not found". An older reader, which never sees such a Pod, still gets 404,
// as does a Pod nobody reported (ADR 0037 section 6).
func TestPodHistoryOfAPodWithNothingMeasuredIsEmptyAtSchema9(t *testing.T) {
	now := time.Now().UTC()
	store := collector.NewStore()
	snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: now,
		NotRunning: []api.NotRunningContainer{{Namespace: "shop", PodName: "worker-0", PodUID: "uid-worker", ContainerName: "worker",
			ContainerID: "worker-id", NodeName: "node-a", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}}}
	if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	handler := NewReadHandler(store, collector.DefaultHandlerOptions(time.Minute))
	cases := []struct {
		pod    string
		schema int
		want   int
	}{
		{"worker-0", api.NotRunningSnapshotSchemaVersion, http.StatusOK},
		{"worker-0", api.PodCgroupSnapshotSchemaVersion, http.StatusNotFound},
		{"unknown-0", api.NotRunningSnapshotSchemaVersion, http.StatusNotFound},
	}
	for _, tc := range cases {
		response := serveNodeRead(t, handler, "/namespaces/shop/pods/"+tc.pod+"/history", strconv.Itoa(tc.schema))
		if response.Code != tc.want {
			t.Fatalf("%s at schema %d: status %d, want %d: %s", tc.pod, tc.schema, response.Code, tc.want, response.Body.String())
		}
		if tc.want != http.StatusOK {
			continue
		}
		var history api.PodMemoryHistory
		decodeRead(t, response, &history)
		if len(history.Series) != 0 {
			t.Fatalf("series = %+v, want none", history.Series)
		}
	}
}
