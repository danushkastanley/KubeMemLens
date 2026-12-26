// Package removedrecords keeps the last stored entry of each container that
// stopped being listed, bounded by a retention, a count and estimated bytes
// (ADR 0038). The collector keeps one store for the cluster; an agent keeps
// one for its own node, to give a new collector generation back (ADR 0039).
package removedrecords

import (
	"sort"
	"time"
	"unsafe"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// Retention is how long the last evidence of a removed container is kept
// after its removal (ADR 0038).
const Retention = time.Hour

// Record is the last stored entry of a container that is no longer listed.
// Exactly one of Container and NotRunning is set, unchanged from the snapshot
// that last listed it. It is evidence about the past: it is never summed,
// ranked or exported as a current value.
type Record struct {
	// RemovedAt is the holder's clock when the removal was observed.
	RemovedAt time.Time
	// LastSeenAt is the capture time of the last snapshot that listed it.
	LastSeenAt time.Time
	Container  *api.ContainerSnapshot
	NotRunning *api.NotRunningContainer
	// Replayed marks a record an agent gave a new collector generation back.
	Replayed bool
	// bytes is the estimated heap the record holds; see EstimateBytes.
	bytes int
}

// Namespace is the namespace the container had, which is what a scoped read
// is authorised against.
func (r Record) Namespace() string {
	if r.Container != nil {
		return r.Container.Namespace
	}
	return r.NotRunning.Namespace
}

// PodName is the name of the Pod the container belonged to.
func (r Record) PodName() string {
	if r.Container != nil {
		return r.Container.PodName
	}
	return r.NotRunning.PodName
}

// Key identifies a record: one per Pod UID and container name.
type Key struct{ PodUID, Container string }

// Key is the record's identity.
func (r Record) Key() Key {
	if r.Container != nil {
		return Key{r.Container.PodUID, r.Container.ContainerName}
	}
	return Key{r.NotRunning.PodUID, r.NotRunning.ContainerName}
}

// Stats describes the unexpired records a store holds.
type Stats struct {
	Held int
	// Bytes is the estimated heap the held records use.
	Bytes int
	// Dropped counts records deleted at the count or byte ceiling, not those
	// that reached the end of their retention.
	Dropped         uint64
	OldestRemovedAt time.Time
	// Replayed is how many of the held records are marked Replayed.
	Replayed int
}

// A record is as large as the container entry it copies, and labels dominate:
// 2,000 records measured from 5.8 MiB to 87 MiB depending on their labels
// (ADR 0038). The estimate below was fitted to those measurements and stays
// within about 8% of them; the collector's TestRemovedRecordMemory prints both.
const (
	recordOverheadBytes = 512 // map entry, record and allocator rounding
	labelOverheadBytes  = 64  // map slot and string headers per label
)

// EstimateBytes is the estimated heap one record holds.
func EstimateBytes(record Record) int {
	size := recordOverheadBytes
	var labels map[string]string
	if record.Container != nil {
		c := record.Container
		size += int(unsafe.Sizeof(*c)) + len(c.Namespace) + len(c.PodName) + len(c.PodUID) + len(c.ContainerName) +
			len(c.ContainerID) + len(c.NodeName) + len(c.CgroupPath) + len(c.Context.OwnerName) + len(c.Context.WorkloadName)
		labels = c.Context.Labels
	} else {
		n := record.NotRunning
		size += int(unsafe.Sizeof(*n)) + len(n.Namespace) + len(n.PodName) + len(n.PodUID) + len(n.ContainerName) +
			len(n.ContainerID) + len(n.NodeName) + len(n.Context.OwnerName) + len(n.Context.WorkloadName)
		labels = n.Context.Labels
	}
	for key, value := range labels {
		size += len(key) + len(value) + labelOverheadBytes
	}
	return size
}

// Listing is what one snapshot of a node listed.
type Listing struct {
	CapturedAt time.Time
	Containers []api.ContainerSnapshot
	NotRunning []api.NotRunningContainer
}

// Store holds one record per Pod UID and container name, bounded by
// Retention, by a count and by estimated bytes. It is not safe for concurrent
// use; its holder guards it.
type Store struct {
	max      int
	maxBytes int
	records  map[Key]Record
	dropped  uint64
}

// NewStore returns an empty store with the given ceilings.
func NewStore(max, maxBytes int) *Store {
	return &Store{max: max, maxBytes: maxBytes, records: map[Key]Record{}}
}

// Max and MaxBytes are the store's ceilings.
func (r *Store) Max() int      { return r.max }
func (r *Store) MaxBytes() int { return r.maxBytes }

// Replace records what previous listed and current does not, and forgets any
// record of a container that current lists again. A container with no Pod UID
// has no key and is not recorded.
func (r *Store) Replace(previous, current Listing, removedAt time.Time) {
	listed := make(map[Key]struct{}, len(current.Containers)+len(current.NotRunning))
	for _, container := range current.Containers {
		listed[Key{container.PodUID, container.ContainerName}] = struct{}{}
	}
	for _, entry := range current.NotRunning {
		listed[Key{entry.PodUID, entry.ContainerName}] = struct{}{}
	}
	for key := range listed {
		delete(r.records, key)
	}
	put := func(record Record) {
		key := record.Key()
		if _, still := listed[key]; still || key.PodUID == "" {
			return
		}
		record.RemovedAt, record.LastSeenAt = removedAt, previous.CapturedAt
		record.bytes = EstimateBytes(record)
		r.records[key] = record
	}
	for _, container := range previous.Containers {
		put(Record{Container: &container})
	}
	for _, entry := range previous.NotRunning {
		put(Record{NotRunning: &entry})
	}
	r.Prune(removedAt)
}

// Expired reports whether a record is past its retention at now.
func Expired(record Record, now time.Time) bool {
	return !now.Before(record.RemovedAt.Add(Retention))
}

// Prune deletes records past their retention, then the oldest records until
// the store is within both its count and its byte ceiling. Only the second
// kind is counted as dropped.
func (r *Store) Prune(now time.Time) {
	total := 0
	for key, record := range r.records {
		if Expired(record, now) {
			delete(r.records, key)
			continue
		}
		total += record.bytes
	}
	if len(r.records) <= r.max && total <= r.maxBytes {
		return
	}
	keys := make([]Key, 0, len(r.records))
	for key := range r.records {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		left, right := r.records[keys[i]].RemovedAt, r.records[keys[j]].RemovedAt
		if !left.Equal(right) {
			return left.Before(right)
		}
		if keys[i].PodUID != keys[j].PodUID {
			return keys[i].PodUID < keys[j].PodUID
		}
		return keys[i].Container < keys[j].Container
	})
	for _, key := range keys {
		if len(r.records) <= r.max && total <= r.maxBytes {
			break
		}
		total -= r.records[key].bytes
		delete(r.records, key)
		r.dropped++
	}
}

