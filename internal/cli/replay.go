package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/incident"
	"github.com/spf13/cobra"
)

const maxIncidentBytes int64 = incident.MaxBytes

func newReplayCommand() *cobra.Command {
	var podRef, nodeRef string
	var exportSchema int
	var exportFile, deprecatedOutput string
	var force bool
	cmd := &cobra.Command{
		Use:   "replay <incident.json>",
		Short: "Replay a captured explanation without cluster access",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			exportOutput, deprecated, err := legacyExportFile(exportFile, deprecatedOutput)
			if err != nil {
				return err
			}
			if deprecated {
				fmt.Fprintln(cmd.ErrOrStderr(), replayOutputDeprecation)
			}
			if (exportSchema != 0 && exportSchema != 1 && exportSchema != 2) || (exportSchema == 0 && (exportOutput != "" || force)) || (exportSchema != 0 && exportOutput == "") {
				return fmt.Errorf("legacy export requires --export-schema 1 or 2 and --export-file")
			}
			if podRef != "" && nodeRef != "" {
				return fmt.Errorf("select either --pod or --node")
			}
			document, err := incident.Read(args[0])
			if err != nil {
				return err
			}
			if exportSchema != 0 {
				if document.Volume == nil {
					return fmt.Errorf("legacy volume export requires a schema-5 incident")
				}
				if nodeRef != "" || (podRef != "" && podRef != document.Volume.Pod.Namespace+"/"+document.Volume.Pod.PodName) {
					return fmt.Errorf("the selected target is not present in the volume incident")
				}
				legacy, err := incident.LegacyVolume(*document.Volume, exportSchema)
				if err != nil {
					return err
				}
				return incident.Write(cmd.OutOrStdout(), exportOutput, force, legacy)
			}
			if document.History != nil {
				return replayHistory(cmd.OutOrStdout(), *document.History, podRef, nodeRef)
			}
			if document.Volume != nil {
				if nodeRef != "" {
					return fmt.Errorf("volume incidents contain Pod evidence")
				}
				return replayVolume(cmd.OutOrStdout(), *document.Volume, podRef)
			}
			if document.Node != nil {
				if podRef != "" {
					return fmt.Errorf("schema 4 contains Node evidence; --pod is unavailable")
				}
				return replayNode(cmd.OutOrStdout(), *document.Node, nodeRef)
			}
			if document.Topology != nil {
				if podRef != "" {
					return fmt.Errorf("schema 7 contains Node topology; --pod is unavailable")
				}
				return replayTopology(cmd.OutOrStdout(), *document.Topology, nodeRef)
			}
			if nodeRef != "" {
				return fmt.Errorf("--node requires a schema-4 incident")
			}
			if document.Restricted != nil {
				return replayRestricted(cmd.OutOrStdout(), *document.Restricted, podRef)
			}
			bundle := *document.Deep
			for _, caveat := range bundle.Caveats {
				fmt.Fprintf(cmd.OutOrStdout(), "Capture caveat: %q\n", caveat)
			}
			if podRef != "" {
				pod, ok := incidentPod(bundle, podRef)
				if !ok {
					return incidentPodSelectorError(fmt.Sprintf("Pod %s was not found in the incident bundle", podRef), bundle)
				}
				printIncidentHeader(cmd.OutOrStdout(), bundle)
				printPodExplanation(cmd.OutOrStdout(), pod, captureClock(bundle.CapturedAt, pod))
				printIncidentHistory(cmd.OutOrStdout(), bundle, pod)
				return nil
			}
			if len(bundle.Pods) == 1 {
				printIncidentHeader(cmd.OutOrStdout(), bundle)
				printPodExplanation(cmd.OutOrStdout(), bundle.Pods[0], captureClock(bundle.CapturedAt, bundle.Pods[0]))
				printIncidentHistory(cmd.OutOrStdout(), bundle, bundle.Pods[0])
				return nil
			}
			printIncidentHeader(cmd.OutOrStdout(), bundle)
			printPodsTable(cmd.OutOrStdout(), bundle.Pods, bundle.CapturedAt)
			fmt.Fprintln(cmd.OutOrStdout(), "\nUse --pod <namespace>/<name> to replay one explanation.")
			return nil
		},
	}
	cmd.Flags().StringVar(&podRef, "pod", "", "replay one Pod as <namespace>/<name>; a redacted capture uses aliases such as namespace-1/pod-1")
	cmd.Flags().StringVar(&nodeRef, "node", "", "replay the selected Node from a schema-4 incident")
	cmd.Flags().IntVar(&exportSchema, "export-schema", 0, "explicitly export a volume incident as legacy schema 1 or 2, omitting volume and I/O enrichment")
	cmd.Flags().StringVar(&exportFile, "export-file", "", "legacy export file, or - for stdout")
	cmd.Flags().StringVarP(&deprecatedOutput, "output", "o", "", "deprecated name for --export-file; selects an output format from 2.0.0")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing legacy export file")
	return cmd
}

// printIncidentHeader states the capture time first, because every age and
// recency statement that follows is measured against it.
func printIncidentHeader(w io.Writer, bundle api.IncidentBundle) {
	captured := "unknown"
	if !bundle.CapturedAt.IsZero() {
		captured = bundle.CapturedAt.UTC().Format(time.RFC3339)
	}
	fmt.Fprintf(w, "Incident captured: %s  Tool: %s  Redacted: %t\n\n", captured, bundle.ToolVersion, bundle.Redacted)
}

func readIncidentBundle(path string) (api.IncidentBundle, error) {
	document, err := incident.Read(path)
	if err != nil {
		return api.IncidentBundle{}, err
	}
	if document.Deep == nil {
		return api.IncidentBundle{}, fmt.Errorf("this incident cannot be read as deep Pod evidence")
	}
	return *document.Deep, nil
}

func incidentPod(bundle api.IncidentBundle, ref string) (api.PodSnapshot, bool) {
	parts := strings.Split(ref, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return api.PodSnapshot{}, false
	}
	for _, pod := range bundle.Pods {
		if pod.Namespace == parts[0] && pod.PodName == parts[1] {
			return pod, true
		}
	}
	return api.PodSnapshot{}, false
}

func printIncidentHistory(w io.Writer, bundle api.IncidentBundle, pod api.PodSnapshot) {
	series := []api.PodHistory{}
	for _, history := range bundle.Histories {
		if history.Namespace == pod.Namespace && history.PodName == pod.PodName {
			series = append(series, history)
		}
	}
	if len(series) > 0 {
		fmt.Fprintln(w, "\nCaptured history:")
		printPodHistory(w, series)
	}
}
