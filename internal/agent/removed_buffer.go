package agent

import (
	"sync"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/podhistory"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

// The agent's removed-record ceilings are the collector's (ADR 0039): one
// hour, 2,000 records and 8 MiB of estimated memory. A node rarely comes near
// them; the byte ceiling is what bounds a node whose Pods carry many labels.
const (
	removedBufferMaxRecords = 2000
	removedBufferMaxBytes   = 8 << 20
)

// RemovedBuffer keeps the last entry of each container this node stopped
// listing, so that a new collector generation can be given them back. It is
// the collector's own removed-record store, fed from this node's snapshots.
type RemovedBuffer struct {
	mu       sync.Mutex
	store    *removedrecords.Store
	previous removedrecords.Listing
	recorded bool
}

// NewRemovedBuffer returns an empty buffer with the agent's ceilings.
func NewRemovedBuffer() *RemovedBuffer {
	return &RemovedBuffer{store: removedrecords.NewStore(removedBufferMaxRecords, removedBufferMaxBytes)}
}

// Record compares a snapshot with the one before it. A snapshot that is not
// newer than the last one is ignored.
func (b *RemovedBuffer) Record(snapshot api.AgentSnapshot) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.recorded && !snapshot.CapturedAt.After(b.previous.CapturedAt) {
		return
	}
	// The entries are built as the collector stores them, so a record given
	// back is what the collector itself would have kept.
	containers, notRunning := podhistory.Stored(snapshot, b.previous.Containers, b.previous.NotRunning, b.previous.CapturedAt)
	current := removedrecords.Listing{CapturedAt: snapshot.CapturedAt, Containers: containers, NotRunning: notRunning}
	b.store.Replace(b.previous, current, snapshot.CapturedAt)
	b.previous, b.recorded = current, true
}

// Stats reports what the buffer holds at now.
func (b *RemovedBuffer) Stats(now time.Time) removedrecords.Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.store.Stats(now)
}

// ReplayPage returns up to limit unexpired records removed before the given
// time that are not in sent, the oldest removal first.
func (b *RemovedBuffer) ReplayPage(before, now time.Time, sent map[removedrecords.Key]struct{}, limit int) []api.ReplayedRemoval {
	b.mu.Lock()
	defer b.mu.Unlock()
	records := b.store.List("", now) // newest removal first
	var page []api.ReplayedRemoval
	for index := len(records) - 1; index >= 0 && len(page) < limit; index-- {
		record := records[index]
		if _, done := sent[record.Key()]; done || !record.RemovedAt.Before(before) {
			continue
		}
		page = append(page, api.ReplayedRemoval{
			RemovedAt: record.RemovedAt, LastSeenAt: record.LastSeenAt,
			Container: record.Container, NotRunning: record.NotRunning,
		})
	}
	return page
}

func removalKey(removal api.ReplayedRemoval) removedrecords.Key {
	return removedrecords.Record{Container: removal.Container, NotRunning: removal.NotRunning}.Key()
}
