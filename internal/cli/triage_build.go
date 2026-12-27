package cli

import (
	"context"
	"slices"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/glossary"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// triageOutcome is one finished triage: the document for JSON, YAML or an
// agent, and what the text view prints from.
type triageOutcome struct {
	document output.Document
	report   triage.Report
	clock    time.Time
}

// triageFailure is a triage that could not be built. cause is classified for
// the Error document; shown is the wording for stderr when the client's is
// more helpful than cause's.
type triageFailure struct {
	scope        output.Scope
	cause, shown error
}

func failTriage(scope output.Scope, cause, shown error) (triageOutcome, *triageFailure) {
	return triageOutcome{}, &triageFailure{scope: scope, cause: cause, shown: shown}
}

// buildTriage reads the scope and builds the triage document without writing
// anything, so the command and the MCP server share one path (ADR 0036,
// section 6).
func buildTriage(ctx context.Context, collectorOptions collectorOptionsProvider, flags triageFlags) (triageOutcome, *triageFailure) {
	scope := flags.scope()
	opts, err := flags.triageOptions()
	if err != nil {
		return failTriage(scope, err, nil)
	}
	if flags.from != "" {
		return captureTriage(flags, opts, scope)
	}
	clientOpts, err := withReadScope(collectorOptions(), flags.namespace, flags.allNamespaces)
	if err != nil {
		return failTriage(scope, output.InvalidArgument("%v", err), nil)
	}
	if clientOpts, err = clientOpts.WithDefaults(); err != nil {
		return failTriage(scope, output.InvalidArgument("%v", err), nil)
	}
	if clientOpts.EvidenceMode == capability.Restricted {
		return restrictedTriage(ctx, flags, opts, scope, clientOpts)
	}
	// The full Pod read is the only read: it is also what proves the caller
	// can read the scope, so no discovery read comes first. In auto mode a
	// caller without deep access, or a cluster without the API, falls back to
	// restricted evidence as discovery would (ADR 0035, section 2).
	reader, description, err := client.NewSnapshotReader(ctx, clientOpts)
	var pods []api.PodSnapshot
	if err == nil {
		pods, err = reader.Pods(ctx)
	}
	if err != nil {
		if clientOpts.EvidenceMode == capability.Auto && deepFallbackAllowed(err) {
			return restrictedTriage(ctx, flags, opts, scope, clientOpts, output.Warning{Code: "deep-evidence-not-available",
				Message: "Deep evidence could not be read in this scope, so restricted evidence was used."})
		}
		return failTriage(scope, err, collectorUnavailableError(clientOpts, description, err))
	}
	now := time.Now().UTC()
	opts.Commands = triage.CommandsDeep
	result := triage.Build(pods, opts, now)
	coverage := triageCoverage(ctx, reader, flags.allNamespaces, result.Report.Summary)
	source := triageSource{source: output.SourceDeep, scope: scope, coverage: coverage, explanations: true, clock: now}
	result.Report.NodePressure = nodePressureSection(ctx, reader, opts)
	if flags.since > 0 {
		removed, warning := removedSection(ctx, reader, flags.since, opts)
		result.Report.Removed = removed
		if warning != nil {
			source.warnings = append(source.warnings, *warning)
		}
	}
	return composeTriage(flags, result, source)
}

// removedNotAvailable is the warning for a --since that the evidence cannot
// answer: removed Pods are kept by the collector only.
func removedNotAvailable(message string) *output.Warning {
	return &output.Warning{Code: "removed-pods-not-available", Message: message}
}

// removedSection reads the removed Pods of the scope. A collector that does
// not serve the list, or a caller refused it, gives a warning and no section:
// an empty list would say that nothing was removed.
func removedSection(ctx context.Context, reader client.SnapshotReader, since time.Duration, opts triage.Options) (*triage.Removed, *output.Warning) {
	lister, ok := reader.(client.RemovedPodsReader)
	if !ok {
		return nil, removedNotAvailable("This connection cannot list removed Pods, so --since was not answered.")
	}
	list, err := lister.RemovedPods(ctx, since)
	if err != nil {
		return nil, removedNotAvailable("The collector did not return removed Pods, so --since was not answered. It may be older than this command.")
	}
	inputs := make([]triage.RemovedPodInput, len(list.Pods))
	for index, removed := range list.Pods {
		inputs[index] = triage.RemovedPodInput{RemovedAt: removed.RemovedAt, LastSeenAt: removed.LastSeenAt, Pod: removed.Snapshot}
	}
	return triage.BuildRemoved(inputs, list.NotListed, since, opts), nil
}

// triageSource is what the document says about where its evidence came from.
type triageSource struct {
	source       output.Source
	scope        output.Scope
	coverage     output.Coverage
	explanations bool
	// clock is the moment the evidence is judged at: the read, or the
	// capture's time for --from.
	clock    time.Time
	warnings []output.Warning
}

// composeTriage turns a ranking into the finished document. Text output is
// printed from the unfitted document, as it always was.
func composeTriage(flags triageFlags, result triage.Result, from triageSource) (triageOutcome, *triageFailure) {
	doc := output.New(triage.Kind, time.Now(), from.source, from.scope, &result.Report)
	doc.Coverage = from.coverage
	if doc.Coverage.Completeness != output.CompletenessComplete && from.source != output.SourceReplay {
		result.Report.NextCommands = coverageCommands(flags, from.source)
	}
	base := append([]output.Warning{}, from.warnings...)
	if flags.since > 0 && result.Report.Removed == nil && !slices.ContainsFunc(base, func(w output.Warning) bool { return w.Code == "removed-pods-not-available" }) {
		base = append(base, *removedNotAvailable("Removed Pods are kept by the collector, so --since was not answered from this evidence."))
	}
	if flags.selector != "" {
		base = append(base, output.Warning{Code: "label-selector-client-side",
			Message: "Labels are matched after the read; a Pod with more than 64 labels may not match."})
	}
	if flags.detail == "full" && !from.explanations {
		base = append(base, output.Warning{Code: "detail-not-available",
			Message: "Restricted evidence has no explanation document; findings are shown in summary."})
	}
	compose := func(r triage.Result) output.Document {
		d := doc
		d.Data, d.Truncation, d.Warnings = &r.Report, r.Truncation, append(append([]output.Warning{}, base...), r.HiddenValueWarnings()...)
		return d
	}
	if flags.output == "text" {
		return triageOutcome{document: compose(result), report: result.Report, clock: from.clock}, nil
	}
	switch {
	case flags.detail == "full" && from.explanations:
		for index := range result.Report.Findings {
			result.Report.Findings[index].Explanation = podExplanationDocumentAt(result.Report.Findings[index].Pod(), from.clock)
		}
	case !flags.limitSet:
		// The budget is for the default limit and detail (ADR 0034, section 6);
		// a caller who sets --limit has asked for that many. The glossary
		// counts towards it. A glossary error stops the trimming and is
		// reported by the call below.
		result.FitWithin(func(r triage.Result) bool {
			fitted, err := withGlossary(compose(r), flags.detail)
			return err != nil || output.Fits(fitted)
		})
	}
	final, err := withGlossary(compose(result), flags.detail)
	if err != nil {
		return failTriage(from.scope, err, nil)
	}
	return triageOutcome{document: final, report: result.Report, clock: from.clock}, nil
}

// withGlossary adds, for full detail, the meaning of each number the document
// carries (issue 456).
func withGlossary(doc output.Document, detail string) (output.Document, error) {
	if detail != "full" {
		return doc, nil
	}
	definitions, err := glossary.For(doc.Data)
	doc.Glossary = definitions
	return doc, err
}
