package cli

import (
	"context"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/client"
	"github.com/danushkastanley/kube-memlens/internal/cost"
	"github.com/danushkastanley/kube-memlens/internal/mcpserver"
	"github.com/danushkastanley/kube-memlens/internal/output"
)

// recommend answers one memlens_recommend call with the document
// `recommend -o json` writes for the same target, in the ADR 0034 envelope.
// The command's --volumes and --profilers are not offered (ADR 0036,
// section 4, lists target kind, name and namespace only).
func (s *mcpSession) recommend(ctx context.Context, input mcpserver.RecommendInput) (any, bool) {
	ctx, cancel := context.WithTimeout(ctx, mcpCallTimeout)
	defer cancel()
	// The input names its target exactly as memlens_explain's does.
	target, contextName, err := s.explainTarget(mcpserver.ExplainInput(input))
	scope := output.Scope{Namespace: target.Namespace}
	if err != nil {
		return errorDocument(scope, err), true
	}
	scope.Target = &output.Target{Kind: target.Kind, Name: target.Name}
	opts, err := withReadScope(s.optionsFor(contextName), target.Namespace, false)
	if err != nil {
		return errorDocument(scope, output.InvalidArgument("%v", err)), true
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return errorDocument(scope, err), true
	}
	defer release()
	document, err := recommendationFor(ctx, opts, target, s.prices)
	if err != nil {
		return errorDocument(scope, err), true
	}
	return document, false
}

// recommendationFor reads one Pod or workload and returns its recommendation
// in the ADR 0034 envelope: the deep recommendation document, or the
// restricted report when deep evidence is not available to the caller.
// With prices it adds the cost section `recommend --prices` writes. A
// restricted report and a removed Pod have no request or peak to price, so
// they carry none; the tool does not fail for that, as the command does.
func recommendationFor(ctx context.Context, opts client.Options, target explanationTarget, prices *cost.Prices) (output.Document, error) {
	scope := output.Scope{Namespace: target.Namespace, Target: &output.Target{Kind: target.Kind, Name: target.Name}}
	if target.Kind == "Pod" {
		session, err := currentPodSession(ctx, opts, target.Name)
		if err != nil {
			return output.Document{}, err
		}
		if session.Plan.Mode == capability.Restricted {
			return restrictedDocument(ctx, session, target, capability.PodScope, scope, restrictedRecommend)
		}
		pod, removed, err := readPodOrRemoved(ctx, session.Reader, target.Namespace, target.Name)
		if err != nil {
			return output.Document{}, err
		}
		if removed != nil {
			document := removedPodRecommendation(target, *removed)
			return deepDocument(kindRecommendation, document.GeneratedAt, scope, document, []api.PodSnapshot{pod}), nil
		}
		document := podRecommendation(target, pod, time.Now().UTC())
		document.Cost = podCost(ctx, session.Reader, prices, []api.PodSnapshot{pod}, document.GeneratedAt)
		return deepDocument(kindRecommendation, document.GeneratedAt, scope, document, []api.PodSnapshot{pod}), nil
	}
	session, err := currentSession(ctx, opts)
	if err != nil {
		return output.Document{}, err
	}
	if session.Plan.Mode == capability.Restricted {
		return restrictedDocument(ctx, session, target, capability.WorkloadScope, scope, restrictedRecommend)
	}
	workload, err := findWorkload(ctx, session.Reader, target)
	if err != nil {
		return output.Document{}, err
	}
	document := workloadRecommendation(workload)
	document.Cost = podCost(ctx, session.Reader, prices, workload.Pods, document.GeneratedAt)
	return deepDocument(kindRecommendation, document.GeneratedAt, scope, document, workload.Pods), nil
}
