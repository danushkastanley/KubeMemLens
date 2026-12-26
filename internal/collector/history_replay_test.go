package collector

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

const replaySchema = api.HistoryReplaySnapshotSchemaVersion

func replayStore(opts HistoryOptions, now *time.Time) *Store {
	store := NewStoreWithHistory(opts)
	store.now = func() time.Time { return *now }
	return store
}

func liveSnapshot(node string, at time.Time, pods ...string) api.AgentSnapshot {
	snapshot := api.AgentSnapshot{SchemaVersion: replaySchema, NodeName: node, CapturedAt: at}
	for _, name := range pods {
		snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
			Namespace: "team-a", PodName: name, PodUID: "uid-" + name, ContainerName: "app", ContainerID: "id-" + name,
			Memory: model.MemoryBreakdown{TotalBytes: uint64(at.Unix())},
		})
	}
	return snapshot
}

func replaySeries(pod string, times ...time.Time) api.PodHistory {
	series := api.PodHistory{Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod}
	for _, at := range times {
		series.Points = append(series.Points, api.MemoryHistoryPoint{CapturedAt: at, TotalBytes: uint64(at.Unix())})
	}
	return series
}

func TestReplayedPointsFillTheTimeBeforeThisGeneration(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(10 * time.Second)
	store := replayStore(HistoryOptions{Duration: 10 * time.Minute, MaxSeries: 10, MaxPoints: 50}, &now)
	for _, at := range []time.Time{first, first.Add(5 * time.Second)} {
		if _, err := store.ReplaceNodeSnapshot(liveSnapshot("node-a", at, "api")); err != nil {
			t.Fatal(err)
		}
	}
	before := []time.Time{first.Add(-15 * time.Second), first.Add(-10 * time.Second), first.Add(-5 * time.Second)}
	page := api.HistoryReplayPage{Series: []api.PodHistory{
		replaySeries("api", append(before, first, first.Add(5*time.Second))...),
		replaySeries("gone", before...),
	}}
	result := store.AcceptHistoryReplay("node-a", page, now)
	if want := (HistoryReplayResult{SeriesAccepted: 2, PointsAccepted: 6, PointsRejected: 2}); result != want {
		t.Fatalf("replay result %+v, want %+v: the two points at or after the first live snapshot are not history this generation lacks", result, want)
	}
	held, _ := store.ListPodHistoryWithReliability("team-a", "api", "", now, replaySchema)
	if len(held) != 1 || len(held[0].Points) != 5 {
		t.Fatalf("a schema 10 reader got %+v, want one series of three replayed and two live points", held)
	}
	for index, point := range held[0].Points {
		if point.Replayed != (index < 3) {
			t.Fatalf("point %d at %s has replayed=%t", index, point.CapturedAt, point.Replayed)
		}
	}
	older, _ := store.ListPodHistoryWithReliability("team-a", "api", "", now, api.NotRunningSnapshotSchemaVersion)
	if len(older) != 1 || len(older[0].Points) != 2 || older[0].Points[0].Replayed {
		t.Fatalf("a schema 9 reader got %+v, want the two live points only", older)
	}
	if gone, _ := store.ListPodHistoryWithReliability("team-a", "gone", "", now, api.NotRunningSnapshotSchemaVersion); len(gone) != 0 {
		t.Fatalf("a schema 9 reader was given a series it cannot tell is replayed: %+v", gone)
	}
	if gone, _ := store.ListPodHistoryWithReliability("team-a", "gone", "", now, replaySchema); len(gone) != 1 || len(gone[0].Points) != 3 || gone[0].NodeName != "node-a" {
		t.Fatalf("the Pod that is gone has no replayed series on node-a: %+v", gone)
	}
	again := store.AcceptHistoryReplay("node-a", page, now)
	if want := (HistoryReplayResult{SeriesRepeated: 2}); again != want {
		t.Fatalf("the same page a second time gave %+v, want %+v", again, want)
	}
	if stats := store.HistoryReplayStats(); stats != (HistoryReplayStats{NodesReplayed: 1, NodesExpected: 1, PointsAccepted: 6, PointsRejected: 2}) {
		t.Fatalf("replay stats %+v", stats)
	}
}

