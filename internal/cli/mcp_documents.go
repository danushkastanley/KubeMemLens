package cli

import (
	"context"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/observationview"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// Kinds of the ADR 0034 documents the MCP tools return. Their data is the
// document the matching command writes with -o json.
const (
	kindExplanation     = "Explanation"
	kindRecommendation  = "Recommendation"
	kindCollectorStatus = "CollectorStatus"
)

// explanationFor reads one Pod or workload and returns its explanation in the
// ADR 0034 envelope: the deep explanation document, or the restricted report
// when deep evidence is not available to the caller.
func explanationFor(ctx context.Context, opts client.Options, target explanationTarget) (output.Document, error) {
	scope := output.Scope{Namespace: target.Namespace, Target: &output.Target{Kind: target.Kind, Name: target.Name}}
	if target.Kind == "Pod" {
		session, err := currentPodSession(ctx, opts, target.Name)
		if err != nil {
			return output.Document{}, err
		}
		if session.Plan.Mode == capability.Restricted {
			return restrictedExplanation(ctx, session, target, capability.PodScope, scope)
		}
		pod, removed, err := readPodOrRemoved(ctx, session.Reader, target.Namespace, target.Name)
		if err != nil {
			return output.Document{}, err
		}
		if removed != nil {
			document := removedPodExplanation(*removed)
			return deepDocument(kindExplanation, document.GeneratedAt, scope, document, []api.PodSnapshot{pod}), nil
		}
		document := podExplanationDocument(pod)
		return deepDocument(kindExplanation, document.GeneratedAt, scope, document, []api.PodSnapshot{pod}), nil
	}
	session, err := currentSession(ctx, opts)
	if err != nil {
		return output.Document{}, err
	}
	if session.Plan.Mode == capability.Restricted {
		return restrictedExplanation(ctx, session, target, capability.WorkloadScope, scope)
	}
	workload, err := findWorkload(ctx, session.Reader, target)
	if err != nil {
		return output.Document{}, err
	}
	return workloadExplanation(scope, workload), nil
}

// findWorkload reads the workloads in scope and returns the one the target
// names, matching its kind as the commands do, in any case.
func findWorkload(ctx context.Context, reader client.SnapshotReader, target explanationTarget) (api.WorkloadSnapshot, error) {
	workloads, err := reader.Workloads(ctx)
	if err != nil {
		return api.WorkloadSnapshot{}, err
	}
	for _, workload := range workloads {
		if workload.Namespace == target.Namespace && strings.EqualFold(workload.Kind, target.Kind) && workload.Name == target.Name {
			return workload, nil
		}
	}
	return api.WorkloadSnapshot{}, &client.ReadError{Kind: client.ReadErrorNotFound, Operation: "find workload"}
}

// deepDocument wraps a document built from deep evidence, with coverage
// counted over every Pod it was built from.
func deepDocument(kind string, generatedAt time.Time, scope output.Scope, data any, pods []api.PodSnapshot) output.Document {
	doc := output.New(kind, generatedAt, output.SourceDeep, scope, data)
	summary := triage.Summary{PodsSeen: len(pods)}
	for _, pod := range pods {
		if pod.Freshness != api.EvidenceFreshnessFresh {
			summary.PodsStale++
		}
		if pod.Completeness != api.EvidenceComplete {
			summary.PodsPartial++
		}
	}
	doc.Coverage = withPodCoverage(output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.FreshnessFresh}, summary)
	return doc
}

// maxExplainedReplicas bounds a workload's explanation: a tool result goes
// into an agent's context, and every replica adds several kilobytes (threat
// model, rule R9). The command lists them all.
const maxExplainedReplicas = 20

// workloadExplanation keeps the first replicas, which are the largest, and
// records the cut. Coverage still counts every Pod.
func workloadExplanation(scope output.Scope, workload api.WorkloadSnapshot) output.Document {
	document := workloadExplanationDocument(workload)
	available := len(document.Replicas)
	if available > maxExplainedReplicas {
		document.Replicas = document.Replicas[:maxExplainedReplicas]
	}
	doc := deepDocument(kindExplanation, document.GeneratedAt, scope, document, workload.Pods)
	if available > maxExplainedReplicas {
		doc.Truncation = []output.Truncation{{Field: "data.replicas", Reason: output.TruncatedByLimit, Returned: maxExplainedReplicas,
			Available: &available, Limit: maxExplainedReplicas, NextCommands: []string{}}}
	}
	return doc
}

