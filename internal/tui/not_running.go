package tui

import (
	"fmt"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	memmodel "github.com/danushkastanley/kube-memlens/internal/model"
)

// notRunningHistoryText says why a Pod with no measured container has no
// history points.
const notRunningHistoryText = "No history while none of this Pod's containers is running: nothing is measured."

// podTotalCell is a Pod's total charge, or "not running" when none of its
// containers was measured: zero would read as a measurement (ADR 0037).
func podTotalCell(pod api.PodSnapshot) string {
	if !api.PodIsMeasured(pod) {
		return "not running"
	}
	return memmodel.FormatCompactBytes(pod.Memory.TotalBytes)
}

// podContainerCount is the containers a Pod's requests and limits cover: its
// measured ones, or its not-running ones when none was measured, because the
// collector builds such a Pod's context from those (internal/aggregate).
func podContainerCount(pod api.PodSnapshot) int {
	if !api.PodIsMeasured(pod) {
		return len(pod.NotRunning)
	}
	return len(pod.Containers)
}

// notRunningDetailLines show each not-running container's Kubernetes state.
func notRunningDetailLines(pod api.PodSnapshot) []string {
	if len(pod.NotRunning) == 0 {
		return nil
	}
	lines := []string{"", "Not running:"}
	for _, entry := range pod.NotRunning {
		line := fmt.Sprintf("- %s: %s %s", entry.ContainerName, entry.State.Kind, tuiValue(entry.State.Reason))
		if entry.State.Kind == api.ContainerStateTerminated {
			line += fmt.Sprintf(" (exit %d)", entry.State.ExitCode)
		}
		line += fmt.Sprintf(" · restarts %d", entry.Context.RestartCount)
		if entry.Context.LastTerminationKnown {
			line += fmt.Sprintf(" · last %s (exit %d)", tuiValue(entry.Context.LastTerminationReason), entry.Context.LastTerminationExitCode)
		}
		lines = append(lines, line)
	}
	return lines
}

// unmeasuredPodDetailLines replace the memory sections of the detail pane for
// a Pod with no measured container.
func (m appModel) unmeasuredPodDetailLines(pod api.PodSnapshot, result explain.Result, width int, historyTitle string) []string {
	lines := []string{
		"Memory: not measured. No container in this Pod is running, so there is no cgroup to read.",
		"Limit:                " + presentPod(pod, 8, false).limit + podLimitSource(pod),
	}
	lines = append(lines, notRunningDetailLines(pod)...)
	lines = append(lines, "")
	lines = append(lines, m.podHistoryLines(pod, width, historyTitle)...)
	lines = append(lines, "")
	lines = append(lines, podContextLines(pod)...)
	lines = append(lines, podCgroupDetailLines(pod)...)
	lines = append(lines, findingTailLines(result)...)
	return append(lines, podDetailCommands(pod)...)
}
