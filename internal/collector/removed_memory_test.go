package collector

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

// removedRecordShape describes the strings and labels of one container record.
// Every string is built per record, so nothing is shared between records.
type removedRecordShape struct {
	name                                           string
	namespace, pod, uid, container, id, cgroupPath int
	owner                                          int
	labels, labelKey, labelValue                   int
}

func filled(length, record int, tag string) string {
	prefix := fmt.Sprintf("%s%06d-", tag, record)
	if length <= len(prefix) {
		return prefix[:max(length, 1)]
	}
	return prefix + strings.Repeat("x", length-len(prefix))
}

func (shape removedRecordShape) record(record int) api.ContainerSnapshot {
	labels := make(map[string]string, shape.labels)
	for label := range shape.labels {
		labels[filled(shape.labelKey, record, fmt.Sprintf("k%02d", label))] = filled(shape.labelValue, record, "v")
	}
	return api.ContainerSnapshot{
		Namespace: filled(shape.namespace, record%50, "ns"), PodName: filled(shape.pod, record, "pod"),
		PodUID: filled(shape.uid, record, "uid"), ContainerName: filled(shape.container, record, "c"),
		ContainerID: filled(shape.id, record, "id"), CgroupPath: filled(shape.cgroupPath, record, "/kubepods"),
		Context: api.ContainerContext{QoSClass: "Burstable", PodPhase: "Running", OwnerKind: "ReplicaSet",
			OwnerName: filled(shape.owner, record, "rs"), WorkloadKind: "Deployment", WorkloadName: filled(shape.owner, record, "dep"),
			NodeMemoryPressure: "False", Labels: labels},
	}
}

func heapInUse() uint64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// TestRemovedRecordMemory measures what a full removed store holds on the Go
// heap, for ADR 0038, and checks the store's size estimate against it. A heap
// reading depends on the platform and on what else is running, so it runs only
// when asked: REMOVED_MEMORY=1 go test ./internal/collector -run TestRemovedRecordMemory -v
func TestRemovedRecordMemory(t *testing.T) {
	if os.Getenv("REMOVED_MEMORY") == "" {
		t.Skip("set REMOVED_MEMORY=1 to measure")
	}
	shapes := []removedRecordShape{
		{name: "density profile (sleeping Pod, 2 labels)", namespace: 20, pod: 30, uid: 36, container: 10, id: 77, cgroupPath: 190, owner: 25, labels: 2, labelKey: 20, labelValue: 15},
		{name: "typical workload (8 labels)", namespace: 20, pod: 45, uid: 36, container: 15, id: 77, cgroupPath: 190, owner: 35, labels: 8, labelKey: 30, labelValue: 20},
		{name: "label-heavy workload (25 labels)", namespace: 30, pod: 60, uid: 36, container: 20, id: 77, cgroupPath: 190, owner: 50, labels: 25, labelKey: 40, labelValue: 30},
		{name: "largest record the collector accepts", namespace: 63, pod: 253, uid: 128, container: 63, id: 256, cgroupPath: 4096, owner: 253, labels: 64, labelKey: 253, labelValue: 253},
	}
	const records = 2000
	for _, shape := range shapes {
		// The byte ceiling is lifted so that every shape holds 2,000 records.
		store := newStore(DefaultHistoryOptions(), StoreLimits{MaxRemovedBytes: 1 << 30})
		clock := time.Unix(1_800_000_000, 0).UTC()
		store.now = func() time.Time { return clock }
		empty := heapInUse()
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: clock}
		for record := range records {
			snapshot.Containers = append(snapshot.Containers, shape.record(record))
		}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
		snapshot.Containers = nil
		live := heapInUse()
		clock = clock.Add(time.Minute)
		if _, err := store.ReplaceNodeSnapshot(api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: clock}); err != nil {
			t.Fatal(err)
		}
		removed := heapInUse()
		if held := store.RemovedStats(clock).Held; held != records {
			t.Fatalf("%s: %d removed records held, want %d", shape.name, held, records)
		}
		clock = clock.Add(RemovedRetention + time.Minute)
		if _, err := store.ReplaceNodeSnapshot(api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: clock}); err != nil {
			t.Fatal(err)
		}
		expired := heapInUse()
		perRecord := float64(removed-expired) / records
		estimate := float64(removedrecords.EstimateBytes(RemovedRecord{Container: new(shape.record(0))}))
		// An estimate that runs low lets the store hold more than its byte
		// ceiling says, so it is the direction that matters.
		if estimate < 0.9*perRecord || estimate > 1.2*perRecord {
			t.Errorf("%s: a record is estimated at %.0f bytes but measured at %.0f; refit removedrecords.EstimateBytes", shape.name, estimate, perRecord)
		}
		t.Logf("%-40s estimate %6.2f KiB per record, %+.1f%% against measured", shape.name, estimate/1024, 100*(estimate-perRecord)/perRecord)
		t.Logf("%-40s live+history %6.2f MiB | removed store full %6.2f MiB | per record %6.2f KiB | after expiry %+.2f MiB against empty",
			shape.name, float64(live-empty)/(1<<20), float64(removed-expired)/(1<<20), perRecord/1024, (float64(expired)-float64(empty))/(1<<20))
		runtime.KeepAlive(store)
	}
}
