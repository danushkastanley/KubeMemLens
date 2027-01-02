package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"k8s.io/apiserver/pkg/authorization/authorizer"
)

// The v1.0.6 CLI asks for snapshot schema 8 and decodes every answer with
// unknown fields refused, so one field it does not know turns a read into
// "the KubeMemLens aggregated API returned an unexpected response".
//
// testdata/reader-fields-v1.0.6.json lists, for each type that release could
// be served, the JSON fields the type had at the v1.0.6 tag. It was written by
// walking the served document types of internal/api in a checkout of that tag
// with readerFields below, and is not edited by hand.
const olderReaderSchema = "8"

// readerTypeName is the key of a type in the field list.
func readerTypeName(t reflect.Type) string {
	parts := strings.Split(t.PkgPath(), "/")
	return parts[len(parts)-1] + "." + t.Name()
}

// readerFields returns a struct's JSON fields and their types, with the
// fields of an embedded struct that has no name of its own folded in.
func readerFields(t reflect.Type, fields map[string]reflect.Type) {
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "-" || !field.IsExported() {
			continue
		}
		if name == "" && field.Anonymous {
			inner := field.Type
			for inner.Kind() == reflect.Pointer {
				inner = inner.Elem()
			}
			readerFields(inner, fields)
			continue
		}
		if name == "" {
			name = field.Name
		}
		fields[name] = field.Type
	}
}

// unknownToReader walks a decoded JSON value beside the Go type it was
// written from and returns the path of every field the older release's type
// did not have.
func unknownToReader(value any, t reflect.Type, path string, known map[string][]string, found map[string]struct{}) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		items, _ := value.([]any)
		for _, item := range items {
			unknownToReader(item, t.Elem(), path, known, found)
		}
	case reflect.Map:
		entries, _ := value.(map[string]any)
		for _, entry := range entries {
			unknownToReader(entry, t.Elem(), path, known, found)
		}
	case reflect.Struct:
		if t.PkgPath() == "time" || strings.Contains(t.PkgPath(), "k8s.io") {
			return
		}
		object, ok := value.(map[string]any)
		if !ok {
			return
		}
		fields := map[string]reflect.Type{}
		readerFields(t, fields)
		had := map[string]struct{}{}
		for _, name := range known[readerTypeName(t)] {
			had[name] = struct{}{}
		}
		for name, inner := range object {
			fieldType, current := fields[name]
			if _, older := had[name]; !older || !current {
				found[path+"."+name] = struct{}{}
				found["type:"+readerTypeName(t)+"."+name] = struct{}{}
				continue
			}
			unknownToReader(inner, fieldType, path+"."+name, known, found)
		}
	}
}

// addedSince lists, as type.field, every JSON field reachable from a served
// document that the older release's type did not have.
func addedSince(t reflect.Type, known map[string][]string, seen map[reflect.Type]struct{}, added map[string]struct{}) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if _, done := seen[t]; done || t.Kind() != reflect.Struct || t.PkgPath() == "time" || strings.Contains(t.PkgPath(), "k8s.io") {
		return
	}
	seen[t] = struct{}{}
	fields := map[string]reflect.Type{}
	readerFields(t, fields)
	had := map[string]struct{}{}
	for _, name := range known[readerTypeName(t)] {
		had[name] = struct{}{}
	}
	for name, fieldType := range fields {
		if _, older := had[name]; !older {
			// What is under a field the reader does not know is not reached.
			added[readerTypeName(t)+"."+name] = struct{}{}
			continue
		}
		addedSince(fieldType, known, seen, added)
	}
}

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
// CLI reads, asking for its schema, from a collector that holds every kind of
// evidence added since. Found by the 1.1.0 upgrade check: `doctor` from the
// published v1.0.6 archive failed against the new collector on
// store.removed in the cluster status.
func TestNoReadGivesAV106ReaderAFieldItDoesNotKnow(t *testing.T) {
	body, err := os.ReadFile("testdata/reader-fields-v1.0.6.json")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string][]string{}
	if err := json.Unmarshal(body, &known); err != nil {
		t.Fatal(err)
	}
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
	for _, route := range routes {
		for _, schema := range []string{olderReaderSchema, fmt.Sprint(api.ReaderSnapshotSchemaVersion)} {
			response := serveNodeRead(t, handler, route.path, schema)
			if response.Code != http.StatusOK {
				t.Errorf("%s at schema %s: status %d: %s", route.path, schema, response.Code, response.Body.String())
				continue
			}
			var decoded any
			if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("%s at schema %s: %v", route.path, schema, err)
			}
			found := map[string]struct{}{}
			unknownToReader(decoded, reflect.TypeOf(route.document), reflect.TypeOf(route.document).Name(), known, found)
			if schema != olderReaderSchema {
				for path := range found {
					if field, isType := strings.CutPrefix(path, "type:"); isType {
						shown[field] = struct{}{}
					}
				}
				continue
			}
			paths := make([]string, 0, len(found))
			for path := range found {
				if !strings.HasPrefix(path, "type:") {
					paths = append(paths, path)
				}
			}
			sort.Strings(paths)
			if len(paths) > 0 {
				t.Errorf("%s gives a v1.0.6 reader %d fields it refuses: %s", route.path, len(paths), strings.Join(paths, ", "))
			}
		}
	}
	// Every field added since must be shown above at the current schema, so
	// that the older read is known to leave it out and not merely to lack it.
	added := map[string]struct{}{}
	seen := map[reflect.Type]struct{}{}
	for _, route := range routes {
		addedSince(reflect.TypeOf(route.document), known, seen, added)
	}
	var uncovered []string
	for field := range added {
		if _, ok := shown[field]; !ok {
			uncovered = append(uncovered, field)
		}
	}
	sort.Strings(uncovered)
	if len(uncovered) > 0 {
		t.Errorf("%d fields added since v1.0.6 are shown by no route at the current schema, so this test does not cover them: %s", len(uncovered), strings.Join(uncovered, ", "))
	}
}
