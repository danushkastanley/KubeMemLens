package agent

import (
	"sort"
	"sync"
	"time"
	"unsafe"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/podhistory"
)

// HistoryBufferOptions bounds the Pod history an agent keeps, in memory only,
// for its own node (ADR 0039). Window and MaxPoints are the collector's own
// history settings, so the two hold the same points.
type HistoryBufferOptions struct {
	Window    time.Duration
	MaxPoints int
	MaxPods   int
	MaxBytes  int
}

func DefaultHistoryBufferOptions() HistoryBufferOptions {
	return HistoryBufferOptions{Window: 15 * time.Minute, MaxPoints: 181, MaxPods: 256, MaxBytes: 16 << 20}
}

// HistoryBufferStats is what the buffer holds and what its ceilings cost.
type HistoryBufferStats struct {
	Pods   int
	Points int
	Bytes  int
	// SkippedPods counts Pod samples left out because the Pod ceiling was
	// reached. DroppedPoints counts points dropped at the byte ceiling.
	SkippedPods   uint64
	DroppedPoints uint64
}

const (
	historyPointBytes     = int(unsafe.Sizeof(api.MemoryHistoryPoint{}))
	historyContainerBytes = int(unsafe.Sizeof(api.ContainerSnapshot{}))
	historySeriesBytes    = 256
	// historyGrowthPoints is how many points a series' storage grows by, and
	// so the most unused room a series holds beyond what bytes() counts.
	historyGrowthPoints = 16
)

// HistoryBuffer builds, from each snapshot the agent would publish, the point
// the collector builds from it, and keeps a bounded window of them.
type HistoryBuffer struct {
	mu         sync.Mutex
	opts       HistoryBufferOptions
	series     map[string]*api.PodHistory
	previous   []api.ContainerSnapshot
	previousAt time.Time
	skipped    uint64
	dropped    uint64
}

func NewHistoryBuffer(opts HistoryBufferOptions) *HistoryBuffer {
	defaults := DefaultHistoryBufferOptions()
	if opts.Window <= 0 {
		opts.Window = defaults.Window
	}
	if opts.MaxPoints <= 0 {
		opts.MaxPoints = defaults.MaxPoints
	}
	if opts.MaxPods <= 0 {
		opts.MaxPods = defaults.MaxPods
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = defaults.MaxBytes
	}
	return &HistoryBuffer{opts: opts, series: map[string]*api.PodHistory{}}
}

// Record adds one snapshot's points. A snapshot that is not newer than the
// last one is ignored, as the collector refuses it.
func (b *HistoryBuffer) Record(snapshot api.AgentSnapshot) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.previousAt.IsZero() && !snapshot.CapturedAt.After(b.previousAt) {
		return
	}
	current := podhistory.WithDeltas(snapshot, b.previous, b.previousAt)
	b.previous, b.previousAt = current, snapshot.CapturedAt
	b.prune(snapshot.CapturedAt)
	for _, sample := range podhistory.Samples(snapshot.CapturedAt, current) {
		series := b.series[sample.Key]
		if series == nil {
			if len(b.series) >= b.opts.MaxPods {
				b.skipped++
				continue
			}
			first := sample.Containers[0]
			series = &api.PodHistory{Namespace: first.Namespace, PodName: first.PodName, PodUID: first.PodUID, NodeName: first.NodeName}
			b.series[sample.Key] = series
		}
		if len(series.Points) >= b.opts.MaxPoints {
			series.Points = dropOldest(series.Points, len(series.Points)-b.opts.MaxPoints+1)
		}
		series.Points = appendPoint(series.Points, sample.Point, b.opts.MaxPoints)
	}
	for b.bytes() > b.opts.MaxBytes {
		if !b.dropOldestPoint() {
			break
		}
		b.dropped++
	}
}

// Series returns a copy of what is held, the Pod with the oldest point first.
func (b *HistoryBuffer) Series() []api.PodHistory {
	b.mu.Lock()
	defer b.mu.Unlock()
	items := make([]api.PodHistory, 0, len(b.series))
	for _, series := range b.series {
		item := *series
		item.Points = append([]api.MemoryHistoryPoint(nil), series.Points...)
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		iFirst, jFirst := items[i].Points[0].CapturedAt, items[j].Points[0].CapturedAt
		if !iFirst.Equal(jFirst) {
			return iFirst.Before(jFirst)
		}
		return seriesKey(items[i]) < seriesKey(items[j])
	})
	return items
}

func (b *HistoryBuffer) Stats() HistoryBufferStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := HistoryBufferStats{Pods: len(b.series), Bytes: b.bytes(), SkippedPods: b.skipped, DroppedPoints: b.dropped}
	for _, series := range b.series {
		stats.Points += len(series.Points)
	}
	return stats
}

func (b *HistoryBuffer) prune(now time.Time) {
	cutoff := now.Add(-b.opts.Window)
	for key, series := range b.series {
		first := 0
		for first < len(series.Points) && series.Points[first].CapturedAt.Before(cutoff) {
			first++
		}
		if first == len(series.Points) {
			delete(b.series, key)
			continue
		}
		series.Points = dropOldest(series.Points, first)
	}
}

// bytes estimates the memory the buffer holds: for each series a fixed part,
// its identity strings twice (the series and its map key) and its points as
// the allocator rounds them, plus the previous snapshot kept for deltas.
func (b *HistoryBuffer) bytes() int {
	total := len(b.previous) * historyContainerBytes
	for key, series := range b.series {
		total += historySeriesBytes + 2*len(key) + allocatedBytes(len(series.Points)*historyPointBytes)
	}
	return total
}

// allocatedBytes is what the Go allocator sets aside for a slice of that many
// bytes: above 32 KiB it rounds up to whole 8 KiB pages.
func allocatedBytes(size int) int {
	const page = 8 << 10
	if size <= 32<<10 {
		return size
	}
	return (size + page - 1) / page * page
}

// dropOldestPoint removes the oldest point held by any series, and the series
// with it when that was its only point. Ties go to the lower key.
func (b *HistoryBuffer) dropOldestPoint() bool {
	oldest := ""
	for key, series := range b.series {
		if oldest == "" {
			oldest = key
			continue
		}
		at, best := series.Points[0].CapturedAt, b.series[oldest].Points[0].CapturedAt
		if at.Before(best) || (at.Equal(best) && key < oldest) {
			oldest = key
		}
	}
	if oldest == "" {
		return false
	}
	series := b.series[oldest]
	if len(series.Points) == 1 {
		delete(b.series, oldest)
		return true
	}
	series.Points = dropOldest(series.Points, 1)
	return true
}

// dropOldest removes the first count points in place, so a full series does
// not allocate on every scan.
func dropOldest(points []api.MemoryHistoryPoint, count int) []api.MemoryHistoryPoint {
	if count <= 0 {
		return points
	}
	kept := copy(points, points[count:])
	clear(points[kept:])
	return points[:kept]
}

// appendPoint grows a series in small steps and never past its ceiling. Go's
// own doubling would leave a full 181-point series holding room for 256.
func appendPoint(points []api.MemoryHistoryPoint, point api.MemoryHistoryPoint, ceiling int) []api.MemoryHistoryPoint {
	if len(points) == cap(points) {
		grown := make([]api.MemoryHistoryPoint, len(points), min(cap(points)+historyGrowthPoints, max(ceiling, len(points)+1)))
		copy(grown, points)
		points = grown
	}
	return append(points, point)
}

func seriesKey(series api.PodHistory) string {
	return podhistory.Key(series.Namespace, series.PodName, series.PodUID, series.NodeName)
}
