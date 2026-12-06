package collector

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// notRunningFixture is a store with measured Pods, Pods whose containers are
// all not running, and measured Pods with one container not running, spread
// over two nodes and two namespaces.
type notRunningFixture struct {
	store      *Store
	now        time.Time
	measured   map[string]bool // Pod name -> has a not-running container too
	unmeasured map[string]bool
	containers map[string]bool // container ID
	notRunning map[string]bool // container ID
}

func newNotRunningFixture(t *testing.T, seed uint64) notRunningFixture {
	t.Helper()
	random := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	now := time.Unix(1_800_000_000, 0).UTC()
	fixture := notRunningFixture{store: NewStore(), now: now, measured: map[string]bool{}, unmeasured: map[string]bool{},
		containers: map[string]bool{}, notRunning: map[string]bool{}}
	for _, node := range []string{"node-a", "node-b"} {
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: node, CapturedAt: now}
		for pod := range random.IntN(6) {
			namespace := []string{"team-a", "team-b"}[random.IntN(2)]
			name := fmt.Sprintf("%s-pod-%d", node, pod)
			kind := random.IntN(3) // 0 measured, 1 unmeasured, 2 measured with a not-running container
			if kind != 1 {
				for container := range 1 + random.IntN(2) {
					id := fmt.Sprintf("%s-c%d", name, container)
					snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
						Namespace: namespace, PodName: name, PodUID: "uid-" + name, ContainerName: fmt.Sprintf("c%d", container),
						ContainerID: id, NodeName: node,
					})
					fixture.containers[id] = true
				}
				fixture.measured[name] = kind == 2
			} else {
				fixture.unmeasured[name] = true
			}
			if kind != 0 {
				for container := range 1 + random.IntN(2) {
					id := fmt.Sprintf("%s-n%d", name, container)
					snapshot.NotRunning = append(snapshot.NotRunning, api.NotRunningContainer{
						Namespace: namespace, PodName: name, PodUID: "uid-" + name, ContainerName: fmt.Sprintf("n%d", container),
						ContainerID: id, NodeName: node,
						State:   api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
						Context: api.ContainerContext{RestartCount: 3},
					})
					fixture.notRunning[id] = true
				}
			}
		}
		if err := ValidateSnapshot(snapshot, now, DefaultHandlerOptions(time.Minute)); err != nil {
			t.Fatalf("fixture snapshot is invalid: %v", err)
		}
		if _, err := fixture.store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatalf("ReplaceNodeSnapshot: %v", err)
		}
	}
	return fixture
}

// Paging Pods, Pod summaries and containers at any page size reaches every
// record exactly once, holds at most the limit, and never returns an empty
// page with a continuation token, which released clients refuse. Below schema 9 a Pod with no measured
// container is never listed and nothing carries notRunning; at schema 9 every
// Pod is listed and carries exactly its own not-running containers.
func FuzzNotRunningPaging(f *testing.F) {
	for _, seed := range []uint64{1, 2, 7, 42, 1 << 40} {
		f.Add(seed, uint8(0))
		f.Add(seed, uint8(2))
	}
	f.Fuzz(func(t *testing.T, seed uint64, rawLimit uint8) {
		fixture := newNotRunningFixture(t, seed)
		limit := int(rawLimit%5) + 1
		for _, schema := range []int{api.PodCgroupSnapshotSchemaVersion, api.NotRunningSnapshotSchemaVersion} {
			for _, summaries := range []bool{false, true} {
				fixture.checkPodPages(t, schema, limit, summaries)
			}
			fixture.checkContainerPages(t, schema, limit, func(query url.Values) (api.ContainerPage, error) {
				return fixture.store.PageContainersScoped(ReadScope{}, fixture.now, time.Minute, query, "fuzz:containers", schema)
			})
			fixture.checkContainerPages(t, schema, limit, fixture.directContainerPage(t, schema))
			fixture.checkPodReads(t, schema)
		}
	})
}

