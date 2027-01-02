package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/readerfields"
	"k8s.io/apiserver/pkg/authorization/authorizer"
)

// everyEvidenceHandler serves a collector that holds each kind of evidence
// added since v1.0.6: a not-running container, an eviction, CPU quota and
// throttling, CPU pressure, a Node under pressure, a removed record and
// replayed history.
func everyEvidenceHandler(t *testing.T) *ReadHandler {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	store := collector.NewStore()
	if err := store.ReconcileNodeIdentities(map[string]string{"node-a": "node-uid-a"}, now); err != nil {
		t.Fatal(err)
	}
	observation := nodeRequest(now, 1).Snapshot.NodeContext
	if err := store.ReplaceNodeContext(*observation); err != nil {
		t.Fatal(err)
	}
	stalled := model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 60, Avg60: 50, TotalMicros: 900}, Full: model.PSIWindow{Avg10: 30, Avg60: 20, TotalMicros: 300}}
	cpu := model.CPU{Known: true, QuotaMicros: 10_000, PeriodMicros: 100_000, UsageKnown: true, UsageMicros: 5_000, ThrottlingKnown: true, Periods: 80, ThrottledPeriods: 40, ThrottledMicros: 900}
	container := func(pod string, tick uint64) api.ContainerSnapshot {
		reading := cpu
		reading.UsageMicros, reading.Periods, reading.ThrottledPeriods = cpu.UsageMicros*tick, cpu.Periods*tick, cpu.ThrottledPeriods*tick
		return api.ContainerSnapshot{
			Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", ContainerID: "id-" + pod,
			Context: api.ContainerContext{
				WorkloadKind: "Deployment", WorkloadName: pod,
				CPU:           api.CPUResources{RequestMillis: 100, RequestKnown: true, LimitMillis: 100, LimitKnown: true},
				PodDisruption: api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: "node-pressure"},
			},
			Memory:    model.MemoryBreakdown{TotalBytes: 64 << 20, CPU: reading, CPUPressure: stalled, IOPressure: stalled},
			PodCgroup: model.PodCgroupMemory{CPU: reading, CPUPressure: stalled},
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
		if _, err := store.ReplaceAuthenticatedNodeSnapshot(snapshot, "node-uid-a"); err != nil {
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
	handler := NewReadHandler(store, collector.DefaultHandlerOptions(time.Minute))
	handler.nodeContextEnabled = true
	handler.now = func() time.Time { return now }
	handler.podAuthorizer = authorizer.AuthorizerFunc(func(context.Context, authorizer.Attributes) (authorizer.Decision, string, error) {
		return authorizer.DecisionAllow, "", nil
	})
	return handler
}

// TestNoReadGivesAV106ReaderAFieldItDoesNotKnow reads every route a v1.0.6
// CLI reads through the aggregated API, asking for its schema, from a
// collector that holds every kind of evidence added since. Found by the 1.1.0
// upgrade check: `doctor` from the published v1.0.6 archive failed against the
// new collector on store.removed in the cluster status.
func TestNoReadGivesAV106ReaderAFieldItDoesNotKnow(t *testing.T) {
	known := readerfields.V106()
	handler := everyEvidenceHandler(t)
	routes := []struct {
		path     string
		document any
	}{
		{"/clusterstatus/current", api.ClusterStatus{}},
		{"/nodes", api.NodeMemoryList{}},
		{"/nodes/node-a", api.NodeMemory{}},
		{"/containers", api.ContainerMemoryList{}},
		{"/namespaces/team-a/containers", api.ContainerMemoryList{}},
		{"/pods", api.PodMemoryList{}},
		{"/namespaces/team-a/pods", api.PodMemoryList{}},
		{"/namespaces/team-a/pods/api", api.PodMemory{}},
		{"/namespaces/team-a/pods/api/history", api.PodMemoryHistory{}},
		{"/workloads", api.WorkloadMemoryList{}},
		{"/namespaces/team-a/workloads", api.WorkloadMemoryList{}},
		{"/nodecontexts", api.NodeContextList{}},
		{"/nodecontexts/node-a", api.NodeContextResource{}},
		{"/nodecontexts/node-a/analysis", api.NodeMemoryAnalysis{}},
	}
	// The same routes at the current schema must show the new evidence, or
	// the collector above holds nothing for the older read to leave out.
	shown := map[string]struct{}{}
	var documents []any
	for _, route := range routes {
		documents = append(documents, route.document)
		for _, schema := range []string{readerfields.V106Schema, fmt.Sprint(api.ReaderSnapshotSchemaVersion)} {
			response := serveNodeRead(t, handler, route.path, schema)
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
	// Every field added since must be shown above at the current schema, so
	// that the older read is known to leave it out and not merely to lack it.
	uncovered := readerfields.Added(known, documents...)
	for field := range shown {
		delete(uncovered, field)
	}
	if len(uncovered) > 0 {
		t.Errorf("%d fields added since v1.0.6 are shown by no route at the current schema, so this test does not cover them: %s", len(uncovered), strings.Join(readerfields.Sorted(uncovered), ", "))
	}
}

// TestTheOtherReadsHaveGainedNoFieldSinceV106 covers the documents the test
// above does not read: trends, trend context, replica baselines, topology,
// Node context history, metrics and Pod volumes. None is given a schema view,
// which is sound only while its types have every field they had at v1.0.6 and
// no more. A field added to one of them fails here, and needs a view before an
// older CLI can read the document again.
func TestTheOtherReadsHaveGainedNoFieldSinceV106(t *testing.T) {
	known := readerfields.V106()
	for name, document := range map[string]any{
		"workload trends":        memoryHistoryResource{},
		"workload trend context": memoryHistoryContextResource{},
		"replica baseline":       replicaResource{},
		"Node topology":          api.NodeMemoryTopology{},
		"Node context history":   api.NodeContextHistory{},
		"metrics":                api.Metrics{},
		"Pod volumes":            api.PodVolumeContext{},
	} {
		if added := readerfields.Added(known, document); len(added) > 0 {
			t.Errorf("%s has fields a v1.0.6 reader refuses and no schema view: %s", name, strings.Join(readerfields.Sorted(added), ", "))
		}
	}
	// Workload volumes carry the workload's snapshot, which api.SnapshotView
	// projects as it does for the workload list read above. Anything added
	// outside that snapshot has no view.
	outside := readerfields.Added(known, api.WorkloadVolumeContext{})
	for field := range readerfields.Added(known, api.WorkloadSnapshot{}) {
		delete(outside, field)
	}
	if len(outside) > 0 {
		t.Errorf("workload volumes have fields outside the workload snapshot that a v1.0.6 reader refuses: %s", strings.Join(readerfields.Sorted(outside), ", "))
	}
}
