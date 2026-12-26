// Package podhistory builds the Pod memory history points that the collector
// stores and that an agent keeps for its own node (ADR 0039). Both import it,
// so a point built on either side from the same snapshots is the same point.
package podhistory

import (
	"sort"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// Sample is one Pod's point from one node snapshot, with the containers it was
// summed from.
type Sample struct {
	Key        string
	Containers []api.ContainerSnapshot
	Point      api.MemoryHistoryPoint
}

// Key identifies one Pod's series on one node.
func Key(namespace, podName, podUID, nodeName string) string {
	return strings.Join([]string{namespace, podName, podUID, nodeName}, "\x00")
}

// SameContainerInstance reports whether two records describe one running
// instance of a container, so that counters can be compared between them. A
// runtime ID alone cannot transfer cumulative evidence between Pod lifetimes.
func SameContainerInstance(a, b api.ContainerSnapshot) bool {
	return a.ContainerID == b.ContainerID && a.PodUID == b.PodUID &&
		a.Namespace == b.Namespace && a.PodName == b.PodName &&
		a.ContainerName == b.ContainerName && a.CgroupPath == b.CgroupPath
}

// WithDeltas returns a snapshot's containers stamped with its capture time and
// node, with event and reclaim deltas taken against the same container
// instance in the previous snapshot of that node. A container with no such
// instance is a first sample. previousAt is when previous was captured.
func WithDeltas(snapshot api.AgentSnapshot, previous []api.ContainerSnapshot, previousAt time.Time) []api.ContainerSnapshot {
	previousByContainer := make(map[string]api.ContainerSnapshot, len(previous))
	for _, container := range previous {
		previousByContainer[container.ContainerID] = container
	}
	containers := make([]api.ContainerSnapshot, 0, len(snapshot.Containers))
	for _, container := range snapshot.Containers {
		container.CapturedAt = snapshot.CapturedAt
		container.NodeName = snapshot.NodeName
		container.DeltaStartedAt = time.Time{}
		container.DeltaWindowKnown = false
		before, ok := previousByContainer[container.ContainerID]
		ok = ok && SameContainerInstance(container, before)
		container.Memory = model.WithEventDeltas(container.Memory, before.Memory, ok)
		if ok {
			container.DeltaStartedAt = previousAt
			container.DeltaWindowKnown = true
		}
		containers = append(containers, container)
	}
	return containers
}

// Samples groups containers already passed through WithDeltas by Pod and
// builds one point for each, in key order. A container without a namespace,
// Pod name or Pod UID belongs to no series and is left out.
func Samples(capturedAt time.Time, containers []api.ContainerSnapshot) []Sample {
	byPod := map[string][]api.ContainerSnapshot{}
	for _, container := range containers {
		if container.Namespace == "" || container.PodName == "" || container.PodUID == "" {
			continue
		}
		key := Key(container.Namespace, container.PodName, container.PodUID, container.NodeName)
		byPod[key] = append(byPod[key], container)
	}
	samples := make([]Sample, 0, len(byPod))
	for key, members := range byPod {
		memories := make([]model.MemoryBreakdown, 0, len(members))
		for _, container := range members {
			memories = append(memories, container.Memory)
		}
		first := members[0]
		memory := model.SumMemory(first.Namespace+"/"+first.PodName, memories)
		samples = append(samples, Sample{Key: key, Containers: members, Point: Point(capturedAt, memory)})
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].Key < samples[j].Key })
	return samples
}

// Point is the history point for one Pod's summed memory at one capture time.
func Point(capturedAt time.Time, memory model.MemoryBreakdown) api.MemoryHistoryPoint {
	oom, oomKill, high, maxEvents := memory.RecentEventCounts()
	return api.MemoryHistoryPoint{
		CapturedAt: capturedAt, TotalBytes: memory.TotalBytes, AnonBytes: memory.AnonBytes,
		FileCacheBytes: memory.FileCacheBytes(), ShmemBytes: memory.ShmemBytes,
		SlabReclaimableBytes: memory.SlabReclaimableBytes, SlabUnreclaimableBytes: memory.SlabUnreclaimableBytes,
		KernelBytes: memory.KernelBytes, SocketBytes: memory.SocketBytes, PageTableBytes: memory.PageTableBytes,
		FileMappedBytes: memory.FileMappedBytes, AnonTHPBytes: memory.AnonTHPBytes,
		FileTHPBytes: memory.FileTHPBytes, ShmemTHPBytes: memory.ShmemTHPBytes,
		ResidualBytes: memory.ResidualBytes(),
		SwapBytes:     memory.SwapCurrentBytes, PeakBytes: memory.PeakBytes,
		PSISomeAvg10: memory.PSISomeAvg10, PSIFullAvg10: memory.PSIFullAvg10,
		OOMEventsDelta: oom, OOMKillEventsDelta: oomKill, HighEventsDelta: high, MaxEventsDelta: maxEvents,
		ReclaimDeltasKnown: memory.ReclaimDeltasKnown,
		RefaultAnonDelta:   memory.RefaultAnonDelta, RefaultFileDelta: memory.RefaultFileDelta,
		PageScanDelta: memory.PageScanDelta, PageStealDelta: memory.PageStealDelta,
		MajorFaultsDelta: memory.MajorPageFaultsDelta,
	}
}
