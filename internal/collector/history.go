package collector

import (
	"sort"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/podhistory"
)

type HistoryOptions struct {
	Duration          time.Duration
	MaxSeries         int
	MaxPoints         int
	MaxResponseSeries int
	ContinuityGap     time.Duration
}

func DefaultHistoryOptions() HistoryOptions {
	return HistoryOptions{
		Duration: 15 * time.Minute, MaxSeries: 1000, MaxPoints: 181, MaxResponseSeries: 20, ContinuityGap: 30 * time.Second,
	}
}

type historyStore struct {
	opts          HistoryOptions
	series        map[string]*api.PodHistory
	coverage      map[string]*historyCoverage
	dropped       map[string]*historyDrop
	resetAt       time.Time
	droppedSeries uint64
	evictedPoints uint64
	lastLossAt    time.Time
	// replayed holds the series this generation has taken from an agent's
	// replay, with the cutoff that applied, so that each is taken once.
	replayed       map[string]time.Time
	replayAccepted uint64
	replayRejected uint64
}

type historyCoverage struct {
	replica         replicaContinuity
	firstRecordedAt time.Time
	lastRecordedAt  time.Time
	lastLossAt      time.Time
	evictedPoints   uint64
	droppedSeries   uint64
}

type historyDrop struct {
	namespace  string
	podName    string
	nodeName   string
	count      uint64
	lastLossAt time.Time
}

func newHistoryStore(opts HistoryOptions) *historyStore {
	defaults := DefaultHistoryOptions()
	if opts.Duration <= 0 {
		opts.Duration = defaults.Duration
	}
	if opts.MaxSeries <= 0 {
		opts.MaxSeries = defaults.MaxSeries
	}
	if opts.MaxPoints <= 0 {
		opts.MaxPoints = defaults.MaxPoints
	}
	if opts.MaxResponseSeries <= 0 {
		opts.MaxResponseSeries = defaults.MaxResponseSeries
	}
	if opts.ContinuityGap <= 0 {
		opts.ContinuityGap = defaults.ContinuityGap
	}
	return &historyStore{
		opts: opts, series: map[string]*api.PodHistory{}, coverage: map[string]*historyCoverage{},
		dropped: map[string]*historyDrop{}, replayed: map[string]time.Time{}, resetAt: time.Now().UTC(),
	}
}

func (h *historyStore) record(capturedAt time.Time, containers []api.ContainerSnapshot, nodeUID string) {
	h.prune(capturedAt)
	for _, sample := range podhistory.Samples(capturedAt, containers) {
		key, containers := sample.Key, sample.Containers
		series := h.series[key]
		if series == nil {
			if len(h.series) >= h.opts.MaxSeries {
				h.droppedSeries++
				h.lastLossAt = capturedAt
				h.recordDrop(key, containers[0], capturedAt)
				continue
			}
			first := containers[0]
			series = &api.PodHistory{Namespace: first.Namespace, PodName: first.PodName, PodUID: first.PodUID, NodeName: first.NodeName}
			h.series[key] = series
			coverage := &historyCoverage{firstRecordedAt: capturedAt}
			if dropped := h.dropped[key]; dropped != nil {
				coverage.droppedSeries = dropped.count
				coverage.lastLossAt = dropped.lastLossAt
				delete(h.dropped, key)
			}
			h.coverage[key] = coverage
		}
		coverage := h.coverage[key]
		coverage.replica.record(capturedAt, replicaFingerprint(nodeUID, containers), coverage.lastRecordedAt, h.opts.ContinuityGap)
		if !coverage.lastRecordedAt.IsZero() && capturedAt.Sub(coverage.lastRecordedAt) > h.opts.ContinuityGap {
			coverage.firstRecordedAt = capturedAt
		}
		if capturedAt.After(coverage.lastRecordedAt) {
			coverage.lastRecordedAt = capturedAt
		}
		point := sample.Point
		if len(series.Points) > 0 && series.Points[len(series.Points)-1].CapturedAt.Equal(capturedAt) {
			series.Points[len(series.Points)-1] = point
		} else {
			series.Points = append(series.Points, point)
		}
		if overflow := len(series.Points) - h.opts.MaxPoints; overflow > 0 {
			h.evictedPoints += uint64(overflow)
			h.lastLossAt = capturedAt
			coverage := h.coverage[key]
			coverage.evictedPoints += uint64(overflow)
			coverage.lastLossAt = capturedAt
			series.Points = append([]api.MemoryHistoryPoint(nil), series.Points[overflow:]...)
		}
	}
}

// list returns a Pod's series. Replayed points are left out unless asked for:
// a reader older than snapshot schema 10 does not know the mark, and would
// read them as points this collector saw arrive.
func (h *historyStore) list(namespace, podName, nodeName string, now time.Time, replayed bool) []api.PodHistory {
	h.prune(now)
	items := []api.PodHistory{}
	for _, series := range h.series {
		if series.Namespace != namespace || series.PodName != podName || (nodeName != "" && series.NodeName != nodeName) {
			continue
		}
		points := series.Points
		if !replayed {
			points = withoutReplayed(points)
		}
		if len(points) == 0 {
			continue
		}
		copy := *series
		copy.Points = append([]api.MemoryHistoryPoint(nil), points...)
		items = append(items, copy)
	}
	sort.Slice(items, func(i, j int) bool {
		iLast := items[i].Points[len(items[i].Points)-1].CapturedAt
		jLast := items[j].Points[len(items[j].Points)-1].CapturedAt
		if !iLast.Equal(jLast) {
			return iLast.After(jLast)
		}
		if items[i].NodeName != items[j].NodeName {
			return items[i].NodeName < items[j].NodeName
		}
		return items[i].PodUID < items[j].PodUID
	})
	if len(items) > h.opts.MaxResponseSeries {
		items = items[:h.opts.MaxResponseSeries]
	}
	return items
}

