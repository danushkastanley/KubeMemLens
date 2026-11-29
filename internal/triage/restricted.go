package triage

import (
	"math"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/observation"
	"github.com/danushkastanley/kube-memlens/internal/risk"
)

// RestrictedSchemaVersion is distinct from the deep schema so that a deep
// consumer rejects restricted findings rather than reading a weaker claim as
// a deep one (ADR 0035, section 6).
const RestrictedSchemaVersion = 2

// Restricted evidence has no cgroup composition, so it has its own three
// findings, each named for where it comes from. DiagnosisNone counts a Pod
// none of them matched; it is never listed.
const (
	DiagnosisOOMKilled           explain.Diagnosis = "oom-killed"
	DiagnosisNodeMemoryPressure  explain.Diagnosis = "node-memory-pressure"
	DiagnosisWorkingSetNearLimit explain.Diagnosis = "working-set-near-limit"
	DiagnosisNone                explain.Diagnosis = "none"
)

// recentOOMWindow is the window explain uses for a recent OOMKilled
// termination (internal/explain/explain.go, recentOOMTermination).
const recentOOMWindow = 15 * time.Minute

const nearLimitRatio = 0.90

const workingSetCaveat = "Working set includes active file cache that the kernel may reclaim, so this is not proof of OOM risk."

// BuildRestricted ranks Pods from restricted evidence: the Metrics API working
// set, configured limits and Kubernetes status.
func BuildRestricted(batch observation.Batch, opts Options, now time.Time) Result {
	pressure := map[string]bool{}
	for _, node := range batch.Nodes {
		pressure[node.Name] = node.MemoryPressure == "True"
	}
	items := []assessed{}
	for _, pod := range batch.Pods {
		snapshot := restrictedSnapshot(pod)
		if inScope(snapshot, opts) {
			items = append(items, restrictedAssess(pod, snapshot, pressure, now))
		}
	}
	return rank(items, opts, RestrictedSchemaVersion)
}

// restrictedSnapshot carries what grouping, filtering and ordering read:
// identity, owner, Node, labels and the working set as the size to break ties.
func restrictedSnapshot(pod observation.Pod) api.PodSnapshot {
	snapshot := api.PodSnapshot{Namespace: pod.Namespace, PodName: pod.Name, NodeName: pod.NodeName, Context: pod.Context,
		Freshness: api.EvidenceFreshnessFresh, Completeness: api.EvidenceComplete}
	if pod.WorkingSet.Bytes != nil {
		snapshot.Memory.TotalBytes = *pod.WorkingSet.Bytes
	} else {
		snapshot.Completeness = api.EvidencePartial
	}
	if pod.WorkingSet.Evidence.Freshness == capability.Stale {
		snapshot.Freshness = api.EvidenceFreshnessStale
	}
	return snapshot
}

func restrictedAssess(pod observation.Pod, snapshot api.PodSnapshot, pressure map[string]bool, now time.Time) assessed {
	nearest, ratio := nearestContainer(pod)
	item := assessed{pod: snapshot, assessment: risk.Assessment{Stale: snapshot.Freshness == api.EvidenceFreshnessStale}}
	var reason string
	switch {
	case recentOOMKill(pod, now):
		item.result = explain.Result{Diagnosis: DiagnosisOOMKilled, Severity: explain.SeverityCritical, Confidence: explain.ConfidenceHigh,
			Summary: "Kubernetes reports that a container in this Pod was recently terminated by the OOM killer."}
		reason = "Kubernetes reports a recent OOMKilled termination"
	case pressure[pod.NodeName] || pod.Context.NodeMemoryPressure == "True":
		item.result = explain.Result{Diagnosis: DiagnosisNodeMemoryPressure, Severity: explain.SeverityHigh, Confidence: explain.ConfidenceMedium,
			Summary: "The Pod's Node reports MemoryPressure."}
		reason = "node MemoryPressure is true"
	case nearest != nil && ratio >= nearLimitRatio:
		item.result = explain.Result{Diagnosis: DiagnosisWorkingSetNearLimit, Severity: explain.SeverityMedium, Confidence: explain.ConfidenceLow,
			Summary: "A container's working set is at least 90% of its configured memory limit."}
		reason = "working set is at least 90% of a container limit"
		item.caveats = []string{workingSetCaveat}
		item.closest = nearest
	default:
		item.result = explain.Result{Diagnosis: DiagnosisNone, Severity: explain.SeverityInfo}
	}
	item.assessment.Severity = item.result.Severity
	item.assessment.Score = int(math.Round(ratio * 100))
	if reason != "" {
		item.assessment.Reasons = []string{reason}
	}
	if item.assessment.Stale {
		item.assessment.Reasons = append(item.assessment.Reasons, "working set is stale")
	}
	item.numbers = restrictedNumbers(pod, snapshot, nearest, pressure)
	return item
}

// recentOOMKill reads the Pod's and each container's last termination, as
// Kubernetes reports it.
func recentOOMKill(pod observation.Pod, now time.Time) bool {
	recent := func(known bool, reason string, finished time.Time) bool {
		age := now.Sub(finished)
		return known && strings.EqualFold(reason, "OOMKilled") && !finished.IsZero() && age >= 0 && age <= recentOOMWindow
	}
	if recent(pod.Context.LastTerminationKnown, pod.Context.LastTerminationReason, pod.Context.LastTerminationFinishedAt) {
		return true
	}
	for _, container := range pod.Containers {
		if recent(container.Context.LastTerminationKnown, container.Context.LastTerminationReason, container.Context.LastTerminationFinishedAt) {
			return true
		}
	}
	return false
}

// nearestContainer compares each container's working set with that
// container's own configured limit. A container without a limit or without a
// working set never matches.
func nearestContainer(pod observation.Pod) (*explain.ContainerLimitUsage, float64) {
	var nearest *explain.ContainerLimitUsage
	best := 0.0
	for _, container := range pod.Containers {
		if container.WorkingSet.Bytes == nil || !container.Context.MemoryLimitKnown || container.Context.MemoryLimitBytes == 0 {
			continue
		}
		ratio := float64(*container.WorkingSet.Bytes) / float64(container.Context.MemoryLimitBytes)
		if nearest == nil || ratio > best {
			best = ratio
			nearest = &explain.ContainerLimitUsage{ContainerName: container.Name, Percent: int(math.Round(ratio * 100))}
		}
	}
	return nearest, best
}

func restrictedNumbers(pod observation.Pod, snapshot api.PodSnapshot, nearest *explain.ContainerLimitUsage, pressure map[string]bool) Numbers {
	var numbers Numbers
	if nearest != nil {
		percent := nearest.Percent
		numbers.LimitUsedPercent = &percent
	}
	if pod.WorkingSet.Bytes != nil {
		bytes := snapshot.Memory.TotalBytes
		numbers.WorkingSetBytes = &bytes
	}
	if restarts := pod.Context.RestartCount; restarts > 0 {
		numbers.Restarts = &restarts
	}
	if _, known := pressure[pod.NodeName]; known {
		value := pressure[pod.NodeName]
		numbers.NodeMemoryPressure = &value
	}
	return numbers
}
