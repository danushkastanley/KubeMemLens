package collector

import (
	"sort"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/aggregate"
	"github.com/danushkastanley/kube-memlens/internal/api"
)

// RemovedRetention is how long the last evidence of a removed container is
// kept after its removal (ADR 0038).
const RemovedRetention = time.Hour

// RemovedRecord is the last stored entry of a container that its node no
// longer reports. Exactly one of Container and NotRunning is set, unchanged
// from the snapshot that last listed it. It is evidence about the past: it is
// never summed, ranked or exported as a current value.
type RemovedRecord struct {
	// RemovedAt is this collector's clock when the removal was observed.
	RemovedAt time.Time
	// LastSeenAt is the capture time of the last snapshot that listed it.
	LastSeenAt time.Time
	Container  *api.ContainerSnapshot
	NotRunning *api.NotRunningContainer
}

// Namespace is the namespace the container had, which is what a scoped read
// is authorised against.
func (r RemovedRecord) Namespace() string {
	if r.Container != nil {
		return r.Container.Namespace
	}
	return r.NotRunning.Namespace
}

func (r RemovedRecord) key() removedKey {
	if r.Container != nil {
		return removedKey{r.Container.PodUID, r.Container.ContainerName}
	}
	return removedKey{r.NotRunning.PodUID, r.NotRunning.ContainerName}
}

// RemovedStats describes the removed records held in this generation.
type RemovedStats struct {
	Held int
	// Dropped counts records deleted at the count ceiling, not those that
	// reached the end of their retention.
	Dropped         uint64
	OldestRemovedAt time.Time
}

type removedKey struct{ podUID, container string }

// removedStore holds one record per Pod UID and container name, bounded by
// RemovedRetention and by max. It is guarded by the Store's lock.
type removedStore struct {
	max     int
	records map[removedKey]RemovedRecord
	dropped uint64
}

func newRemovedStore(max int) *removedStore {
	return &removedStore{max: max, records: map[removedKey]RemovedRecord{}}
}

// replaceNode records what previous listed and current does not, and forgets
// any record of a container that current lists again. A container with no Pod
// UID has no key and is not recorded.
func (r *removedStore) replaceNode(previous, current nodeSnapshot, removedAt time.Time) {
	listed := make(map[removedKey]struct{}, current.records())
	for _, container := range current.containers {
		listed[removedKey{container.PodUID, container.ContainerName}] = struct{}{}
	}
	for _, entry := range current.notRunning {
		listed[removedKey{entry.PodUID, entry.ContainerName}] = struct{}{}
	}
	for key := range listed {
		delete(r.records, key)
	}
	put := func(record RemovedRecord) {
		key := record.key()
		if _, still := listed[key]; still || key.podUID == "" {
			return
		}
		record.RemovedAt, record.LastSeenAt = removedAt, previous.capturedAt
		r.records[key] = record
	}
	for _, container := range previous.containers {
		put(RemovedRecord{Container: &container})
	}
	for _, entry := range previous.notRunning {
		put(RemovedRecord{NotRunning: &entry})
	}
	r.prune(removedAt)
}

func expiredRemoval(record RemovedRecord, now time.Time) bool {
	return !now.Before(record.RemovedAt.Add(RemovedRetention))
}

// prune deletes records past their retention, then the oldest records over
// the count ceiling. Only the second kind is counted as dropped.
func (r *removedStore) prune(now time.Time) {
	for key, record := range r.records {
		if expiredRemoval(record, now) {
			delete(r.records, key)
		}
	}
	over := len(r.records) - r.max
	if over <= 0 {
		return
	}
	keys := make([]removedKey, 0, len(r.records))
	for key := range r.records {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		left, right := r.records[keys[i]].RemovedAt, r.records[keys[j]].RemovedAt
		if !left.Equal(right) {
			return left.Before(right)
		}
		if keys[i].podUID != keys[j].podUID {
			return keys[i].podUID < keys[j].podUID
		}
		return keys[i].container < keys[j].container
	})
	for _, key := range keys[:over] {
		delete(r.records, key)
	}
	r.dropped += uint64(over)
}

