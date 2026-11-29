// Package triage ranks memory findings across a scope from one read of Pod
// snapshots (ADR 0035). It adds no diagnosis of its own: every finding is the
// diagnosis `explain pod` gives for the same snapshot and clock.
package triage

import (
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/risk"
)

const (
	// Kind is the document kind inside the ADR 0034 envelope.
	Kind = "TriageReport"
	// SchemaVersion is the deep-mode schema; restricted mode will use 2.
	SchemaVersion = 1
	DefaultLimit  = 20
	MaxExamples   = 3
	MaxNamespaces = 20
)

// Commands chooses the follow-up commands a finding offers. A capture read
// offline offers none, since its cluster may not be the current one.
type Commands string

const (
	CommandsDeep       Commands = "deep"
	CommandsRestricted Commands = "restricted"
	CommandsNone       Commands = "none"
)

// GroupBy chooses whether replicas sharing a diagnosis become one finding.
type GroupBy string

const (
	GroupByWorkload GroupBy = "workload"
	GroupByPod      GroupBy = "pod"
)

// Workload names a top-level workload.
type Workload struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Options is what the caller asked for. The read already applied the
// namespace or all-namespaces scope; the rest narrows it here.
type Options struct {
	Namespace     string
	AllNamespaces bool
	Node          string
	Workload      *Workload
	Selector      labels.Selector
	SelectorText  string
	MinSeverity   explain.Severity
	GroupBy       GroupBy
	Commands      Commands
	Limit         int
	StaleAfter    time.Duration
}

// Report is the data of a TriageReport document.
type Report struct {
	SchemaVersion int              `json:"schemaVersion"`
	Summary       Summary          `json:"summary"`
	Findings      []Finding        `json:"findings"`
	Namespaces    []NamespaceCount `json:"namespaces,omitempty"`
	NextCommands  []string         `json:"nextCommands,omitempty"`
}

// Summary counts what was seen. FindingsBySeverity counts findings after
// grouping; PodsWithFindings counts Pods.
type Summary struct {
	PodsSeen             int            `json:"podsSeen"`
	PodsWithFindings     int            `json:"podsWithFindings"`
	PodsStale            int            `json:"podsStale"`
	PodsPartial          int            `json:"podsPartial"`
	FindingsBySeverity   map[string]int `json:"findingsBySeverity"`
	NotListedByDiagnosis map[string]int `json:"notListedByDiagnosis"`
}

// NamespaceCount helps a caller narrow an all-namespaces call.
type NamespaceCount struct {
	Namespace     string           `json:"namespace"`
	Findings      int              `json:"findings"`
	WorstSeverity explain.Severity `json:"worstSeverity"`
}

// Result is the report with the envelope parts it decides.
type Result struct {
	Report     Report
	Truncation []output.Truncation
	Warnings   []output.Warning
	options    Options
	total      int
	all        []Finding
}

// assessed is one Pod with everything a finding shows, worked out before
// grouping so that deep and restricted evidence share the same ranking.
type assessed struct {
	pod        api.PodSnapshot
	result     explain.Result
	assessment risk.Assessment
	numbers    Numbers
	closest    *explain.ContainerLimitUsage
	caveats    []string
}

// Build diagnoses every Pod in scope at now, groups and orders the findings,
// and applies the limit.
func Build(pods []api.PodSnapshot, opts Options, now time.Time) Result {
	items := []assessed{}
	for _, pod := range pods {
		if inScope(pod, opts) {
			items = append(items, deepAssess(pod, now, opts.StaleAfter))
		}
	}
	return rank(items, opts, SchemaVersion)
}

func deepAssess(pod api.PodSnapshot, now time.Time, staleAfter time.Duration) assessed {
	result := explain.AnalyzePodAt(pod, now)
	result.Summary = summaryFor(pod, result)
	item := assessed{pod: pod, result: result, assessment: risk.Pod(pod, now, staleAfter), numbers: numbersFor(pod, result)}
	if usage, ok := explain.ClosestContainerToLimit(pod); ok {
		item.closest = &usage
	}
	return item
}

