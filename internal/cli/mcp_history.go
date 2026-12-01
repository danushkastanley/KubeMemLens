package cli

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/memoryhistory"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

const kindMemoryTrendReport = "MemoryTrendReport"

// history answers one memlens_history call. A Pod from the local source is
// answered from the history every collector keeps. A workload, a container or
// the prometheus source needs the optional trends adapter, and is answered
// with the report `history trends -o json` writes.
func (s *mcpSession) history(ctx context.Context, input mcpserver.HistoryInput) (any, bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	scope := output.Scope{Namespace: input.Namespace, Target: &output.Target{Kind: input.Kind, Name: input.Name}}
	contextName, err := s.contextFor(input.Context)
	if err != nil {
		return errorDocument(scope, err), true
	}
	if scope.Namespace, err = s.namespaceFor(contextName, input.Namespace, false); err != nil {
		return errorDocument(scope, err), true
	}
	opts, err := withReadScope(s.optionsFor(contextName), scope.Namespace, false)
	if err != nil {
		return errorDocument(scope, output.InvalidArgument("%v", err)), true
	}
	read := func(ctx context.Context) (output.Document, error) {
		return podHistoryFor(ctx, opts, scope.Namespace, input.Name, time.Duration(input.WindowMinutes)*time.Minute, scope)
	}
	if input.Kind != "pod" || input.Source == string(memoryhistory.Prometheus) {
		request, query, err := trendQuery(input, scope.Namespace)
		if err != nil {
			return errorDocument(scope, err), true
		}
		read = func(ctx context.Context) (output.Document, error) { return trendFor(ctx, opts, request, query, scope) }
	} else if !nextcommand.SafeNames(input.Name) {
		return errorDocument(scope, &toolRefusal{message: "The name is not a Pod name.", remedy: "Give the Pod's name as Kubernetes shows it, with no kind or namespace in front."}), true
	} else if input.Metric != "" && input.Metric != string(memoryhistory.Charge) {
		// The collector's history is charged memory with its composition. A
		// request for another metric must not be answered with this one.
		return errorDocument(scope, &toolRefusal{message: "The local source follows charged memory only.", remedy: "Leave metric out, or use the prometheus source for working-set or rss."}), true
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return errorDocument(scope, err), true
	}
	defer release()
	document, err := read(ctx)
	if err != nil {
		return errorDocument(scope, err), true
	}
	return document, false
}

// trendQuery turns a tool input into the request and query the command would
// build, with a step that keeps each series within the tool's bound.
func trendQuery(input mcpserver.HistoryInput, namespace string) (memoryhistory.Request, memoryhistory.Query, error) {
	source := input.Source
	if source == "" {
		source = string(memoryhistory.Local)
	}
	request, err := trendRequest(memoryhistory.Scope(input.Kind), namespace, input.Name)
	if err != nil {
		return request, memoryhistory.Query{}, &toolRefusal{message: "The name does not have the form its kind needs.",
			remedy: "Give a Pod's name; a container as pod/container; a workload as kind/name with a kind KubeMemLens follows, for example deployment/api."}
	}
	if request.Scope == memoryhistory.Container && source == string(memoryhistory.Local) {
		return request, memoryhistory.Query{}, &toolRefusal{message: "The local source does not follow one container.",
			remedy: "Follow the Pod, or use the prometheus source for a container."}
	}
	// The window is always sent, so that it and the step agree whatever the
	// parser's own default is.
	window := time.Duration(input.WindowMinutes) * time.Minute
	if window == 0 {
		window = toolHistoryWindow(memoryhistory.Source(source))
	}
	query, err := parseTrendWindow(source, input.Metric, window, historyStep(window), request.Scope)
	if err != nil {
		return request, query, &toolRefusal{message: "The kind, window, source and metric do not go together.",
			remedy: "The local source follows a Pod or workload by cgroup-charge; a container, working-set and rss need the prometheus source. Use a window of at most 1440 minutes."}
	}
	return request, query, nil
}

