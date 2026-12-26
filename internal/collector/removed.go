package collector

import (
	"time"

	"github.com/danushkastanley/kube-memlens/internal/aggregate"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

// RemovedRetention is how long the last evidence of a removed container is
// kept after its removal (ADR 0038).
const RemovedRetention = removedrecords.Retention

// RemovedRecord is the last stored entry of a container that its node no
// longer reports. The store itself is shared with the agent, which keeps one
// for its own node (ADR 0039).
type RemovedRecord = removedrecords.Record

// RemovedStats describes the removed records held in this generation.
type RemovedStats = removedrecords.Stats

func (n nodeSnapshot) listing() removedrecords.Listing {
	return removedrecords.Listing{CapturedAt: n.capturedAt, Containers: n.containers, NotRunning: n.notRunning}
}

// ListRemoved returns the removed records a scope may read, newest removal
// first. Records past their retention are not returned, even before the next
// write prunes them.
func (s *Store) ListRemoved(scope ReadScope, now time.Time) []RemovedRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.removed.List(scope.Namespace, now)
}

// RemovedStats reports the unexpired records held across all namespaces.
func (s *Store) RemovedStats(now time.Time) RemovedStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.removed.Stats(now)
}

func (s *Store) removedDebugLocked(now time.Time) *api.RemovedDebug {
	stats := s.removed.Stats(now)
	debug := &api.RemovedDebug{Held: stats.Held, Max: s.removed.Max(), Bytes: stats.Bytes, MaxBytes: s.removed.MaxBytes(), Dropped: stats.Dropped, Replayed: stats.Replayed}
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
		if record.PodName() == name {
			latest = record
			break
		}
	}
	if latest.Container == nil && latest.NotRunning == nil {
		return RemovedPod{}, false
	}
	return removedPodOf(records, latest.Key().PodUID, name)
}

// removedPodOf rebuilds one removed Pod from the records of its UID and name.
func removedPodOf(records []RemovedRecord, podUID, name string) (RemovedPod, bool) {
	result := RemovedPod{}
	var containers []api.ContainerSnapshot
	var notRunning []api.NotRunningContainer
	for _, record := range records {
		if record.Key().PodUID != podUID || record.PodName() != name {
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

// RemovedPods returns the removed Pods a scope may read that were removed at
// or after since and that keep accepts, newest removal first, at most limit of
// them, with the number left out. A Pod that still has a container in a
// current snapshot is not a removed Pod, whatever its name: a StatefulSet's
// replacement under the same name does not hide the Pod it replaced.
func (s *Store) RemovedPods(scope ReadScope, now time.Time, ttl time.Duration, since time.Time, limit int, keep func(api.PodSnapshot) bool) ([]RemovedPod, int) {
	current := map[string]struct{}{}
	for _, container := range s.ListContainersScoped(scope, now, ttl) {
		current[container.PodUID] = struct{}{}
	}
	for _, entry := range s.ListNotRunningScoped(scope, now, ttl) {
		current[entry.PodUID] = struct{}{}
	}
	records := s.ListRemoved(scope, now)
	type podKey struct{ uid, name string }
	seen := map[podKey]struct{}{}
	var pods []RemovedPod
	notListed := 0
	for _, record := range records { // newest removal first
		key := podKey{record.Key().PodUID, record.PodName()}
		if _, done := seen[key]; done {
			continue
		}
		seen[key] = struct{}{}
		if _, live := current[key.uid]; live {
			continue
		}
		pod, ok := removedPodOf(records, key.uid, key.name)
		if !ok || pod.RemovedAt.Before(since) || !keep(pod.Pod) {
			continue
		}
		if len(pods) >= limit {
			notListed++
			continue
		}
		pods = append(pods, pod)
	}
	return pods, notListed
}
