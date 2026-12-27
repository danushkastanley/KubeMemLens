package collector

import (
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// validatePressure refuses CPU pressure and Node pressure below schema 13,
// and any reading an agent could not have read from a cgroup (ADR 0042).
// Deltas are the collector's to set, so a snapshot that carries one is refused.
func validatePressure(snapshot api.AgentSnapshot) error {
	check := func(field string, reading model.PSIReading) error {
		if reading == (model.PSIReading{}) {
			return nil
		}
		if snapshot.SchemaVersion < api.PressureSnapshotSchemaVersion {
			return fmt.Errorf("%s requires snapshot schema %d", field, api.PressureSnapshotSchemaVersion)
		}
		if err := api.ValidatePressure(reading); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		return nil
	}
	for _, resource := range []struct {
		name    string
		reading model.PSIReading
	}{{"memory", snapshot.NodePressure.Memory}, {"cpu", snapshot.NodePressure.CPU}, {"io", snapshot.NodePressure.IO}} {
		if err := check("nodePressure."+resource.name, resource.reading); err != nil {
			return err
		}
	}
	for i, container := range snapshot.Containers {
		if err := check(fmt.Sprintf("containers[%d].memory.cpuPressure", i), container.Memory.CPUPressure); err != nil {
			return err
		}
		if err := check(fmt.Sprintf("containers[%d].podCgroup.cpuPressure", i), container.PodCgroup.CPUPressure); err != nil {
			return err
		}
	}
	for i, entry := range snapshot.NotRunning {
		if err := check(fmt.Sprintf("notRunning[%d].podCgroup.cpuPressure", i), entry.PodCgroup.CPUPressure); err != nil {
			return err
		}
	}
	return nil
}

// NodePressure returns the pressure a Node's agent read with its latest
// snapshot, and when that was. It is not found for a Node this collector has
// no snapshot from, whose snapshot is older than ttl, or whose agent read
// none of the three files.
func (s *Store) NodePressure(node string, now time.Time, ttl time.Duration) (model.NodePressure, time.Time, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	stored, exists := s.nodes[node]
	if !exists || !stored.pressure.Known() || (ttl > 0 && now.Sub(stored.receivedAt) > ttl) {
		return model.NodePressure{}, time.Time{}, false
	}
	return stored.pressure, stored.capturedAt, true
}
