package api

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

const LegacySchemaVersion = 1

// Callers advertise their highest understood snapshot schema. An absent header
// retains the representation understood by existing strict JSON clients.
const SnapshotSchemaHeader = "X-KubeMemLens-Snapshot-Schema"

func NegotiateSnapshotSchema(value string) (int, error) {
	if value == "" {
		return LegacySchemaVersion, nil
	}
	version, err := strconv.ParseUint(value, 10, 16)
	if err != nil || version < LegacySchemaVersion {
		return 0, fmt.Errorf("snapshot schema must be a positive version number")
	}
	return min(int(version), CurrentSnapshotSchemaVersion), nil
}

func SupportedSnapshotSchema(version int) bool {
	return version >= LegacySchemaVersion && version <= CurrentSnapshotSchemaVersion
}

func AgentSnapshotForSchema(snapshot AgentSnapshot, version int) AgentSnapshot {
	snapshot.SchemaVersion = version
	if version < TopologySnapshotSchemaVersion {
		snapshot.Topology = nil
	}
	if version < VolumeSnapshotSchemaVersion {
		snapshot.VolumeBatch = nil
	}
	if version < 3 {
		snapshot.NodeContext = nil
	}
	if version < PressureSnapshotSchemaVersion {
		snapshot.NodePressure = model.NodePressure{}
	}
	snapshot.Containers = containersForSchema(snapshot.Containers, version)
	snapshot.NotRunning = postedNotRunningForSchema(snapshot.NotRunning, version)
	return snapshot
}

func LegacyPodSnapshot(pod PodSnapshot) PodSnapshot {
	return podForSchema(pod, LegacySchemaVersion)
}

func containersForSchema(containers []ContainerSnapshot, version int) []ContainerSnapshot {
	if version >= PressureSnapshotSchemaVersion {
		return containers
	}
	if !slices.ContainsFunc(containers, containerHasCPUPressure) && (version >= CPUSnapshotSchemaVersion || (!slices.ContainsFunc(containers, containerHasCPU) &&
		(version >= PodDisruptionSnapshotSchemaVersion ||
			(version >= PodCgroupSnapshotSchemaVersion && !slices.ContainsFunc(containers, containerHasDisruption))))) {
		return containers
	}
	items := slices.Clone(containers)
	for index := range items {
		items[index] = containerForSchema(items[index], version)
	}
	return items
}

func legacyPods(pods []PodSnapshot) []PodSnapshot {
	return podsForSchema(pods, LegacySchemaVersion)
}

func podsForSchema(pods []PodSnapshot, version int) []PodSnapshot {
	if version >= PressureSnapshotSchemaVersion {
		return pods
	}
	if !slices.ContainsFunc(pods, PodHasCPUPressure) && (version >= CPUSnapshotSchemaVersion || (!slices.ContainsFunc(pods, PodHasCPU) &&
		(version >= PodDisruptionSnapshotSchemaVersion ||
			(version >= NotRunningSnapshotSchemaVersion && !slices.ContainsFunc(pods, PodHasDisruption))))) {
		return pods
	}
	if version < NotRunningSnapshotSchemaVersion {
		pods = measuredPods(pods)
	}
	items := slices.Clone(pods)
	for index := range items {
		items[index] = podForSchema(items[index], version)
	}
	return items
}

func workloadForSchema(workload WorkloadSnapshot, version int) WorkloadSnapshot {
	workload.Pods = podsForSchema(workload.Pods, version)
	if version < PodCgroupSnapshotSchemaVersion {
		workload.Memory.IOPressure = model.IOPressure{}
		workload.Memory = memoryWithoutSchema8Evidence(workload.Memory)
	}
	return workload
}

