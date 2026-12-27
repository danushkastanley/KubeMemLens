// Package risk orders memory findings. The terminal dashboard sorts by it,
// and triage (ADR 0035) ranks with it, so both put the same Pod first.
package risk

import (
	"fmt"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// severityOnlyReason stands in when nothing but the diagnosis severity orders a row.
const severityOnlyReason = "ordering follows the existing diagnosis severity"

// Assessment is a finding's place in the order and the reasons a reader can
// check. Score is only for ordering; it is not shown or promised to anyone.
type Assessment struct {
	Severity explain.Severity
	Score    int
	Reasons  []string
	Stale    bool
}

// Pod scores a Pod at now. The diagnosis is taken at now too, so a recent
// OOMKilled termination is judged against the same clock as staleness.
func Pod(pod api.PodSnapshot, now time.Time, staleAfter time.Duration) Assessment {
	result := explain.AnalyzePodAt(pod, now)
	risk := Memory(pod.LimitView(), result.Severity)
	if result.Diagnosis == explain.DiagnosisLimitRisk && !pod.EffectiveLimit().AtRisk() {
		// No Pod-level signal produced this diagnosis, so the only reason so
		// far is the placeholder for ordering by severity alone.
		risk.Score += 5
		risk.Reasons = []string{"a container is close to its own memory limit"}
	}
	if result.Diagnosis == explain.DiagnosisCPUThrottled {
		risk = withScoredReason(risk, 0, "CPU periods were throttled in the last interval")
	}
	risk = withPodCgroupEvents(risk, explain.RecentPodCgroupEvents(pod.PodCgroup))
	if pod.Context.NodeMemoryPressure == "True" {
		risk = withScoredReason(risk, 25, "node MemoryPressure is true")
	}
	if len(pod.NotRunning) > 0 {
		risk = withScoredReason(risk, 15, "a container is not running")
	}
	if pod.Context.LastTerminationKnown {
		risk = withScoredReason(risk, 10, "a recent container termination is reported")
	}
	if PodEvidenceStale(pod, now, staleAfter) {
		risk.Stale = true
		risk.Reasons = append(risk.Reasons, "snapshot is stale")
	}
	// A Pod with no measured container has no counters, so no window is missing.
	if api.PodIsMeasured(pod) && !result.EvidenceWindow.DeltaKnown {
		risk.Reasons = append(risk.Reasons, "counter delta window is unavailable")
	}
	return risk
}

// SeverityRank orders severities, the most severe highest.
func SeverityRank(severity explain.Severity) int {
	switch severity {
	case explain.SeverityCritical:
		return 4
	case explain.SeverityHigh:
		return 3
	case explain.SeverityMedium:
		return 2
	default:
		return 1
	}
}

// PodBefore reports whether the left Pod ranks above the right one: severity
// first, then score, then total memory, then namespace and name. Severity
// leads because the points a score adds for events and pressure can exceed
// the step between two severities. Triage and the dashboard both sort with it.
func PodBefore(left Assessment, leftPod api.PodSnapshot, right Assessment, rightPod api.PodSnapshot) bool {
	if l, r := SeverityRank(left.Severity), SeverityRank(right.Severity); l != r {
		return l > r
	}
	if left.Score != right.Score {
		return left.Score > right.Score
	}
	if leftPod.Memory.TotalBytes != rightPod.Memory.TotalBytes {
		return leftPod.Memory.TotalBytes > rightPod.Memory.TotalBytes
	}
	if leftPod.Namespace != rightPod.Namespace {
		return leftPod.Namespace < rightPod.Namespace
	}
	return leftPod.PodName < rightPod.PodName
}

// PodEvidenceStale prefers the collector's freshness and otherwise compares
// the capture time with now.
func PodEvidenceStale(pod api.PodSnapshot, now time.Time, staleAfter time.Duration) bool {
	if pod.Freshness != "" {
		return pod.Freshness == api.EvidenceFreshnessStale
	}
	return isStale(pod.CapturedAt, now, staleAfter)
}

// Memory scores one memory breakdown, for a container, workload or namespace
// row, or as the base of a Pod's score.
func Memory(memory model.MemoryBreakdown, severity explain.Severity) Assessment {
	risk := Assessment{Severity: severity}
	switch severity {
	case explain.SeverityCritical:
		risk.Score = 400
	case explain.SeverityHigh:
		risk.Score = 300
	case explain.SeverityMedium:
		risk.Score = 200
	default:
		risk.Score = 100
	}
	oom, kill, high, maxEvents := memory.RecentEventCounts()
	if kill > 0 {
		risk.Score += 40
		risk.Reasons = append(risk.Reasons, fmt.Sprintf("%d recent OOM kill event(s)", kill))
	} else if oom > 0 {
		risk.Score += 30
		risk.Reasons = append(risk.Reasons, fmt.Sprintf("%d recent OOM event(s)", oom))
	}
	if maxEvents > 0 {
		risk.Score += 20
		risk.Reasons = append(risk.Reasons, fmt.Sprintf("%d recent memory.max event(s)", maxEvents))
	}
	if high > 0 {
		risk.Score += 10
		risk.Reasons = append(risk.Reasons, fmt.Sprintf("%d recent memory.high event(s)", high))
	}
	if memory.PressureKnown && memory.PSIFullAvg10 > 0 {
		risk.Score += 15
		risk.Reasons = append(risk.Reasons, "full memory PSI is non-zero")
	}
	if memory.HasLimitRisk() {
		risk.Score += 5
		risk.Reasons = append(risk.Reasons, "cgroup limit headroom is low")
	}
	if len(risk.Reasons) == 0 {
		risk.Reasons = []string{severityOnlyReason}
	}
	return risk
}

// withScoredReason adds a reason that raises the score. Once one is known the
// stand-in saying that only severity orders the row is no longer true.
func withScoredReason(risk Assessment, points int, reason string) Assessment {
	if len(risk.Reasons) == 1 && risk.Reasons[0] == severityOnlyReason {
		risk.Reasons = nil
	}
	risk.Score += points
	risk.Reasons = append(risk.Reasons, reason)
	return risk
}

func isStale(capturedAt, now time.Time, staleAfter time.Duration) bool {
	if capturedAt.IsZero() || now.IsZero() || staleAfter <= 0 {
		return false
	}
	return now.Sub(capturedAt) > staleAfter
}
