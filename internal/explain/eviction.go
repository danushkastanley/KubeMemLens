package explain

import (
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// DiagnosisEvicted is a Pod the kubelet evicted (ADR 0040). It outranks every
// other diagnosis: an evicted Pod never runs again, so what its memory looked
// like matters only as a signal beside the eviction.
const DiagnosisEvicted Diagnosis = "evicted"

const evictedCaveat = "The resource and cause are classified from the kubelet's eviction message, whose wording Kubernetes may change. " +
	"An eviction says which Pod the kubelet chose, not which workload used the resource."

// AnalyzePodAt judges a Pod at a given clock, such as the time it was last
// seen, so that a recent OOM kill stays recent when read later.
func AnalyzePodAt(pod api.PodSnapshot, now time.Time) Result {
	result := withCPUThrottling(analyzePodMemoryAt(pod, now), pod)
	if !pod.Context.Disruption.Evicted {
		return result
	}
	return finalisePod(evictedResult(result, pod), pod)
}

// evictedResult replaces a result with the eviction and keeps the earlier
// signals after it, so an OOM kill before the eviction is still listed.
func evictedResult(earlier Result, pod api.PodSnapshot) Result {
	disruption := pod.Context.Disruption
	resource := evictionResourceWording(disruption.EvictionResource)
	signals := []string{"Kubernetes reports the Pod's status reason as Evicted"}
	var explanation string
	var checks []string
	switch disruption.EvictionCause {
	case api.EvictionCauseNodePressure:
		signals = append(signals, "the kubelet's message says the node was low on "+resource)
		explanation = "The kubelet evicted this Pod because its node was low on " + resource + ". " +
			"The kubelet chooses Pods by their usage against their requests and by priority, so the Pod chosen is not always the cause."
		if disruption.EvictionResource == "memory" {
			explanation += " A memory eviction is the kubelet acting before the kernel's OOM killer, so the Pod's own memory limit need not have been reached."
		}
		checks = []string{
			"Read the Node's conditions and the usage of its other Pods around the time of the eviction.",
			"Compare this workload's requests with what it uses: a Pod using more than it requests is evicted first.",
			"Check whether the Pod was replaced, and whether the replacement landed on the same node.",
		}
	case api.EvictionCausePodLimit:
		signals = append(signals, "the kubelet's message says the Pod exceeded its own limit on "+resource)
		explanation = "The kubelet evicted this Pod because it, one of its containers or one of its emptyDir volumes used more " + resource + " than its limit. " +
			"This is the Pod's own limit, not node pressure."
		checks = []string{
			"Compare the ephemeral-storage limits and emptyDir sizeLimit values with what the workload writes.",
			"Check logs and temporary files written to the container's filesystem or to emptyDir volumes.",
			"Check whether the Pod was replaced and whether the replacement is filling up the same way.",
		}
	default:
		signals = append(signals, "the kubelet's eviction message was not recognised, so the resource and cause are unknown")
		explanation = "The kubelet evicted this Pod. Its message was not one KubeMemLens recognises, so the resource and cause are not classified."
		checks = []string{
			"Read the Pod's events and the Node's conditions around the time of the eviction.",
			"Check whether the Pod was replaced.",
		}
	}
	switch {
	case strings.EqualFold(pod.Context.NodeMemoryPressure, "True"):
		signals = append(signals, "Kubernetes Node condition MemoryPressure=True when the Pod was last seen")
	case strings.EqualFold(pod.Context.NodeMemoryPressure, "False"):
		signals = append(signals, "Kubernetes Node condition MemoryPressure=False when the Pod was last seen")
	}
	return Result{
		Diagnosis:           DiagnosisEvicted,
		Summary:             "The kubelet evicted this Pod.",
		LikelyExplanation:   explanation,
		SuggestedChecks:     checks,
		Signals:             appendUnique(signals, earlier.Signals...),
		Confidence:          ConfidenceHigh,
		ConfidenceReason:    "Kubernetes reports the Pod's status reason as Evicted.",
		OOMKilledNotRunning: earlier.OOMKilledNotRunning,
		EvictionCause:       disruption.EvictionCause,
	}
}

// evictionResourceWording keeps a resource name out of a sentence unless it
// is one KubeMemLens knows (agent output threat model, rule R1). The reported
// name stays in the document's typed field.
func evictionResourceWording(resource string) string {
	switch resource {
	case "memory":
		return "memory"
	case "ephemeral-storage":
		return "local ephemeral storage"
	case "pids":
		return "process IDs"
	default:
		return "a resource named in the typed eviction field"
	}
}
