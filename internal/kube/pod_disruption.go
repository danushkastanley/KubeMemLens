package kube

import (
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/api"
	corev1 "k8s.io/api/core/v1"
)

// evictedReason is the status reason the kubelet sets on a Pod it evicts.
const evictedReason = "Evicted"

// The kubelet's eviction messages, from pkg/kubelet/eviction/helpers.go as
// read on 26 December 2026. They are wording, not an API contract: a message
// that matches none of them is reported as unknown (ADR 0040).
const (
	nodeLowMessagePrefix = "The node was low on resource: "
)

var podLimitMessageMarkers = []string{
	"Pod ephemeral local storage usage exceeds the total limit of containers",
	"Usage of EmptyDir volume ",
	" exceeded its local ephemeral storage limit ",
}

// podDisruption reads whether Kubernetes reports the Pod as evicted or as a
// disruption target. The eviction message is classified and not kept: it
// names containers and quantities the diagnosis does not need.
func podDisruption(pod corev1.Pod) api.PodDisruption {
	var disruption api.PodDisruption
	if pod.Status.Reason == evictedReason {
		disruption.Evicted = true
		disruption.EvictionResource, disruption.EvictionCause = classifyEviction(pod.Status.Message)
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.DisruptionTarget && condition.Status == corev1.ConditionTrue && api.ValidDisruptionReason(condition.Reason) {
			disruption.DisruptionReason = condition.Reason
		}
	}
	return disruption
}

// classifyEviction returns the resource and cause of an eviction from the
// kubelet's message. Every result is inside the vocabulary PodDisruption
// validates, whatever the message holds.
func classifyEviction(message string) (resource, cause string) {
	if rest, found := strings.CutPrefix(message, nodeLowMessagePrefix); found {
		name, _, terminated := strings.Cut(rest, ". ")
		if !terminated {
			name = strings.TrimSuffix(rest, ".")
		}
		if api.ValidEvictionResource(name) {
			return name, api.EvictionCauseNodePressure
		}
		return api.EvictionResourceUnknown, api.EvictionCauseNodePressure
	}
	for _, marker := range podLimitMessageMarkers {
		if strings.Contains(message, marker) {
			return string(corev1.ResourceEphemeralStorage), api.EvictionCausePodLimit
		}
	}
	return api.EvictionResourceUnknown, api.EvictionCauseUnknown
}