func (h *historyStore) stats() (series, points int) {
	for _, item := range h.series {
		series++
		points += len(item.Points)
	}
	return series, points
}

func (h *historyStore) reliability(now time.Time) api.HistoryReliability {
	result := api.HistoryReliability{
		ResetAt: h.resetAt, Completeness: api.EvidencePartial,
		DroppedSeries: h.droppedSeries, EvictedPoints: h.evictedPoints, LastLossAt: h.lastLossAt,
	}
	complete := true
	found := false
	for key, series := range h.series {
		found = true
		coverage := h.coverage[key]
		windowAvailable := now.Sub(h.coveredFrom(series, coverage)) >= h.opts.Duration
		tailCurrent := now.Sub(coverage.lastRecordedAt) <= h.opts.ContinuityGap
		lossOutsideWindow := coverage.lastLossAt.IsZero() || !coverage.lastLossAt.After(now.Add(-h.opts.Duration))
		complete = complete && windowAvailable && tailCurrent && lossOutsideWindow
		for _, point := range withoutReplayed(series.Points) {
			if result.AvailableFrom.IsZero() || point.CapturedAt.Before(result.AvailableFrom) {
				result.AvailableFrom = point.CapturedAt
			}
		}
	}
	lossOutsideWindow := result.LastLossAt.IsZero() || !result.LastLossAt.After(now.Add(-h.opts.Duration))
	if found && complete && lossOutsideWindow {
		result.Completeness = api.EvidenceComplete
	}
	return result
}

func (h *historyStore) scopedReliability(namespace, podName, nodeName string, now time.Time) api.HistoryReliability {
	result := api.HistoryReliability{ResetAt: h.resetAt, Completeness: api.EvidencePartial}
	complete := true
	found := false
	replay := scopedReplay{nodes: map[string]bool{}}
	for key, series := range h.series {
		if series.Namespace != namespace || series.PodName != podName || (nodeName != "" && series.NodeName != nodeName) {
			continue
		}
		found = true
		coverage := h.coverage[key]
		result.DroppedSeries += coverage.droppedSeries
		result.EvictedPoints += coverage.evictedPoints
		if coverage.lastLossAt.After(result.LastLossAt) {
			result.LastLossAt = coverage.lastLossAt
		}
		for _, point := range withoutReplayed(series.Points) {
			if result.AvailableFrom.IsZero() || point.CapturedAt.Before(result.AvailableFrom) {
				result.AvailableFrom = point.CapturedAt
			}
		}
		windowAvailable := now.Sub(h.coveredFrom(series, coverage)) >= h.opts.Duration
		tailCurrent := now.Sub(coverage.lastRecordedAt) <= h.opts.ContinuityGap
		lossOutsideWindow := coverage.lastLossAt.IsZero() || !coverage.lastLossAt.After(now.Add(-h.opts.Duration))
		complete = complete && windowAvailable && tailCurrent && lossOutsideWindow
		replay.add(series)
	}
	result.Replay = replay.block()
	for _, dropped := range h.dropped {
		if dropped.namespace != namespace || dropped.podName != podName || (nodeName != "" && dropped.nodeName != nodeName) {
			continue
		}
		result.DroppedSeries += dropped.count
		if dropped.lastLossAt.After(result.LastLossAt) {
			result.LastLossAt = dropped.lastLossAt
		}
		complete = false
	}
	if found && complete {
		result.Completeness = api.EvidenceComplete
	}
	return result
}

func (h *historyStore) prune(now time.Time) {
	cutoff := now.Add(-h.opts.Duration)
	for key, series := range h.series {
		first := 0
		for first < len(series.Points) && series.Points[first].CapturedAt.Before(cutoff) {
			first++
		}
		if first == len(series.Points) {
			delete(h.series, key)
			delete(h.coverage, key)
			continue
		}
		if first > 0 {
			series.Points = append([]api.MemoryHistoryPoint(nil), series.Points[first:]...)
		}
	}
	for key, dropped := range h.dropped {
		if dropped.lastLossAt.Before(cutoff) {
			delete(h.dropped, key)
		}
	}
	// A replayed point must be older than its node's first live snapshot and
	// inside the window. Once that snapshot has left the window no point can
	// be both, so the record that a series was taken is no longer needed.
	for key, replayCutoff := range h.replayed {
		if replayCutoff.Before(cutoff) {
			delete(h.replayed, key)
		}
	}
}

func (h *historyStore) recordDrop(key string, container api.ContainerSnapshot, capturedAt time.Time) {
	dropped := h.dropped[key]
	if dropped == nil {
		if len(h.dropped) >= h.opts.MaxSeries {
			return
		}
		dropped = &historyDrop{
			namespace: container.Namespace, podName: container.PodName, nodeName: container.NodeName,
		}
		h.dropped[key] = dropped
	}
	dropped.count++
	dropped.lastLossAt = capturedAt
}
