package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/glossary"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// triageStaleAfter matches the collector's two-minute snapshot age limit.
const triageStaleAfter = 2 * time.Minute

type triageFlags struct {
	namespace, node, workload, selector  string
	minSeverity, groupBy, detail, output string
	from                                 string
	allNamespaces                        bool
	limit                                int
}

func newTriageCommand(collectorOptions collectorOptionsProvider) *cobra.Command {
	var flags triageFlags
	cmd := &cobra.Command{
		Use:   "triage",
		Short: "Rank memory findings across a namespace, Node, workload or the cluster",
		Long: "Rank memory findings from one read of the authorised scope. Each finding is the diagnosis explain gives " +
			"for that Pod; healthy Pods and memory composition are counted, not listed. Without deep access it uses restricted " +
			"evidence: recent OOM kills, Node memory pressure and working set near a container's limit.",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &output.ExitError{Code: output.ExitUsage, Err: output.InvalidArgument("triage takes no arguments; use -n, -A, --node, --workload or -l")}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error { return runTriage(cmd, collectorOptions, flags) },
	}
	cmd.Flags().StringVarP(&flags.namespace, "namespace", "n", "default", "namespace to triage when --all-namespaces is not set")
	cmd.Flags().BoolVarP(&flags.allNamespaces, "all-namespaces", "A", false, "triage every namespace you can read")
	cmd.Flags().StringVar(&flags.node, "node", "", "only Pods on this Node")
	cmd.Flags().StringVar(&flags.workload, "workload", "", "only Pods of this workload, written as <kind>/<name>")
	cmd.Flags().StringVarP(&flags.selector, "selector", "l", "", "only Pods matching this label selector")
	cmd.Flags().StringVar(&flags.minSeverity, "min-severity", string(explain.SeverityMedium), "lowest severity to list: critical, high, medium or info")
	cmd.Flags().StringVar(&flags.groupBy, "group-by", string(triage.GroupByWorkload), "workload groups replicas that share a diagnosis; pod lists every Pod")
	cmd.Flags().IntVar(&flags.limit, "limit", triage.DefaultLimit, "most findings to list (1-1000); without it, JSON and YAML stay under 32 KiB")
	cmd.Flags().StringVar(&flags.detail, "detail", "summary", "summary, or full to add each finding's explanation document to JSON or YAML")
	cmd.Flags().StringVarP(&flags.output, "output", "o", "text", "output format: text, json or yaml")
	cmd.Flags().StringVar(&flags.from, "from", "", "triage a deep or restricted incident capture instead of the cluster; every namespace unless -n is given")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &output.ExitError{Code: output.ExitUsage, Err: err}
	})
	return cmd
}

