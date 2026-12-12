package explain

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// DiagnosisNotRunning is a Pod with a container that Kubernetes reports as
// waiting, or terminated with a non-zero exit code, and that has no cgroup to
// measure (ADR 0037). It applies only when no stronger diagnosis exists.
const DiagnosisNotRunning Diagnosis = "not-running"

const unmeasuredPodCaveat = "No container in this Pod is running, so it has no measured memory; the evidence is Kubernetes status."

// currentOOMKill returns a container whose current state is terminated by the
// OOM killer. It counts whatever its age: a failed Job keeps that state, and
// the diagnosis must not fall back to normal once the termination is old.
func currentOOMKill(entries []api.NotRunningContainer) (api.NotRunningContainer, bool) {
	for _, entry := range entries {
		if entry.State.Kind == api.ContainerStateTerminated && strings.EqualFold(entry.State.Reason, "OOMKilled") {
			return entry, true
		}
	}
	return api.NotRunningContainer{}, false
}

// currentOOMKillResult is oom-risk from a container that is still terminated
// with OOMKilled, measured or not.
func currentOOMKillResult(entry api.NotRunningContainer, now time.Time) Result {
	signals := []string{
		// The reason is fixed wording here: this runs only for OOMKilled
		// (agent output threat model, rule R1).
		fmt.Sprintf("a container's current state is terminated, OOMKilled with exit code %d", entry.State.ExitCode),
	}
	if !entry.State.FinishedAt.IsZero() && !now.Before(entry.State.FinishedAt) {
		signals = append(signals, fmt.Sprintf("termination occurred %s ago", now.Sub(entry.State.FinishedAt).Round(time.Second)))
	}
	return Result{
		Diagnosis: DiagnosisOOMRisk,
		Summary:   "A container in this Pod was terminated by the OOM killer and has not run since.",
		LikelyExplanation: "Kubernetes reports the container's current state as terminated by the OOM killer. " +
			"It has no cgroup now, so the memory that reached the limit cannot be measured until it runs again.",
		SuggestedChecks: []string{
			"Inspect the terminated container logs and events around the OOM timestamp.",
			"Compare the configured memory limit with the work the container was doing when it stopped.",
			"Check whether the container is restarted, or whether its Job or Pod has failed.",
		},
		Signals:          signals,
		Confidence:       ConfidenceHigh,
		ConfidenceReason: "Kubernetes reports a container in this Pod as terminated with OOMKilled.",
	}
}

// runningContainerHasOOMEvidence reports OOM events measured in a container
// that is running. Its readings then matter to the check, whatever happened
// to a container beside it.
func runningContainerHasOOMEvidence(pod api.PodSnapshot) bool {
	return slices.ContainsFunc(pod.Containers, func(container api.ContainerSnapshot) bool { return container.Memory.HasOOMRisk() })
}

// withCurrentOOMKillNotRunning marks a current OOM kill as the not-running
// container's own evidence, unless a running container has OOM events too.
func withCurrentOOMKillNotRunning(result Result, pod api.PodSnapshot) Result {
	result.OOMKilledNotRunning = !runningContainerHasOOMEvidence(pod)
	return result
}

// withKilledContainerNotRunning marks recent OOM evidence that belongs to a
// container now waiting to restart. The Pod's last termination is that
// container's own, so the replacement the result describes does not exist yet.
func withKilledContainerNotRunning(result Result, pod api.PodSnapshot) Result {
	if runningContainerHasOOMEvidence(pod) || !slices.ContainsFunc(pod.NotRunning, func(entry api.NotRunningContainer) bool {
		last := entry.Context
		return last.LastTerminationKnown && strings.EqualFold(last.LastTerminationReason, "OOMKilled") &&
			last.LastTerminationFinishedAt.Equal(pod.Context.LastTerminationFinishedAt)
	}) {
		return result
	}
	result.OOMKilledNotRunning = true
	result.LikelyExplanation = "Kubernetes termination state provides recent OOM evidence. " +
		"The container that was killed is not running now, so it has no cgroup to read until it runs again."
	result.SuggestedChecks[1] = "Compare the killed container's configured memory limit with the work it was doing when it stopped."
	return result
}

// nodePressureLimitCheck warns against a limit change from the Node condition
// alone, and names only evidence the Pod has.
func nodePressureLimitCheck(pod api.PodSnapshot) string {
	if !api.PodIsMeasured(pod) {
		return "Do not change this Pod's limit solely from the node condition; read its last termination and events first."
	}
	return "Do not change this Pod's limit solely from the node condition; inspect local composition and pressure first."
}

// podMemoryResult is the diagnosis from the Pod's measured memory. A Pod with
// nothing measured has no composition, so it starts with no diagnosis and no
// signal: an analysis of its empty memory would describe a cgroup never read.
func podMemoryResult(pod api.PodSnapshot) Result {
	if !api.PodIsMeasured(pod) {
		return Result{Diagnosis: DiagnosisNormal, Confidence: ConfidenceLow}
	}
	return AnalyzePodMemory(pod)
}

