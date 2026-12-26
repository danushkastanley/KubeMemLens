package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
)

func newExplainCommand(collectorOptions collectorOptionsProvider) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "explain",
		Short: "Explain Kubernetes memory usage",
	}

	var namespace string
	var podOutput string
	var includeVolumes bool
	podCmd := &cobra.Command{
		Use:   "pod <pod-name>",
		Short: "Explain one pod",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if podOutput != "text" && podOutput != "json" && podOutput != "yaml" {
				return fmt.Errorf("invalid output %q, want text, json, or yaml", podOutput)
			}
			opts, err := withReadScope(collectorOptions(), namespace, false)
			if err != nil {
				return err
			}
			session, err := currentPodSession(cmd.Context(), opts, args[0])
			if err != nil {
				return collectorUnavailableError(opts, session.Description, err)
			}
			if session.Plan.Mode == capability.Restricted {
				if includeVolumes {
					return fmt.Errorf("volume correlation requires the authenticated collector volume profile")
				}
				return runRestrictedReport(cmd, session, explanationTarget{Kind: "Pod", Namespace: namespace, Name: args[0]}, capability.PodScope, podOutput, restrictedExplain)
			}
			reader, description := session.Reader, session.Description
			pod, err := readPod(cmd.Context(), reader, namespace, args[0])
			if client.IsNotFound(err) && !includeVolumes {
				if removed, found := readRemovedPod(cmd.Context(), reader, namespace, args[0]); found {
					return writeRemovedPodExplanation(cmd.OutOrStdout(), podOutput, removed)
				}
			}
			if err != nil {
				return collectorUnavailableError(opts, description, err)
			}
			if includeVolumes {
				return explainPodWithVolumes(cmd, reader, pod, podOutput)
			}
			if podOutput == "text" {
				printPodExplanation(cmd.OutOrStdout(), pod, liveClock())
				return nil
			}
			return writeExplanationDocument(cmd.OutOrStdout(), podOutput, podExplanationDocument(pod))
		},
	}
	podCmd.Flags().StringVarP(&namespace, "namespace", "n", "default", "Kubernetes namespace")
	podCmd.Flags().StringVarP(&podOutput, "output", "o", "text", "output format: text, json, or yaml")
	podCmd.Flags().BoolVar(&includeVolumes, "volumes", false, "include authorised volume evidence; structured output uses explanation schema 5")
	cmd.AddCommand(podCmd)

	var workloadNamespace string
	var workloadOutput string
	var workloadVolumes bool
	workloadCmd := &cobra.Command{
		Use:   "workload <kind>/<name>",
		Short: "Explain one top-level workload and show replica outliers",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if workloadOutput != "text" && workloadOutput != "json" && workloadOutput != "yaml" {
				return fmt.Errorf("invalid output %q, want text, json, or yaml", workloadOutput)
			}
			parts := strings.Split(args[0], "/")
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				return fmt.Errorf("workload must be written as <kind>/<name>, for example deployment/api")
			}
			if workloadVolumes {
				return runWorkloadVolumes(cmd, collectorOptions, workloadNamespace, parts[0], parts[1], workloadOutput)
			}
			opts, err := withReadScope(collectorOptions(), workloadNamespace, false)
			if err != nil {
				return err
			}
			session, err := currentSession(cmd.Context(), opts)
			if err != nil {
				return collectorUnavailableError(opts, session.Description, err)
			}
			if session.Plan.Mode == capability.Restricted {
				return runRestrictedReport(cmd, session, explanationTarget{Kind: parts[0], Namespace: workloadNamespace, Name: parts[1]}, capability.WorkloadScope, workloadOutput, restrictedExplain)
			}
			reader, description := session.Reader, session.Description
			workloads, err := reader.Workloads(cmd.Context())
			if err != nil {
				return collectorUnavailableError(opts, description, err)
			}
			for _, workload := range workloads {
				if workload.Namespace == workloadNamespace && strings.EqualFold(workload.Kind, parts[0]) && workload.Name == parts[1] {
					if workloadOutput == "text" {
						printWorkloadExplanation(cmd.OutOrStdout(), workload)
						return nil
					}
					return writeExplanationDocument(cmd.OutOrStdout(), workloadOutput, workloadExplanationDocument(workload))
				}
			}
			return fmt.Errorf("workload %s/%s was not found in current collector snapshots", parts[0], parts[1])
		},
	}
	workloadCmd.Flags().StringVarP(&workloadNamespace, "namespace", "n", "default", "Kubernetes namespace")
	workloadCmd.Flags().StringVarP(&workloadOutput, "output", "o", "text", "output format: text, json, or yaml")
	workloadCmd.Flags().BoolVar(&workloadVolumes, "volumes", false, "include one authorised workload volume composition; requires the workload volume profile")
	cmd.AddCommand(workloadCmd)
	cmd.AddCommand(newExplainNodeCommand(collectorOptions))

	return cmd
}

