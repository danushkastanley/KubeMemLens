package triage

import (
	"fmt"
	"sort"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/risk"
)

const findingsField = "data.findings"

// limitFindings keeps the first n findings and records the cut. A later cut
// for size replaces the entry for the same list.
func (r *Result) limitFindings(n int, reason string) {
	if len(r.Report.Findings) <= n {
		return
	}
	r.Report.Findings = r.Report.Findings[:n]
	available := r.total
	entry := output.Truncation{Field: findingsField, Reason: reason, Returned: n, Available: &available,
		Limit: r.options.Limit, NextCommands: r.moreCommands(reason)}
	for index := range r.Truncation {
		if r.Truncation[index].Field == findingsField {
			r.Truncation[index] = entry
			return
		}
	}
	r.Truncation = append(r.Truncation, entry)
}

func (r *Result) limitNamespaces() {
	if len(r.Report.Namespaces) <= MaxNamespaces {
		return
	}
	available := len(r.Report.Namespaces)
	r.Report.Namespaces = r.Report.Namespaces[:MaxNamespaces]
	r.Truncation = append(r.Truncation, output.Truncation{Field: "data.namespaces", Reason: output.TruncatedByLimit,
		Returned: MaxNamespaces, Available: &available, Limit: MaxNamespaces, NextCommands: r.namespaceCommands()})
}

// FitWithin enforces the size budget the writer cannot know generically:
// examples go first, then findings from the end, until fits accepts the
// result. Each cut is reported.
func (r *Result) FitWithin(fits func(Result) bool) {
	if fits(*r) {
		return
	}
	for index := range r.Report.Findings {
		if r.Report.Findings[index].Affected != nil {
			r.Report.Findings[index].Affected.Examples = nil
		}
	}
	for !fits(*r) && len(r.Report.Findings) > 0 {
		r.limitFindings(len(r.Report.Findings)-1, output.TruncatedBySize)
	}
}

// HiddenValueWarnings names each field left empty because its value did not
// have the shape of a Kubernetes name or reason. Call it once the findings are
// final.
func (r Result) HiddenValueWarnings() []output.Warning {
	warnings := []output.Warning{}
	for index, finding := range r.Report.Findings {
		for _, hidden := range finding.hidden {
			warnings = append(warnings, output.Warning{Code: "value-not-shown",
				Message: fmt.Sprintf("findings[%d].%s was not shown because it is not a plain %s", index, hidden.field, hidden.what)})
		}
	}
	return warnings
}

func namespaceCounts(findings []Finding) []NamespaceCount {
	byName := map[string]*NamespaceCount{}
	for _, finding := range findings {
		if finding.Target.Namespace == "" {
			// A namespace whose name was not shown has no entry to narrow to.
			continue
		}
		count, ok := byName[finding.Target.Namespace]
		if !ok {
			count = &NamespaceCount{Namespace: finding.Target.Namespace, WorstSeverity: finding.Severity}
			byName[finding.Target.Namespace] = count
		}
		count.Findings++
		if risk.SeverityRank(finding.Severity) > risk.SeverityRank(count.WorstSeverity) {
			count.WorstSeverity = finding.Severity
		}
	}
	counts := make([]NamespaceCount, 0, len(byName))
	for _, count := range byName {
		counts = append(counts, *count)
	}
	sort.Slice(counts, func(i, j int) bool {
		if l, r := risk.SeverityRank(counts[i].WorstSeverity), risk.SeverityRank(counts[j].WorstSeverity); l != r {
			return l > r
		}
		if counts[i].Findings != counts[j].Findings {
			return counts[i].Findings > counts[j].Findings
		}
		return counts[i].Namespace < counts[j].Namespace
	})
	return counts
}

// moreCommands offers the call that returns the rest: a higher limit when the
// limit cut the list, a narrower scope when size did. A selector is free text,
// so no command is offered when one was given.
func (r Result) moreCommands(reason string) []string {
	if reason == output.TruncatedBySize {
		return r.narrowerCommands()
	}
	base, ok := r.baseCommand()
	if !ok {
		return []string{}
	}
	return []string{fmt.Sprintf("%s --limit %d", base, r.total)}
}

func (r Result) narrowerCommands() []string {
	if r.options.AllNamespaces {
		return r.namespaceCommands()
	}
	// The first finding left out is the next one to look at.
	if next := len(r.Report.Findings); next < len(r.all) && len(r.all[next].NextCommands) > 0 {
		return []string{r.all[next].NextCommands[0]}
	}
	return []string{}
}

func (r Result) namespaceCommands() []string {
	commands := []string{}
	if r.options.SelectorText != "" || r.options.Commands == CommandsNone {
		return commands
	}
	for _, count := range r.Report.Namespaces {
		if len(commands) == 3 {
			break
		}
		if nextcommand.SafeNames(count.Namespace) {
			commands = append(commands, "kubectl memlens triage -n "+count.Namespace)
		}
	}
	return commands
}

// baseCommand rebuilds the caller's scope from plain names only.
func (r Result) baseCommand() (string, bool) {
	opts := r.options
	if opts.SelectorText != "" || opts.Commands == CommandsNone {
		return "", false
	}
	parts := []string{"kubectl memlens triage"}
	switch {
	case opts.AllNamespaces:
		parts = append(parts, "-A")
	case nextcommand.SafeNames(opts.Namespace):
		parts = append(parts, "-n "+opts.Namespace)
	default:
		return "", false
	}
	if opts.Node != "" {
		if !nextcommand.SafeNames(opts.Node) {
			return "", false
		}
		parts = append(parts, "--node "+opts.Node)
	}
	if opts.Workload != nil {
		if !nextcommand.SafeKind(opts.Workload.Kind) || !nextcommand.SafeNames(opts.Workload.Name) {
			return "", false
		}
		parts = append(parts, "--workload "+strings.ToLower(opts.Workload.Kind)+"/"+opts.Workload.Name)
	}
	if opts.MinSeverity != "" && opts.MinSeverity != explain.SeverityMedium {
		parts = append(parts, "--min-severity "+string(opts.MinSeverity))
	}
	if opts.GroupBy == GroupByPod {
		parts = append(parts, "--group-by pod")
	}
	return strings.Join(parts, " "), true
}
