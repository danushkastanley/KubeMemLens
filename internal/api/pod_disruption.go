package api

import (
	"fmt"
	"slices"
)

// PodDisruptionSnapshotSchemaVersion adds PodDisruption to a container's
// context and to a Pod's context (ADR 0040). Every older schema projects it
// out, so an older strict reader sees what it saw before.
const PodDisruptionSnapshotSchemaVersion = 11

// PodDisruptionIncidentCaveat is recorded when an incident file of schema 1 or
// 2 drops this evidence.
const PodDisruptionIncidentCaveat = "Pod eviction and disruption evidence was omitted; incident files do not keep it."

// Why the kubelet evicted a Pod, as the agent classifies the kubelet's
// message. The message itself is never kept.
const (
	EvictionCauseNodePressure = "node-pressure"
	EvictionCausePodLimit     = "pod-limit"
	EvictionCauseUnknown      = "unknown"

	EvictionResourceUnknown = "unknown"

	maxEvictionResourceBytes = 63
	maxDisruptionReasonBytes = 64
)

// PodDisruption is what Kubernetes reports about a Pod being evicted or
// otherwise disrupted. It is the same on every container of a Pod, as the
// Pod's phase is. The zero value means nothing was reported.
type PodDisruption struct {
	// Evicted is true when the Pod's status reason is Evicted.
	Evicted bool `json:"evicted,omitempty"`
	// EvictionResource is the resource the kubelet named, such as memory or
	// ephemeral-storage, or unknown. Set only with Evicted.
	EvictionResource string `json:"evictionResource,omitempty"`
	// EvictionCause is node-pressure, pod-limit or unknown. Set only with
	// Evicted.
	EvictionCause string `json:"evictionCause,omitempty"`
	// DisruptionReason is the reason of the Pod's DisruptionTarget condition
	// when that condition is true, such as TerminationByKubelet.
	DisruptionReason string `json:"disruptionReason,omitempty"`
}

// IsZero reports whether nothing was reported.
func (d PodDisruption) IsZero() bool { return d == PodDisruption{} }

// Validate refuses a value outside the vocabulary: an eviction without both
// classifications, a classification without an eviction, an unknown cause, or
// text that is not a short name.
func (d PodDisruption) Validate() error {
	if !d.Evicted {
		if d.EvictionResource != "" || d.EvictionCause != "" {
			return fmt.Errorf("evictionResource and evictionCause require evicted")
		}
	} else {
		switch d.EvictionCause {
		case EvictionCauseNodePressure, EvictionCausePodLimit, EvictionCauseUnknown:
		default:
			return fmt.Errorf("evictionCause must be %s, %s or %s", EvictionCauseNodePressure, EvictionCausePodLimit, EvictionCauseUnknown)
		}
		if !ValidEvictionResource(d.EvictionResource) {
			return fmt.Errorf("evictionResource must be a resource name of at most %d bytes", maxEvictionResourceBytes)
		}
	}
	if len(d.DisruptionReason) > maxDisruptionReasonBytes || !isReasonName(d.DisruptionReason) {
		return fmt.Errorf("disruptionReason must be letters and digits, at most %d bytes", maxDisruptionReasonBytes)
	}
	return nil
}

// ValidEvictionResource reports whether value can be reported as the resource
// of an eviction: a lower-case resource name such as memory, pids or
// ephemeral-storage, at most 63 bytes.
func ValidEvictionResource(value string) bool {
	if value == "" || len(value) > maxEvictionResourceBytes {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		letterOrDigit := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !letterOrDigit && (i == 0 || i == len(value)-1 || (c != '-' && c != '.' && c != '/')) {
			return false
		}
	}
	return true
}

// ValidDisruptionReason reports whether value can be reported as a
// DisruptionTarget reason: CamelCase letters and digits, as Kubernetes
// condition reasons are, at most 64 bytes.
func ValidDisruptionReason(value string) bool {
	return value != "" && len(value) <= maxDisruptionReasonBytes && isReasonName(value)
}