func restrictedExplanation(ctx context.Context, session client.EvidenceSession, target explanationTarget, targetScope capability.Scope, scope output.Scope) (output.Document, error) {
	return restrictedDocument(ctx, session, target, targetScope, scope, restrictedExplain)
}

// restrictedDocumentKinds names the document each restricted report is
// returned as.
var restrictedDocumentKinds = map[restrictedReportKind]string{restrictedExplain: kindExplanation, restrictedRecommend: kindRecommendation}

// restrictedDocument is the restricted report of the given kind as a tool
// returns it: an Explanation or a Recommendation document.
func restrictedDocument(ctx context.Context, session client.EvidenceSession, target explanationTarget, targetScope capability.Scope, scope output.Scope,
	reportKind restrictedReportKind) (output.Document, error) {
	report, _, err := buildRestrictedReport(ctx, session, target, targetScope, reportKind)
	if err != nil {
		return output.Document{}, err
	}
	// details is the text view written for people: lines that name the owner,
	// the containers and their termination reasons. An agent reads the same
	// facts from the typed observation and children, where a name cannot pass
	// for a sentence of ours (threat model, rule R1).
	report.Details = []string{}
	doc := output.New(restrictedDocumentKinds[reportKind], report.GeneratedAt, output.SourceRestricted, scope, report)
	doc.Coverage = selectionCoverage(session.Plan)
	doc.Warnings = []output.Warning{{Code: "text-view-not-included",
		Message: "The text view of restricted evidence is left out; the same facts are in data.observation and data.children."}}
	// A workload lists every Pod as a child. Like the deep replicas, the
	// tool keeps the largest and records the cut (threat model, rule R9).
	if available := len(report.Children); available > maxExplainedReplicas {
		observationview.Sort(report.Children, observationview.ByMemory)
		report.Children = report.Children[:maxExplainedReplicas]
		doc.Data = report
		doc.Truncation = []output.Truncation{{Field: "data.children", Reason: output.TruncatedByLimit, Returned: maxExplainedReplicas,
			Available: &available, Limit: maxExplainedReplicas, NextCommands: []string{}}}
	}
	return doc, nil
}

// selectionCoverage is what discovery says about the evidence it chose:
// whether its sources were complete, and how fresh what it sampled was.
func selectionCoverage(plan capability.Selection) output.Coverage {
	coverage := output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.Unknown}
	if plan.Completeness != capability.Complete {
		coverage.Completeness = output.CompletenessPartial
		coverage.Reasons = []string{"sources-partial"}
	}
	switch plan.Freshness {
	case capability.Fresh:
		coverage.Freshness = output.FreshnessFresh
	case capability.Stale:
		coverage.Freshness = output.FreshnessStale
	}
	return coverage
}

// collectorStatusData is the status report with the version ADR 0034 gives a
// document that had none.
type collectorStatusData struct {
	SchemaVersion int `json:"schemaVersion"`
	statusReport
}

// statusFor returns what `status -o json` reports, in the ADR 0034 envelope.
// At cluster scope its coverage is the collector's own.
func statusFor(ctx context.Context, opts client.Options, scope output.Scope) (output.Document, error) {
	report, err := buildStatusReport(ctx, opts)
	if err != nil {
		return output.Document{}, err
	}
	source, coverage := output.SourceDeep, output.Coverage{Completeness: output.Unknown, Freshness: output.Unknown}
	if report.Evidence != nil {
		coverage = selectionCoverage(*report.Evidence)
		if report.Evidence.Mode == capability.Restricted {
			source = output.SourceRestricted
		}
	}
	if report.Store != nil {
		coverage = collectorCoverage(report.Store.Reliability)
	}
	doc := output.New(kindCollectorStatus, time.Now(), source, scope, collectorStatusData{SchemaVersion: 1, statusReport: report})
	doc.Coverage = coverage
	return doc, nil
}
