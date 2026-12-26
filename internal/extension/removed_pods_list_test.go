package extension

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// removedPodsHandler seeds five Pods and then a snapshot that lists only a new
// Pod named ledger: one OOM-killed and one evicted in team-a, a healthy one, an
// OOM-killed one in team-b, and an OOM-killed ledger whose name the new Pod
// reuses, as a StatefulSet's replacement does.
func removedPodsHandler(t *testing.T) *ReadHandler {
	t.Helper()
	seen := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	pod := func(namespace, name, uid string, context api.ContainerContext) api.ContainerSnapshot {
		container := readContainer(namespace, uid, "container-"+uid, seen)
		container.PodName, container.Context = name, context
		return container
	}
	oomKilled := api.ContainerContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationExitCode: 137}
	evicted := api.ContainerContext{PodDisruption: api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure}}
	store := collector.NewStore()
	for index, containers := range [][]api.ContainerSnapshot{
		{pod("team-a", "killed", "uid-killed", oomKilled), pod("team-a", "evicted", "uid-evicted", evicted), pod("team-a", "healthy", "uid-healthy", api.ContainerContext{}),
			pod("team-b", "killed-b", "uid-killed-b", oomKilled), pod("team-a", "ledger", "uid-ledger-old", oomKilled)},
		{pod("team-a", "ledger", "uid-ledger-new", api.ContainerContext{})},
	} {
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: seen.Add(time.Duration(index) * time.Minute), Containers: containers}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatalf("snapshot %d: %v", index, err)
		}
	}
	handler := NewReadHandler(store, collector.DefaultHandlerOptions(10*time.Minute))
	handler.now = func() time.Time { return time.Now().UTC() }
	return handler
}

const (
	removedPodsTeamA = "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/pods?removed=true"
	removedPodsAll   = "/apis/memory.kubememlens.io/v1alpha1/pods?removed=true"
)

func removedNames(list api.RemovedPodMemoryList) map[string]string {
	names := map[string]string{}
	for _, item := range list.Items {
		names[item.Namespace+"/"+item.Name] = item.Snapshot.PodUID
	}
	return names
}

// The list holds the removed Pods of the scope that ended in an OOM kill or an
// eviction, never a healthy one, never another namespace's, and still the Pod
// whose name a current Pod has taken.
func TestReadHandlerListsRemovedPodsThatEndedBadlyInTheScope(t *testing.T) {
	handler := removedPodsHandler(t)
	var teamA api.RemovedPodMemoryList
	decodeRead(t, serveCurrentRead(t, handler, removedPodsTeamA), &teamA)
	want := map[string]string{"team-a/killed": "uid-killed", "team-a/evicted": "uid-evicted", "team-a/ledger": "uid-ledger-old"}
	if got := removedNames(teamA); teamA.Kind != "RemovedPodMemoryList" || len(got) != len(want) || got["team-a/killed"] != want["team-a/killed"] ||
		got["team-a/evicted"] != want["team-a/evicted"] || got["team-a/ledger"] != want["team-a/ledger"] || teamA.NotListed != 0 {
		t.Fatalf("removed Pods of team-a = kind %q, %v, not listed %d; want %v", teamA.Kind, got, teamA.NotListed, want)
	}
	for _, item := range teamA.Items {
		if item.RemovedAt.IsZero() || item.LastSeenAt.IsZero() || item.Snapshot.Freshness != api.EvidenceFreshnessStale {
			t.Fatalf("%s has removedAt %s, lastSeenAt %s, freshness %q", item.Name, item.RemovedAt, item.LastSeenAt, item.Snapshot.Freshness)
		}
	}
	var all api.RemovedPodMemoryList
	decodeRead(t, serveCurrentRead(t, handler, removedPodsAll), &all)
	if got := removedNames(all); len(got) != 4 || got["team-b/killed-b"] != "uid-killed-b" {
		t.Fatalf("removed Pods of every namespace = %v, want the three of team-a and team-b's one", got)
	}

	// The ordinary list is unchanged.
	var pods api.PodMemoryList
	decodeRead(t, serveCurrentRead(t, handler, "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/pods"), &pods)
	if pods.Kind != "PodMemoryList" || len(pods.Items) != 1 || pods.Items[0].Snapshot.PodUID != "uid-ledger-new" {
		t.Fatalf("Pod list of team-a = kind %q with %d items", pods.Kind, len(pods.Items))
	}
}

