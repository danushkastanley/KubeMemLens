package agent

import (
	"cmp"
	"slices"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/cgroup"
	"github.com/danushkastanley/kube-memlens/internal/kube"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// notRunningScan collects, during one cgroup scan, what the reporting rule of
// ADR 0037 needs: the container IDs that mapped to a cgroup, and the sandbox
// cgroup of each Pod, through which the Pod's own cgroup is read.
type notRunningScan struct {
	measured  map[string]struct{}
	sandboxes map[string]cgroup.Entry
}

func newNotRunningScan() *notRunningScan {
	return &notRunningScan{measured: map[string]struct{}{}, sandboxes: map[string]cgroup.Entry{}}
}

func (s *notRunningScan) measuredContainer(containerID string) {
	s.measured[containerID] = struct{}{}
}

// sandbox records an infrastructure cgroup under the Pod its path names. A
// path that names no Pod the index knows is ignored.
func (s *notRunningScan) sandbox(entry cgroup.Entry, idx kube.PodIndex) {
	if podUID, known := idx.PodUIDs[entry.PodUID]; known {
		s.sandboxes[podUID] = entry
	}
}

// containers returns the containers Kubernetes reports on this Node that are
// not running, are waiting or terminated with a non-zero exit code, and have no
// cgroup in this scan. A completed container and one that never started (no
// container ID, so not in the index) are left out. The result is sorted so the
// same cluster state always gives the same post.
func (s *notRunningScan) containers(idx kube.PodIndex, nodeName string, capturedAt time.Time, podCgroups *podCgroupReader) []api.NotRunningContainer {
	var items []api.NotRunningContainer
	report := func(containerID string, ref kube.PodRef) {
		if !reportedNotRunning(ref, nodeName) {
			return
		}
		if _, measured := s.measured[containerID]; measured {
			return
		}
		ref.Context.NodeMemoryPressure = idx.NodeContext.MemoryPressureStatus
		ref.Context.NodeMemoryAllocatable = idx.NodeContext.MemoryAllocatableBytes
		ref.Context.NodeMemoryAllocatableKnown = idx.NodeContext.MemoryAllocatableKnown
		items = append(items, api.NotRunningContainer{
			Namespace:     ref.Namespace,
			PodName:       ref.PodName,
			PodUID:        ref.PodUID,
			ContainerName: ref.ContainerName,
			ContainerID:   containerID,
			NodeName:      nodeName,
			CapturedAt:    capturedAt,
			State:         ref.State,
			Context:       ref.Context,
			PodCgroup:     s.podCgroup(ref.PodUID, podCgroups),
		})
	}
	for containerID, ref := range idx.ByContainerID {
		report(containerID, ref)
	}
	// An evicted Pod's containers usually have no container ID. They are
	// reported without one so the eviction can be seen at all (ADR 0040).
	for _, ref := range idx.EvictedWithoutID {
		report("", ref)
	}
	slices.SortFunc(items, func(a, b api.NotRunningContainer) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.PodName, b.PodName),
			cmp.Compare(a.ContainerName, b.ContainerName), cmp.Compare(a.ContainerID, b.ContainerID))
	})
	return items
}

func reportedNotRunning(ref kube.PodRef, nodeName string) bool {
	if ref.Running || ref.NodeName != nodeName || ref.Namespace == "" || ref.PodName == "" {
		return false
	}
	switch ref.State.Kind {
	case api.ContainerStateWaiting:
		return true
	case api.ContainerStateTerminated:
		return ref.State.ExitCode != 0
	default:
		return false
	}
}

// podCgroup reads the Pod's own cgroup through its sandbox cgroup, under the
// same rules a measured container's Pod cgroup follows.
func (s *notRunningScan) podCgroup(podUID string, podCgroups *podCgroupReader) model.PodCgroupMemory {
	entry, found := s.sandboxes[podUID]
	if !found {
		return model.PodCgroupMemory{}
	}
	return podCgroups.forContainer(entry, podUID)
}