func rank(items []assessed, opts Options, schemaVersion int) Result {
	if opts.Limit <= 0 {
		opts.Limit = DefaultLimit
	}
	report := Report{SchemaVersion: schemaVersion, Findings: []Finding{},
		Summary: Summary{FindingsBySeverity: map[string]int{}, NotListedByDiagnosis: map[string]int{}}}
	listed := []assessed{}
	workloadSizes := map[string]int{}
	for _, item := range items {
		pod := item.pod
		report.Summary.PodsSeen++
		if item.assessment.Stale {
			report.Summary.PodsStale++
		}
		if pod.Completeness == api.EvidencePartial {
			report.Summary.PodsPartial++
		}
		workloadSizes[workloadKey(pod)]++
		if !listable(item.result, opts.MinSeverity) {
			report.Summary.NotListedByDiagnosis[string(item.result.Diagnosis)]++
			continue
		}
		listed = append(listed, item)
	}
	findings := group(listed, opts, workloadSizes)
	sort.SliceStable(findings, func(i, j int) bool { return findingBefore(findings[i], findings[j]) })
	for index := range findings {
		findings[index].Rank = index + 1
		report.Summary.PodsWithFindings += findings[index].pods
		report.Summary.FindingsBySeverity[string(findings[index].Severity)]++
	}
	result := Result{Report: report, options: opts, total: len(findings), all: findings}
	if opts.AllNamespaces {
		result.Report.Namespaces = namespaceCounts(findings)
		result.limitNamespaces()
	}
	result.Report.Findings = append([]Finding{}, findings...)
	result.limitFindings(opts.Limit, output.TruncatedByLimit)
	return result
}

func inScope(pod api.PodSnapshot, opts Options) bool {
	if !opts.AllNamespaces && opts.Namespace != "" && pod.Namespace != opts.Namespace {
		return false
	}
	if opts.Node != "" && pod.NodeName != opts.Node {
		return false
	}
	if opts.Workload != nil && (!strings.EqualFold(pod.Context.WorkloadKind, opts.Workload.Kind) || pod.Context.WorkloadName != opts.Workload.Name) {
		return false
	}
	return opts.Selector == nil || opts.Selector.Matches(labels.Set(pod.Context.Labels))
}

// listable keeps composition diagnoses out of the list unless asked for, and
// never lists a normal Pod or one restricted evidence found nothing in.
func listable(result explain.Result, minimum explain.Severity) bool {
	return result.Diagnosis != explain.DiagnosisNormal && result.Diagnosis != DiagnosisNone &&
		severityRank(result.Severity) >= severityRank(minimum)
}

func severityRank(severity explain.Severity) int {
	switch severity {
	case explain.SeverityCritical:
		return 4
	case explain.SeverityHigh:
		return 3
	case explain.SeverityMedium:
		return 2
	default:
		return 1
	}
}

// workloadKey groups replicas only under an owner whose kind and name are
// plain Kubernetes names. A Pod whose owner fails that check stands alone and
// is never merged with another (threat model R2).
func workloadKey(pod api.PodSnapshot) string {
	if pod.Context.WorkloadKind == "" || pod.Context.WorkloadName == "" ||
		!nextcommand.SafeKind(pod.Context.WorkloadKind) || !nextcommand.SafeNames(pod.Context.WorkloadName) {
		return "pod/" + pod.Namespace + "/" + pod.PodName
	}
	return "workload/" + pod.Namespace + "/" + strings.ToLower(pod.Context.WorkloadKind) + "/" + pod.Context.WorkloadName
}

func group(items []assessed, opts Options, workloadSizes map[string]int) []Finding {
	by := opts.GroupBy
	groups := map[string][]assessed{}
	order := []string{}
	for _, item := range items {
		key := "pod/" + item.pod.Namespace + "/" + item.pod.PodName
		if by != GroupByPod {
			key = workloadKey(item.pod) + "/" + string(item.result.Diagnosis)
		}
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], item)
	}
	findings := make([]Finding, 0, len(order))
	for _, key := range order {
		members := groups[key]
		sort.SliceStable(members, func(i, j int) bool { return assessedBefore(members[i], members[j]) })
		findings = append(findings, newFinding(members, workloadSizes[workloadKey(members[0].pod)], opts))
	}
	return findings
}

func assessedBefore(left, right assessed) bool {
	if l, r := severityRank(left.result.Severity), severityRank(right.result.Severity); l != r {
		return l > r
	}
	if left.assessment.Score != right.assessment.Score {
		return left.assessment.Score > right.assessment.Score
	}
	if left.pod.Memory.TotalBytes != right.pod.Memory.TotalBytes {
		return left.pod.Memory.TotalBytes > right.pod.Memory.TotalBytes
	}
	if left.pod.Namespace != right.pod.Namespace {
		return left.pod.Namespace < right.pod.Namespace
	}
	return left.pod.PodName < right.pod.PodName
}

func findingBefore(left, right Finding) bool {
	return assessedBefore(left.worst, right.worst)
}
