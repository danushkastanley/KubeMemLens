package cli

import (
	"context"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/incident"
	"github.com/danushkastanley/kube-memlens/internal/observation"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// restrictedTriage reads restricted evidence through the same discovery
// restricted top and explain use.
func restrictedTriage(ctx context.Context, flags triageFlags, opts triage.Options, scope output.Scope, clientOpts client.Options, warnings ...output.Warning) (triageOutcome, *triageFailure) {
	clientOpts.EvidenceMode = capability.Restricted
	session, err := currentSession(ctx, clientOpts)
	if err != nil {
		return failTriage(scope, err, collectorUnavailableError(clientOpts, session.Description, err))
	}
	batch, err := session.Observations.Current(ctx)
	if err != nil {
		return failTriage(scope, err, nil)
	}
	opts.Commands = triage.CommandsRestricted
	now := time.Now().UTC()
	result := triage.BuildRestricted(batch, opts, now)
	return composeTriage(flags, result, triageSource{source: output.SourceRestricted, scope: scope,
		coverage: restrictedCoverage(batch, result.Report.Summary), clock: now, warnings: warnings})
}

// captureTriage ranks an incident capture at the time it was taken. A capture
// may come from another cluster, so no follow-up command is offered.
func captureTriage(flags triageFlags, opts triage.Options, scope output.Scope) (triageOutcome, *triageFailure) {
	if !flags.namespaceSet {
		opts.AllNamespaces, scope.AllNamespaces, scope.Namespace = true, true, ""
	}
	opts.Commands = triage.CommandsNone
	document, err := incident.Read(flags.from)
	if err != nil {
		return failTriage(scope, output.InvalidArgument("%v", err), nil)
	}
	switch {
	case document.Deep != nil:
		bundle := document.Deep
		result := triage.Build(bundle.Pods, opts, bundle.CapturedAt)
		coverage := output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.FreshnessFresh}
		if bundle.Reliability != nil {
			coverage = collectorCoverage(*bundle.Reliability)
		}
		coverage = withPodCoverage(coverage, result.Report.Summary)
		if bundle.Partial {
			coverage.Completeness = output.CompletenessPartial
			coverage.Reasons = append(coverage.Reasons, "capture-partial")
		}
		return composeTriage(flags, result, triageSource{source: output.SourceReplay, scope: scope, coverage: coverage,
			explanations: true, clock: bundle.CapturedAt})
	case document.Restricted != nil:
		bundle := document.Restricted
		result := triage.BuildRestricted(bundle.Observations, opts, bundle.CapturedAt)
		return composeTriage(flags, result, triageSource{source: output.SourceReplay, scope: scope,
			coverage: restrictedCoverage(bundle.Observations, result.Report.Summary), clock: bundle.CapturedAt})
	default:
		return failTriage(scope, output.InvalidArgument("--from reads deep (schema 1 or 2) and restricted (schema 3) incident captures"), nil)
	}
}

// restrictedCoverage starts from the batch's own completeness: a source the
// caller could not read makes the whole read partial.
func restrictedCoverage(batch observation.Batch, summary triage.Summary) output.Coverage {
	coverage := output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.FreshnessFresh}
	if batch.Completeness != capability.Complete {
		coverage.Completeness = output.CompletenessPartial
		coverage.Reasons = append(coverage.Reasons, "restricted-sources-partial")
	}
	return withPodCoverage(coverage, summary)
}
