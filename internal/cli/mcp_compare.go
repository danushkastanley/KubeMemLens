package cli

import (
	"context"
	"errors"
	"net/http"

	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/memoryhistory"
	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/internal/replicabaseline"
)

// compare answers one memlens_compare call from the report `replicas pod|workload`
// reads, as the bounded view in mcp_compare_view.go.
func (s *mcpSession) compare(ctx context.Context, input mcpserver.CompareInput) (any, bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	// The input names its target exactly as memlens_explain's does.
	target, contextName, err := s.explainTarget(mcpserver.ExplainInput(input))
	scope := output.Scope{Namespace: target.Namespace}
	if err != nil {
		return errorDocument(scope, err), true
	}
	scope.Target = &output.Target{Kind: target.Kind, Name: target.Name}
	request, err := trendRequest(memoryhistory.Scope(input.Kind), target.Namespace, input.Name)
	if err != nil {
		return errorDocument(scope, &toolRefusal{message: "The name does not have the form its kind needs.",
			remedy: "Give a Pod's name, or a workload as kind/name with a kind KubeMemLens follows, for example deployment/api."}), true
	}
	opts, err := withReadScope(s.optionsFor(contextName), target.Namespace, false)
	if err != nil {
		return errorDocument(scope, output.InvalidArgument("%v", err)), true
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return errorDocument(scope, err), true
	}
	defer release()
	document, err := comparisonFor(ctx, opts, request, scope)
	if err != nil {
		return errorDocument(scope, err), true
	}
	return document, false
}

// comparisonFor reads the replica baseline the collector computes and
// returns the agent's view of it.
func comparisonFor(ctx context.Context, opts client.Options, request memoryhistory.Request, scope output.Scope) (output.Document, error) {
	reader, _, err := client.NewSnapshotReader(ctx, opts)
	if err != nil {
		return output.Document{}, err
	}
	replicas, ok := reader.(client.ReplicaReader)
	if !ok {
		return output.Document{}, &toolRefusal{code: output.CodeEvidenceUnavailable, message: "Replica comparisons are not available through this connection.",
			remedy: "Check what the cluster offers with memlens_status. memlens_explain on the workload lists its largest replicas."}
	}
	report, err := replicas.ReplicaBaseline(ctx, request)
	var readErr *client.ReadError
	fromServer := errors.As(err, &readErr)
	switch {
	case errors.Is(err, replicabaseline.ErrInvalid) && !fromServer:
		return output.Document{}, &toolRefusal{message: "The comparison request is not valid.", remedy: "Check the kind and the name."}
	case fromServer && readErr.StatusCode == http.StatusNotFound && !readErr.APINotInstalled:
		// The collector answers 404 both for a target it cannot find and for
		// a namespace replica comparisons are not enabled for.
		return output.Document{}, &toolRefusal{code: output.CodeNotFound, message: "The target was not found, or replica comparisons are not enabled for its namespace.",
			remedy: "Check the name. Replica comparisons need replicaBaselines enabled for the namespace in the chart. Without them, memlens_explain on the workload lists its largest replicas."}
	case err != nil:
		return output.Document{}, err
	}
	return comparisonDocument(report, request, scope), nil
}
