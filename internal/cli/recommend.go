package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/cost"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/profiler"
	"github.com/danushkastanley/kube-memlens/internal/recommend"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

type recommendationDocument struct {
	SchemaVersion int               `json:"schemaVersion"`
	GeneratedAt   time.Time         `json:"generatedAt"`
	Target        explanationTarget `json:"target"`
	Finding       findingEvidence   `json:"finding"`
	// NotRunning lists the Pod's containers that are not running (ADR 0037).
	NotRunning []explain.NotRunningContainer `json:"notRunning,omitempty"`
	// Removed is set when no node reports the Pod any more and the document
	// is built from its last recorded state (ADR 0038).
	Removed          *removedEvidence           `json:"removed,omitempty"`
	Recommendations  []recommend.Recommendation `json:"recommendations"`
	ProfilerHandoffs []profiler.Result          `json:"profilerHandoffs,omitempty"`
	// Cost prices the observed request and peak from the operator's price
	// file; set only with --prices (ADR 0043).
	Cost              *cost.Block `json:"cost,omitempty"`
	AutomaticMutation bool        `json:"automaticMutation"`
}

func newRecommendCommand(collectorOptions collectorOptionsProvider) *cobra.Command {
	cmd := &cobra.Command{Use: "recommend", Short: "Export composition-aware, read-only recommendations"}
	cmd.AddCommand(newRecommendPodCommand(collectorOptions), newRecommendWorkloadCommand(collectorOptions))
	return cmd
}

func newRecommendPodCommand(collectorOptions collectorOptionsProvider) *cobra.Command {
	var namespace, output, pricesPath string
	var includeVolumes, includeProfilers bool
	cmd := &cobra.Command{
		Use: "pod <pod-name>", Short: "Recommend next investigation steps for one Pod", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if includeVolumes {
				return runVolumeRecommendations(cmd, collectorOptions, namespace, "Pod", args[0], output)
			}
			if err := validateRecommendationOutput(output); err != nil {
				return err
			}
			prices, err := loadPrices(pricesPath)
			if err != nil {
				return err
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
				if includeProfilers {
					return fmt.Errorf("profiler handoffs require fresh deep container evidence")
				}
				if prices != nil {
					return errPricesNeedDeepEvidence
				}
				return runRestrictedReport(cmd, session, explanationTarget{Kind: "Pod", Namespace: namespace, Name: args[0]}, capability.PodScope, output, restrictedRecommend)
			}
			reader, description := session.Reader, session.Description
			target := explanationTarget{Kind: "Pod", Namespace: namespace, Name: args[0]}
			pod, err := readPod(cmd.Context(), reader, namespace, args[0])
			// A profiler handoff needs a running process, so --profilers
			// keeps reporting a removed Pod as not found.
			if client.IsNotFound(err) && !includeProfilers {
				if removed, found := readRemovedPod(cmd.Context(), reader, namespace, args[0]); found {
					if output == "text" {
						writeRemovedPodHeader(cmd.OutOrStdout(), removed)
					}
					return writeRecommendationDocument(cmd.OutOrStdout(), output, removedPodRecommendation(target, removed))
				}
			}
			if err != nil {
				return collectorUnavailableError(opts, description, err)
			}
			document := podRecommendation(target, pod, time.Now().UTC())
			document.Cost = podCost(cmd.Context(), reader, prices, []api.PodSnapshot{pod}, document.GeneratedAt)
			if includeProfilers {
				document.SchemaVersion = 4
				document.ProfilerHandoffs = profiler.ForPods([]api.PodSnapshot{pod}, document.GeneratedAt)
			}
			return writeRecommendationDocument(cmd.OutOrStdout(), output, document)
		},
	}
	cmd.Flags().StringVarP(&namespace, "namespace", "n", "default", "Kubernetes namespace")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text, json, or yaml")
	cmd.Flags().BoolVar(&includeVolumes, "volumes", false, "include fresh authorised volume evidence; structured output uses recommendation schema 3")
	cmd.Flags().BoolVar(&includeProfilers, "profilers", false, "include declared runtime profiler handoffs; structured output uses recommendation schema 4")
	cmd.Flags().StringVar(&pricesPath, "prices", "", pricesFlagHelp)
	cmd.MarkFlagsMutuallyExclusive("volumes", "profilers")
	cmd.MarkFlagsMutuallyExclusive("volumes", "prices")
	return cmd
}

