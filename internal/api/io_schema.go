package api

import (
	"slices"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

const IOPressureSnapshotSchemaVersion = 6

func containerForSchema(container ContainerSnapshot, version int) ContainerSnapshot {
	if version == LegacySchemaVersion {
		container.Context.Resources = model.ContainerMemoryResources{}
	}
	if version < IOPressureSnapshotSchemaVersion {
		container.Memory.IOPressure = model.IOPressure{}
	}
	if version < PodCgroupSnapshotSchemaVersion {
		container.PodCgroup = model.PodCgroupMemory{}
		container.Memory = memoryWithoutSchema8Evidence(container.Memory)
	}
	if version < PodDisruptionSnapshotSchemaVersion {
		container.Context.PodDisruption = PodDisruption{}
	}
	if version < CPUSnapshotSchemaVersion {
		container = containerWithoutCPU(container)
	}
	if version < PressureSnapshotSchemaVersion {
		container = containerWithoutCPUPressure(container)
	}
	return container
}

func podForSchema(pod PodSnapshot, version int) PodSnapshot {
	if version == LegacySchemaVersion {
		pod.Context.Resources = model.PodMemoryResources{}
	}
	if version < IOPressureSnapshotSchemaVersion {
		pod.Memory.IOPressure = model.IOPressure{}
	}
	if version < PodCgroupSnapshotSchemaVersion {
		pod.PodCgroup = model.PodCgroupMemory{}
		pod.Memory = memoryWithoutSchema8Evidence(pod.Memory)
	}
	if version < PodDisruptionSnapshotSchemaVersion {
		pod.Context.Disruption = PodDisruption{}
	}
	if version < CPUSnapshotSchemaVersion {
		pod.Memory.CPU, pod.PodCgroup.CPU = model.CPU{}, model.CPU{}
	}
	if version < PressureSnapshotSchemaVersion {
		pod.Memory.CPUPressure, pod.PodCgroup.CPUPressure = model.PSIReading{}, model.PSIReading{}
		pod.Containers = containersForSchema(pod.Containers, version)
		pod.NotRunning = notRunningForSchema(pod.NotRunning, version)
	}
	return pod
}

// WithoutIOIncident keeps existing incident schemas 1/2 readable by their
// original strict readers. Volume schema 5 owns the new enrichment domain.
// Not-running containers and schema 8 evidence are dropped first, each with
// its own caveat, because no incident schema keeps them.
func WithoutIOIncident(bundle IncidentBundle) IncidentBundle {
	bundle = withoutPodCgroupIncident(withoutNotRunningIncident(withoutDisruptionIncident(withoutCPUIncident(withoutCPUPressureIncident(bundle)))))
	omitted := false
	for _, pod := range bundle.Pods {
		omitted = omitted || pod.Memory.IOPressure.State != ""
		for _, container := range pod.Containers {
			omitted = omitted || container.Memory.IOPressure.State != ""
		}
	}
	if omitted {
		bundle.Partial = true
		bundle.Caveats = append(slices.Clone(bundle.Caveats), "Cgroup I/O pressure was omitted for incident schema 1/2; use a volume incident to retain it.")
		bundle.Pods = podsForSchema(bundle.Pods, VolumeHealthSnapshotSchemaVersion)
	}
	return bundle
}