// nodePressureExplanation says why node pressure is the diagnosis, without a
// claim about a cgroup that was not read.
func nodePressureExplanation(pod api.PodSnapshot) string {
	const pressure = "the Kubernetes Node condition indicates node-wide memory pressure that can cause reclaim or eviction impact."
	if !api.PodIsMeasured(pod) {
		return "No container in this Pod is running, so there is no cgroup to read, but " + pressure
	}
	return "The container cgroup does not show a stronger local diagnosis, but " + pressure
}

// withNotRunningDiagnosis replaces an info-level result with not-running when
// a container is not running, and otherwise adds the not-running signals. A
// measured Pod keeps its composition signals after them.
func withNotRunningDiagnosis(result Result, pod api.PodSnapshot) Result {
	if len(pod.NotRunning) == 0 {
		return result
	}
	signals := notRunningSignals(pod)
	if severityFor(result.Diagnosis) != SeverityInfo {
		result.Signals = append(result.Signals, signals...)
		return result
	}
	summary := "A container in this Pod is not running, so its memory is not measured."
	if api.PodIsMeasured(pod) {
		signals = append(signals, result.Signals...)
	} else {
		summary = "No container in this Pod is running, so its memory is not measured."
	}
	return Result{
		Diagnosis: DiagnosisNotRunning,
		Summary:   summary,
		LikelyExplanation: "Kubernetes reports the container as waiting, or as terminated with a non-zero exit code, and it has no cgroup to measure. " +
			"Its state, restart count and last termination come from Kubernetes status.",
		SuggestedChecks: []string{
			"Inspect the logs of the container's previous run and the Pod's events.",
			"Check the last termination reason and exit code for the cause of the restarts.",
			"If the container was OOM-killed earlier, compare its memory limit with its usage once it runs again.",
		},
		Signals:          signals,
		Confidence:       ConfidenceHigh,
		ConfidenceReason: "Kubernetes reports the container state directly.",
	}
}

// notRunningSignals describe each not-running container in fixed wording with
// numbers. Container names and free-form reasons stay in typed fields (rule R1).
func notRunningSignals(pod api.PodSnapshot) []string {
	signals := make([]string, 0, len(pod.NotRunning)+1)
	for _, entry := range pod.NotRunning {
		switch {
		case entry.State.Kind == api.ContainerStateWaiting && entry.State.Reason == "CrashLoopBackOff":
			signals = append(signals, "a container is waiting in CrashLoopBackOff")
		case entry.State.Kind == api.ContainerStateWaiting:
			signals = append(signals, "a container is waiting and has no cgroup")
		default:
			signals = append(signals, fmt.Sprintf("a container terminated with exit code %d and has not restarted", entry.State.ExitCode))
		}
	}
	// The finish time stays in typed fields: an age in this sentence would
	// change with the reader's clock.
	if pod.Context.LastTerminationKnown {
		signals = append(signals, fmt.Sprintf("the last termination had exit code %d", pod.Context.LastTerminationExitCode))
	}
	return signals
}

// finalisePod sets severity, caveats and the evidence window. A Pod with no
// measured container has no counters or composition, so the caveats about
// them are replaced by one that says nothing was measured.
func finalisePod(result Result, pod api.PodSnapshot) Result {
	if api.PodIsMeasured(pod) {
		return attachPodEvidenceWindow(finaliseResult(result, pod.Memory), pod)
	}
	result.NothingMeasured = true
	result.Severity = severityFor(result.Diagnosis)
	result.Caveats = appendUnique(diagnosisCaveats(result.Diagnosis, pod.Memory), unmeasuredPodCaveat)
	result.EvidenceWindow = evidenceWindow(nil, []time.Time{pod.CapturedAt})
	return result
}

// NotRunningContainer is what a document shows for a container that is not
// running, in place of a byte count: its state, restarts and last termination
// as Kubernetes reports them.
type NotRunningContainer struct {
	Name                      string     `json:"name"`
	State                     string     `json:"state"`
	Reason                    string     `json:"reason,omitempty"`
	ExitCode                  int32      `json:"exitCode,omitempty"`
	FinishedAt                *time.Time `json:"finishedAt,omitempty"`
	Restarts                  int32      `json:"restarts"`
	LastTerminationReason     string     `json:"lastTerminationReason,omitempty"`
	LastTerminationExitCode   int32      `json:"lastTerminationExitCode,omitempty"`
	LastTerminationFinishedAt *time.Time `json:"lastTerminationFinishedAt,omitempty"`
}

// NotRunningContainers lists the Pod's not-running containers in its order.
// The values are as reported; a document applies its own shape checks.
func NotRunningContainers(pod api.PodSnapshot) []NotRunningContainer {
	items := make([]NotRunningContainer, 0, len(pod.NotRunning))
	for _, entry := range pod.NotRunning {
		item := NotRunningContainer{Name: entry.ContainerName, State: entry.State.Kind, Reason: entry.State.Reason,
			ExitCode: entry.State.ExitCode, FinishedAt: knownTime(entry.State.FinishedAt), Restarts: entry.Context.RestartCount}
		if entry.Context.LastTerminationKnown {
			item.LastTerminationReason = entry.Context.LastTerminationReason
			item.LastTerminationExitCode = entry.Context.LastTerminationExitCode
			item.LastTerminationFinishedAt = knownTime(entry.Context.LastTerminationFinishedAt)
		}
		items = append(items, item)
	}
	return items
}

func knownTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}
