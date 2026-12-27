package explain

import (
	"fmt"
	"math"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// DiagnosisCPUThrottled is a Pod whose container, or whose Pod cgroup, was
// stopped by its CPU quota in a large share of the last scan interval
// (ADR 0041). It outranks the composition diagnoses and normal, which are not
// problems by themselves, and is outranked by every memory problem.
const DiagnosisCPUThrottled Diagnosis = "cpu-throttled"

const (
	// cpuThrottledMinPeriods is how many enforcement periods must have elapsed
	// between the two scans before the share decides anything, so a container
	// that has just started, or a missed scan, is not judged on a handful.
	cpuThrottledMinPeriods = 20
	cpuThrottledShare      = 0.25
	cpuThrottledHighShare  = 0.75
)

const cpuThrottledCaveat = "The share covers the interval between the last two scans only; a bursty workload can be throttled in one interval and not the next. " +
	"Throttling shows that the quota stopped the cgroup, not how much slower a request became."

const alsoThrottledSignal = "the Pod is also throttled by its CPU quota"

// CPUThrottling is the cgroup that decided a Pod's throttling. Container is
// the container's name, which its owner chose, so it stays in this typed
// field and never in a sentence. It is empty when the Pod cgroup decided.
type CPUThrottling struct {
	Container            string
	PodCgroup            bool
	Share                float64
	Periods              uint64
	ThrottledPeriods     uint64
	Throttled            time.Duration
	ShareSinceStart      float64
	ShareSinceStartKnown bool
	QuotaMicros          uint64
	PeriodMicros         uint64
	LimitMillis          int64
	LimitKnown           bool
}

// Percent is the share of periods throttled in the last interval, rounded.
func (t CPUThrottling) Percent() int { return int(math.Round(t.Share * 100)) }

// PodCPUThrottling returns the most throttled cgroup of a Pod that meets the
// rule: enough periods elapsed between the last two scans, and at least a
// quarter of them throttled. A container wins a tie with the Pod cgroup.
func PodCPUThrottling(pod api.PodSnapshot) (CPUThrottling, bool) {
	var worst CPUThrottling
	found := false
	consider := func(candidate CPUThrottling, cpu model.CPU) {
		share, known := cpu.ThrottledShare()
		if !known || cpu.PeriodsDelta < cpuThrottledMinPeriods || share < cpuThrottledShare || (found && share <= worst.Share) {
			return
		}
		candidate.Share, candidate.Periods, candidate.ThrottledPeriods = share, cpu.PeriodsDelta, cpu.ThrottledPeriodsDelta
		candidate.Throttled = time.Duration(cpu.ThrottledMicrosDelta) * time.Microsecond
		candidate.ShareSinceStart, candidate.ShareSinceStartKnown = cpu.ThrottledShareSinceStart()
		if cpu.Known && !cpu.Unlimited {
			candidate.QuotaMicros, candidate.PeriodMicros = cpu.QuotaMicros, cpu.PeriodMicros
		}
		worst, found = candidate, true
	}
	for _, container := range pod.Containers {
		limit := container.Context.CPU
		consider(CPUThrottling{Container: container.ContainerName, LimitMillis: limit.LimitMillis, LimitKnown: limit.LimitKnown}, container.Memory.CPU)
	}
	consider(CPUThrottling{PodCgroup: true}, pod.PodCgroup.CPU)
	return worst, found
}

// withCPUThrottling applies the precedence of ADR 0041 to a Pod's memory
// result: a memory problem keeps its diagnosis and gains a line; anything
// else becomes cpu-throttled and keeps the earlier signals after its own.
func withCPUThrottling(result Result, pod api.PodSnapshot) Result {
	throttling, found := PodCPUThrottling(pod)
	if !found {
		return result
	}
	if severityFor(result.Diagnosis) != SeverityInfo {
		result.CPUThrottling = &throttling
		result.Signals = appendUnique(result.Signals, alsoThrottledSignal)
		return result
	}
	subject := "a container"
	if throttling.PodCgroup {
		subject = "the Pod cgroup"
	}
	signals := []string{fmt.Sprintf("%s was throttled in %d%% of its CPU periods in the last interval (%d of %d), for %s in total",
		subject, throttling.Percent(), throttling.ThrottledPeriods, throttling.Periods, throttling.Throttled.Round(time.Millisecond))}
	if throttling.PeriodMicros > 0 {
		quota := fmt.Sprintf("its CPU quota is %s in each %s period",
			time.Duration(throttling.QuotaMicros)*time.Microsecond, time.Duration(throttling.PeriodMicros)*time.Microsecond)
		if throttling.LimitKnown {
			quota += fmt.Sprintf("; the Kubernetes CPU limit is %dm", throttling.LimitMillis)
		}
		signals = append(signals, quota)
	}
	if throttling.ShareSinceStartKnown {
		signals = append(signals, fmt.Sprintf("since the cgroup was created, %d%% of its CPU periods were throttled", int(math.Round(throttling.ShareSinceStart*100))))
	}
	throttled := finalisePod(Result{
		Diagnosis: DiagnosisCPUThrottled,
		Summary:   "A CPU limit is stopping this Pod for part of each period.",
		LikelyExplanation: "The kernel enforces a CPU limit as a quota of CPU time in each short period. When the quota is used up the cgroup is stopped until the next period, " +
			"so work is delayed even when average CPU use looks low. Bursty and multi-threaded workloads reach the quota soonest.",
		SuggestedChecks: []string{
			"Compare the throttled share with latency or queueing symptoms over the same time.",
			"Check whether the work is bursty or runs many threads at once: both use a period's quota quickly.",
			"Review the CPU limit against the CPU request and what the workload needs at its busiest.",
		},
		Signals:          appendUnique(signals, result.Signals...),
		Confidence:       ConfidenceHigh,
		ConfidenceReason: "The kernel counted the throttled periods for this cgroup between the last two scans.",
		CPUThrottling:    &throttling,
	}, pod)
	if throttling.Share >= cpuThrottledHighShare {
		throttled.Severity = SeverityHigh
	}
	return throttled
}
