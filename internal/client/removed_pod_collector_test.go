package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
)

// The direct and service-proxy connections read a removed Pod from the
// collector's own API. This runs the direct client against a real collector
// handler whose node has stopped listing one Pod.
func TestDirectConnectionReadsARemovedPodFromTheCollector(t *testing.T) {
	store := collector.NewStore()
	now := time.Now().UTC()
	container := func(namespace, pod string) api.ContainerSnapshot {
		return api.ContainerSnapshot{Namespace: namespace, PodName: pod, PodUID: "uid-" + namespace + "-" + pod, ContainerName: "app",
			ContainerID: "id-" + namespace + "-" + pod, NodeName: "node-a"}
	}
	post := func(at time.Time, containers ...api.ContainerSnapshot) {
		t.Helper()
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: at, Containers: containers}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
	}
	// "reused" is removed and then appears again as a new Pod of that name.
	earlier, again := container("shop", "reused"), container("shop", "reused")
	again.PodUID, again.ContainerID = "uid-shop-reused-2", "id-shop-reused-2"
	post(now.Add(-10*time.Second), container("shop", "checkout"), container("shop", "basket"), container("other", "ledger"), earlier)
	post(now.Add(-5*time.Second), container("shop", "basket"))
	post(now.Add(-2*time.Second), container("shop", "basket"), again)
	server := httptest.NewServer(collector.NewHandler(store, time.Minute, nil))
	defer server.Close()

	reader := NewCollectorClient(server.URL)
	var asRemovedReader RemovedPodReader = reader
	removed, err := asRemovedReader.RemovedPod(context.Background(), "shop", "checkout")
	if err != nil || removed.Snapshot.PodName != "checkout" || removed.Snapshot.Namespace != "shop" || removed.RemovedAt.IsZero() || removed.LastSeenAt.IsZero() {
		t.Fatalf("shop/checkout, which its node stopped listing, read as %+v err=%v; want its removed record with both times", removed, err)
	}
	if _, err := reader.RemovedPod(context.Background(), "shop", "reused"); err == nil {
		t.Fatal("shop/reused is running again, but the collector answered for it from the earlier Pod's removed record")
	}
	if _, err := reader.RemovedPod(context.Background(), "shop", "never-existed"); err == nil {
		t.Fatal("a Pod that never existed was answered as removed")
	}
	if _, err := reader.RemovedPod(context.Background(), "other", "checkout"); err == nil {
		t.Fatal("other/checkout was answered from shop/checkout's removed record")
	}

	// A client scoped to one namespace is refused another's removed Pod
	// before any request is sent.
	scope, err := NamespaceScope("shop")
	if err != nil {
		t.Fatal(err)
	}
	scoped := NewCollectorClient(server.URL)
	scoped.scope = scope
	if _, err := scoped.RemovedPod(context.Background(), "other", "ledger"); !IsForbidden(err) {
		t.Fatalf("a client scoped to shop read other/ledger's removed record: err=%v; want forbidden", err)
	}

	// A reader from before schema 9 cannot read a record's not-running
	// containers, so it is told nothing is held.
	request, _ := http.NewRequest(http.MethodGet, server.URL+"/api/v1/removed/pods/shop/checkout", nil)
	request.Header.Set(api.SnapshotSchemaHeader, "8")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("a schema 8 reader got status %d for a removed Pod; want 404", response.StatusCode)
	}
}

// A collector from before the route answers 404; the client must report no
// evidence, and must not accept a body that is not a removed record.
func TestRemovedPodFromAnOlderOrWrongCollectorIsNoEvidence(t *testing.T) {
	answers := map[string]string{
		"/api/v1/removed/pods/shop/current": `{"kind":"PodMemory","snapshot":{"namespace":"shop","podName":"current"}}`,
		"/api/v1/removed/pods/shop/other":   `{"kind":"RemovedPodMemory","removedAt":"2027-01-15T09:00:00Z","lastSeenAt":"2027-01-15T08:59:00Z","snapshot":{"namespace":"elsewhere","podName":"other"}}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, ok := answers[r.URL.Path]; ok {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	reader := NewCollectorClient(server.URL)
	for _, pod := range []string{"gone", "current", "other"} {
		if removed, err := reader.RemovedPod(context.Background(), "shop", pod); err == nil {
			t.Fatalf("shop/%s was accepted as removed evidence: %+v", pod, removed)
		}
	}
}
