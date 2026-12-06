package api

import "slices"

// NotRunningIncidentCaveat is recorded when an incident file of schema 1 or 2
// drops containers that were not running (ADR 0037 section 7).
const NotRunningIncidentCaveat = "Containers that were not running, and Pods with no running container, were omitted; incident files do not keep them."

// withoutNotRunningIncident keeps incident schemas 1 and 2 readable by their
// original strict readers, which know neither NotRunning nor a Pod with no
// measured container.
func withoutNotRunningIncident(bundle IncidentBundle) IncidentBundle {
	if !slices.ContainsFunc(bundle.Pods, func(pod PodSnapshot) bool { return len(pod.NotRunning) > 0 }) {
		return bundle
	}
	bundle.Partial = true
	bundle.Caveats = append(slices.Clone(bundle.Caveats), NotRunningIncidentCaveat)
	bundle.Pods = podsForSchema(bundle.Pods, PodCgroupSnapshotSchemaVersion)
	return bundle
}
