package podhistory

import (
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// Stored returns a snapshot's containers and not-running entries as a holder
// keeps them: stamped with the snapshot's capture time and node, and with
// event deltas against the listing it held before. The collector stores a
// node's snapshot this way, and an agent builds the same entries for the
// removed-container records it keeps for replay (ADR 0039), so a record is
// the same whichever of them made it.
func Stored(snapshot api.AgentSnapshot, previousContainers []api.ContainerSnapshot, previousNotRunning []api.NotRunningContainer, previousAt time.Time) ([]api.ContainerSnapshot, []api.NotRunningContainer) {
	containers := WithDeltas(snapshot, previousContainers, previousAt)
	notRunning := make([]api.NotRunningContainer, len(snapshot.NotRunning))
	for index, entry := range snapshot.NotRunning {
		entry.CapturedAt, entry.NodeName = snapshot.CapturedAt, snapshot.NodeName
		entry.Freshness, entry.Completeness = "", ""
		notRunning[index] = entry
	}
	withPodCgroupDeltas(containers, notRunning, previousContainers, previousNotRunning)
	return containers, notRunning
}

type podKey struct{ namespace, podName, podUID string }

// withPodCgroupDeltas sets the Pod cgroup's local event deltas from the
// previous stored listing of the same node, matched by Pod identity, and
// applies one result to every record of the Pod, measured or not, so they still
// agree. A Pod not in the previous snapshot is a first sample. Every delta is
// overwritten.
func withPodCgroupDeltas(containers []api.ContainerSnapshot, notRunning []api.NotRunningContainer, previousContainers []api.ContainerSnapshot, previousNotRunning []api.NotRunningContainer) {
	before := map[podKey]model.PodCgroupMemory{}
	remember := func(key podKey, value model.PodCgroupMemory) {
		if _, found := before[key]; !found && value != (model.PodCgroupMemory{}) {
			before[key] = value
		}
	}
	for _, container := range previousContainers {
		remember(podKey{container.Namespace, container.PodName, container.PodUID}, container.PodCgroup)
	}
	for _, entry := range previousNotRunning {
		remember(podKey{entry.Namespace, entry.PodName, entry.PodUID}, entry.PodCgroup)
	}
	after := map[podKey]model.PodCgroupMemory{}
	withDeltas := func(key podKey, value model.PodCgroupMemory) model.PodCgroupMemory {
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
		container.PodCgroup = withDeltas(podKey{container.Namespace, container.PodName, container.PodUID}, container.PodCgroup)
	}
	for index := range notRunning {
		entry := &notRunning[index]
		entry.PodCgroup = withDeltas(podKey{entry.Namespace, entry.PodName, entry.PodUID}, entry.PodCgroup)
	}
}