func printWorkloadExplanation(w interface{ Write([]byte) (int, error) }, workload api.WorkloadSnapshot) {
	result := explain.AnalyzeWorkload(workload)
	printMemoryExplanation(w, fmt.Sprintf("Workload: %s/%s/%s", workload.Kind, workload.Namespace, workload.Name), workload.Memory, result)
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Replicas: %d  Largest: %s (%s)\n\n", workload.PodCount, workload.LargestPodName, model.FormatCompactBytes(workload.LargestPodBytes))
	fmt.Fprintln(w, "Pods (largest first):")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "POD\tNODE\tTOTAL\tLIMIT\tANON\tCACHE\tSHMEM\tOTHER\tDIAGNOSIS")
	for _, pod := range workload.Pods {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			pod.PodName, pod.NodeName, model.FormatCompactBytes(pod.Memory.TotalBytes), podLimitUsage(pod),
			model.FormatCompactBytes(pod.Memory.RSSBytes()), model.FormatCompactBytes(pod.Memory.CacheBytes()),
			model.FormatCompactBytes(pod.Memory.ShmemBytes), model.FormatCompactBytes(pod.Memory.ResidualBytes()),
			explain.AnalyzePod(pod).Diagnosis,
		)
	}
	_ = tw.Flush()
	if commands := workloadNextCommands(workload); len(commands) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Next commands:")
		for _, command := range commands {
			fmt.Fprintln(w, "- "+command)
		}
	}
}

func printPodExplanation(w interface{ Write([]byte) (int, error) }, pod api.PodSnapshot, clock evidenceClock) {
	printPodExplanationBody(w, pod, clock)
	printNextCommands(w, pod)
}

// printPodExplanationBody prints everything but the next commands.
func printPodExplanationBody(w interface{ Write([]byte) (int, error) }, pod api.PodSnapshot, clock evidenceClock) {
	result := explain.AnalyzePodAt(pod, clock.at)
	title := fmt.Sprintf("Pod: %s/%s", pod.Namespace, pod.PodName)
	if !api.PodIsMeasured(pod) {
		printUnmeasuredPod(w, title, pod, result, clock)
		return
	}
	printMemoryExplanationWith(w, title, pod.Memory, hardLimitText(podLimitMemory(pod)), podCgroupTextLines(pod), result)
	printPodContext(w, pod, clock)
	printNotRunning(w, pod, clock)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Containers:")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CONTAINER\tTOTAL\tANON\tCACHE\tSHMEM\tOTHER\tDIAGNOSIS")
	for _, container := range pod.Containers {
		fmt.Fprintf(
			tw,
			"%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			container.ContainerName,
			model.FormatCompactBytes(container.Memory.TotalBytes),
			model.FormatCompactBytes(container.Memory.RSSBytes()),
			model.FormatCompactBytes(container.Memory.CacheBytes()),
			model.FormatCompactBytes(container.Memory.ShmemBytes),
			model.FormatCompactBytes(container.Memory.ResidualBytes()),
			explain.AnalyzeContainer(container).Diagnosis,
		)
	}
	_ = tw.Flush()
}

func printNextCommands(w interface{ Write([]byte) (int, error) }, pod api.PodSnapshot) {
	fmt.Fprintln(w)
	commands := podNextCommands(pod)
	if len(commands) == 0 {
		return
	}
	fmt.Fprintln(w, "Next commands:")
	for _, command := range commands {
		fmt.Fprintln(w, "- "+command)
	}
}

// podNextCommands offers commands only for names that are plain Kubernetes
// names: the operator is invited to copy and run these lines.
func podNextCommands(pod api.PodSnapshot) []string {
	if !nextcommand.SafeNames(pod.Namespace, pod.PodName) {
		return nil
	}
	commands := []string{
		fmt.Sprintf("kubectl memlens history pod %s -n %s", pod.PodName, pod.Namespace),
		fmt.Sprintf("kubectl describe pod/%s -n %s", pod.PodName, pod.Namespace),
		fmt.Sprintf("kubectl get events -n %s --field-selector involvedObject.name=%s --sort-by=.lastTimestamp", pod.Namespace, pod.PodName),
	}
	if nextcommand.SafeKind(pod.Context.WorkloadKind) && nextcommand.SafeNames(pod.Context.WorkloadName) {
		commands = append(commands, fmt.Sprintf("kubectl memlens explain workload %s/%s -n %s", strings.ToLower(pod.Context.WorkloadKind), pod.Context.WorkloadName, pod.Namespace))
	}
	return commands
}

func workloadNextCommands(workload api.WorkloadSnapshot) []string {
	if !nextcommand.SafeNames(workload.LargestPodName, workload.Namespace) {
		return nil
	}
	commands := []string{
		fmt.Sprintf("kubectl memlens explain pod %s -n %s", workload.LargestPodName, workload.Namespace),
		fmt.Sprintf("kubectl memlens history pod %s -n %s", workload.LargestPodName, workload.Namespace),
	}
	if nextcommand.SafeKind(workload.Kind) && nextcommand.SafeNames(workload.Name) {
		commands = append(commands, fmt.Sprintf("kubectl describe %s/%s -n %s", strings.ToLower(workload.Kind), workload.Name, workload.Namespace))
	}
	return commands
}
