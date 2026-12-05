package api

import (
	"fmt"
	"slices"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

// NotRunningSnapshotSchemaVersion adds NotRunning to the agent's post and to
// Pods, and lets a Pod exist with no measured container (ADR 0037). Every older
// schema projects both out: NotRunning is removed and a Pod with no measured
// container is not listed at all.
const NotRunningSnapshotSchemaVersion = 9

// ReaderSnapshotSchemaVersion is the schema the CLI asks the collector for.
// It stays below NotRunningSnapshotSchemaVersion until every reader can show a
// Pod with no measured memory without reading it as zero bytes.
const ReaderSnapshotSchemaVersion = PodCgroupSnapshotSchemaVersion

// Container states a NotRunningContainer can report.
const (
	ContainerStateWaiting    = "waiting"
	ContainerStateTerminated = "terminated"
)

// NotRunningContainer is a container that Kubernetes reports on the Node but
// that has no cgroup in the scan: it is waiting to restart, or it has
// terminated with a non-zero exit code. It carries no memory breakdown, so
// nothing that sums, ranks, stores or exports memory can read it as zero.
type NotRunningContainer struct {
	Namespace     string    `json:"namespace"`
	PodName       string    `json:"podName"`
	PodUID        string    `json:"podUID"`
	ContainerName string    `json:"containerName"`
	ContainerID   string    `json:"containerID"`
	NodeName      string    `json:"nodeName"`
	CapturedAt    time.Time `json:"capturedAt"`
	// Freshness and completeness belong to the read and are stamped on as the
	// entry is handed out, as they are for a ContainerSnapshot.
	Freshness    EvidenceFreshness    `json:"freshness,omitempty"`
	Completeness EvidenceCompleteness `json:"completeness,omitempty"`
	State        ContainerState       `json:"state"`
	Context      ContainerContext     `json:"context"`
	// PodCgroup is the Pod's own cgroup, which outlives the container; it is
	// zero when the scanner could not attach it.
	PodCgroup model.PodCgroupMemory `json:"podCgroup,omitzero"`
}

// ContainerState is the container's current Kubernetes state. Reason is the
// waiting reason, such as CrashLoopBackOff, or the terminated reason, such as
// OOMKilled. ExitCode and FinishedAt are set only for a terminated container.
type ContainerState struct {
	Kind       string    `json:"kind"`
	Reason     string    `json:"reason,omitempty"`
	ExitCode   int32     `json:"exitCode,omitempty"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
}

// Validate rejects a state that is neither waiting nor terminated, and a
// waiting state that claims a termination.
func (s ContainerState) Validate() error {
	switch s.Kind {
	case ContainerStateWaiting:
		if s.ExitCode != 0 || !s.FinishedAt.IsZero() {
			return fmt.Errorf("a waiting container has no exit code or finish time")
		}
	case ContainerStateTerminated:
		if s.ExitCode == 0 {
			return fmt.Errorf("a terminated container is reported only with a non-zero exit code")
		}
	default:
		return fmt.Errorf("state kind must be %q or %q", ContainerStateWaiting, ContainerStateTerminated)
	}
	if len(s.Reason) > 64 {
		return fmt.Errorf("state reason exceeds 64 bytes")
	}
	return nil
}

// PodIsMeasured reports whether the Pod has measured memory. A Pod that is not
// measured has no memory to show, rank or sum: it has NotRunning entries and no
// measured container. A Pod summary carries no containers, so a summary of a
// measured Pod never carries NotRunning either; only a Pod with no measured
// container is summarised with its NotRunning list.
func PodIsMeasured(pod PodSnapshot) bool {
	return len(pod.Containers) > 0 || len(pod.NotRunning) == 0
}

// measuredPods returns the Pods an older schema can represent, in order. The
// input is not modified.
func measuredPods(pods []PodSnapshot) []PodSnapshot {
	if !slices.ContainsFunc(pods, func(pod PodSnapshot) bool { return !PodIsMeasured(pod) }) {
		return pods
	}
	return slices.DeleteFunc(slices.Clone(pods), func(pod PodSnapshot) bool { return !PodIsMeasured(pod) })
}

func measuredPodMemories(items []PodMemory) []PodMemory {
	if !slices.ContainsFunc(items, func(item PodMemory) bool { return !PodIsMeasured(item.Snapshot) }) {
		return items
	}
	return slices.DeleteFunc(slices.Clone(items), func(item PodMemory) bool { return !PodIsMeasured(item.Snapshot) })
}
