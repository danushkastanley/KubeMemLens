package agent

import (
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// historyReplay is the publisher's place in sending its node's buffered Pod
// history to a new collector generation (ADR 0039). A replay starts when the
// publisher adopts a new ingestion epoch. The first snapshot the collector
// accepts in that epoch sets the cutoff: only points older than it are sent,
// because the collector has everything from there on. Each later post carries
// one page until every buffered Pod has been sent once.
type historyReplay struct {
	source *HistoryBuffer
	active bool
	before time.Time
	sent   map[string]struct{}
	// series counts the Pod series the collector has accepted a post for.
	series uint64
}

func (r *historyReplay) start() {
	r.active = r.source != nil
	r.before = time.Time{}
	r.sent = map[string]struct{}{}
}

// page returns the next page, or nil when there is nothing to send now.
func (r *historyReplay) page(schema int) *api.HistoryReplayPage {
	if !r.active || r.before.IsZero() || schema < api.HistoryReplaySnapshotSchemaVersion {
		return nil
	}
	series := r.source.ReplayPage(r.before, r.sent, api.MaxHistoryReplaySeries)
	if len(series) == 0 {
		r.active = false
		return nil
	}
	return &api.HistoryReplayPage{Series: series}
}

// accepted records that the collector accepted a post: its snapshot, and the
// page beside it if there was one.
func (r *historyReplay) accepted(snapshotAt time.Time, page *api.HistoryReplayPage) {
	if !r.active {
		return
	}
	if r.before.IsZero() {
		r.before = snapshotAt
	}
	if page == nil {
		return
	}
	for _, series := range page.Series {
		r.sent[seriesKey(series)] = struct{}{}
	}
	r.series += uint64(len(page.Series))
}

// ReplayPage returns up to limit series that hold points older than before
// and are not in sent, the Pod with the oldest point first, each with those
// points only.
func (b *HistoryBuffer) ReplayPage(before time.Time, sent map[string]struct{}, limit int) []api.PodHistory {
	var page []api.PodHistory
	for _, series := range b.Series() {
		if len(page) == limit {
			break
		}
		if _, done := sent[seriesKey(series)]; done {
			continue
		}
		older := 0
		for older < len(series.Points) && series.Points[older].CapturedAt.Before(before) {
			older++
		}
		if older == 0 {
			continue
		}
		series.Points = series.Points[:older]
		page = append(page, series)
	}
	return page
}