func runTriage(cmd *cobra.Command, collectorOptions collectorOptionsProvider, flags triageFlags) error {
	scope := flags.scope()
	opts, err := flags.triageOptions()
	if err != nil {
		return flags.fail(cmd, scope, err, nil)
	}
	if flags.from != "" {
		return runTriageFromCapture(cmd, flags, opts, scope)
	}
	clientOpts, err := withReadScope(collectorOptions(), flags.namespace, flags.allNamespaces)
	if err != nil {
		return flags.fail(cmd, scope, output.InvalidArgument("%v", err), nil)
	}
	if clientOpts, err = clientOpts.WithDefaults(); err != nil {
		return flags.fail(cmd, scope, output.InvalidArgument("%v", err), nil)
	}
	if clientOpts.EvidenceMode == capability.Restricted {
		return runRestrictedTriage(cmd, flags, opts, scope, clientOpts)
	}
	// The full Pod read is the only read: it is also what proves the caller
	// can read the scope, so no discovery read comes first. In auto mode a
	// caller without deep access, or a cluster without the API, falls back to
	// restricted evidence as discovery would (ADR 0035, section 2).
	reader, description, err := client.NewSnapshotReader(cmd.Context(), clientOpts)
	var pods []api.PodSnapshot
	if err == nil {
		pods, err = reader.Pods(cmd.Context())
	}
	if err != nil {
		if clientOpts.EvidenceMode == capability.Auto && deepFallbackAllowed(err) {
			return runRestrictedTriage(cmd, flags, opts, scope, clientOpts, output.Warning{Code: "deep-evidence-not-available",
				Message: "Deep evidence could not be read in this scope, so restricted evidence was used."})
		}
		return flags.fail(cmd, scope, err, collectorUnavailableError(clientOpts, description, err))
	}
	now := time.Now().UTC()
	opts.Commands = triage.CommandsDeep
	result := triage.Build(pods, opts, now)
	coverage := triageCoverage(cmd.Context(), reader, flags.allNamespaces, result.Report.Summary)
	return emitTriage(cmd, flags, result, triageSource{source: output.SourceDeep, scope: scope, coverage: coverage, explanations: true, clock: now})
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

func emitTriage(cmd *cobra.Command, flags triageFlags, result triage.Result, from triageSource) error {
	doc := output.New(triage.Kind, time.Now(), from.source, from.scope, &result.Report)
	doc.Coverage = from.coverage
	if doc.Coverage.Completeness != output.CompletenessComplete && from.source != output.SourceReplay {
		result.Report.NextCommands = coverageCommands(flags, from.source)
	}
	base := append([]output.Warning{}, from.warnings...)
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
		return printTriage(cmd.OutOrStdout(), compose(result), result.Report, from.clock)
	}
	switch {
	case flags.detail == "full" && from.explanations:
		for index := range result.Report.Findings {
			result.Report.Findings[index].Explanation = podExplanationDocumentAt(result.Report.Findings[index].Pod(), from.clock)
		}
	case !cmd.Flags().Changed("limit"):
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
		return flags.fail(cmd, from.scope, err, nil)
	}
	return output.Write(cmd.OutOrStdout(), flags.output, final)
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

func (f triageFlags) scope() output.Scope {
	scope := output.Scope{Namespace: f.namespace, AllNamespaces: f.allNamespaces, Node: f.node, Selector: f.selector}
	if f.allNamespaces {
		scope.Namespace = ""
	}
	if kind, name, ok := strings.Cut(f.workload, "/"); ok {
		scope.Target = &output.Target{Kind: kind, Name: name}
	}
	return scope
}

func (f triageFlags) triageOptions() (triage.Options, error) {
	opts := triage.Options{Namespace: f.namespace, AllNamespaces: f.allNamespaces, Node: f.node, SelectorText: f.selector,
		MinSeverity: explain.Severity(f.minSeverity), GroupBy: triage.GroupBy(f.groupBy), Limit: f.limit, StaleAfter: triageStaleAfter}
	switch {
	case f.output != "text" && f.output != "json" && f.output != "yaml":
		return opts, output.InvalidArgument("invalid output %q, want text, json or yaml", f.output)
	case f.detail != "summary" && f.detail != "full":
		return opts, output.InvalidArgument("invalid --detail %q, want summary or full", f.detail)
	case f.detail == "full" && f.output == "text":
		return opts, output.InvalidArgument("--detail full adds explanation documents to JSON or YAML; use -o json or -o yaml")
	case f.limit < 1 || f.limit > 1000:
		return opts, output.InvalidArgument("--limit must be between 1 and 1000, got %d", f.limit)
	case opts.GroupBy != triage.GroupByWorkload && opts.GroupBy != triage.GroupByPod:
		return opts, output.InvalidArgument("invalid --group-by %q, want workload or pod", f.groupBy)
	case f.allNamespaces && f.workload != "":
		return opts, output.InvalidArgument("--workload needs a namespace; use -n instead of -A")
	}
	switch opts.MinSeverity {
	case explain.SeverityCritical, explain.SeverityHigh, explain.SeverityMedium, explain.SeverityInfo:
	default:
		return opts, output.InvalidArgument("invalid --min-severity %q, want critical, high, medium or info", f.minSeverity)
	}
	if f.workload != "" {
		kind, name, ok := strings.Cut(f.workload, "/")
		if !ok || kind == "" || name == "" || strings.Contains(name, "/") {
			return opts, output.InvalidArgument("--workload must be written as <kind>/<name>, for example deployment/api")
		}
		opts.Workload = &triage.Workload{Kind: kind, Name: name}
	}
	if f.selector != "" {
		selector, err := labels.Parse(f.selector)
		if err != nil {
			return opts, output.InvalidArgument("invalid label selector: %v", err)
		}
		opts.Selector = selector
	}
	return opts, nil
}

// deepFallbackAllowed follows discovery: restricted evidence is used when the
// caller is refused deep access or the deep source is absent, never when the
// credentials are rejected or the collector is down (capability.fallbackAllowed).
func deepFallbackAllowed(err error) bool {
	var readErr *client.ReadError
	if !errors.As(err, &readErr) {
		return false
	}
	return readErr.Kind == client.ReadErrorNotFound || readErr.Kind == client.ReadErrorForbidden && readErr.StatusCode != 401
}

// coverageCommands points to the command that explains coverage and that the
// caller can run: doctor reads deep evidence at cluster scope, status reads
// the namespace, and restricted callers need status in restricted mode.
func coverageCommands(f triageFlags, source output.Source) []string {
	if source == output.SourceRestricted {
		if f.allNamespaces {
			return []string{"kubectl memlens status --mode=restricted"}
		}
		if nextcommand.SafeNames(f.namespace) {
			return []string{"kubectl memlens status --mode=restricted -n " + f.namespace}
		}
		return []string{}
	}
	if f.allNamespaces {
		return []string{"kubectl memlens doctor"}
	}
	if nextcommand.SafeNames(f.namespace) {
		return []string{"kubectl memlens status -n " + f.namespace}
	}
	return []string{}
}

// fail writes the Error document in JSON or YAML mode and returns the exit
// status for the error. shown is the message for stderr, when the client's
// wording is more helpful than cause's. An interrupt writes nothing.
func (f triageFlags) fail(cmd *cobra.Command, scope output.Scope, cause, shown error) error {
	if shown == nil {
		shown = cause
	}
	if cmd.Context() != nil && cmd.Context().Err() != nil {
		return shown
	}
	data := output.Classify(cause)
	if f.output == "json" || f.output == "yaml" {
		_ = output.Write(cmd.OutOrStdout(), f.output, output.New(output.KindError, time.Now(), output.SourceDeep, scope, data))
	}
	return &output.ExitError{Code: output.ExitCode(data), Err: shown}
}

// triageCoverage reads the collector's own coverage when the caller may, and
// otherwise derives it from the Pods. No Pods observed is never complete: an
// empty namespace and an agent that stopped reporting look the same.
func triageCoverage(ctx context.Context, reader client.SnapshotReader, allNamespaces bool, summary triage.Summary) output.Coverage {
	if summary.PodsSeen == 0 {
		return output.Coverage{Completeness: output.Unknown, Freshness: output.Unknown, Reasons: []string{"no-pods-observed"}}
	}
	coverage := output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.FreshnessFresh}
	if allNamespaces {
		if store, err := reader.DebugStore(ctx); err == nil {
			coverage = collectorCoverage(store.Reliability)
		} else {
			coverage.Reasons = append(coverage.Reasons, "collector-status-not-read")
		}
	}
	return withPodCoverage(coverage, summary)
}