func TestReplayIsRefusedForASeriesThatIsNotTheNodesOwn(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first
	store := replayStore(HistoryOptions{Duration: 10 * time.Minute, MaxSeries: 10, MaxPoints: 50}, &now)
	if _, err := store.ReplaceNodeSnapshot(liveSnapshot("node-a", first, "api")); err != nil {
		t.Fatal(err)
	}
	old := first.Add(-5 * time.Second)
	otherNode := replaySeries("api", old)
	otherNode.NodeName = "node-b"
	noUID := replaySeries("api", old)
	noUID.PodUID = ""
	forged := replaySeries("api\x1b[2J", old)
	longName := replaySeries(string(make([]byte, 254)), old)
	for name, series := range map[string]api.PodHistory{"another node": otherNode, "no Pod UID": noUID, "a control character": forged, "an over-long name": longName} {
		if result := store.AcceptHistoryReplay("node-a", api.HistoryReplayPage{Series: []api.PodHistory{series}}, now); result != (HistoryReplayResult{SeriesRejected: 1, PointsRejected: 1}) {
			t.Errorf("a series with %s gave %+v, want it rejected", name, result)
		}
	}
	if result := store.AcceptHistoryReplay("node-b", api.HistoryReplayPage{Series: []api.PodHistory{replaySeries("api", old)}}, now); result.SeriesAccepted != 0 {
		t.Errorf("a node with no live snapshot in this generation replayed history: %+v", result)
	}
}

func TestReplayKeepsTheNewestPointsAtTheSeriesCeiling(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(5 * time.Second)
	store := replayStore(HistoryOptions{Duration: 10 * time.Minute, MaxSeries: 10, MaxPoints: 4}, &now)
	for _, at := range []time.Time{first, now} {
		if _, err := store.ReplaceNodeSnapshot(liveSnapshot("node-a", at, "api")); err != nil {
			t.Fatal(err)
		}
	}
	var before []time.Time
	for seconds := 25; seconds > 0; seconds -= 5 {
		before = append(before, first.Add(-time.Duration(seconds)*time.Second))
	}
	result := store.AcceptHistoryReplay("node-a", api.HistoryReplayPage{Series: []api.PodHistory{replaySeries("api", before...)}}, now)
	if want := (HistoryReplayResult{SeriesAccepted: 1, PointsAccepted: 2, PointsRejected: 3}); result != want {
		t.Fatalf("five replayed points beside two live ones with room for four gave %+v, want %+v", result, want)
	}
	held, reliability := store.ListPodHistoryWithReliability("team-a", "api", "", now, replaySchema)
	var times []time.Time
	for _, point := range held[0].Points {
		times = append(times, point.CapturedAt)
	}
	if want := []time.Time{first.Add(-10 * time.Second), first.Add(-5 * time.Second), first, now}; !reflect.DeepEqual(times, want) {
		t.Fatalf("held %v, want the two newest replayed points and both live ones: %v", times, want)
	}
	if reliability.EvictedPoints != 3 || !reliability.LastLossAt.Equal(now) {
		t.Fatalf("the three points the ceiling cost are not counted as lost: %+v", reliability)
	}
}

// TestReplayNeverChangesWhatThisGenerationSaw sends generated pages, among
// them repeated, out-of-window, future, unordered, oversized and wrong-node
// series, at a store that holds live history. After every page: live points
// and current readings are unchanged; no series exceeds its point ceiling or
// the store its series ceiling; every replayed point is older than the node's
// first live snapshot and inside the window; and a series once taken never
// changes again.
func TestReplayNeverChangesWhatThisGenerationSaw(t *testing.T) {
	for seed := uint64(1); seed <= 300; seed++ {
		checkReplayPages(t, seed)
	}
}

func FuzzHistoryReplay(f *testing.F) {
	for _, seed := range []uint64{1, 9, 77, 1 << 33} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, seed uint64) { checkReplayPages(t, seed) })
}

