package collector

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

type removedExpectation struct {
	removedAt, lastSeenAt time.Time
	namespace             string
	notRunning            bool
}

// removedRun drives two stores with the same generated snapshots and node
// removals: one that never reaches its count ceiling and one with a ceiling of
// five. It keeps its own account of what was listed and when it went away.
type removedRun struct {
	t         *testing.T
	random    *rand.Rand
	clock     time.Time
	wide      *Store
	narrow    *Store
	live      map[string]map[removedrecords.Key]removedExpectation // by node
	captured  map[string]time.Time
	expected  map[removedrecords.Key]removedExpectation
	narrowMax int
}

func newRemovedRun(t *testing.T, seed uint64) *removedRun {
	run := &removedRun{t: t, random: rand.New(rand.NewPCG(seed, seed^0x5851f42d4c957f2d)),
		clock: time.Unix(1_800_000_000, 0).UTC(), narrowMax: 5,
		live: map[string]map[removedrecords.Key]removedExpectation{}, captured: map[string]time.Time{},
		expected: map[removedrecords.Key]removedExpectation{}}
	run.wide = newStore(DefaultHistoryOptions(), StoreLimits{MaxRemoved: 100000})
	run.narrow = newStore(DefaultHistoryOptions(), StoreLimits{MaxRemoved: run.narrowMax})
	for _, store := range []*Store{run.wide, run.narrow} {
		store.now = func() time.Time { return run.clock }
	}
	return run
}

func (run *removedRun) leave(node string, listed map[removedrecords.Key]removedExpectation) {
	for key, was := range run.live[node] {
		if _, still := listed[key]; !still && key.PodUID != "" {
			was.removedAt, was.lastSeenAt = run.clock, run.captured[node]
			run.expected[key] = was
		}
	}
	for key := range listed {
		delete(run.expected, key)
	}
	run.live[node] = listed
}

func (run *removedRun) post(node string) {
	snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: node, CapturedAt: run.clock}
	listed := map[removedrecords.Key]removedExpectation{}
	for pod := range 6 {
		if run.random.IntN(2) == 0 {
			continue
		}
		namespace := []string{"team-a", "team-b"}[pod%2]
		name, uid := fmt.Sprintf("%s-pod-%d", node, pod), fmt.Sprintf("uid-%s-%d", node, pod)
		if pod == 5 {
			uid = "" // a container the agent could not map to a Pod
		}
		for container := range 1 + run.random.IntN(2) {
			containerName := fmt.Sprintf("c%d", container)
			notRunning := run.random.IntN(3) == 0
			if notRunning {
				snapshot.NotRunning = append(snapshot.NotRunning, api.NotRunningContainer{Namespace: namespace, PodName: name,
					PodUID: uid, ContainerName: containerName, ContainerID: name + containerName})
			} else {
				snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{Namespace: namespace, PodName: name,
					PodUID: uid, ContainerName: containerName, ContainerID: name + containerName})
			}
			listed[removedrecords.Key{PodUID: uid, Container: containerName}] = removedExpectation{namespace: namespace, notRunning: notRunning}
		}
	}
	for _, store := range []*Store{run.wide, run.narrow} {
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			run.t.Fatalf("snapshot for %s at %s was refused: %v", node, run.clock, err)
		}
	}
	run.leave(node, listed)
	run.captured[node] = run.clock
}

func (run *removedRun) removeNode(node string, nodes []string) {
	kept := map[string]string{}
	for _, name := range nodes {
		if name != node {
			kept[name] = ""
		}
	}
	for _, store := range []*Store{run.wide, run.narrow} {
		if err := store.ReconcileNodeIdentities(kept, run.clock); err != nil {
			run.t.Fatalf("inventory without %s at %s was refused: %v", node, run.clock, err)
		}
	}
	run.leave(node, map[removedrecords.Key]removedExpectation{})
}

func (run *removedRun) check(step int) {
	t := run.t
	t.Helper()
	want := map[removedrecords.Key]removedExpectation{}
	for key, expectation := range run.expected {
		if run.clock.Sub(expectation.removedAt) < RemovedRetention {
			want[key] = expectation
		}
	}
	got := run.wide.ListRemoved(ReadScope{}, run.clock)
	if len(got) != len(want) {
		t.Fatalf("step %d: %d removed records held, want %d", step, len(got), len(want))
	}
	for _, record := range got {
		key := record.Key()
		expectation, found := want[key]
		if !found {
			t.Fatalf("step %d: record for %v is held but that container is listed, expired or was never removed", step, key)
		}
		if (record.Container == nil) == (record.NotRunning == nil) || (record.NotRunning != nil) != expectation.notRunning {
			t.Fatalf("step %d: record for %v does not hold the kind of entry last listed", step, key)
		}
		if !record.RemovedAt.Equal(expectation.removedAt) || !record.LastSeenAt.Equal(expectation.lastSeenAt) || record.Namespace() != expectation.namespace {
			t.Fatalf("step %d: record for %v has removedAt %s, lastSeenAt %s, namespace %s; want %s, %s, %s", step, key,
				record.RemovedAt, record.LastSeenAt, record.Namespace(), expectation.removedAt, expectation.lastSeenAt, expectation.namespace)
		}
	}
	for _, record := range run.wide.ListRemoved(ReadScope{Namespace: "team-a"}, run.clock) {
		if record.Namespace() != "team-a" {
			t.Fatalf("step %d: a read scoped to team-a returned a record of %s", step, record.Namespace())
		}
	}
	// The store with a ceiling holds no more than it, nothing the other store
	// lacks, and never an older record than one it dropped.
	held := run.narrow.ListRemoved(ReadScope{}, run.clock)
	if len(held) > run.narrowMax {
		t.Fatalf("step %d: store with a ceiling of %d holds %d records", step, run.narrowMax, len(held))
	}
	kept := map[removedrecords.Key]bool{}
	for _, record := range held {
		if _, found := want[record.Key()]; !found {
			t.Fatalf("step %d: the store with a ceiling holds %v, which the store without one does not", step, record.Key())
		}
		kept[record.Key()] = true
	}
	missing := 0
	for _, record := range got {
		if kept[record.Key()] {
			continue
		}
		missing++
		if len(held) > 0 && held[len(held)-1].RemovedAt.Before(record.RemovedAt) {
			t.Fatalf("step %d: the ceiling dropped %v, removed at %s, and kept an older record from %s", step, record.Key(),
				record.RemovedAt, held[len(held)-1].RemovedAt)
		}
	}
	stats := run.narrow.RemovedStats(run.clock)
	if stats.Held != len(held) || len(held) > 0 && !stats.OldestRemovedAt.Equal(held[len(held)-1].RemovedAt) {
		t.Fatalf("step %d: stats report %d held, oldest %s; the list has %d", step, stats.Held, stats.OldestRemovedAt, len(held))
	}
	if stats.Dropped < uint64(missing) {
		t.Fatalf("step %d: %d records are missing under the ceiling but only %d are counted as dropped", step, missing, stats.Dropped)
	}
}

