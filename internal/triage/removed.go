package triage

import (
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
)

const (
	// MaxRemovedSince is the removed records' retention: a longer window
	// could not be answered.
	MaxRemovedSince = time.Hour
	// MaxRemovedListed is the most removed Pods one report lists.
	MaxRemovedListed = 20
)

// RemovedPodInput is one removed Pod as the collector returned it.
type RemovedPodInput struct {
	RemovedAt  time.Time
	LastSeenAt time.Time
	Pod        api.PodSnapshot
}

// Removed is the report's section for Pods that no node reports any more and
// whose last recorded state was an OOM kill or an eviction (ADR 0040). They
// are never ranked and never counted in the summary: nothing about them is a
// current reading.
type Removed struct {
	// Since is the window asked for, as a duration back from the read.
	Since string       `json:"since"`
	Pods  []RemovedPod `json:"pods"`
	// PodsNotListed counts the matching Pods left out of Pods.
	PodsNotListed int `json:"podsNotListed"`
}

// RemovedPod is one removed Pod and how it ended.
type RemovedPod struct {
	Target   Target    `json:"target"`
	Workload *Workload `json:"workload,omitempty"`
	Node     string    `json:"node,omitempty"`
	// Outcome is evicted or oom-killed.
	Outcome          string    `json:"outcome"`
	EvictionResource string    `json:"evictionResource,omitempty"`
	EvictionCause    string    `json:"evictionCause,omitempty"`
	RemovedAt        time.Time `json:"removedAt"`
	LastSeenAt       time.Time `json:"lastSeenAt"`
	NextCommands     []string  `json:"nextCommands"`
}

// BuildRemoved makes the section from the collector's list: the Pods in the
// options' scope, newest removal first, at most MaxRemovedListed. notListed is
// the number the collector itself left out.
func BuildRemoved(pods []RemovedPodInput, notListed int, since time.Duration, opts Options) *Removed {
	section := &Removed{Since: since.String(), Pods: []RemovedPod{}, PodsNotListed: notListed}
	for _, removed := range pods {
		outcome := api.PodEndedOutcome(removed.Pod)
		if outcome == "" || !inScope(removed.Pod, opts) {
			continue
		}
		if len(section.Pods) >= MaxRemovedListed {
			section.PodsNotListed++
			continue
		}
		pod := removed.Pod
		entry := RemovedPod{Target: Target{Kind: "Pod", Namespace: pod.Namespace, Name: pod.PodName}, Outcome: outcome,
			RemovedAt: removed.RemovedAt.UTC(), LastSeenAt: removed.LastSeenAt.UTC(), NextCommands: []string{}}
		if nextcommand.SafeKind(pod.Context.WorkloadKind) && nextcommand.SafeNames(pod.Context.WorkloadName) {
			entry.Workload = &Workload{Kind: pod.Context.WorkloadKind, Name: pod.Context.WorkloadName}
		}
		if nextcommand.SafeNames(pod.NodeName) {
			entry.Node = pod.NodeName
		}
		if disruption := pod.Context.Disruption; outcome == api.RemovedOutcomeEvicted && disruption.Validate() == nil {
			entry.EvictionResource, entry.EvictionCause = disruption.EvictionResource, disruption.EvictionCause
		}
		if opts.Commands == CommandsDeep && nextcommand.SafeNames(pod.Namespace, pod.PodName) {
			entry.NextCommands = append(entry.NextCommands, fmt.Sprintf("kubectl memlens explain pod %s -n %s", pod.PodName, pod.Namespace))
		}
		section.Pods = append(section.Pods, entry)
	}
	return section
}