// FuzzDecodeHistoryReplay takes the bytes of a request as an agent could send
// them. Whatever the wire bound and the decoder let through is given to a
// store that holds live history, which must still hold exactly that history,
// with every replayed point before its first live snapshot, inside the window
// and under the series ceiling.
func FuzzDecodeHistoryReplay(f *testing.F) {
	first := time.Unix(1_800_000_000, 0).UTC()
	stamp := func(seconds int) string { return first.Add(time.Duration(seconds) * time.Second).Format(time.RFC3339) }
	f.Add([]byte(`{"replay":{"series":[{"namespace":"team-a","podName":"api","podUID":"uid-api","points":[{"capturedAt":"` + stamp(-10) + `","totalBytes":1},{"capturedAt":"` + stamp(-5) + `"}]}]}}`))
	f.Add([]byte(`{"replay":{"series":[{"namespace":"team-a","podName":"api","podUID":"uid-api","nodeName":"node-b","points":[{"capturedAt":"` + stamp(-5) + `"}]}]}}`))
	f.Add([]byte(`{"replay":{"series":[{"namespace":"team-a","podName":"gone","podUID":"u","points":[{"capturedAt":"` + stamp(5) + `","replayed":false},{"capturedAt":"` + stamp(-400) + `"},{}]}]}}`))
	f.Add([]byte(`{"replay":{"Series":[{"podName":"api\u001b","points":[null,0,{}]}],"series":[{},{},{}]}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		opts := HistoryOptions{Duration: 5 * time.Minute, MaxSeries: 4, MaxPoints: 6, MaxResponseSeries: 100}
		if len(data) > maxFuzzSnapshotBytes || BoundIngestWire(data, WireLimits{Containers: 4, ReplaySeries: api.MaxHistoryReplaySeries, ReplayPoints: opts.MaxPoints}) != nil {
			return
		}
		var request api.NodeSnapshotRequest
		if json.Unmarshal(data, &request) != nil || request.Replay == nil {
			return
		}
		now := first.Add(5 * time.Second)
		store := replayStore(opts, &now)
		for _, at := range []time.Time{first, now} {
			if _, err := store.ReplaceNodeSnapshot(liveSnapshot("node-a", at, "api")); err != nil {
				t.Fatal(err)
			}
		}
		live := store.ListPodHistory("team-a", "api", "", now)
		store.AcceptHistoryReplay("node-a", *request.Replay, now)
		if after := store.ListPodHistory("team-a", "api", "", now); !reflect.DeepEqual(after, live) {
			t.Fatalf("live history changed: %+v", after)
		}
		if series := store.Debug(now, time.Hour).HistorySeries; series > opts.MaxSeries {
			t.Fatalf("%d series held, ceiling %d", series, opts.MaxSeries)
		}
		for _, incoming := range request.Replay.Series {
			held, _ := store.ListPodHistoryWithReliability(incoming.Namespace, incoming.PodName, "", now, replaySchema)
			for _, series := range held {
				if series.NodeName != "node-a" || len(series.Points) > opts.MaxPoints {
					t.Fatalf("series on node %q with %d points; want node-a and at most %d", series.NodeName, len(series.Points), opts.MaxPoints)
				}
				for _, point := range series.Points {
					if point.Replayed && (!point.CapturedAt.Before(first) || point.CapturedAt.Before(now.Add(-opts.Duration))) {
						t.Fatalf("replayed point at %s; the first live snapshot was %s", point.CapturedAt, first)
					}
				}
			}
		}
	})
}

func checkReplayPages(t testing.TB, seed uint64) {
	t.Helper()
	random := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	opts := HistoryOptions{Duration: 5 * time.Minute, MaxSeries: 3 + random.IntN(6), MaxPoints: 4 + random.IntN(12), MaxResponseSeries: 100}
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first
	store := replayStore(opts, &now)
	pods := []string{"pod-0", "pod-1", "pod-2", "pod-3", "pod-4", "pod-5", "pod-6", "pod-7"}
	livePods := pods[:1+random.IntN(3)]
	for step := 0; step <= random.IntN(6); step++ {
		now = first.Add(time.Duration(step) * 5 * time.Second)
		if _, err := store.ReplaceNodeSnapshot(liveSnapshot("node-a", now, livePods...)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(schema int) map[string][]api.MemoryHistoryPoint {
		held := map[string][]api.MemoryHistoryPoint{}
		for _, pod := range pods {
			series, _ := store.ListPodHistoryWithReliability("team-a", pod, "", now, schema)
			for _, item := range series {
				held[item.PodName+"/"+item.NodeName] = item.Points
			}
		}
		return held
	}
	liveBefore, currentBefore := read(api.NotRunningSnapshotSchemaVersion), store.ListContainers(now, time.Hour)
	taken := map[string][]api.MemoryHistoryPoint{}
	var pages []api.HistoryReplayPage
	for round := 0; round < 12; round++ {
		var page api.HistoryReplayPage
		if len(pages) > 0 && random.IntN(4) == 0 {
			page = pages[random.IntN(len(pages))]
		} else {
			for index := 0; index <= random.IntN(api.MaxHistoryReplaySeries+3); index++ {
				page.Series = append(page.Series, generatedReplaySeries(random, pods, first, opts))
			}
			pages = append(pages, page)
		}
		node := "node-a"
		if random.IntN(10) == 0 {
			node = "node-b"
		}
		result := store.AcceptHistoryReplay(node, page, now)
		if live := read(api.NotRunningSnapshotSchemaVersion); !reflect.DeepEqual(live, liveBefore) {
			t.Fatalf("seed %d round %d: live history changed\nbefore: %v\nafter: %v", seed, round, liveBefore, live)
		}
		if current := store.ListContainers(now, time.Hour); !reflect.DeepEqual(current, currentBefore) {
			t.Fatalf("seed %d round %d: current readings changed", seed, round)
		}
		all := read(replaySchema)
		if len(all) > opts.MaxSeries {
			t.Fatalf("seed %d round %d: %d series held, ceiling %d", seed, round, len(all), opts.MaxSeries)
		}
		replayedNow := 0
		for key, points := range all {
			if len(points) > opts.MaxPoints {
				t.Fatalf("seed %d round %d: %s holds %d points, ceiling %d", seed, round, key, len(points), opts.MaxPoints)
			}
			var replayed []api.MemoryHistoryPoint
			for index, point := range points {
				if index > 0 && !point.CapturedAt.After(points[index-1].CapturedAt) {
					t.Fatalf("seed %d round %d: %s is out of order or repeats a point at %s", seed, round, key, point.CapturedAt)
				}
				if !point.Replayed {
					continue
				}
				if len(replayed) != index {
					t.Fatalf("seed %d round %d: %s has a replayed point after a live one", seed, round, key)
				}
				if !point.CapturedAt.Before(first) || point.CapturedAt.Before(now.Add(-opts.Duration)) {
					t.Fatalf("seed %d round %d: %s holds a replayed point at %s; the first live snapshot was %s and the window is %s", seed, round, key, point.CapturedAt, first, opts.Duration)
				}
				replayed = append(replayed, point)
			}
			if !reflect.DeepEqual(points[len(replayed):], liveBefore[key]) && len(liveBefore[key])+len(points[len(replayed):]) > 0 {
				t.Fatalf("seed %d round %d: %s live points differ at schema 10", seed, round, key)
			}
			if earlier, done := taken[key]; done && !reflect.DeepEqual(earlier, replayed) {
				t.Fatalf("seed %d round %d: %s was replayed twice\nfirst: %v\nnow: %v", seed, round, key, earlier, replayed)
			}
			if len(replayed) > 0 {
				if _, done := taken[key]; !done {
					replayedNow += len(replayed)
				}
				taken[key] = replayed
			}
		}
		if result.PointsAccepted != replayedNow {
			t.Fatalf("seed %d round %d: the result says %d points accepted, %d new replayed points are held", seed, round, result.PointsAccepted, replayedNow)
		}
	}
}

func generatedReplaySeries(random *rand.Rand, pods []string, first time.Time, opts HistoryOptions) api.PodHistory {
	series := api.PodHistory{Namespace: "team-a", PodName: pods[random.IntN(len(pods))]}
	series.PodUID = "uid-" + series.PodName
	switch random.IntN(14) {
	case 0:
		series.NodeName = "node-b"
	case 1:
		series.PodUID = ""
	case 2:
		series.PodName += "\n"
	case 3:
		series.NodeName = "node-a"
	}
	// Mostly before the first live snapshot and inside the window; sometimes
	// older than the window, at or after the first live snapshot, or in the
	// future; sometimes out of order or repeated; sometimes far too many.
	at := first.Add(-time.Duration(random.IntN(int(opts.Duration/time.Second)+90)) * time.Second)
	for count := random.IntN(opts.MaxPoints + 8); count > 0; count-- {
		switch random.IntN(12) {
		case 0:
			at = at.Add(-time.Duration(random.IntN(20)) * time.Second)
		case 1:
			at = first.Add(time.Duration(random.IntN(600)) * time.Second)
		default:
			at = at.Add(time.Duration(1+random.IntN(20)) * time.Second)
		}
		series.Points = append(series.Points, api.MemoryHistoryPoint{CapturedAt: at, TotalBytes: uint64(random.IntN(1 << 30)), Replayed: random.IntN(2) == 0})
	}
	if random.IntN(20) == 0 {
		series.Points = append(series.Points, api.MemoryHistoryPoint{TotalBytes: 1})
	}
	return series
}
