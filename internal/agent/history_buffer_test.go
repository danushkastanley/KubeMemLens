package agent

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

func bufferSnapshot(at time.Time, pods ...string) api.AgentSnapshot {
	snapshot := api.AgentSnapshot{NodeName: "node-a", CapturedAt: at}
	for _, name := range pods {
		snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
			Namespace: "team-a", PodName: name, PodUID: "uid-" + name, ContainerName: "app", ContainerID: "id-" + name,
			Memory: model.MemoryBreakdown{TotalBytes: uint64(at.Unix())},
		})
	}
	return snapshot
}

// TestHistoryBufferStaysWithinItsBounds runs generated scan sequences through
// a tightly bounded buffer and an unbounded one. After every scan the bounded
// buffer must be inside each ceiling, and what it holds must be the newest
// points of what the unbounded one holds: a ceiling may only cost old points.
func TestHistoryBufferStaysWithinItsBounds(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		random := rand.New(rand.NewPCG(seed, seed^0x5851f42d4c957f2d))
		opts := HistoryBufferOptions{
			Window: time.Duration(20+random.IntN(120)) * time.Second, MaxPoints: 1 + random.IntN(8),
			MaxPods: 1 + random.IntN(6), MaxBytes: 10*historyContainerBytes + 2000 + random.IntN(8000),
		}
		bounded := NewHistoryBuffer(opts)
		reference := NewHistoryBuffer(HistoryBufferOptions{Window: 24 * time.Hour, MaxPoints: 1 << 20, MaxPods: 1 << 20, MaxBytes: 1 << 40})
		at := time.Unix(1_700_000_000, 0).UTC()
		for step := 0; step < 60; step++ {
			at = at.Add(time.Duration(1+random.IntN(15)) * time.Second)
			pods := []string{}
			for index := 0; index < 10; index++ {
				if random.IntN(3) != 0 {
					pods = append(pods, fmt.Sprintf("pod-%d", index))
				}
			}
			snapshot := bufferSnapshot(at, pods...)
			bounded.Record(snapshot)
			reference.Record(snapshot)
			stats := bounded.Stats()
			if stats.Pods > opts.MaxPods || stats.Bytes > opts.MaxBytes {
				t.Fatalf("seed %d step %d: holds %d Pods and %d bytes, ceilings %d and %d", seed, step, stats.Pods, stats.Bytes, opts.MaxPods, opts.MaxBytes)
			}
			all := map[string][]api.MemoryHistoryPoint{}
			for _, series := range reference.Series() {
				all[series.PodName] = series.Points
			}
			for _, series := range bounded.Series() {
				points := series.Points
				if len(points) == 0 || len(points) > opts.MaxPoints {
					t.Fatalf("seed %d step %d: Pod %s holds %d points, ceiling %d", seed, step, series.PodName, len(points), opts.MaxPoints)
				}
				if points[0].CapturedAt.Before(at.Add(-opts.Window)) {
					t.Fatalf("seed %d step %d: Pod %s holds a point from %s, older than the %s window", seed, step, series.PodName, points[0].CapturedAt, opts.Window)
				}
				full := all[series.PodName]
				if len(points) > len(full) || !reflect.DeepEqual(full[len(full)-len(points):], points) {
					t.Fatalf("seed %d step %d: Pod %s does not hold its newest points\nheld: %v\nall: %v", seed, step, series.PodName, times(points), times(full))
				}
			}
		}
	}
}

func TestHistoryBufferCountsPodsOverItsCeiling(t *testing.T) {
	buffer := NewHistoryBuffer(HistoryBufferOptions{MaxPods: 2})
	at := time.Unix(1_700_000_000, 0).UTC()
	buffer.Record(bufferSnapshot(at, "a", "b", "c"))
	buffer.Record(bufferSnapshot(at.Add(5*time.Second), "a", "b", "c"))
	stats := buffer.Stats()
	if stats.Pods != 2 || stats.Points != 4 || stats.SkippedPods != 2 {
		t.Fatalf("with three Pods and a ceiling of two, got %+v; want 2 Pods, 4 points, 2 skipped samples", stats)
	}
	if series := buffer.Series(); series[0].PodName != "a" || series[1].PodName != "b" {
		t.Fatalf("the Pods already buffered were not the ones kept: %s, %s", series[0].PodName, series[1].PodName)
	}
}

func TestHistoryBufferDropsItsOldestPointsAtTheByteCeiling(t *testing.T) {
	perPod := historySeriesBytes + 2*len(seriesKey(api.PodHistory{Namespace: "team-a", PodName: "a", PodUID: "uid-a", NodeName: "node-a"}))
	limit := 2*historyContainerBytes + 2*perPod + 5*historyPointBytes
	buffer := NewHistoryBuffer(HistoryBufferOptions{MaxBytes: limit})
	at := time.Unix(1_700_000_000, 0).UTC()
	for step := 0; step < 4; step++ {
		buffer.Record(bufferSnapshot(at.Add(time.Duration(step)*5*time.Second), "a", "b"))
	}
	stats := buffer.Stats()
	if stats.Points != 5 || stats.DroppedPoints != 3 || stats.Bytes > limit {
		t.Fatalf("eight points against room for five: got %+v; want 5 held and 3 dropped", stats)
	}
	for _, series := range buffer.Series() {
		if last := series.Points[len(series.Points)-1].CapturedAt; !last.Equal(at.Add(15 * time.Second)) {
			t.Fatalf("Pod %s lost its newest point; holds %v", series.PodName, times(series.Points))
		}
	}
}

func TestHistoryBufferIgnoresASnapshotThatIsNotNewer(t *testing.T) {
	buffer := NewHistoryBuffer(HistoryBufferOptions{})
	at := time.Unix(1_700_000_000, 0).UTC()
	buffer.Record(bufferSnapshot(at, "a"))
	buffer.Record(bufferSnapshot(at, "a"))
	buffer.Record(bufferSnapshot(at.Add(-time.Second), "a"))
	if stats := buffer.Stats(); stats.Points != 1 {
		t.Fatalf("a repeated and an older snapshot added points: %+v", stats)
	}
}

func times(points []api.MemoryHistoryPoint) []int64 {
	out := make([]int64, len(points))
	for index, point := range points {
		out[index] = point.CapturedAt.Unix()
	}
	return out
}

func TestHistoryBufferTakesItsByteCeilingFromTheOldestPod(t *testing.T) {
	perPod := historySeriesBytes + 2*len(seriesKey(api.PodHistory{Namespace: "team-a", PodName: "a", PodUID: "uid-a", NodeName: "node-a"}))
	buffer := NewHistoryBuffer(HistoryBufferOptions{MaxBytes: 2*historyContainerBytes + 2*perPod + 3*historyPointBytes})
	at := time.Unix(1_700_000_000, 0).UTC()
	buffer.Record(bufferSnapshot(at, "a"))
	buffer.Record(bufferSnapshot(at.Add(5*time.Second), "a"))
	buffer.Record(bufferSnapshot(at.Add(10*time.Second), "a", "b"))
	held := map[string][]int64{}
	for _, series := range buffer.Series() {
		held[series.PodName] = times(series.Points)
	}
	want := map[string][]int64{"a": {at.Unix() + 5, at.Unix() + 10}, "b": {at.Unix() + 10}}
	if !reflect.DeepEqual(held, want) {
		t.Fatalf("four points against room for three: held %v, want the oldest point of the oldest Pod gone: %v", held, want)
	}
}