func checkRemovedRecords(t *testing.T, seed uint64) {
	run := newRemovedRun(t, seed)
	nodes := []string{"node-a", "node-b", "node-c"}
	for step := range 40 {
		run.clock = run.clock.Add(time.Duration(1+run.random.IntN(25)) * time.Minute)
		node := nodes[run.random.IntN(len(nodes))]
		if run.random.IntN(6) == 0 {
			run.removeNode(node, nodes)
		} else {
			run.post(node)
		}
		run.check(step)
	}
	if run.wide.RemovedStats(run.clock).Dropped != 0 {
		t.Fatalf("the store that never reached its ceiling counts dropped records")
	}
}

func TestRemovedRecordsFollowWhatNodesStopListing(t *testing.T) {
	for seed := range uint64(200) {
		checkRemovedRecords(t, seed)
	}
}

func FuzzRemovedRecords(f *testing.F) {
	for _, seed := range []uint64{0, 1, 42} {
		f.Add(seed)
	}
	f.Fuzz(checkRemovedRecords)
}

// A burst of removals must never cause a live snapshot to be refused: the
// removed records have their own ceiling, apart from the container capacity.
func TestRemovedRecordsDoNotUseContainerCapacity(t *testing.T) {
	store := newStore(DefaultHistoryOptions(), StoreLimits{MaxContainers: 3, MaxRemoved: 2})
	at := time.Unix(1_800_000_000, 0).UTC()
	for round := range 4 {
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: at.Add(time.Duration(round) * time.Second)}
		for container := range 3 {
			snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{Namespace: "team-a", PodName: "pod",
				PodUID: fmt.Sprintf("uid-%d-%d", round, container), ContainerName: "c", ContainerID: fmt.Sprintf("%d-%d", round, container)})
		}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatalf("round %d: a full live snapshot was refused with removed records held: %v", round, err)
		}
	}
	if stats := store.RemovedStats(store.now()); stats.Held != 2 || stats.Dropped != 7 {
		t.Fatalf("held %d and dropped %d removed records, want 2 and 7", stats.Held, stats.Dropped)
	}
}

// The count ceiling does not bound memory: a record is as large as its labels.
// Records with many labels must be dropped, oldest first, once their estimated
// size passes the byte ceiling, well before the count ceiling is reached.
func TestRemovedRecordsStayWithinTheirByteCeiling(t *testing.T) {
	const ceiling = 64 << 10
	store := newStore(DefaultHistoryOptions(), StoreLimits{MaxRemoved: 2000, MaxRemovedBytes: ceiling})
	clock := time.Unix(1_800_000_000, 0).UTC()
	store.now = func() time.Time { return clock }
	heavy := func(round int) api.ContainerSnapshot {
		labels := map[string]string{}
		for label := range 40 {
			labels[fmt.Sprintf("example.com/label-%02d", label)] = strings.Repeat("v", 100)
		}
		return api.ContainerSnapshot{Namespace: "team-a", PodName: fmt.Sprintf("pod-%d", round), PodUID: fmt.Sprintf("uid-%d", round),
			ContainerName: "app", ContainerID: fmt.Sprintf("id-%d", round), Context: api.ContainerContext{Labels: labels}}
	}
	for round := range 30 {
		clock = clock.Add(time.Second)
		snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: clock,
			Containers: []api.ContainerSnapshot{heavy(round)}}
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		stats := store.RemovedStats(clock)
		if stats.Bytes > ceiling {
			t.Fatalf("round %d: removed records are estimated at %d bytes, over the ceiling of %d", round, stats.Bytes, ceiling)
		}
	}
	stats, held := store.RemovedStats(clock), store.ListRemoved(ReadScope{}, clock)
	if stats.Held >= 29 || stats.Held == 0 || stats.Dropped != uint64(29-stats.Held) {
		t.Fatalf("held %d of 29 removed records and counted %d dropped; the byte ceiling must drop some and count each", stats.Held, stats.Dropped)
	}
	// Round 29 is still listed, so 28 is the newest removal: the newest are kept.
	if newest := held[0].Container.PodName; newest != "pod-28" {
		t.Fatalf("the newest removal kept is %s, want pod-28: the oldest must be dropped first", newest)
	}
	if oldest := held[len(held)-1].Container.PodName; oldest != fmt.Sprintf("pod-%d", 29-stats.Held) {
		t.Fatalf("the oldest removal kept is %s with %d held; a gap means a newer record was dropped before an older one", oldest, stats.Held)
	}
}
