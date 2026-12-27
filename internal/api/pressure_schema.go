package api

import (
	"errors"
	"slices"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

// PressureSnapshotSchemaVersion adds a cgroup's CPU pressure to a container's
// evidence and to the Pod cgroup, and the Node's memory, CPU and I/O pressure
// to an agent's snapshot (ADR 0042). Every older schema projects them out.
const PressureSnapshotSchemaVersion = 13

// PressureIncidentCaveat is recorded when an incident file of schema 1 or 2
// drops this evidence.
const PressureIncidentCaveat = "CPU pressure evidence was omitted; incident files do not keep it."

// ValidatePressure refuses a pressure reading an agent could not have read
// from a cgroup: averages outside 0 to 100, values beside a state that says
// nothing was read, or deltas, which only the collector sets.
func ValidatePressure(reading model.PSIReading) error {
	if err := reading.Validate(); err != nil {
		return errors.New("pressure has a value no cgroup file reports")
	}
	if reading.DeltaKnown || reading.CounterReset || reading.SomeDeltaMicros != 0 || reading.FullDeltaMicros != 0 {
		return errors.New("pressure deltas are set by the collector")
	}
	return nil
}

// ValidateNodePressure applies ValidatePressure to each of the three resources.
func ValidateNodePressure(pressure model.NodePressure) error {
	for _, reading := range []model.PSIReading{pressure.Memory, pressure.CPU, pressure.IO} {
		if err := ValidatePressure(reading); err != nil {
			return err
		}
	}
	return nil
}

func containerHasCPUPressure(container ContainerSnapshot) bool {
	return container.Memory.CPUPressure != (model.PSIReading{}) || container.PodCgroup.CPUPressure != (model.PSIReading{})
}

func notRunningHasCPUPressure(entry NotRunningContainer) bool {
	return entry.PodCgroup.CPUPressure != (model.PSIReading{})
}

// PodHasCPUPressure reports whether a Pod, or anything listed under it,
// carries evidence a schema below 13 cannot represent.
func PodHasCPUPressure(pod PodSnapshot) bool {
	return pod.Memory.CPUPressure != (model.PSIReading{}) || pod.PodCgroup.CPUPressure != (model.PSIReading{}) ||
		slices.ContainsFunc(pod.Containers, containerHasCPUPressure) || slices.ContainsFunc(pod.NotRunning, notRunningHasCPUPressure)
}

func containerWithoutCPUPressure(container ContainerSnapshot) ContainerSnapshot {
	container.Memory.CPUPressure, container.PodCgroup.CPUPressure = model.PSIReading{}, model.PSIReading{}
	return container
}

func notRunningWithoutCPUPressure(entry NotRunningContainer) NotRunningContainer {
	entry.PodCgroup.CPUPressure = model.PSIReading{}
	return entry
}

func podWithoutCPUPressure(pod PodSnapshot) PodSnapshot {
	pod.Memory.CPUPressure, pod.PodCgroup.CPUPressure = model.PSIReading{}, model.PSIReading{}
	pod.Containers = slices.Clone(pod.Containers)
	for index := range pod.Containers {
		pod.Containers[index] = containerWithoutCPUPressure(pod.Containers[index])
	}
	pod.NotRunning = slices.Clone(pod.NotRunning)
	for index := range pod.NotRunning {
		pod.NotRunning[index] = notRunningWithoutCPUPressure(pod.NotRunning[index])
	}
	return pod
}

// withoutCPUPressureIncident drops the evidence from an incident bundle, with
// a caveat when there was any.
func withoutCPUPressureIncident(bundle IncidentBundle) IncidentBundle {
	if !slices.ContainsFunc(bundle.Pods, PodHasCPUPressure) {
		return bundle
	}
	bundle.Partial = true
	bundle.Caveats = append(slices.Clone(bundle.Caveats), PressureIncidentCaveat)
	bundle.Pods = slices.Clone(bundle.Pods)
	for index := range bundle.Pods {
		bundle.Pods[index] = podWithoutCPUPressure(bundle.Pods[index])
	}
	return bundle
}
