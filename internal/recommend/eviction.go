package recommend

import (
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
)

// evictionRecommendation is the next check after an eviction. The cause
// decides where to look: the node for node pressure, the Pod's own storage
// limits for a limit it exceeded (ADR 0040).
func evictionRecommendation(finding explain.Result) Recommendation {
	switch finding.EvictionCause {
	case api.EvictionCauseNodePressure:
		return Recommendation{
			ID: "investigate-eviction", Priority: "investigate",
			Action:    "Read the Node's conditions and the usage of its Pods around the eviction, then compare this workload's requests with what it uses.",
			Rationale: "The kubelet evicted the Pod because its node was low on a resource. It evicts Pods that use more than they request first, so the Pod chosen is not always the cause.",
			Conditions: []string{"Do not raise this Pod's limit because it was evicted: a node-pressure eviction is not a limit being reached.",
				"Set requests close to real usage so that the scheduler places the workload where it fits."},
		}
	case api.EvictionCausePodLimit:
		return Recommendation{
			ID: "investigate-eviction", Priority: "investigate",
			Action:    "Compare the Pod's ephemeral-storage limits and emptyDir sizeLimit values with what the workload writes to its filesystem and volumes.",
			Rationale: "The kubelet evicted the Pod because it used more local storage than its own limit. This is not memory pressure on the node.",
			Conditions: []string{"Find what is written before changing the limit: logs, temporary files and caches are the usual sources.",
				"A memory-backed emptyDir counts against memory, not this limit."},
		}
	default:
		return Recommendation{
			ID: "investigate-eviction", Priority: "investigate",
			Action:     "Read the Pod's events and the Node's conditions around the eviction before changing any resource.",
			Rationale:  "The kubelet evicted the Pod, and its message was not one KubeMemLens recognises, so the resource and cause are unknown.",
			Conditions: []string{"Check whether the Pod was replaced and whether the replacement is healthy."},
		}
	}
}
