package collector

import (
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// validatePodDisruption refuses eviction or disruption evidence below schema
// 11, and any value outside its vocabulary (ADR 0040). The agent classifies
// the kubelet's message itself, so the collector never sees free text here.
func validatePodDisruption(snapshot api.AgentSnapshot) error {
	check := func(field string, index int, disruption api.PodDisruption) error {
		if disruption.IsZero() {
			return nil
		}
		if snapshot.SchemaVersion < api.PodDisruptionSnapshotSchemaVersion {
			return fmt.Errorf("%s[%d].context.podDisruption requires snapshot schema %d", field, index, api.PodDisruptionSnapshotSchemaVersion)
		}
		if err := disruption.Validate(); err != nil {
			return fmt.Errorf("%s[%d].context.podDisruption: %w", field, index, err)
		}
		return nil
	}
	for i, container := range snapshot.Containers {
		if err := check("containers", i, container.Context.PodDisruption); err != nil {
			return err
		}
	}
	for i, entry := range snapshot.NotRunning {
		if err := check("notRunning", i, entry.Context.PodDisruption); err != nil {
			return err
		}
	}
	return nil
}
