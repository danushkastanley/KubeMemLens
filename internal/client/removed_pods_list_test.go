package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The client asks for the removed Pods of its own scope and window, and takes
// only a removed-Pod list for an answer: a collector from before this read
// ignores the parameter and returns the current Pods.
func TestRemovedPodsReadsTheScopeAndRefusesAnOrdinaryPodList(t *testing.T) {
	removedAt := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	var answer any
	var asked string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path + "?" + r.URL.RawQuery
		writeTestJSON(t, w, answer)
	}))
	defer server.Close()
	scope, err := NamespaceScope("shop")
	if err != nil {
		t.Fatal(err)
	}
	reader := newTestKubernetesAPIClient(t, server.URL, scope)

	answer = api.RemovedPodMemoryList{TypeMeta: metav1.TypeMeta{Kind: "RemovedPodMemoryList"}, NotListed: 3, Items: []api.RemovedPodMemory{
		{RemovedAt: removedAt, LastSeenAt: removedAt.Add(-5 * time.Second), Snapshot: api.PodSnapshot{Namespace: "shop", PodName: "checkout"}},
		{Snapshot: api.PodSnapshot{Namespace: "shop", PodName: "no-removal-time"}},
	}}
	list, err := reader.RemovedPods(context.Background(), 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Pods) != 1 || list.Pods[0].Snapshot.PodName != "checkout" || !list.Pods[0].RemovedAt.Equal(removedAt) || list.NotListed != 3 {
		t.Fatalf("removed Pods = %+v, not listed %d; want checkout alone and 3 not listed", list.Pods, list.NotListed)
	}
	if want := "/apis/memory.kubememlens.io/v1alpha1/namespaces/shop/pods?removed=true&since=30m0s"; asked != want {
		t.Fatalf("the client asked %s, want %s", asked, want)
	}

	answer = api.PodMemoryList{TypeMeta: metav1.TypeMeta{Kind: "PodMemoryList"}, Items: []api.PodMemory{{Snapshot: api.PodSnapshot{Namespace: "shop", PodName: "live"}}}}
	if list, err := reader.RemovedPods(context.Background(), 30*time.Minute); !IsNotFound(err) || len(list.Pods) != 0 {
		t.Fatalf("an ordinary Pod list was taken as removed Pods: %+v, %v", list.Pods, err)
	}
}
