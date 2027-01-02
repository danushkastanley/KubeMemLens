package collector

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

func goneContainer(pod string, removedAt time.Time) api.ReplayedRemoval {
	return api.ReplayedRemoval{RemovedAt: removedAt, LastSeenAt: removedAt.Add(-5 * time.Second), Container: &api.ContainerSnapshot{
		Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", ContainerID: "id-" + pod,
		Memory: model.MemoryBreakdown{TotalBytes: 4096},
	}}
}

func goneNotRunning(pod string, removedAt time.Time) api.ReplayedRemoval {
	return api.ReplayedRemoval{RemovedAt: removedAt, LastSeenAt: removedAt.Add(-5 * time.Second), NotRunning: &api.NotRunningContainer{
		Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", ContainerID: "id-" + pod,
		State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
	}}
}

// restartedWithLive is a collector generation whose node-a has listed the Pod
// "api" from first to now.
func restartedWithLive(t *testing.T, first time.Time, now *time.Time) *Store {
	t.Helper()
	store := replayStore(HistoryOptions{}, now)
	for at := first; !at.After(*now); at = at.Add(5 * time.Second) {
		if _, err := store.ReplaceNodeSnapshot(liveSnapshot("node-a", at, "api")); err != nil {
			t.Fatal(err)
		}
	}
	return store
}

func TestAReplayedRemovalIsHeldAsARemovedPodWithItsOwnRemovalTime(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(10 * time.Second)
	store := restartedWithLive(t, first, &now)
	removedAt := first.Add(-20 * time.Minute)
	opts := DefaultHandlerOptions(time.Minute)

	// What the agent says about the entry's own capture time is not taken.
	gone := goneContainer("gone", removedAt)
	gone.Container.CapturedAt = now.Add(time.Hour)
	result := store.AcceptRemovedReplay("node-a", []api.ReplayedRemoval{gone, goneNotRunning("crashed", removedAt.Add(time.Minute))}, now, opts)
	if want := (RemovedReplayResult{Accepted: 2}); result != want {
		t.Fatalf("result %+v, want %+v", result, want)
	}
	pod, found := store.RemovedPod("team-a", "gone", now)
	if !found || !pod.RemovedAt.Equal(removedAt) || !pod.LastSeenAt.Equal(removedAt.Add(-5*time.Second)) || pod.Pod.NodeName != "node-a" {
		t.Fatalf("removed Pod found=%t removedAt=%s lastSeenAt=%s node=%q; want the agent's times and node-a", found, pod.RemovedAt, pod.LastSeenAt, pod.Pod.NodeName)
	}
	if at := pod.Pod.Containers[0].CapturedAt; !at.Equal(pod.LastSeenAt) {
		t.Fatalf("the held entry says it was captured at %s; want %s, when it was last seen", at, pod.LastSeenAt)
	}
	if _, found := store.RemovedPod("team-a", "crashed", now); !found {
		t.Fatal("a replayed not-running record is not held")
	}
	if stats := store.RemovedStats(now); stats.Held != 2 || stats.Replayed != 2 {
		t.Fatalf("stats %+v, want 2 held, both marked replayed", stats)
	}
	if debug := store.Debug(now, time.Minute).Removed; debug == nil || debug.Replayed != 2 {
		t.Fatalf("status reports %+v, want replayed 2", debug)
	}
	// The retention runs from the agent's removal time, not from the replay.
	later := removedAt.Add(RemovedRetention)
	if _, found := store.RemovedPod("team-a", "gone", later); found {
		t.Fatalf("a record removed at %s is still held at %s: the replay extended its retention", removedAt, later)
	}
	if again := store.AcceptRemovedReplay("node-a", []api.ReplayedRemoval{goneNotRunning("crashed", removedAt.Add(time.Minute))}, now, opts); again.Accepted != 0 || again.Rejected != 1 {
		t.Fatalf("the same record a second time: %+v, want it refused", again)
	}
}