func isReasonName(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func containerHasDisruption(container ContainerSnapshot) bool {
	return !container.Context.PodDisruption.IsZero()
}

func notRunningHasDisruption(entry NotRunningContainer) bool {
	return !entry.Context.PodDisruption.IsZero()
}

// PodHasDisruption reports whether a Pod, or anything listed under it,
// carries evidence an older schema cannot represent.
func PodHasDisruption(pod PodSnapshot) bool {
	return !pod.Context.Disruption.IsZero() || slices.ContainsFunc(pod.Containers, containerHasDisruption) ||
		slices.ContainsFunc(pod.NotRunning, notRunningHasDisruption)
}

// notRunningForSchema returns the not-running list as a schema represents it:
// nothing below schema 9, and without PodDisruption below schema 11. The
// input is not modified.
func notRunningForSchema(entries []NotRunningContainer, version int) []NotRunningContainer {
	if version < NotRunningSnapshotSchemaVersion {
		return nil
	}
	stripDisruption := version < PodDisruptionSnapshotSchemaVersion && slices.ContainsFunc(entries, notRunningHasDisruption)
	stripCPU := version < CPUSnapshotSchemaVersion && slices.ContainsFunc(entries, notRunningHasCPU)
	stripPressure := version < PressureSnapshotSchemaVersion && slices.ContainsFunc(entries, notRunningHasCPUPressure)
	if !stripDisruption && !stripCPU && !stripPressure {
		return entries
	}
	items := slices.Clone(entries)
	for index := range items {
		if stripDisruption {
			items[index].Context.PodDisruption = PodDisruption{}
		}
		if stripCPU {
			items[index] = notRunningWithoutCPU(items[index])
		}
		if stripPressure {
			items[index] = notRunningWithoutCPUPressure(items[index])
		}
	}
	return items
}

// postedNotRunningForSchema returns the not-running list an agent may post at
// a schema. A collector below schema 11 refuses an entry with no container
// ID, and with it the whole snapshot, so those entries are left out as well
// as the PodDisruption of the rest. The input is not modified.
func postedNotRunningForSchema(entries []NotRunningContainer, version int) []NotRunningContainer {
	entries = notRunningForSchema(entries, version)
	if version >= PodDisruptionSnapshotSchemaVersion || !slices.ContainsFunc(entries, notRunningWithoutID) {
		return entries
	}
	return slices.DeleteFunc(slices.Clone(entries), notRunningWithoutID)
}

func notRunningWithoutID(entry NotRunningContainer) bool { return entry.ContainerID == "" }

// ReplayPageForSchema returns a replay page as a schema represents it: below
// schema 13 its removed entries lose their CPU pressure, below schema 12
// their CPU quota and throttling, below schema 11 they
// lose PodDisruption, and a not-running entry with no container ID is left
// out. The input is not modified.
func ReplayPageForSchema(page *HistoryReplayPage, version int) *HistoryReplayPage {
	if page == nil || version >= PressureSnapshotSchemaVersion {
		return page
	}
	withoutID := func(removal ReplayedRemoval) bool {
		return version < PodDisruptionSnapshotSchemaVersion && removal.NotRunning != nil && notRunningWithoutID(*removal.NotRunning)
	}
	carries := func(removal ReplayedRemoval) bool {
		if removal.Container != nil && containerHasCPUPressure(*removal.Container) || removal.NotRunning != nil && notRunningHasCPUPressure(*removal.NotRunning) {
			return true
		}
		if version < CPUSnapshotSchemaVersion && (removal.Container != nil && containerHasCPU(*removal.Container) || removal.NotRunning != nil && notRunningHasCPU(*removal.NotRunning)) {
			return true
		}
		return version < PodDisruptionSnapshotSchemaVersion && (withoutID(removal) ||
			(removal.Container != nil && containerHasDisruption(*removal.Container)) ||
			(removal.NotRunning != nil && notRunningHasDisruption(*removal.NotRunning)))
	}
	if !slices.ContainsFunc(page.Removed, carries) {
		return page
	}
	copied := *page
	copied.Removed = slices.DeleteFunc(slices.Clone(page.Removed), withoutID)
	for index, removal := range copied.Removed {
		if removal.Container != nil {
			container := containerWithoutCPUPressure(*removal.Container)
			if version < CPUSnapshotSchemaVersion {
				container = containerWithoutCPU(container)
			}
			if version < PodDisruptionSnapshotSchemaVersion {
				container.Context.PodDisruption = PodDisruption{}
			}
			copied.Removed[index].Container = &container
		}
		if removal.NotRunning != nil {
			entry := notRunningWithoutCPUPressure(*removal.NotRunning)
			if version < CPUSnapshotSchemaVersion {
				entry = notRunningWithoutCPU(entry)
			}
			if version < PodDisruptionSnapshotSchemaVersion {
				entry.Context.PodDisruption = PodDisruption{}
			}
			copied.Removed[index].NotRunning = &entry
		}
	}
	return &copied
}

// withoutDisruptionIncident keeps incident schemas 1 and 2 readable by their
// original strict readers. No incident schema keeps this evidence.
func withoutDisruptionIncident(bundle IncidentBundle) IncidentBundle {
	if !slices.ContainsFunc(bundle.Pods, PodHasDisruption) {
		return bundle
	}
	bundle.Partial = true
	bundle.Caveats = append(slices.Clone(bundle.Caveats), PodDisruptionIncidentCaveat)
	bundle.Pods = podsForSchema(bundle.Pods, HistoryReplaySnapshotSchemaVersion)
	return bundle
}