func newRecommendWorkloadCommand(collectorOptions collectorOptionsProvider) *cobra.Command {
	var namespace, output, pricesPath string
	var includeVolumes, includeProfilers bool
	cmd := &cobra.Command{
		Use: "workload <kind>/<name>", Short: "Recommend next investigation steps for a workload", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateRecommendationOutput(output); err != nil {
				return err
			}
			parts := strings.Split(args[0], "/")
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				return fmt.Errorf("workload must be written as <kind>/<name>")
			}
			if includeVolumes {
				return runVolumeRecommendations(cmd, collectorOptions, namespace, parts[0], parts[1], output)
			}
			prices, err := loadPrices(pricesPath)
			if err != nil {
				return err
			}
			opts, err := withReadScope(collectorOptions(), namespace, false)
			if err != nil {
				return err
			}
			session, err := currentSession(cmd.Context(), opts)
			if err != nil {
				return collectorUnavailableError(opts, session.Description, err)
			}
			if session.Plan.Mode == capability.Restricted {
				if includeProfilers {
					return fmt.Errorf("profiler handoffs require fresh deep container evidence")
				}
				if prices != nil {
					return errPricesNeedDeepEvidence
				}
				return runRestrictedReport(cmd, session, explanationTarget{Kind: parts[0], Namespace: namespace, Name: parts[1]}, capability.WorkloadScope, output, restrictedRecommend)
			}
			reader, description := session.Reader, session.Description
			workloads, err := reader.Workloads(cmd.Context())
			if err != nil {
				return collectorUnavailableError(opts, description, err)
			}
			for _, workload := range workloads {
				if workload.Namespace == namespace && workload.Name == parts[1] && strings.EqualFold(workload.Kind, parts[0]) {
					document := workloadRecommendation(workload)
					document.Cost = podCost(cmd.Context(), reader, prices, workload.Pods, document.GeneratedAt)
					if includeProfilers {
						document.SchemaVersion = 4
						document.ProfilerHandoffs = profiler.ForPods(workload.Pods, document.GeneratedAt)
					}
					return writeRecommendationDocument(cmd.OutOrStdout(), output, document)
				}
			}
			return fmt.Errorf("workload %s/%s was not found in current collector snapshots", parts[0], parts[1])
		},
	}
	cmd.Flags().StringVarP(&namespace, "namespace", "n", "default", "Kubernetes namespace")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text, json, or yaml")
	cmd.Flags().BoolVar(&includeVolumes, "volumes", false, "include fresh authorised workload volume evidence; requires the workload volume profile")
	cmd.Flags().BoolVar(&includeProfilers, "profilers", false, "include declared runtime profiler handoffs; structured output uses recommendation schema 4")
	cmd.Flags().StringVar(&pricesPath, "prices", "", pricesFlagHelp)
	cmd.MarkFlagsMutuallyExclusive("volumes", "profilers")
	cmd.MarkFlagsMutuallyExclusive("volumes", "prices")
	return cmd
}

// podRecommendation is what `recommend pod` reports for one Pod, before any
// profiler handoffs. The command and memlens_recommend both build it here.
func podRecommendation(target explanationTarget, pod api.PodSnapshot, now time.Time) recommendationDocument {
	document := recommendationOutput(target, explain.AnalyzePodAt(pod, now), now)
	document.Recommendations = append(document.Recommendations, recommend.ForPodMemoryQoS([]api.PodSnapshot{pod})...)
	if len(pod.NotRunning) > 0 {
		var check shapeCheck
		document.NotRunning = explain.NotRunningContainers(pod)
		check.notRunning(document.NotRunning)
		document.Finding.Caveats = append(document.Finding.Caveats, check.notShown...)
	}
	return document
}

// workloadRecommendation is what `recommend workload` reports, before any
// profiler handoffs.
func workloadRecommendation(workload api.WorkloadSnapshot) recommendationDocument {
	target := explanationTarget{Kind: workload.Kind, Namespace: workload.Namespace, Name: workload.Name}
	document := recommendationOutput(target, explain.AnalyzeWorkload(workload), time.Now().UTC())
	document.Recommendations = append(document.Recommendations, recommend.ForPodMemoryQoS(workload.Pods)...)
	return document
}

func recommendationOutput(target explanationTarget, finding explain.Result, now time.Time) recommendationDocument {
	document := recommendationDocument{
		SchemaVersion: api.CurrentRecommendationSchemaVersion, GeneratedAt: now, Target: target,
		Finding: findingOutput(finding), Recommendations: recommend.ForFinding(finding), AutomaticMutation: false,
	}
	// Rule R2: a target whose kind or name fails its shape is left out.
	var check shapeCheck
	check.target(&document.Target, target.Kind == "Pod")
	document.Finding.Caveats = append(document.Finding.Caveats, check.notShown...)
	return document
}

func validateRecommendationOutput(output string) error {
	if output != "text" && output != "json" && output != "yaml" {
		return fmt.Errorf("invalid output %q, want text, json, or yaml", output)
	}
	return nil
}

func writeRecommendationDocument(w io.Writer, output string, document recommendationDocument) error {
	if output == "text" {
		fmt.Fprintf(w, "Recommendation: %s/%s/%s\nDiagnosis: %s (%s confidence)\nAutomatic mutation: disabled\n\n", document.Target.Kind, document.Target.Namespace, document.Target.Name, document.Finding.Diagnosis, document.Finding.Confidence)
		for _, item := range document.Recommendations {
			fmt.Fprintf(w, "%s [%s]\n%s\nWhy: %s\n", item.ID, item.Priority, item.Action, item.Rationale)
			for _, condition := range item.Conditions {
				fmt.Fprintln(w, "- "+condition)
			}
			fmt.Fprintln(w)
		}
		if document.ProfilerHandoffs != nil {
			for _, line := range profiler.Lines(document.ProfilerHandoffs) {
				fmt.Fprintln(w, line)
			}
		}
		for _, line := range costLines(document.Cost) {
			fmt.Fprintln(w, line)
		}
		return nil
	}
	body, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	if output == "yaml" {
		body, err = yaml.JSONToYAML(body)
		if err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(w, string(body))
	return err
}
