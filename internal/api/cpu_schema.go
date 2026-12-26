package api

import (
	"errors"
	"slices"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

// CPUSnapshotSchemaVersion adds a cgroup's CPU quota and throttling to a
// container's memory evidence and to the Pod cgroup, and the Kubernetes CPU
// request and limit to a container's context (ADR 0041). Every older schema
// projects them out, so an older strict reader sees what it saw before.
const CPUSnapshotSchemaVersion = 12

// CPUIncidentCaveat is recorded when an incident file of schema 1 or 2 drops
// this evidence.
const CPUIncidentCaveat = "CPU quota and throttling evidence was omitted; incident files do not keep it."

// CPUResources is a container's CPU request and limit from its Pod spec, in
// thousandths of a CPU. A value the spec does not set is not known.
type CPUResources struct {
	RequestMillis int64 `json:"requestMillis,omitempty"`
	RequestKnown  bool  `json:"requestKnown,omitempty"`
	LimitMillis   int64 `json:"limitMillis,omitempty"`
	LimitKnown    bool  `json:"limitKnown,omitempty"`
}

// Validate refuses values Kubernetes would not have admitted.
func (r CPUResources) Validate() error {
	switch {
	case r.RequestMillis < 0 || r.LimitMillis < 0:
		return errors.New("a CPU request or limit must not be negative")
	case !r.RequestKnown && r.RequestMillis != 0, !r.LimitKnown && r.LimitMillis != 0:
		return errors.New("a CPU request or limit has a value but is not known")
	}
	return nil
}

// ValidateCPU refuses a CPU object an agent could not have read from a
// cgroup: values without their known flag, a quota beside unlimited, more
// periods throttled than elapsed, or deltas, which only the collector sets.
func ValidateCPU(cpu model.CPU) error {
	switch {
	case !cpu.Known && (cpu.QuotaMicros != 0 || cpu.PeriodMicros != 0 || cpu.Unlimited):
		return errors.New("cpu has a quota but is not known")
	case cpu.Known && (cpu.PeriodMicros == 0 || cpu.Unlimited == (cpu.QuotaMicros != 0)):
		return errors.New("cpu needs a period, and a quota unless it is unlimited")
	case !cpu.UsageKnown && cpu.UsageMicros != 0:
		return errors.New("cpu has usage but it is not known")
	case !cpu.ThrottlingKnown && (cpu.Periods != 0 || cpu.ThrottledPeriods != 0 || cpu.ThrottledMicros != 0):
		return errors.New("cpu has throttling counters but they are not known")
	case cpu.ThrottledPeriods > cpu.Periods:
		return errors.New("cpu has more periods throttled than elapsed")
	case cpu.DeltaKnown || cpu.UsageMicrosDelta != 0 || cpu.PeriodsDelta != 0 || cpu.ThrottledPeriodsDelta != 0 || cpu.ThrottledMicrosDelta != 0:
		return errors.New("cpu deltas are set by the collector")
	}
	return nil
}

func containerHasCPU(container ContainerSnapshot) bool {
	return container.Memory.CPU != (model.CPU{}) || container.PodCgroup.CPU != (model.CPU{}) || container.Context.CPU != (CPUResources{})
}

func notRunningHasCPU(entry NotRunningContainer) bool {
	return entry.PodCgroup.CPU != (model.CPU{}) || entry.Context.CPU != (CPUResources{})
}

// PodHasCPU reports whether a Pod, or anything listed under it, carries
// evidence a schema below 12 cannot represent.
func PodHasCPU(pod PodSnapshot) bool {
	return pod.Memory.CPU != (model.CPU{}) || pod.PodCgroup.CPU != (model.CPU{}) ||
		slices.ContainsFunc(pod.Containers, containerHasCPU) || slices.ContainsFunc(pod.NotRunning, notRunningHasCPU)
}

func containerWithoutCPU(container ContainerSnapshot) ContainerSnapshot {
	container.Memory.CPU, container.PodCgroup.CPU, container.Context.CPU = model.CPU{}, model.CPU{}, CPUResources{}
	return container
}

func notRunningWithoutCPU(entry NotRunningContainer) NotRunningContainer {
	entry.PodCgroup.CPU, entry.Context.CPU = model.CPU{}, CPUResources{}
	return entry
}

// withoutCPUIncident drops the evidence from an incident bundle, with a
// caveat when there was any.
func withoutCPUIncident(bundle IncidentBundle) IncidentBundle {
	if !slices.ContainsFunc(bundle.Pods, PodHasCPU) {
		return bundle
	}
	bundle.Partial = true
	bundle.Caveats = append(slices.Clone(bundle.Caveats), CPUIncidentCaveat)
	bundle.Pods = slices.Clone(bundle.Pods)
	for index := range bundle.Pods {
		bundle.Pods[index] = podWithoutCPU(bundle.Pods[index])
	}
	return bundle
}

func podWithoutCPU(pod PodSnapshot) PodSnapshot {
	pod.Memory.CPU, pod.PodCgroup.CPU = model.CPU{}, model.CPU{}
	pod.Containers = slices.Clone(pod.Containers)
	for index := range pod.Containers {
		pod.Containers[index] = containerWithoutCPU(pod.Containers[index])
	}
	pod.NotRunning = slices.Clone(pod.NotRunning)
	for index := range pod.NotRunning {
		pod.NotRunning[index] = notRunningWithoutCPU(pod.NotRunning[index])
	}
	return pod
}
