package collector

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/readerfields"
)

// everyEvidenceStore holds each kind of evidence added since v1.0.6: a
// not-running container, an eviction, CPU quota and throttling, CPU pressure,
// a Node under pressure, a removed record and replayed history.
func everyEvidenceStore(t *testing.T) *Store {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	store := NewStore()
	stalled := model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 60, Avg60: 50, TotalMicros: 900}, Full: model.PSIWindow{Avg10: 30, Avg60: 20, TotalMicros: 300}}
	container := func(pod string, tick uint64) api.ContainerSnapshot {
		cpu := model.CPU{Known: true, QuotaMicros: 10_000, PeriodMicros: 100_000, UsageKnown: true, UsageMicros: 5_000 * tick, ThrottlingKnown: true, Periods: 80 * tick, ThrottledPeriods: 40 * tick, ThrottledMicros: 900}
		return api.ContainerSnapshot{
			Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", ContainerID: "id-" + pod,
			Context: api.ContainerContext{
				WorkloadKind: "Deployment", WorkloadName: pod,
				CPU:           api.CPUResources{RequestMillis: 100, RequestKnown: true, LimitMillis: 100, LimitKnown: true},
				PodDisruption: api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: "node-pressure"},
			},
			Memory:    model.MemoryBreakdown{TotalBytes: 64 << 20, CPU: cpu, CPUPressure: stalled, IOPressure: stalled},
			PodCgroup: model.PodCgroupMemory{CPU: cpu, CPUPressure: stalled},
		}
	}
	waiting := api.NotRunningContainer{
		Namespace: "team-a", PodName: "crashing", PodUID: "uid-crashing", ContainerName: "app", ContainerID: "id-crashing",
		State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
	}
	for tick, pods := range [][]string{{"api", "gone"}, {"api", "gone"}, {"api"}} {
		snapshot := api.AgentSnapshot{
			SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: now.Add(time.Duration(tick-2) * 5 * time.Second),
			Environment:  api.NodeEnvironment{CgroupVersion: "v2", WorkloadContextAvailable: true},
			NotRunning:   []api.NotRunningContainer{waiting},
			NodePressure: model.NodePressure{Memory: stalled, CPU: stalled, IO: stalled},
		}
		for _, pod := range pods {
			snapshot.Containers = append(snapshot.Containers, container(pod, uint64(tick+1)))
		}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatalf("snapshot %d: %v", tick, err)
		}
	}
	earlier := now.Add(-time.Minute)
	replay := api.HistoryReplayPage{Series: []api.PodHistory{{
		Namespace: "team-a", PodName: "api", PodUID: "uid-api",
		Points: []api.MemoryHistoryPoint{{CapturedAt: earlier, TotalBytes: 1 << 20}, {CapturedAt: earlier.Add(5 * time.Second), TotalBytes: 2 << 20}},
	}}}
	if result := store.AcceptHistoryReplay("node-a", replay, now); result.PointsAccepted != 2 {
		t.Fatalf("history replay result %+v, want two points taken", result)
	}
	return store
}

// TestTheCollectorsOwnAPIGivesAV106ReaderNoFieldItDoesNotKnow reads every
// route a v1.0.6 CLI reads with --collector-url, asking for its schema. The
// Node list and the store document named no schema before, so a Node under
// pressure, a removed record or a replay made that CLI's read fail.
func TestTheCollectorsOwnAPIGivesAV106ReaderNoFieldItDoesNotKnow(t *testing.T) {
	known := readerfields.V106()
	handler := NewReadHandlerWithOptions(everyEvidenceStore(t), DefaultHandlerOptions(time.Minute))
	routes := []struct {
		path     string
		document any
	}{
		{"/api/v1/containers", []api.ContainerSnapshot{}},
		{"/api/v1/pages/containers", api.ContainerPage{}},
		{"/api/v1/pods", []api.PodSnapshot{}},
		{"/api/v1/namespaces", []api.NamespaceSnapshot{}},
		{"/api/v1/nodes", []api.NodeSnapshotStatus{}},
		{"/api/v1/workloads", []api.WorkloadSnapshot{}},
		{"/api/v1/history/pods/team-a/api", []api.PodHistory{}},
		{"/api/v1/debug/store", api.DebugStore{}},
	}
	shown := map[string]struct{}{}
	var documents []any
	for _, route := range routes {
		documents = append(documents, route.document)
		for _, schema := range []string{readerfields.V106Schema, fmt.Sprint(api.ReaderSnapshotSchemaVersion)} {
			request := httptest.NewRequest(http.MethodGet, route.path, nil)
			request.Header.Set(api.SnapshotSchemaHeader, schema)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Errorf("%s at schema %s: status %d: %s", route.path, schema, response.Code, response.Body.String())
				continue
			}
			var decoded any
			if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("%s at schema %s: %v", route.path, schema, err)
			}
			if schema != readerfields.V106Schema {
				readerfields.Unknown(decoded, route.document, known, map[string]struct{}{}, shown)
				continue
			}
			refused := map[string]struct{}{}
			readerfields.Unknown(decoded, route.document, known, refused, map[string]struct{}{})
			if len(refused) > 0 {
				t.Errorf("%s gives a v1.0.6 reader %d fields it refuses: %s", route.path, len(refused), strings.Join(readerfields.Sorted(refused), ", "))
			}
		}
	}
	uncovered := readerfields.Added(known, documents...)
	for field := range shown {
		delete(uncovered, field)
	}
	// This API serves live points only, to every reader, so it never writes
	// the mark of a replayed point.
	delete(uncovered, "api.MemoryHistoryPoint.replayed")
	if len(uncovered) > 0 {
		t.Errorf("%d fields added since v1.0.6 are shown by no route at the current schema, so this test does not cover them: %s", len(uncovered), strings.Join(readerfields.Sorted(uncovered), ", "))
	}
}
