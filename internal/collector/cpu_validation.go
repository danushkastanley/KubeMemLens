package collector

import (
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// validateCPU refuses CPU evidence below schema 12, and any value an agent
// could not have read from a cgroup or a Pod spec (ADR 0041). Deltas are the
// collector's to set, so a snapshot that carries one is refused.
func validateCPU(snapshot api.AgentSnapshot) error {
	check := func(field string, cpu model.CPU) error {
		if cpu == (model.CPU{}) {
			return nil
		}
		if snapshot.SchemaVersion < api.CPUSnapshotSchemaVersion {
			return fmt.Errorf("%s requires snapshot schema %d", field, api.CPUSnapshotSchemaVersion)
		}
		if err := api.ValidateCPU(cpu); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		return nil
	}
	resources := func(field string, cpu api.CPUResources) error {
		if cpu == (api.CPUResources{}) {
			return nil
		}
		if snapshot.SchemaVersion < api.CPUSnapshotSchemaVersion {
			return fmt.Errorf("%s requires snapshot schema %d", field, api.CPUSnapshotSchemaVersion)
		}
		if err := cpu.Validate(); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		return nil
	}
	for i, container := range snapshot.Containers {
		if err := check(fmt.Sprintf("containers[%d].memory.cpu", i), container.Memory.CPU); err != nil {
			return err
		}
		if err := check(fmt.Sprintf("containers[%d].podCgroup.cpu", i), container.PodCgroup.CPU); err != nil {
			return err
		}
		if err := resources(fmt.Sprintf("containers[%d].context.cpu", i), container.Context.CPU); err != nil {
			return err
		}
	}
	for i, entry := range snapshot.NotRunning {
		if err := check(fmt.Sprintf("notRunning[%d].podCgroup.cpu", i), entry.PodCgroup.CPU); err != nil {
			return err
		}
		if err := resources(fmt.Sprintf("notRunning[%d].context.cpu", i), entry.Context.CPU); err != nil {
			return err
		}
	}
	return nil
}
