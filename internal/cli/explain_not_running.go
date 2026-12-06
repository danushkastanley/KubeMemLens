package cli

import (
	"fmt"
	"strconv"
	"text/tabwriter"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
)

type textWriter = interface{ Write([]byte) (int, error) }

// printUnmeasuredPod explains a Pod with no measured container (ADR 0037):
// it says that nothing was measured and shows each container's Kubernetes
// state in place of byte counts, which would read as zero.
func printUnmeasuredPod(w textWriter, title string, pod api.PodSnapshot, result explain.Result, clock evidenceClock) {
	fmt.Fprintf(w, "%s\n\n", title)
	fmt.Fprintln(w, "Memory: not measured. No container in this Pod is running, so there is no cgroup to read.")
	for _, line := range podCgroupTextLines(pod) {
		fmt.Fprintln(w, line)
	}
	fmt.Fprintln(w)
	printDiagnosis(w, result)
	printPodContext(w, pod, clock)
	printNotRunning(w, pod, clock)
	printNextCommands(w, pod)
}

// printNotRunning lists the Pod's containers that are not running. Text for
// people shows names and reasons in their own columns.
func printNotRunning(w textWriter, pod api.PodSnapshot, clock evidenceClock) {
	if len(pod.NotRunning) == 0 {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Not running:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CONTAINER\tSTATE\tREASON\tEXIT\tRESTARTS\tLAST TERMINATION")
	for _, entry := range pod.NotRunning {
		exit := "-"
		if entry.State.Kind == api.ContainerStateTerminated {
			exit = strconv.Itoa(int(entry.State.ExitCode))
		}
		last := "-"
		if entry.Context.LastTerminationKnown {
			last = fmt.Sprintf("%s (exit %d)%s", valueOrUnknown(entry.Context.LastTerminationReason),
				entry.Context.LastTerminationExitCode, clock.age(entry.Context.LastTerminationFinishedAt))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", entry.ContainerName, entry.State.Kind,
			valueOrUnknown(entry.State.Reason), exit, entry.Context.RestartCount, last)
	}
	_ = tw.Flush()
}