// withPodCoverage marks coverage partial or stale from the Pods themselves.
func withPodCoverage(coverage output.Coverage, summary triage.Summary) output.Coverage {
	if summary.PodsSeen == 0 {
		return output.Coverage{Completeness: output.Unknown, Freshness: output.Unknown, Reasons: []string{"no-pods-observed"}}
	}
	if summary.PodsStale > 0 {
		coverage.Freshness, coverage.Completeness = output.FreshnessStale, output.CompletenessPartial
		coverage.Reasons = append(coverage.Reasons, "pods-stale")
	}
	if summary.PodsPartial > 0 {
		coverage.Completeness = output.CompletenessPartial
		coverage.Reasons = append(coverage.Reasons, "pods-partial")
	}
	return coverage
}

func collectorCoverage(reliability api.CollectorReliability) output.Coverage {
	expected, reporting, stale := reliability.ExpectedNodes, reliability.FreshNodes, reliability.StaleNodes
	coverage := output.Coverage{Completeness: string(reliability.Completeness), Freshness: output.FreshnessFresh,
		NodesExpected: &expected, NodesReporting: &reporting, NodesStale: &stale}
	if coverage.Completeness == "" {
		coverage.Completeness = output.Unknown
	}
	if reliability.State != "" && reliability.State != api.CollectorReady {
		coverage.Reasons = append(coverage.Reasons, "collector-"+string(reliability.State))
	}
	if reliability.StaleNodes > 0 || reliability.State == api.CollectorStale {
		coverage.Freshness = output.FreshnessStale
		coverage.Reasons = append(coverage.Reasons, "nodes-stale")
	}
	if reliability.MissingNodes > 0 {
		coverage.Reasons = append(coverage.Reasons, "nodes-missing")
	}
	return coverage
}