// toolHistoryWindow is the window the command uses when none is given.
func toolHistoryWindow(source memoryhistory.Source) time.Duration {
	if source == memoryhistory.Prometheus {
		return 24 * time.Hour
	}
	return 15 * time.Minute
}

// historyStep is the smallest whole-second step, of at least a minute, that
// keeps a window within the tool's points per series.
func historyStep(window time.Duration) time.Duration {
	intervals := time.Duration(mcpserver.MaxHistoryPoints - 1)
	step := (window + intervals - 1) / intervals
	step = (step + time.Second - 1) / time.Second * time.Second
	return max(step, memoryhistory.MinStep)
}

// trendFor reads the trend and returns it without the identifiers the report
// carries for other tools: an agent follows names, and UIDs and container IDs
// are node detail it has no use for (agent output threat model).
func trendFor(ctx context.Context, opts client.Options, request memoryhistory.Request, query memoryhistory.Query, scope output.Scope) (output.Document, error) {
	reader, _, err := client.NewSnapshotReader(ctx, opts)
	if err != nil {
		return output.Document{}, err
	}
	history, ok := reader.(client.MemoryHistoryReader)
	if !ok {
		return output.Document{}, &toolRefusal{code: output.CodeEvidenceUnavailable, message: "Memory history is not available through this connection.",
			remedy: "Check what the cluster offers with memlens_status."}
	}
	report, err := history.MemoryHistory(ctx, request, query)
	var readErr *client.ReadError
	fromServer := errors.As(err, &readErr)
	switch {
	case errors.Is(err, memoryhistory.ErrInvalid) && !fromServer:
		// The client refused the request before sending it. A response that
		// fails validation is a read error and is classified as one.
		return output.Document{}, &toolRefusal{message: "The history request is not valid.",
			remedy: "Check the kind, the name and the window. The local source follows Pods and workloads only."}
	case fromServer && readErr.StatusCode == http.StatusNotFound && !readErr.APINotInstalled:
		// The API answers 404 both for a target it cannot find and for a
		// namespace the optional trends adapter is not enabled for.
		return output.Document{}, &toolRefusal{code: output.CodeNotFound, message: "The target was not found, or memory trends are not enabled for it.",
			remedy: "Check the name. A workload, a container and the prometheus source need the memoryHistory adapter enabled for the namespace. A Pod's recent history needs nothing: ask with kind pod and the local source."}
	case fromServer && readErr.StatusCode == http.StatusRequestEntityTooLarge:
		return output.Document{}, &toolRefusal{code: output.CodeResponseTooLarge, message: "The history asked for exceeds what one query may read.",
			remedy: "Ask for a shorter window, or for one Pod in place of a workload."}
	case err != nil:
		return output.Document{}, err
	}
	withoutIdentifiers(&report)
	doc := output.New(kindMemoryTrendReport, time.Now(), output.SourceDeep, scope, report)
	doc.Coverage = trendCoverage(report)
	return doc, nil
}

func withoutIdentifiers(report *memoryhistory.Report) {
	clear := func(target *memoryhistory.Target) { target.PodUID, target.ContainerID, target.NodeUID = "", "", "" }
	report.Selection.UID, report.Selection.Revision = "", ""
	for index := range report.Selection.Targets {
		clear(&report.Selection.Targets[index])
	}
	for index := range report.Series {
		clear(&report.Series[index].Target)
	}
}

func trendCoverage(report memoryhistory.Report) output.Coverage {
	coverage := output.Coverage{Completeness: output.CompletenessComplete, Freshness: output.Unknown}
	if report.Completeness != memoryhistory.Complete {
		coverage.Completeness = output.CompletenessPartial
	}
	switch report.State {
	case memoryhistory.Fresh:
		coverage.Freshness = output.FreshnessFresh
	case memoryhistory.Stale:
		coverage.Freshness = output.FreshnessStale
	default:
		coverage.Completeness = output.Unknown
		coverage.Reasons = []string{"history-" + string(report.State)}
	}
	return coverage
}