func (f notRunningFixture) checkPodPages(t *testing.T, schema, limit int, summaries bool) {
	t.Helper()
	seen := map[string]bool{}
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	for range len(f.measured) + len(f.unmeasured) + 1 {
		var page ScopedPodPage
		var err error
		if summaries {
			page, err = f.store.PagePodSummariesScoped(ReadScope{}, f.now, time.Minute, query, "fuzz:pods", 1<<20, schema)
		} else {
			page, err = f.store.PagePodsScoped(ReadScope{}, f.now, time.Minute, query, "fuzz:pods", 1<<20, schema)
		}
		if err != nil {
			t.Fatalf("schema %d summaries=%t: %v", schema, summaries, err)
		}
		if len(page.Items) == 0 && page.Continue != "" {
			t.Fatalf("schema %d summaries=%t limit %d: empty page with a continuation token", schema, summaries, limit)
		}
		for _, pod := range page.Items {
			if seen[pod.PodName] {
				t.Fatalf("schema %d summaries=%t: Pod %s listed twice", schema, summaries, pod.PodName)
			}
			seen[pod.PodName] = true
			f.checkPod(t, schema, summaries, pod)
		}
		if page.Continue == "" {
			break
		}
		query.Set("continue", page.Continue)
	}
	for name := range f.measured {
		if !seen[name] {
			t.Fatalf("schema %d summaries=%t: measured Pod %s was never listed", schema, summaries, name)
		}
	}
	for name := range f.unmeasured {
		if seen[name] != (schema >= api.NotRunningSnapshotSchemaVersion) {
			t.Fatalf("schema %d summaries=%t: Pod %s with no measured container listed=%t", schema, summaries, name, seen[name])
		}
	}
}

func (f notRunningFixture) checkPod(t *testing.T, schema int, summary bool, pod api.PodSnapshot) {
	t.Helper()
	if f.unmeasured[pod.PodName] {
		if len(pod.Containers) != 0 || len(pod.NotRunning) == 0 || api.PodIsMeasured(pod) || pod.Memory.TotalBytes != 0 {
			t.Fatalf("schema %d: Pod %s with no measured container is shown as measured: %+v", schema, pod.PodName, pod)
		}
		return
	}
	wantNotRunning := schema >= api.NotRunningSnapshotSchemaVersion && f.measured[pod.PodName] && !summary
	if (len(pod.NotRunning) > 0) != wantNotRunning || !api.PodIsMeasured(pod) {
		t.Fatalf("schema %d summary=%t: Pod %s carries %d not-running containers", schema, summary, pod.PodName, len(pod.NotRunning))
	}
	for _, entry := range pod.NotRunning {
		if entry.PodName != pod.PodName || !f.notRunning[entry.ContainerID] {
			t.Fatalf("Pod %s carries another Pod's not-running container %s", pod.PodName, entry.ContainerID)
		}
	}
}

func (f notRunningFixture) checkContainerPages(t *testing.T, schema, limit int, read func(url.Values) (api.ContainerPage, error)) {
	t.Helper()
	containers, notRunning := map[string]int{}, map[string]int{}
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	for range len(f.containers) + len(f.notRunning) + 2 {
		page, err := read(query)
		if err != nil {
			t.Fatalf("schema %d: %v", schema, err)
		}
		// Below schema 9 a page is judged by its containers alone, as released
		// clients judge it. At schema 9 not-running containers are records of
		// the page too: they count towards the limit, so no page grows without
		// bound, and a page of them alone is not empty.
		records := len(page.Items)
		if schema >= api.NotRunningSnapshotSchemaVersion {
			records += len(page.NotRunning)
		}
		if records == 0 && page.Continue != "" {
			t.Fatalf("schema %d limit %d: empty container page with a continuation token", schema, limit)
		}
		if records > limit {
			t.Fatalf("schema %d limit %d: container page holds %d records", schema, limit, records)
		}
		for _, item := range page.Items {
			containers[item.ContainerID]++
		}
		for _, entry := range page.NotRunning {
			notRunning[entry.ContainerID]++
		}
		if page.Continue == "" {
			break
		}
		query.Set("continue", page.Continue)
	}
	for id := range f.containers {
		if containers[id] != 1 {
			t.Fatalf("schema %d: container %s read %d times", schema, id, containers[id])
		}
	}
	want := 0
	if schema >= api.NotRunningSnapshotSchemaVersion {
		want = 1
	}
	for id := range f.notRunning {
		if notRunning[id] != want {
			t.Fatalf("schema %d limit %d: not-running container %s read %d times, want %d", schema, limit, id, notRunning[id], want)
		}
	}
}

