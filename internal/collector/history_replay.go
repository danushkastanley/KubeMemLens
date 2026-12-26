package collector

import (
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/podhistory"
)

// HistoryReplayResult counts what one replay page added and what it did not.
type HistoryReplayResult struct {
	SeriesAccepted int
	// SeriesRepeated counts series this generation had already taken from the
	// node. They change nothing and are not a rejection: an agent that lost a
	// response sends its page again.
	SeriesRepeated int
	SeriesRejected int
	PointsAccepted int
	PointsRejected int
}

// HistoryReplayStats is what this collector generation has taken by replay.
type HistoryReplayStats struct {
	NodesReplayed  int
	NodesExpected  int
	PointsAccepted uint64
	PointsRejected uint64
}

// AcceptHistoryReplay adds one page of an agent's buffered Pod history
// (ADR 0039). nodeName is the node the request was authenticated for, and the
// page is taken only after that node's live snapshot in the same request was
// stored. A replayed point is accepted only if it is older than the node's
// first live snapshot in this generation and inside the history window, so it
// can fill the time before this generation and nothing else. Whatever does
// not qualify is dropped and counted; nothing here can fail the request. now
// is the clock the request's snapshot was validated against.
func (s *Store) AcceptHistoryReplay(nodeName string, page api.HistoryReplayPage, now time.Time) HistoryReplayResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, known := s.nodes[nodeName]
	cutoff := node.firstCapturedAt
	if !known {
		cutoff = time.Time{}
	}
	result := s.history.replay(nodeName, cutoff, page.Series, now)
	if known && result.SeriesAccepted > 0 && !node.replayed {
		node.replayed = true
		s.nodes[nodeName] = node
	}
	return result
}

// HistoryMaxPoints is the most points one Pod series holds, and so the most a
// replayed series may carry.
func (s *Store) HistoryMaxPoints() int { return s.history.opts.MaxPoints }

// HistoryReplayStats reports what replay has added in this generation.
func (s *Store) HistoryReplayStats() HistoryReplayStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := HistoryReplayStats{PointsAccepted: s.history.replayAccepted, PointsRejected: s.history.replayRejected}
	for _, node := range s.nodes {
		if node.capturedAt.IsZero() {
			continue
		}
		stats.NodesExpected++
		if node.replayed {
			stats.NodesReplayed++
		}
	}
	return stats
}

func (h *historyStore) replay(nodeName string, cutoff time.Time, page []api.PodHistory, now time.Time) HistoryReplayResult {
	h.prune(now)
	var result HistoryReplayResult
	oldest := now.Add(-h.opts.Duration)
	for index, incoming := range page {
		if index >= api.MaxHistoryReplaySeries || cutoff.IsZero() || !validReplaySeries(incoming, nodeName) {
			result.SeriesRejected++
			result.PointsRejected += len(incoming.Points)
			continue
		}
		key := podhistory.Key(incoming.Namespace, incoming.PodName, incoming.PodUID, nodeName)
		if _, done := h.replayed[key]; done {
			result.SeriesRepeated++
			continue
		}
		accepted := make([]api.MemoryHistoryPoint, 0, min(len(incoming.Points), h.opts.MaxPoints))
		var last time.Time
		for _, point := range incoming.Points {
			at := point.CapturedAt
			// Points must be in order, so that one point cannot be sent twice.
			if !at.Before(cutoff) || at.Before(oldest) || !at.After(last) {
				result.PointsRejected++
				continue
			}
			point.CapturedAt, point.Replayed, last = at.UTC(), true, at
			accepted = append(accepted, point)
		}
		if len(accepted) == 0 {
			result.SeriesRejected++
			continue
		}
		series := h.series[key]
		if series == nil {
			if len(h.series) >= h.opts.MaxSeries {
				h.droppedSeries++
				h.lastLossAt = now
				h.recordDrop(key, api.ContainerSnapshot{Namespace: incoming.Namespace, PodName: incoming.PodName, NodeName: nodeName}, now)
				result.SeriesRejected++
				result.PointsRejected += len(accepted)
				continue
			}
			series = &api.PodHistory{Namespace: incoming.Namespace, PodName: incoming.PodName, PodUID: incoming.PodUID, NodeName: nodeName}
			h.series[key] = series
			h.coverage[key] = &historyCoverage{firstRecordedAt: accepted[0].CapturedAt, lastRecordedAt: accepted[len(accepted)-1].CapturedAt}
		}
		// Every live point of this node is at or after the cutoff, so the
		// replayed points all come first. The series ceiling keeps the newest.
		if overflow := len(accepted) + len(series.Points) - h.opts.MaxPoints; overflow > 0 {
			overflow = min(overflow, len(accepted))
			h.evictedPoints += uint64(overflow)
			h.lastLossAt = now
			coverage := h.coverage[key]
			coverage.evictedPoints += uint64(overflow)
			coverage.lastLossAt = now
			result.PointsRejected += overflow
			accepted = accepted[overflow:]
		}
		if len(accepted) > 0 {
			series.Points = append(accepted, series.Points...)
		}
		// The key is recorded even when the ceiling left no room, so that a
		// second page cannot try again for the same series.
		h.replayed[key] = cutoff
		result.SeriesAccepted++
		result.PointsAccepted += len(accepted)
	}
	h.replayAccepted += uint64(result.PointsAccepted)
	h.replayRejected += uint64(result.PointsRejected)
	return result
}

