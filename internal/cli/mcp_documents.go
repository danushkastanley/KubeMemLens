package cli

import (
	"context"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// Kinds of the ADR 0034 documents the MCP tools return. Their data is the
// document the matching command writes with -o json.
const (
	kindExplanation     = "Explanation"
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
		pod, err := readPod(ctx, session.Reader, target.Namespace, target.Name)
		if err != nil {
			return output.Document{}, err
		}
		return deepExplanation(scope, podExplanationDocument(pod), []api.PodSnapshot{pod}), nil
	}
	session, err := currentSession(ctx, opts)
	if err != nil {
		return output.Document{}, err
	}
	if session.Plan.Mode == capability.Restricted {
		return restrictedExplanation(ctx, session, target, capability.WorkloadScope, scope)
	}
	workloads, err := session.Reader.Workloads(ctx)
	if err != nil {
		return output.Document{}, err
	}
	for _, workload := range workloads {
		if workload.Namespace == target.Namespace && strings.EqualFold(workload.Kind, target.Kind) && workload.Name == target.Name {
			return deepExplanation(scope, workloadExplanationDocument(workload), workload.Pods), nil
		}
	}
	return output.Document{}, &client.ReadError{Kind: client.ReadErrorNotFound, Operation: "find workload"}
}

func deepExplanation(scope output.Scope, document explanationDocument, pods []api.PodSnapshot) output.Document {
	doc := output.New(kindExplanation, document.GeneratedAt, output.SourceDeep, scope, document)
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

func restrictedExplanation(ctx context.Context, session client.EvidenceSession, target explanationTarget, targetScope capability.Scope, scope output.Scope) (output.Document, error) {
	report, _, err := buildRestrictedReport(ctx, session, target, targetScope, restrictedExplain)
	if err != nil {
		return output.Document{}, err
	}
	doc := output.New(kindExplanation, report.GeneratedAt, output.SourceRestricted, scope, report)
	doc.Coverage = selectionCoverage(session.Plan)
	return doc, nil
}

// selectionCoverage is what discovery says about the evidence it chose. It
// knows whether sources were complete, not how fresh each Pod is.
func selectionCoverage(plan capability.Selection) output.Coverage {
	coverage := output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.Unknown}
	if plan.Completeness != capability.Complete {
		coverage.Completeness = output.CompletenessPartial
		coverage.Reasons = []string{"sources-partial"}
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