// SnapshotView projects only the existing read representations containing
// resource context. It preserves identity, pagination, memory evidence and
// source ownership. The caller must negotiate version before reading data.
// Below schema 9 a Pod with no measured container is left out of every list;
// a paginated read must leave it out before the page is cut (ADR 0037), and a
// single Pod read must answer not found for it.
func SnapshotView(value any, version int) any {
	if version < 3 {
		switch data := value.(type) {
		case DebugStore:
			data.NodeContext = nil
			value = data
		case ClusterStatus:
			data.Store.NodeContext = nil
			value = data
		}
	}
	if version >= PressureSnapshotSchemaVersion {
		return value
	}
	if view, ok := statusView(value, version); ok {
		return view
	}
	switch data := value.(type) {
	case ContainerPage:
		data.Items = containersForSchema(data.Items, version)
		data.NotRunning = notRunningForSchema(data.NotRunning, version)
		return data
	case []ContainerSnapshot:
		return containersForSchema(data, version)
	case []PodSnapshot:
		return podsForSchema(data, version)
	case PodSnapshot:
		return podForSchema(data, version)
	case []WorkloadSnapshot:
		items := slices.Clone(data)
		for index := range items {
			items[index] = workloadForSchema(items[index], version)
		}
		return items
	case PodMemory:
		data.Snapshot = podForSchema(data.Snapshot, version)
		return data
	case RemovedPodMemory:
		data.Snapshot = podForSchema(data.Snapshot, version)
		return data
	case RemovedPodMemoryList:
		data.Items = slices.Clone(data.Items)
		for index := range data.Items {
			data.Items[index].Snapshot = podForSchema(data.Items[index].Snapshot, version)
		}
		return data
	case PodMemoryList:
		if version < NotRunningSnapshotSchemaVersion {
			data.Items = measuredPodMemories(data.Items)
		}
		data.Items = slices.Clone(data.Items)
		for index := range data.Items {
			data.Items[index].Snapshot = podForSchema(data.Items[index].Snapshot, version)
		}
		return data
	case ContainerMemory:
		data.Snapshot = containerForSchema(data.Snapshot, version)
		return data
	case ContainerMemoryList:
		data.NotRunning = notRunningForSchema(data.NotRunning, version)
		data.Items = slices.Clone(data.Items)
		for index := range data.Items {
			data.Items[index].Snapshot = containerForSchema(data.Items[index].Snapshot, version)
		}
		return data
	case WorkloadMemory:
		data.Snapshot = workloadForSchema(data.Snapshot, version)
		return data
	case WorkloadMemoryList:
		data.Items = slices.Clone(data.Items)
		for index := range data.Items {
			data.Items[index].Snapshot = workloadForSchema(data.Items[index].Snapshot, version)
		}
		return data
	case []NamespaceSnapshot:
		items := slices.Clone(data)
		for index := range items {
			items[index] = namespaceForSchema(items[index], version)
		}
		return items
	case WorkloadVolumeContext:
		data.Workload = workloadForSchema(data.Workload, version)
		return data
	default:
		return value
	}
}

func IncidentSchema(pods []PodSnapshot) int {
	for _, pod := range pods {
		if PodHasResourceContext(pod) {
			return CurrentIncidentSchemaVersion
		}
	}
	return LegacySchemaVersion
}

func PodHasResourceContext(pod PodSnapshot) bool {
	if !pod.Context.Resources.IsZero() {
		return true
	}
	for _, container := range pod.Containers {
		if !container.Context.Resources.IsZero() {
			return true
		}
	}
	return false
}

func LegacyIncident(bundle IncidentBundle) IncidentBundle {
	bundle = WithoutIOIncident(bundle)
	if IncidentSchema(bundle.Pods) != LegacySchemaVersion {
		bundle.Partial = true
		bundle.Caveats = append(slices.Clone(bundle.Caveats), "Pod resource and resize context was omitted for incident schema 1.")
	}
	bundle.SchemaVersion = LegacySchemaVersion
	bundle.Pods = legacyPods(bundle.Pods)
	return bundle
}
