package extension

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A Pod in team-a and one in team-b, both named api, are reported once and
// then gone from the node's next snapshot. The store stamps a removal with its
// own clock, so the fixture is placed just before the real time.
func removedPodHandler(t *testing.T) (*ReadHandler, time.Time) {
	t.Helper()
	seen := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	store := collector.NewStore()
	teamA, teamB := readContainer("team-a", "uid-a", "container-a", seen), readContainer("team-b", "uid-b", "container-b", seen)
	teamA.Memory.TotalBytes = 64 << 20
	other := readContainer("team-a", "uid-live", "container-live", seen)
	other.PodName = "worker"
	// An earlier Pod that had the name of one that is current now.
	earlier := readContainer("team-a", "uid-earlier", "container-earlier", seen)
	earlier.PodName = "worker"
	for index, containers := range [][]api.ContainerSnapshot{{teamA, teamB, earlier}, {other}} {
		snapshot := api.AgentSnapshot{NodeName: "node-a", CapturedAt: seen.Add(time.Duration(index) * time.Minute), Containers: containers}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatalf("snapshot %d: %v", index, err)
		}
	}
	handler := NewReadHandler(store, collector.DefaultHandlerOptions(10*time.Minute))
	handler.now = func() time.Time { return time.Now().UTC() }
	return handler, seen
}

// serveCurrentRead reads as a current client does: it names the snapshot schema
// it understands. A request without one is treated as an older reader.
func serveCurrentRead(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	request := readRequest(t, path, true)
	request.Header.Set(api.SnapshotSchemaHeader, strconv.Itoa(api.ReaderSnapshotSchemaVersion))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

const removedPodPath = "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/pods/api"

func TestReadHandlerServesARemovedPodOnlyWhenAskedAndOnlyInItsNamespace(t *testing.T) {
	handler, seen := removedPodHandler(t)

	assertStatus(t, serveCurrentRead(t, handler, removedPodPath), http.StatusNotFound, metav1.StatusReasonNotFound)

	var removed api.RemovedPodMemory
	decodeRead(t, serveCurrentRead(t, handler, removedPodPath+"?removed=true"), &removed)
	if removed.Kind != "RemovedPodMemory" || removed.Namespace != "team-a" || removed.Snapshot.PodUID != "uid-a" {
		t.Fatalf("removed Pod of team-a = kind %q, namespace %q, UID %q", removed.Kind, removed.Namespace, removed.Snapshot.PodUID)
	}
	if !removed.LastSeenAt.Equal(seen) || removed.RemovedAt.IsZero() || removed.Snapshot.Memory.TotalBytes != 64<<20 {
		t.Fatalf("removed Pod has lastSeenAt %s, removedAt %s, total %d; want last seen %s and the last recorded 64 MiB",
			removed.LastSeenAt, removed.RemovedAt, removed.Snapshot.Memory.TotalBytes, seen)
	}
	if removed.Snapshot.Freshness != api.EvidenceFreshnessStale {
		t.Fatalf("removed Pod evidence is marked %q, want stale", removed.Snapshot.Freshness)
	}

	for name, path := range map[string]string{
		"a namespace that never had the Pod": "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-c/pods/api?removed=true",
		"a name that a current Pod has now":  "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/pods/worker?removed=true",
	} {
		if response := serveCurrentRead(t, handler, path); response.Code != http.StatusNotFound {
			t.Fatalf("removed read of %s answered %d, want 404", name, response.Code)
		}
	}
	assertStatus(t, serveCurrentRead(t, handler, removedPodPath+"?removed=yes"), http.StatusBadRequest, metav1.StatusReasonBadRequest)

	// The list never includes it.
	var pods api.PodMemoryList
	decodeRead(t, serveCurrentRead(t, handler, "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/pods"), &pods)
	if len(pods.Items) != 1 || pods.Items[0].Snapshot.PodName != "worker" {
		t.Fatalf("Pod list of team-a has %d items; the removed Pod must not be listed", len(pods.Items))
	}
}

func TestReadHandlerRefusesARemovedPodToAReaderBelowSchemaNine(t *testing.T) {
	handler, _ := removedPodHandler(t)
	request := readRequest(t, removedPodPath+"?removed=true", true)
	request.Header.Set(api.SnapshotSchemaHeader, "8")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	assertStatus(t, recorder, http.StatusNotFound, metav1.StatusReasonNotFound)
}

func TestReadHandlerStopsServingARemovedPodAfterItsRetention(t *testing.T) {
	handler, _ := removedPodHandler(t)
	handler.now = func() time.Time { return time.Now().UTC().Add(collector.RemovedRetention) }
	assertStatus(t, serveCurrentRead(t, handler, removedPodPath+"?removed=true"), http.StatusNotFound, metav1.StatusReasonNotFound)
}