// directContainerPage reads /api/v1/pages/containers as a direct client does.
func (f notRunningFixture) directContainerPage(t *testing.T, schema int) func(url.Values) (api.ContainerPage, error) {
	handler := NewHandler(f.store, time.Hour, func(string, ...any) {})
	return func(query url.Values) (api.ContainerPage, error) {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/pages/containers?"+query.Encode(), nil)
		request.Header.Set(api.SnapshotSchemaHeader, strconv.Itoa(schema))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		var page api.ContainerPage
		if response.Code != http.StatusOK {
			return page, fmt.Errorf("status %d: %s", response.Code, response.Body.String())
		}
		decoder := json.NewDecoder(response.Body)
		decoder.DisallowUnknownFields()
		return page, decoder.Decode(&page)
	}
}

// checkPodReads checks the single Pod read and the direct Pod list.
func (f notRunningFixture) checkPodReads(t *testing.T, schema int) {
	t.Helper()
	for name := range f.unmeasured {
		pod, found, err := f.store.GetPodBounded(namespaceOf(f, name), name, f.now, time.Minute, 1<<20, schema)
		if err != nil || found != (schema >= api.NotRunningSnapshotSchemaVersion) {
			t.Fatalf("schema %d: GetPodBounded(%s) found=%t err=%v", schema, name, found, err)
		}
		if found && api.PodIsMeasured(pod) {
			t.Fatalf("schema %d: Pod %s with no measured container read as measured", schema, name)
		}
	}
	if schema < api.NotRunningSnapshotSchemaVersion {
		// An older reader's direct Pod list is what it was before schema 9:
		// built from measured containers alone, so no restart of a container
		// that is not running reaches a measured Pod's context.
		want, err := json.Marshal(api.SnapshotView(f.store.ListPods(f.now, time.Minute), schema))
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodGet, "/api/v1/pods", nil)
		request.Header.Set(api.SnapshotSchemaHeader, strconv.Itoa(schema))
		response := httptest.NewRecorder()
		NewHandler(f.store, time.Hour, func(string, ...any) {}).ServeHTTP(response, request)
		if got := bytes.TrimSpace(response.Body.Bytes()); !bytes.Equal(got, want) {
			t.Fatalf("schema %d direct Pod list differs from the measured Pods:\n got %s\nwant %s", schema, got, want)
		}
	}
	listed := api.SnapshotView(f.store.ListPodsWithNotRunning(f.now, time.Minute), schema).([]api.PodSnapshot)
	unmeasured := slices.ContainsFunc(listed, func(pod api.PodSnapshot) bool { return f.unmeasured[pod.PodName] })
	if unmeasured != (schema >= api.NotRunningSnapshotSchemaVersion && len(f.unmeasured) > 0) {
		t.Fatalf("schema %d: direct Pod list includes Pods with no measured container=%t", schema, unmeasured)
	}
}

func namespaceOf(f notRunningFixture, podName string) string {
	for _, entry := range f.store.ListNotRunningScoped(ReadScope{}, f.now, time.Minute) {
		if entry.PodName == podName {
			return entry.Namespace
		}
	}
	return ""
}
