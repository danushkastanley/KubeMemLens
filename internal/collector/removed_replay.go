package collector

import (
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

// RemovedReplayResult is what the collector did with the removed-container
// records of one replay page.
type RemovedReplayResult struct {
	Accepted int
	Rejected int
}

// ValidateReplayedRemoval holds a replayed record to what a live snapshot of
// its node must satisfy: one container or one not-running entry, with the
// same identity, text, context and size limits.
func ValidateReplayedRemoval(removal api.ReplayedRemoval, nodeName string, now time.Time, opts HandlerOptions) error {
	if (removal.Container == nil) == (removal.NotRunning == nil) {
		return fmt.Errorf("exactly one of container and notRunning is required")
	}
	snapshot := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: nodeName, CapturedAt: now}
	podUID := ""
	if removal.Container != nil {
		snapshot.Containers = []api.ContainerSnapshot{*removal.Container}
		podUID = removal.Container.PodUID
		if removal.Container.Namespace == "" || removal.Container.PodName == "" || removal.Container.ContainerName == "" {
			return fmt.Errorf("namespace, podName and containerName are required")
		}
	} else {
		snapshot.NotRunning = []api.NotRunningContainer{*removal.NotRunning}
		podUID = removal.NotRunning.PodUID
	}
	if podUID == "" {
		return fmt.Errorf("podUID is required")
	}
	return ValidateSnapshot(snapshot, now, opts)
}

// AcceptRemovedReplay stores the removed-container records an agent gives
// this collector generation back for its own node (ADR 0039). A record is
// taken only if it is valid as a live entry of that node would be, the node
// has reported in this generation, the removal is older than the node's first
// live snapshot here and inside its retention, the node does not list the
// container now, and no record is held for it already. The store itself drops
// a record past its retention as it is added. A taken record keeps
// the agent's removal time, so its retention is not extended, and is marked.
// Call it after the request's live snapshot is stored.
func (s *Store) AcceptRemovedReplay(nodeName string, removals []api.ReplayedRemoval, now time.Time, opts HandlerOptions) RemovedReplayResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result RemovedReplayResult
	node, known := s.nodes[nodeName]
	if !known || node.firstCapturedAt.IsZero() {
		result.Rejected = len(removals)
		return result
	}
	listed := make(map[removedrecords.Key]struct{}, node.records())
	for _, container := range node.containers {
		listed[removedrecords.Key{PodUID: container.PodUID, Container: container.ContainerName}] = struct{}{}
	}
	for _, entry := range node.notRunning {
		listed[removedrecords.Key{PodUID: entry.PodUID, Container: entry.ContainerName}] = struct{}{}
	}
	for index, removal := range removals {
		record := removedrecords.Record{RemovedAt: removal.RemovedAt, LastSeenAt: removal.LastSeenAt, Replayed: true}
		acceptable := index < api.MaxHistoryReplayRemoved &&
			ValidateReplayedRemoval(removal, nodeName, now, opts) == nil &&
			!removal.LastSeenAt.IsZero() && !removal.LastSeenAt.After(removal.RemovedAt) &&
			removal.RemovedAt.Before(node.firstCapturedAt)
		if acceptable {
			if removal.Container != nil {
				// What a stored entry says about itself is the collector's
				// to set, as it is for a live snapshot.
				container := *removal.Container
				container.NodeName, container.CapturedAt = nodeName, removal.LastSeenAt
				container.Freshness, container.Completeness = "", ""
				record.Container = &container
			} else {
				entry := *removal.NotRunning
				entry.NodeName, entry.CapturedAt = nodeName, removal.LastSeenAt
				entry.Freshness, entry.Completeness = "", ""
				record.NotRunning = &entry
			}
			_, current := listed[record.Key()]
			acceptable = !current && s.removed.Add(record, now)
		}
		if acceptable {
			result.Accepted++
		} else {
			result.Rejected++
		}
	}
	return result
}