// ListRemoved returns the removed records a scope may read, newest removal
// first. Records past their retention are not returned, even before the next
// write prunes them.
func (s *Store) ListRemoved(scope ReadScope, now time.Time) []RemovedRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]RemovedRecord, 0)
	for _, record := range s.removed.records {
		if expiredRemoval(record, now) || scope.Namespace != "" && record.Namespace() != scope.Namespace {
			continue
		}
		items = append(items, record)
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].RemovedAt.Equal(items[j].RemovedAt) {
			return items[i].RemovedAt.After(items[j].RemovedAt)
		}
		left, right := items[i].key(), items[j].key()
		if left.podUID != right.podUID {
			return left.podUID < right.podUID
		}
		return left.container < right.container
	})
	return items
}

// RemovedStats reports the unexpired records held across all namespaces.
func (s *Store) RemovedStats(now time.Time) RemovedStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.removed.stats(now)
}

func (r *removedStore) stats(now time.Time) RemovedStats {
	stats := RemovedStats{Dropped: r.dropped}
	for _, record := range r.records {
		if expiredRemoval(record, now) {
			continue
		}
		stats.Held++
		if stats.OldestRemovedAt.IsZero() || record.RemovedAt.Before(stats.OldestRemovedAt) {
			stats.OldestRemovedAt = record.RemovedAt
		}
	}
	return stats
}

func (r *removedStore) debug(now time.Time) *api.RemovedDebug {
	stats := r.stats(now)
	debug := &api.RemovedDebug{Held: stats.Held, Max: r.max, Dropped: stats.Dropped}
	if stats.Held > 0 {
		debug.OldestRemovedAt = &stats.OldestRemovedAt
	}
	return debug
}

// RemovedPod is the last known state of a Pod that no node reports any more,
// rebuilt from its removed records. Its evidence is marked stale: it describes
// the Pod as it was at LastSeenAt.
type RemovedPod struct {
	// RemovedAt and LastSeenAt are the latest among the Pod's records.
	RemovedAt  time.Time
	LastSeenAt time.Time
	Pod        api.PodSnapshot
}

// RemovedPod returns the removed Pod with this name in the namespace. When
// several Pods have had the name, it is the one removed last. A Pod that still
// has a container in a current snapshot is not a removed Pod; callers read
// the current Pod first.
func (s *Store) RemovedPod(namespace, name string, now time.Time) (RemovedPod, bool) {
	var latest RemovedRecord
	records := s.ListRemoved(ReadScope{Namespace: namespace}, now)
	for _, record := range records { // newest removal first
		if recordPodName(record) == name {
			latest = record
			break
		}
	}
	if latest.Container == nil && latest.NotRunning == nil {
		return RemovedPod{}, false
	}
	result := RemovedPod{}
	var containers []api.ContainerSnapshot
	var notRunning []api.NotRunningContainer
	for _, record := range records {
		if record.key().podUID != latest.key().podUID || recordPodName(record) != name {
			continue
		}
		if record.RemovedAt.After(result.RemovedAt) {
			result.RemovedAt = record.RemovedAt
		}
		if record.LastSeenAt.After(result.LastSeenAt) {
			result.LastSeenAt = record.LastSeenAt
		}
		if record.Container != nil {
			container := *record.Container
			container.Freshness = api.EvidenceFreshnessStale
			containers = append(containers, container)
		} else {
			entry := *record.NotRunning
			entry.Freshness = api.EvidenceFreshnessStale
			notRunning = append(notRunning, entry)
		}
	}
	sortContainers(containers)
	pods := aggregate.WithNotRunning(aggregate.Pods(containers), notRunning)
	if len(pods) != 1 {
		return RemovedPod{}, false
	}
	result.Pod = pods[0]
	return result, true
}

func recordPodName(record RemovedRecord) string {
	if record.Container != nil {
		return record.Container.PodName
	}
	return record.NotRunning.PodName
}
