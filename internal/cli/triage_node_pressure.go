package cli

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/nodeanalysis"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// nodePressureSection reads the Nodes under pressure in a Node or
// all-namespaces scope (ADR 0042). One Node list says which Nodes are under
// pressure; at most triage.MaxPressureNodes analysis reads follow. A
// namespace scope has no section: a namespace viewer may not see other
// tenants' Pods. A caller who may not list Nodes gets none either, and one
// who may not read an analysis gets the resource and severity only. The
// server decides who is sent contributors.
func nodePressureSection(ctx context.Context, reader client.SnapshotReader, opts triage.Options) *triage.NodePressure {
	if opts.Node == "" && !opts.AllNamespaces {
		return nil
	}
	nodes, err := reader.Nodes(ctx)
	if err != nil {
		return nil
	}
	var pressured []api.NodeSnapshotStatus
	for _, node := range nodes {
		if len(node.Pressure) > 0 && !node.Stale && (opts.Node == "" || node.NodeName == opts.Node) {
			pressured = append(pressured, node)
		}
	}
	sort.SliceStable(pressured, func(i, j int) bool {
		left, right := statusCritical(pressured[i]), statusCritical(pressured[j])
		if left != right {
			return left
		}
		return pressured[i].NodeName < pressured[j].NodeName
	})
	notListed := max(0, len(pressured)-triage.MaxPressureNodes)
	pressured = pressured[:len(pressured)-notListed]
	analyser, _ := reader.(client.NodeAnalysisReader)
	inputs := make([]triage.NodePressureInput, 0, len(pressured))
	for _, node := range pressured {
		input := triage.NodePressureInput{Node: node.NodeName, Summary: node.Pressure}
		if analyser != nil {
			if analysis, err := analyser.NodeAnalysis(ctx, node.NodeName, nodeanalysis.Total, triage.MaxPressureContributors); err == nil {
				input.Analysis = &analysis
			}
		}
		inputs = append(inputs, input)
	}
	return triage.BuildNodePressure(inputs, notListed)
}

func statusCritical(node api.NodeSnapshotStatus) bool {
	for _, item := range node.Pressure {
		if item.Severity == nodeanalysis.Critical {
			return true
		}
	}
	return false
}

// printNodePressure prints the section after the coverage line and before
// the findings. It is not ranked with them.
func printNodePressure(w io.Writer, section *triage.NodePressure) {
	if section == nil {
		return
	}
	fmt.Fprintln(w, "Nodes under pressure (not ranked; PSI is the share of time tasks waited):")
	for _, node := range section.Nodes {
		for _, resource := range node.Resources {
			line := fmt.Sprintf("  %s: %s %s", node.Node, resource.Resource, resource.Severity)
			if resource.SomeAvg10 != nil {
				line += fmt.Sprintf(", some avg10 %.1f%%", *resource.SomeAvg10)
			}
			if resource.FullAvg10 != nil {
				line += fmt.Sprintf(", full avg10 %.1f%%", *resource.FullAvg10)
			}
			fmt.Fprintln(w, line)
			for _, contributor := range resource.Contributors {
				parts := []string{}
				if contributor.UsePercent != nil {
					parts = append(parts, fmt.Sprintf("uses %.1f%%", *contributor.UsePercent))
				}
				if contributor.StalledSomeAvg10 != nil {
					parts = append(parts, fmt.Sprintf("stalled %.1f%%", *contributor.StalledSomeAvg10))
				}
				if contributor.StalledFullAvg10 != nil {
					parts = append(parts, fmt.Sprintf("fully stalled %.1f%%", *contributor.StalledFullAvg10))
				}
				fmt.Fprintf(w, "    %s/%s: %s\n", contributor.Namespace, contributor.Name, strings.Join(parts, ", "))
			}
			if resource.ContributorsTruncated {
				fmt.Fprintf(w, "    More Pods are not listed; see: kubectl memlens explain node %s\n", node.Node)
			}
		}
	}
	if section.NodesNotListed > 0 {
		fmt.Fprintf(w, "  %d more Nodes under pressure are not listed.\n", section.NodesNotListed)
	}
	if section.Caveat != "" {
		fmt.Fprintln(w, "  Listed Pods used the most, or stalled the most, at the time. That does not show which Pod caused the pressure.")
	}
}
