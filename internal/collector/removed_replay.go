package collector

import (
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/removedrecords"
)

// RemovedReplayResult is what the collector did with the removed-container
// records of one replay page.
type RemovedReplayResult struct {
	Accepted int
	Rejected int
}

// withoutStoredCPUDeltas returns a CPU reading without its deltas, once they
// are ones a holder could have set from the reading's own counters: known
// only beside the counters, and never larger than them.
func withoutStoredCPUDeltas(cpu model.CPU) (model.CPU, error) {
	counters := cpu.ThrottlingKnown && cpu.UsageKnown
	switch {
	case !cpu.DeltaKnown && (cpu.UsageMicrosDelta != 0 || cpu.PeriodsDelta != 0 || cpu.ThrottledPeriodsDelta != 0 || cpu.ThrottledMicrosDelta != 0):
		return cpu, fmt.Errorf("cpu has deltas that are not known")
	case cpu.DeltaKnown && !counters:
		return cpu, fmt.Errorf("cpu has deltas without the counters they are taken from")
	case cpu.UsageMicrosDelta > cpu.UsageMicros || cpu.PeriodsDelta > cpu.Periods ||
		cpu.ThrottledPeriodsDelta > cpu.ThrottledPeriods || cpu.ThrottledMicrosDelta > cpu.ThrottledMicros:
		return cpu, fmt.Errorf("cpu has a delta larger than its counter")
	}
	cpu.DeltaKnown, cpu.UsageMicrosDelta, cpu.PeriodsDelta, cpu.ThrottledPeriodsDelta, cpu.ThrottledMicrosDelta = false, 0, 0, 0, 0
	return cpu, nil
}

// withoutStoredPressureDeltas does the same for a pressure reading. Its own
// validation, which the live path applies as well, holds a delta to its total.
func withoutStoredPressureDeltas(reading model.PSIReading) model.PSIReading {
	reading.DeltaKnown, reading.CounterReset, reading.SomeDeltaMicros, reading.FullDeltaMicros = false, false, 0, 0
	return reading
}

// withoutStoredDeltas checks the CPU and CPU pressure deltas of a replayed
// entry and returns the entry without them, so that the rest can be held to
// what a live entry must satisfy. An agent builds a removed record as a holder
// stores it, deltas included (ADR 0039), while a live snapshot must carry
// none, because the collector sets them (ADRs 0041 and 0042).
func withoutStoredDeltas(removal api.ReplayedRemoval) (api.ReplayedRemoval, error) {
	var err error
	if removal.Container != nil {
		container := *removal.Container
		if container.Memory.CPU, err = withoutStoredCPUDeltas(container.Memory.CPU); err != nil {
			return removal, fmt.Errorf("container.memory.cpu: %w", err)
		}
		if container.PodCgroup.CPU, err = withoutStoredCPUDeltas(container.PodCgroup.CPU); err != nil {
			return removal, fmt.Errorf("container.podCgroup.cpu: %w", err)
		}
		container.Memory.CPUPressure = withoutStoredPressureDeltas(container.Memory.CPUPressure)
		container.PodCgroup.CPUPressure = withoutStoredPressureDeltas(container.PodCgroup.CPUPressure)
		removal.Container = &container
	}
	if removal.NotRunning != nil {
		entry := *removal.NotRunning
		if entry.PodCgroup.CPU, err = withoutStoredCPUDeltas(entry.PodCgroup.CPU); err != nil {
			return removal, fmt.Errorf("notRunning.podCgroup.cpu: %w", err)
		}
		entry.PodCgroup.CPUPressure = withoutStoredPressureDeltas(entry.PodCgroup.CPUPressure)
		removal.NotRunning = &entry
	}
	return removal, nil
}

// ValidateReplayedRemoval holds a replayed record to what a live snapshot of
// its node must satisfy: one container or one not-running entry, with the
// same identity, text, context and size limits. Its CPU and CPU pressure
// deltas are the one difference: a stored entry has them and a live one must
// not, so they are checked against the entry's own counters instead.
func ValidateReplayedRemoval(removal api.ReplayedRemoval, nodeName string, now time.Time, opts HandlerOptions) error {
	for _, reading := range replayedPressure(removal) {
		if reading.Validate() != nil {
			return fmt.Errorf("pressure has a value or a delta no holder could have set")
		}
	}
	removal, err := withoutStoredDeltas(removal)
	if err != nil {
		return err
	}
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

// replayedPressure lists the CPU pressure readings a replayed record carries.
func replayedPressure(removal api.ReplayedRemoval) []model.PSIReading {
	var readings []model.PSIReading
	if removal.Container != nil {
		readings = append(readings, removal.Container.Memory.CPUPressure, removal.Container.PodCgroup.CPUPressure)
	}
	if removal.NotRunning != nil {
		readings = append(readings, removal.NotRunning.PodCgroup.CPUPressure)
	}
	return readings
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