// List returns the unexpired records whose namespace is the one given, or all
// of them for an empty namespace, newest removal first.
func (r *Store) List(namespace string, now time.Time) []Record {
	items := make([]Record, 0)
	for _, record := range r.records {
		if Expired(record, now) || namespace != "" && record.Namespace() != namespace {
			continue
		}
		items = append(items, record)
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].RemovedAt.Equal(items[j].RemovedAt) {
			return items[i].RemovedAt.After(items[j].RemovedAt)
		}
		left, right := items[i].Key(), items[j].Key()
		if left.PodUID != right.PodUID {
			return left.PodUID < right.PodUID
		}
		return left.Container < right.Container
	})
	return items
}

// Stats reports the unexpired records held.
func (r *Store) Stats(now time.Time) Stats {
	stats := Stats{Dropped: r.dropped}
	for _, record := range r.records {
		if Expired(record, now) {
			continue
		}
		stats.Held++
		if record.Replayed {
			stats.Replayed++
		}
		stats.Bytes += record.bytes
		if stats.OldestRemovedAt.IsZero() || record.RemovedAt.Before(stats.OldestRemovedAt) {
			stats.OldestRemovedAt = record.RemovedAt
		}
	}
	return stats
}

// Add stores a record with the removal and last-seen times it carries, unless
// one is already held for its key or it has no Pod UID. It reports whether the
// record was stored and survived the ceilings.
func (r *Store) Add(record Record, now time.Time) bool {
	key := record.Key()
	if _, held := r.records[key]; held || key.PodUID == "" {
		return false
	}
	record.bytes = EstimateBytes(record)
	r.records[key] = record
	r.Prune(now)
	_, kept := r.records[key]
	return kept
}

// Len is how many records the store holds, expired ones included until the
// next write prunes them.
func (r *Store) Len() int { return len(r.records) }
