package collector

import (
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// validatePodCgroupEvidence rejects schema 8 values below schema 8, values
// that claim a number for something unknown, a Pod cgroup on a container that
// names no Pod, and containers of one Pod that disagree about its cgroup.
func validatePodCgroupEvidence(snapshot api.AgentSnapshot) error {
	for i, container := range snapshot.Containers {
		if snapshot.SchemaVersion < api.PodCgroupSnapshotSchemaVersion {
			if field := schema8Field(container); field != "" {
				return fmt.Errorf("containers[%d].%s requires snapshot schema 8", i, field)
			}
		}
		if err := api.ValidateContainerSchema8Evidence(container); err != nil {
			return fmt.Errorf("containers[%d]: %w", i, err)
		}
		if container.PodCgroup != (model.PodCgroupMemory{}) && container.PodUID == "" {
			return fmt.Errorf("containers[%d].podCgroup requires a Pod UID", i)
		}
	}
	return validatePodCgroupAgreement(snapshot.Containers)
}

func schema8Field(container api.ContainerSnapshot) string {
	switch {
	case container.PodCgroup != (model.PodCgroupMemory{}):
		return "podCgroup"
	case container.Memory.Zswap != (model.Zswap{}):
		return "memory.zswap"
	case container.Memory.OOMGroupKill != (model.OOMGroupKill{}):
		return "memory.oomGroupKill"
	default:
		return ""
	}
}

// validatePodCgroupAgreement holds the Pod cgroup to the rule Pod resources
// follow: every container of one Pod that carries it carries the same value.
func validatePodCgroupAgreement(containers []api.ContainerSnapshot) error {
	observed := map[podResourceKey]model.PodCgroupMemory{}
	for _, container := range containers {
		if container.PodCgroup == (model.PodCgroupMemory{}) {
			continue
		}
		key := podResourceKey{container.Namespace, container.PodName, container.PodUID}
		if previous, found := observed[key]; found && previous != container.PodCgroup {
			return fmt.Errorf("Pod cgroup differs between containers in the same snapshot")
		}
		observed[key] = container.PodCgroup
	}
	return nil
}

// withPodCgroupDeltas sets the Pod cgroup's local event deltas from the
// previous stored snapshot of the same node, matched by Pod identity, and
// applies one result to every record of the Pod, measured or not, so they still
// agree. A Pod not in the previous snapshot is a first sample. Every delta is
// overwritten.
func withPodCgroupDeltas(containers []api.ContainerSnapshot, notRunning []api.NotRunningContainer, previous nodeSnapshot) {
	before := map[podResourceKey]model.PodCgroupMemory{}
	remember := func(key podResourceKey, value model.PodCgroupMemory) {
		if _, found := before[key]; !found && value != (model.PodCgroupMemory{}) {
			before[key] = value
		}
	}
	for _, container := range previous.containers {
		remember(podResourceKey{container.Namespace, container.PodName, container.PodUID}, container.PodCgroup)
	}
	for _, entry := range previous.notRunning {
		remember(podResourceKey{entry.Namespace, entry.PodName, entry.PodUID}, entry.PodCgroup)
	}
	after := map[podResourceKey]model.PodCgroupMemory{}
	withDeltas := func(key podResourceKey, value model.PodCgroupMemory) model.PodCgroupMemory {
		if value == (model.PodCgroupMemory{}) {
			return value
		}
		computed, done := after[key]
		if !done {
			last, hasPrevious := before[key]
			computed = model.WithPodCgroupDeltas(value, last, hasPrevious)
			after[key] = computed
		}
		return computed
	}
	for index := range containers {
		container := &containers[index]
		container.PodCgroup = withDeltas(podResourceKey{container.Namespace, container.PodName, container.PodUID}, container.PodCgroup)
	}
	for index := range notRunning {
		entry := &notRunning[index]
		entry.PodCgroup = withDeltas(podResourceKey{entry.Namespace, entry.PodName, entry.PodUID}, entry.PodCgroup)
	}
}