func TestAReplayedRemovalIsRefusedUnlessItIsThisNodesOwnPast(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(10 * time.Second)
	removedAt := first.Add(-time.Minute)
	opts := DefaultHandlerOptions(time.Minute)
	alter := func(change func(*api.ReplayedRemoval)) api.ReplayedRemoval {
		removal := goneContainer("gone", removedAt)
		change(&removal)
		return removal
	}
	cases := map[string]api.ReplayedRemoval{
		"another node's container":            alter(func(r *api.ReplayedRemoval) { r.Container.NodeName = "node-b" }),
		"a container and a not-running entry": alter(func(r *api.ReplayedRemoval) { r.NotRunning = goneNotRunning("gone", removedAt).NotRunning }),
		"neither":                             alter(func(r *api.ReplayedRemoval) { r.Container = nil }),
		"removed at the first live snapshot":  alter(func(r *api.ReplayedRemoval) { r.RemovedAt = first }),
		"removed after the first live":        alter(func(r *api.ReplayedRemoval) { r.RemovedAt = first.Add(5 * time.Second) }),
		"past its retention": alter(func(r *api.ReplayedRemoval) {
			r.RemovedAt, r.LastSeenAt = now.Add(-RemovedRetention), now.Add(-RemovedRetention-time.Second)
		}),
		"last seen after it was removed":       alter(func(r *api.ReplayedRemoval) { r.LastSeenAt = r.RemovedAt.Add(time.Second) }),
		"no last-seen time":                    alter(func(r *api.ReplayedRemoval) { r.LastSeenAt = time.Time{} }),
		"a container the node lists now":       alter(func(r *api.ReplayedRemoval) { r.Container.PodUID, r.Container.PodName = "uid-api", "api" }),
		"a control character in its Pod name":  alter(func(r *api.ReplayedRemoval) { r.Container.PodName = "gone\x1b[2J" }),
		"no Pod UID":                           alter(func(r *api.ReplayedRemoval) { r.Container.PodUID = "" }),
		"a namespace longer than Kubernetes's": alter(func(r *api.ReplayedRemoval) { r.Container.Namespace = strings.Repeat("n", 64) }),
	}
	for name, removal := range cases {
		store := restartedWithLive(t, first, &now)
		if result := store.AcceptRemovedReplay("node-a", []api.ReplayedRemoval{removal}, now, opts); result.Accepted != 0 || result.Rejected != 1 {
			t.Errorf("%s: %+v, want it refused", name, result)
		}
		if held := store.RemovedStats(now).Held; held != 0 {
			t.Errorf("%s: %d removed records held", name, held)
		}
	}
	store := restartedWithLive(t, first, &now)
	if result := store.AcceptRemovedReplay("node-b", []api.ReplayedRemoval{goneContainer("gone", removedAt)}, now, opts); result.Accepted != 0 {
		t.Errorf("a node that has not reported in this generation replayed a record: %+v", result)
	}
	page := make([]api.ReplayedRemoval, api.MaxHistoryReplayRemoved+3)
	for index := range page {
		page[index] = goneContainer("gone-"+string(rune('a'+index)), removedAt)
	}
	if result := store.AcceptRemovedReplay("node-a", page, now, opts); result.Accepted != api.MaxHistoryReplayRemoved || result.Rejected != 3 {
		t.Errorf("a page of %d: %+v, want %d taken and 3 refused", len(page), result, api.MaxHistoryReplayRemoved)
	}
}

// TestRemovedReplayNeverChangesWhatThisGenerationSaw sends pages of valid and
// broken records at a collector that has live containers and removed records
// of its own, under a small ceiling.
func TestRemovedReplayNeverChangesWhatThisGenerationSaw(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		checkRemovedReplay(t, seed)
	}
}

func FuzzRemovedReplay(f *testing.F) {
	f.Add(uint64(1))
	f.Add(uint64(7919))
	f.Fuzz(func(t *testing.T, seed uint64) { checkRemovedReplay(t, seed) })
}