// validReplaySeries holds a replayed series to the identity rules of a live
// container record. An empty node name means the request's node.
func validReplaySeries(series api.PodHistory, nodeName string) bool {
	if series.Namespace == "" || series.PodName == "" || series.PodUID == "" {
		return false
	}
	if len(series.Namespace) > 63 || len(series.PodName) > 253 || len(series.PodUID) > 128 {
		return false
	}
	if series.NodeName != "" && series.NodeName != nodeName {
		return false
	}
	return printableFields(textField{"namespace", series.Namespace}, textField{"podName", series.PodName}, textField{"podUID", series.PodUID}) == nil
}

// withoutReplayed returns the points the collector saw arrive live.
func withoutReplayed(points []api.MemoryHistoryPoint) []api.MemoryHistoryPoint {
	first := 0
	for first < len(points) && points[first].Replayed {
		first++
	}
	return points[first:]
}

// coveredFrom is when a series' unbroken record starts. It is this
// generation's first sample, moved back over the replayed points that join it
// with no gap longer than the continuity gap: a series that is continuous
// across a collector restart is covered from before the restart.
func (h *historyStore) coveredFrom(series *api.PodHistory, coverage *historyCoverage) time.Time {
	from := coverage.firstRecordedAt
	live := withoutReplayed(series.Points)
	if len(live) == 0 || len(live) == len(series.Points) {
		return from
	}
	edge := live[0].CapturedAt
	for index := len(series.Points) - len(live) - 1; index >= 0; index-- {
		at := series.Points[index].CapturedAt
		if edge.Sub(at) > h.opts.ContinuityGap {
			break
		}
		edge = at
	}
	if edge.Before(from) {
		return edge
	}
	return from
}

// earliestReplayed is the earliest replayed point held, or zero.
func (h *historyStore) earliestReplayed() time.Time {
	var earliest time.Time
	for _, series := range h.series {
		if len(series.Points) > 0 && series.Points[0].Replayed && (earliest.IsZero() || series.Points[0].CapturedAt.Before(earliest)) {
			earliest = series.Points[0].CapturedAt
		}
	}
	return earliest
}

// scopedReplay gathers the replay block for the series of one read.
type scopedReplay struct {
	nodes  map[string]bool
	from   time.Time
	points uint64
}

func (r *scopedReplay) add(series *api.PodHistory) {
	held := len(series.Points) - len(withoutReplayed(series.Points))
	r.nodes[series.NodeName] = r.nodes[series.NodeName] || held > 0
	if held == 0 {
		return
	}
	r.points += uint64(held)
	if at := series.Points[0].CapturedAt; r.from.IsZero() || at.Before(r.from) {
		r.from = at
	}
}

func (r *scopedReplay) block() *api.HistoryReplay {
	if r.points == 0 {
		return nil
	}
	block := &api.HistoryReplay{NodesExpected: len(r.nodes), ReplayedFrom: r.from, PointsAccepted: r.points}
	for _, replayed := range r.nodes {
		if replayed {
			block.NodesReplayed++
		}
	}
	return block
}

// replayReliabilityLocked is the collector-wide replay block, or nil when no
// agent has replayed anything to this generation.
func (s *Store) replayReliabilityLocked() *api.HistoryReplay {
	block := &api.HistoryReplay{
		PointsAccepted: s.history.replayAccepted, PointsRejected: s.history.replayRejected,
		ReplayedFrom: s.history.earliestReplayed(),
	}
	for _, node := range s.nodes {
		if node.capturedAt.IsZero() {
			continue
		}
		block.NodesExpected++
		if node.replayed {
			block.NodesReplayed++
		}
	}
	if block.NodesReplayed == 0 && block.PointsAccepted == 0 && block.PointsRejected == 0 {
		return nil
	}
	return block
}

// historyReliabilityLocked is the collector-wide history reliability with its
// replay block.
func (s *Store) historyReliabilityLocked(now time.Time) api.HistoryReliability {
	reliability := s.history.reliability(now)
	reliability.Replay = s.replayReliabilityLocked()
	return reliability
}
