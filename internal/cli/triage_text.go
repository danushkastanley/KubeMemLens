package cli

import (
	"cmp"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// printTriage renders the findings table, then what was not listed and what
// the read could see.
func printTriage(w io.Writer, doc output.Document, report triage.Report, capturedAt time.Time) error {
	switch doc.Source {
	case output.SourceRestricted:
		fmt.Fprintln(w, "Restricted evidence: working set, configured limits and Kubernetes status; no cgroup composition.")
	case output.SourceReplay:
		fmt.Fprintf(w, "From a capture taken at %s.\n", capturedAt.UTC().Format(time.RFC3339))
	}
	if len(report.Findings) == 0 {
		fmt.Fprintln(w, "No findings at the requested severity or above.")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "RANK\tSEVERITY\tDIAGNOSIS\tPOD\tWORKLOAD\tKEY NUMBERS")
		for _, finding := range report.Findings {
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s/%s\t%s\t%s\n", finding.Rank, finding.Severity, finding.Diagnosis,
				finding.Target.Namespace, finding.Target.Name, triageWorkloadCell(finding), triageNumbersCell(finding))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Pods seen: %d, with findings: %d. Not listed: %s.\n",
		report.Summary.PodsSeen, report.Summary.PodsWithFindings, countsText(report.Summary.NotListedByDiagnosis))
	fmt.Fprintf(w, "Coverage: %s, %s%s.\n", doc.Coverage.Completeness, doc.Coverage.Freshness, coverageDetail(doc.Coverage))
	for _, cut := range doc.Truncation {
		if cut.Field == "data.findings" {
			fmt.Fprintf(w, "Showing %d of %d findings.%s\n", cut.Returned, valueOr(cut.Available, cut.Returned), commandsText(cut.NextCommands))
		}
	}
	for _, warning := range doc.Warnings {
		fmt.Fprintf(w, "Note: %s\n", warning.Message)
	}
	if len(report.NextCommands) > 0 {
		fmt.Fprintf(w, "Check coverage:%s\n", commandsText(report.NextCommands))
	}
	return nil
}

func triageWorkloadCell(finding triage.Finding) string {
	if finding.Workload == nil {
		return "-"
	}
	cell := finding.Workload.Kind + "/" + finding.Workload.Name
	if finding.Affected != nil {
		cell += fmt.Sprintf(" (%d/%d)", finding.Affected.Pods, finding.Affected.Of)
	}
	return cell
}

func triageNumbersCell(finding triage.Finding) string {
	n := finding.Numbers
	parts := []string{}
	add := func(label, value string) { parts = append(parts, label+"="+value) }
	if n.OOMKills != nil {
		add("oomKills", strconv.FormatUint(*n.OOMKills, 10))
	}
	if n.LimitUsedPercent != nil {
		add("limit", strconv.Itoa(*n.LimitUsedPercent)+"%")
	}
	if n.PSISomeAvg10 != nil {
		add("psiSome10", strconv.FormatFloat(*n.PSISomeAvg10, 'f', 1, 64))
	}
	if n.PSIFullAvg10 != nil {
		add("psiFull10", strconv.FormatFloat(*n.PSIFullAvg10, 'f', 1, 64))
	}
	if n.MemoryHighEvents != nil {
		add("high", strconv.FormatUint(*n.MemoryHighEvents, 10))
	}
	if n.MemoryMaxEvents != nil {
		add("max", strconv.FormatUint(*n.MemoryMaxEvents, 10))
	}
	if n.WorkingSetBytes != nil {
		add("workingSet", model.FormatCompactBytes(*n.WorkingSetBytes))
	}
	if n.Restarts != nil {
		add("restarts", strconv.Itoa(int(*n.Restarts)))
	}
	if n.NodeMemoryPressure != nil {
		add("nodePressure", strconv.FormatBool(*n.NodeMemoryPressure))
	}
	for _, bytes := range []struct {
		label string
		value *uint64
	}{{"anon", n.AnonBytes}, {"cache", n.FileCacheBytes}, {"shmem", n.ShmemBytes}, {"total", n.TotalBytes}} {
		if bytes.value != nil {
			add(bytes.label, model.FormatCompactBytes(*bytes.value))
		}
	}
	for _, item := range finding.NotRunning {
		add("notRunning", notRunningCell(item))
	}
	if finding.ClosestContainer != nil {
		add("container", fmt.Sprintf("%s %d%%", finding.ClosestContainer.Name, finding.ClosestContainer.LimitUsedPercent))
	}
	return strings.Join(parts, " ")
}

// notRunningCell is "name:reason/exit", or the state when no reason is shown,
// with a dash for a name the document left out.
func notRunningCell(item explain.NotRunningContainer) string {
	cell := cmp.Or(item.Name, "-") + ":" + cmp.Or(item.Reason, item.State)
	if item.State == api.ContainerStateTerminated {
		cell += "/" + strconv.Itoa(int(item.ExitCode))
	}
	return cell
}

func countsText(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] != counts[names[j]] {
			return counts[names[i]] > counts[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s %d", name, counts[name]))
	}
	return strings.Join(parts, ", ")
}

func coverageDetail(coverage output.Coverage) string {
	detail := ""
	if coverage.NodesExpected != nil && coverage.NodesReporting != nil {
		detail = fmt.Sprintf(" (%d of %d Nodes reporting)", *coverage.NodesReporting, *coverage.NodesExpected)
	}
	if len(coverage.Reasons) > 0 {
		detail += "; " + strings.Join(coverage.Reasons, ", ")
	}
	// Removed containers are never ranked. The count says there is evidence
	// of them to ask for with explain pod.
	if coverage.RemovedRecords != nil && *coverage.RemovedRecords > 0 {
		detail += fmt.Sprintf("; removed container records held, not ranked: %d", *coverage.RemovedRecords)
	}
	return detail
}

func commandsText(commands []string) string {
	if len(commands) == 0 {
		return ""
	}
	return " Try: " + strings.Join(commands, " ; ")
}

func valueOr(value *int, fallback int) int {
	if value == nil {
		return fallback
	}
	return *value
}