func checkRemovedReplay(t testing.TB, seed uint64) {
	random := rand.New(rand.NewPCG(seed, 31))
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(10 * time.Second)
	limits := DefaultStoreLimits()
	limits.MaxRemoved = 4
	store := NewStoreWithHistoryAndLimits(HistoryOptions{}, limits)
	store.now = func() time.Time { return now }
	for _, snapshot := range []api.AgentSnapshot{liveSnapshot("node-a", first, "api", "left"), liveSnapshot("node-a", first.Add(5*time.Second), "api")} {
		if _, err := store.ReplaceNodeSnapshot(snapshot); err != nil {
			t.Fatal(err)
		}
	}
	containersBefore := store.ListContainers(now, time.Hour)
	own, found := store.RemovedPod("team-a", "left", now)
	if !found {
		t.Fatal("the collector holds no record of the Pod it saw removed")
	}
	opts := DefaultHandlerOptions(time.Minute)
	for round := range 4 {
		var page []api.ReplayedRemoval
		for range random.IntN(8) {
			pod := []string{"api", "left", "gone-a", "gone-b", "gone-c", "gone-d", "gone-e"}[random.IntN(7)]
			removal := goneContainer(pod, first.Add(time.Duration(random.IntN(5000)-4000)*time.Second))
			if random.IntN(4) == 0 {
				removal = goneNotRunning(pod, removal.RemovedAt)
			}
			if random.IntN(6) == 0 {
				removal.LastSeenAt = removal.RemovedAt.Add(time.Minute)
			}
			page = append(page, removal)
		}
		store.AcceptRemovedReplay("node-a", page, now, opts)
		if after := store.ListContainers(now, time.Hour); !reflect.DeepEqual(after, containersBefore) {
			t.Fatalf("seed %d round %d: current containers changed", seed, round)
		}
		for _, record := range store.ListRemoved(ReadScope{}, now) {
			if !record.Replayed {
				continue
			}
			if !record.RemovedAt.Before(first) || !now.Before(record.RemovedAt.Add(RemovedRetention)) || record.Key().PodUID == "uid-api" {
				t.Fatalf("seed %d round %d: replayed record %v removed at %s is held; the first live snapshot was %s", seed, round, record.Key(), record.RemovedAt, first)
			}
		}
		if held := store.RemovedStats(now).Held; held > limits.MaxRemoved {
			t.Fatalf("seed %d round %d: %d removed records held, ceiling %d", seed, round, held, limits.MaxRemoved)
		}
		// The collector's own record is the newest removal, so the ceiling
		// never drops it for a replayed one, and a replay never rewrites it.
		if still, found := store.RemovedPod("team-a", "left", now); !found || !reflect.DeepEqual(still, own) {
			t.Fatalf("seed %d round %d: the collector's own removed record changed or was dropped: found=%t", seed, round, found)
		}
	}
}

// storedCPU and storedPressure are readings as a holder stores them: with the
// deltas it took from the reading before.
func storedCPU() model.CPU {
	return model.CPU{
		Known: true, QuotaMicros: 10_000, PeriodMicros: 100_000, UsageKnown: true, UsageMicros: 2_000,
		ThrottlingKnown: true, Periods: 100, ThrottledPeriods: 40, ThrottledMicros: 800,
		DeltaKnown: true, UsageMicrosDelta: 1_000, PeriodsDelta: 50, ThrottledPeriodsDelta: 20, ThrottledMicrosDelta: 400,
	}
}

func storedPressure() model.PSIReading {
	return model.PSIReading{
		State: model.IOAvailable, Some: model.PSIWindow{Avg10: 12.5, TotalMicros: 600}, Full: model.PSIWindow{Avg10: 2.5, TotalMicros: 200},
		DeltaKnown: true, SomeDeltaMicros: 300, FullDeltaMicros: 100,
	}
}

func TestAReplayedRemovalKeepsTheDeltasAHolderSet(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(10 * time.Second)
	store := restartedWithLive(t, first, &now)
	removedAt := first.Add(-time.Minute)
	opts := DefaultHandlerOptions(time.Minute)

	gone := goneContainer("gone", removedAt)
	gone.Container.Memory.CPU, gone.Container.PodCgroup.CPU = storedCPU(), storedCPU()
	gone.Container.Memory.CPUPressure, gone.Container.PodCgroup.CPUPressure = storedPressure(), storedPressure()
	crashed := goneNotRunning("crashed", removedAt)
	crashed.NotRunning.PodCgroup.CPU, crashed.NotRunning.PodCgroup.CPUPressure = storedCPU(), storedPressure()

	if result := store.AcceptRemovedReplay("node-a", []api.ReplayedRemoval{gone, crashed}, now, opts); result != (RemovedReplayResult{Accepted: 2}) {
		t.Fatalf("result %+v, want both taken: %v / %v", result,
			ValidateReplayedRemoval(gone, "node-a", now, opts), ValidateReplayedRemoval(crashed, "node-a", now, opts))
	}
	pod, found := store.RemovedPod("team-a", "gone", now)
	if !found {
		t.Fatal("the replayed record is not held")
	}
	held := pod.Pod.Containers[0]
	if held.Memory.CPU != storedCPU() || held.PodCgroup.CPU != storedCPU() || held.Memory.CPUPressure != storedPressure() || held.PodCgroup.CPUPressure != storedPressure() {
		t.Fatalf("the held record lost or changed its deltas: cpu %+v pressure %+v", held.Memory.CPU, held.Memory.CPUPressure)
	}
	if share, known := held.Memory.CPU.ThrottledShare(); !known || share != 0.4 {
		t.Fatalf("throttled share of the held record is %v known=%t, want 0.4", share, known)
	}
	// The caller's record is not changed by the check.
	if gone.Container.Memory.CPU != storedCPU() || crashed.NotRunning.PodCgroup.CPU != storedCPU() {
		t.Fatal("validating a replayed record changed the caller's copy")
	}
}