func TestReadHandlerBoundsTheRemovedPodListByTimeSchemaAndRetention(t *testing.T) {
	handler := removedPodsHandler(t)
	// The store stamped the removals with its own clock, so read five minutes on.
	handler.now = func() time.Time { return time.Now().UTC().Add(5 * time.Minute) }
	var recent api.RemovedPodMemoryList
	decodeRead(t, serveCurrentRead(t, handler, removedPodsTeamA+"&since=1m"), &recent)
	if len(recent.Items) != 0 {
		t.Fatalf("since=1m lists %d Pods removed five minutes ago", len(recent.Items))
	}
	var window api.RemovedPodMemoryList
	decodeRead(t, serveCurrentRead(t, handler, removedPodsTeamA+"&since=30m"), &window)
	if len(window.Items) != 3 {
		t.Fatalf("since=30m lists %d Pods, want 3", len(window.Items))
	}
	for _, bad := range []string{"0s", "-5m", "61m", "soon"} {
		assertStatus(t, serveCurrentRead(t, handler, removedPodsTeamA+"&since="+bad), http.StatusBadRequest, metav1.StatusReasonBadRequest)
	}
	assertStatus(t, serveCurrentRead(t, handler, "/apis/memory.kubememlens.io/v1alpha1/namespaces/team-a/pods?removed=yes"), http.StatusBadRequest, metav1.StatusReasonBadRequest)

	// A reader below schema 11 cannot be told an eviction.
	request := readRequest(t, removedPodsTeamA, true)
	request.Header.Set(api.SnapshotSchemaHeader, "10")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	assertStatus(t, recorder, http.StatusNotFound, metav1.StatusReasonNotFound)

	handler.now = func() time.Time { return time.Now().UTC().Add(collector.RemovedRetention) }
	var expired api.RemovedPodMemoryList
	decodeRead(t, serveCurrentRead(t, handler, removedPodsTeamA), &expired)
	if len(expired.Items) != 0 {
		t.Fatalf("%d removed Pods are listed after their retention", len(expired.Items))
	}
}

// Past the list's bound the newest removals are kept and the rest counted.
func TestRemovedPodsKeepsTheNewestAndCountsTheRest(t *testing.T) {
	seen := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	store := collector.NewStore()
	oomKilled := api.ContainerContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled"}
	names := []string{"first", "second", "third"}
	var all []api.ContainerSnapshot
	for _, name := range names {
		container := readContainer("team-a", "uid-"+name, "container-"+name, seen)
		container.PodName, container.Context = name, oomKilled
		all = append(all, container)
	}
	// Each snapshot drops one more Pod, so the removals are in name order.
	for index := 0; index <= len(all); index++ {
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: seen.Add(time.Duration(index) * time.Minute), Containers: all[min(index, len(all)):]}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	now := time.Now().UTC()
	keep := func(pod api.PodSnapshot) bool { return api.PodEndedOutcome(pod) != "" }
	pods, notListed := store.RemovedPods(collector.ReadScope{}, now, 10*time.Minute, now.Add(-time.Hour), 2, keep)
	if len(pods) != 2 || notListed != 1 || pods[0].Pod.PodName != "third" || pods[1].Pod.PodName != "second" {
		t.Fatalf("limit 2 gave %d Pods (%+v), %d not listed; want third then second and one not listed", len(pods), podNames(pods), notListed)
	}
	if none, left := store.RemovedPods(collector.ReadScope{}, now, 10*time.Minute, now.Add(-time.Hour), 2, func(api.PodSnapshot) bool { return false }); len(none) != 0 || left != 0 {
		t.Fatalf("a filter that keeps nothing gave %d Pods and %d not listed", len(none), left)
	}
}

func podNames(pods []collector.RemovedPod) []string {
	names := make([]string, len(pods))
	for index, pod := range pods {
		names[index] = pod.Pod.PodName
	}
	return names
}

// A Pod that lost one container but is still reported is not a removed Pod,
// though the store holds a removed record for the container that went.
func TestRemovedPodsLeavesOutAPodThatIsStillReported(t *testing.T) {
	seen := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	oomKilled := api.ContainerContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled"}
	app, sidecar := readContainer("team-a", "uid-api", "container-app", seen), readContainer("team-a", "uid-api", "container-sidecar", seen)
	app.Context, sidecar.Context, sidecar.ContainerName = oomKilled, oomKilled, "sidecar"
	store := collector.NewStore()
	for index, containers := range [][]api.ContainerSnapshot{{app, sidecar}, {app}} {
		for at := range containers {
			containers[at].CapturedAt = seen.Add(time.Duration(index) * time.Minute)
		}
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: seen.Add(time.Duration(index) * time.Minute), Containers: containers}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	if held := store.RemovedStats(now).Held; held != 1 {
		t.Fatalf("the store holds %d removed records, want the sidecar's one", held)
	}
	pods, notListed := store.RemovedPods(collector.ReadScope{}, now, 10*time.Minute, now.Add(-time.Hour), 10, func(api.PodSnapshot) bool { return true })
	if len(pods) != 0 || notListed != 0 {
		t.Fatalf("a Pod that is still reported is listed as removed: %v", podNames(pods))
	}
}
