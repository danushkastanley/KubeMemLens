package api

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// The outcomes a removed Pod can be listed for (ADR 0040).
const (
	RemovedOutcomeEvicted   = "evicted"
	RemovedOutcomeOOMKilled = "oom-killed"

	oomKilledReason = "OOMKilled"

	// MaxRemovedPodsListed bounds one list of removed Pods. A list is served
	// only for the Pods that ended in an outcome above, so a rollout that
	// removes many healthy Pods does not fill it.
	MaxRemovedPodsListed = 100
)

// PodEndedOutcome says how a Pod's last recorded state ended: evicted, OOM
// killed, or "" for neither. An eviction outranks an OOM kill, as it does in
// the diagnosis. An OOM kill is read from the last termination Kubernetes
// reported for a container, which may be older than the removal.
func PodEndedOutcome(pod PodSnapshot) string {
	if pod.Context.Disruption.Evicted {
		return RemovedOutcomeEvicted
	}
	if pod.Context.LastTerminationKnown && pod.Context.LastTerminationReason == oomKilledReason {
		return RemovedOutcomeOOMKilled
	}
	for _, container := range pod.Containers {
		if container.Context.LastTerminationKnown && container.Context.LastTerminationReason == oomKilledReason {
			return RemovedOutcomeOOMKilled
		}
	}
	for _, entry := range pod.NotRunning {
		if entry.State.Reason == oomKilledReason || entry.Context.LastTerminationKnown && entry.Context.LastTerminationReason == oomKilledReason {
			return RemovedOutcomeOOMKilled
		}
	}
	return ""
}

// RemovedPodMemoryList is the answer to a list of Pods with removed=true: the
// removed Pods in the scope whose last recorded state was an OOM kill or an
// eviction, newest removal first (ADR 0040). It is served at snapshot schema
// 11 and above, where an eviction can be told apart.
type RemovedPodMemoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []RemovedPodMemory `json:"items"`
	// NotListed counts the matching Pods left out by MaxRemovedPodsListed.
	NotListed int `json:"notListed"`
}