func TestAReplayedRemovalIsRefusedWithDeltasNoHolderCouldHaveSet(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(10 * time.Second)
	removedAt := first.Add(-time.Minute)
	opts := DefaultHandlerOptions(time.Minute)
	cpu := func(change func(*model.CPU)) api.ReplayedRemoval {
		removal := goneContainer("gone", removedAt)
		value := storedCPU()
		change(&value)
		removal.Container.Memory.CPU = value
		return removal
	}
	podCPU := func(change func(*model.CPU)) api.ReplayedRemoval {
		removal := goneNotRunning("gone", removedAt)
		value := storedCPU()
		change(&value)
		removal.NotRunning.PodCgroup.CPU = value
		return removal
	}
	pressure := func(change func(*model.PSIReading)) api.ReplayedRemoval {
		removal := goneContainer("gone", removedAt)
		value := storedPressure()
		change(&value)
		removal.Container.PodCgroup.CPUPressure = value
		return removal
	}
	cases := map[string]api.ReplayedRemoval{
		"more periods in the delta than elapsed":     cpu(func(c *model.CPU) { c.PeriodsDelta = c.Periods + 1 }),
		"more throttled periods than ever throttled": cpu(func(c *model.CPU) { c.ThrottledPeriodsDelta = c.ThrottledPeriods + 1 }),
		"more throttled time than ever throttled":    cpu(func(c *model.CPU) { c.ThrottledMicrosDelta = c.ThrottledMicros + 1 }),
		"more CPU time in the delta than ever used":  cpu(func(c *model.CPU) { c.UsageMicrosDelta = c.UsageMicros + 1 }),
		"a delta that is not known":                  cpu(func(c *model.CPU) { c.DeltaKnown = false }),
		"a known delta without throttling counters": cpu(func(c *model.CPU) {
			c.ThrottlingKnown, c.Periods, c.ThrottledPeriods, c.ThrottledMicros = false, 0, 0, 0
		}),
		"a known delta without usage":                cpu(func(c *model.CPU) { c.UsageKnown, c.UsageMicros, c.UsageMicrosDelta = false, 0, 0 }),
		"a Pod cgroup delta larger than its counter": podCPU(func(c *model.CPU) { c.PeriodsDelta = c.Periods + 1 }),
		"a CPU reading no cgroup reports":            cpu(func(c *model.CPU) { c.ThrottledPeriods = c.Periods + 1 }),
		"a pressure delta larger than its total":     pressure(func(p *model.PSIReading) { p.SomeDeltaMicros = p.Some.TotalMicros + 1 }),
		"a pressure delta that is not known":         pressure(func(p *model.PSIReading) { p.DeltaKnown = false }),
		"a pressure counter reset beside a delta":    pressure(func(p *model.PSIReading) { p.CounterReset = true }),
		"a pressure average no cgroup reports":       pressure(func(p *model.PSIReading) { p.Some.Avg10 = 101 }),
	}
	for name, removal := range cases {
		store := restartedWithLive(t, first, &now)
		if result := store.AcceptRemovedReplay("node-a", []api.ReplayedRemoval{removal}, now, opts); result.Accepted != 0 || result.Rejected != 1 {
			t.Errorf("%s: %+v, want it refused", name, result)
		}
	}
}

func TestALiveSnapshotStillCarriesNoDelta(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	opts := DefaultHandlerOptions(time.Minute)
	for name, change := range map[string]func(*api.ContainerSnapshot){
		"a CPU delta":      func(c *api.ContainerSnapshot) { c.Memory.CPU = storedCPU() },
		"a pressure delta": func(c *api.ContainerSnapshot) { c.Memory.CPUPressure = storedPressure() },
	} {
		snapshot := liveSnapshot("node-a", now, "api")
		snapshot.SchemaVersion = api.CurrentSnapshotSchemaVersion
		change(&snapshot.Containers[0])
		if err := ValidateSnapshot(snapshot, now, opts); err == nil || !strings.Contains(err.Error(), "set by the collector") {
			t.Errorf("a live snapshot with %s: %v, want it refused as the collector's to set", name, err)
		}
	}
}
