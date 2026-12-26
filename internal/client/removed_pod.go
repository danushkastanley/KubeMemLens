package client

import (
	"context"
	"net/url"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// RemovedPod is the last known state of a Pod that no node reports any more.
type RemovedPod struct {
	RemovedAt  time.Time
	LastSeenAt time.Time
	Snapshot   api.PodSnapshot
}

// RemovedPodReader is implemented by connections that can ask the collector
// for a removed Pod. A not-found error means there is no such evidence, either
// because none is held or because the collector does not keep any.
type RemovedPodReader interface {
	RemovedPod(ctx context.Context, namespace, podName string) (RemovedPod, error)
}

const removedPodKind = "RemovedPodMemory"

func (c *KubernetesAPIClient) RemovedPod(ctx context.Context, namespace, podName string) (RemovedPod, error) {
	path, err := c.namespacedObjectPath(namespace, "pods", podName)
	if err != nil {
		return RemovedPod{}, err
	}
	var removed api.RemovedPodMemory
	if err := c.get(ctx, "get removed Pod", path+"?removed=true", &removed); err != nil {
		return RemovedPod{}, err
	}
	return removedPodFrom(removed)
}

// removedPodFrom accepts only a removed record. A collector from before
// removed records ignores the request's parameter and may answer with the
// current Pod, if one has appeared since the caller's own read. That is not
// removed evidence.
func removedPodFrom(removed api.RemovedPodMemory) (RemovedPod, error) {
	if removed.Kind != removedPodKind || removed.RemovedAt.IsZero() {
		return RemovedPod{}, &ReadError{Kind: ReadErrorNotFound, Operation: "get removed Pod"}
	}
	return RemovedPod{RemovedAt: removed.RemovedAt, LastSeenAt: removed.LastSeenAt, Snapshot: removed.Snapshot}, nil
}

// removedPodFromCollector reads a removed Pod from the collector's own API,
// which the direct and service-proxy connections use. A collector from before
// the route answers 404, which the caller reads as no evidence.
func removedPodFromCollector(ctx context.Context, get func(context.Context, string, any) error, scope ReadScope, namespace, podName string) (RemovedPod, error) {
	if !scope.allowsNamespace(namespace) {
		return RemovedPod{}, &ReadError{Kind: ReadErrorForbidden, Operation: "get removed Pod"}
	}
	var removed api.RemovedPodMemory
	path := "/api/v1/removed/pods/" + url.PathEscape(namespace) + "/" + url.PathEscape(podName)
	if err := get(ctx, path, &removed); err != nil {
		return RemovedPod{}, err
	}
	// The scope is the client's own on these connections, so the answer is
	// held to the namespace that was asked for.
	if removed.Snapshot.Namespace != namespace || removed.Snapshot.PodName != podName {
		return RemovedPod{}, &ReadError{Kind: ReadErrorNotFound, Operation: "get removed Pod"}
	}
	return removedPodFrom(removed)
}

func (c *CollectorClient) RemovedPod(ctx context.Context, namespace, podName string) (RemovedPod, error) {
	return removedPodFromCollector(ctx, c.get, c.scope, namespace, podName)
}

func (c *KubeProxyCollectorClient) RemovedPod(ctx context.Context, namespace, podName string) (RemovedPod, error) {
	return removedPodFromCollector(ctx, c.getJSON, c.scope, namespace, podName)
}

// RemovedPodList is the removed Pods of a scope whose last recorded state was
// an OOM kill or an eviction, newest removal first.
type RemovedPodList struct {
	Pods []RemovedPod
	// NotListed counts the matching Pods the collector left out of the list.
	NotListed int
}

// RemovedPodsReader is implemented by connections that can list the removed
// Pods of their read scope. A not-found error means the collector does not
// serve the list.
type RemovedPodsReader interface {
	RemovedPods(ctx context.Context, since time.Duration) (RemovedPodList, error)
}

const removedPodListKind = "RemovedPodMemoryList"

func (c *KubernetesAPIClient) RemovedPods(ctx context.Context, since time.Duration) (RemovedPodList, error) {
	path, err := c.scope.resourcePath("pods")
	if err != nil {
		return RemovedPodList{}, err
	}
	var list api.RemovedPodMemoryList
	query := url.Values{"removed": {"true"}, "since": {since.String()}}
	if err := c.get(ctx, "list removed Pods", path+"?"+query.Encode(), &list); err != nil {
		return RemovedPodList{}, err
	}
	// A collector from before this read ignores the parameter and answers
	// with the current Pods. Those are not removed evidence.
	if list.Kind != removedPodListKind {
		return RemovedPodList{}, &ReadError{Kind: ReadErrorNotFound, Operation: "list removed Pods"}
	}
	result := RemovedPodList{NotListed: list.NotListed, Pods: make([]RemovedPod, 0, len(list.Items))}
	for _, item := range list.Items {
		if item.RemovedAt.IsZero() {
			continue
		}
		result.Pods = append(result.Pods, RemovedPod{RemovedAt: item.RemovedAt, LastSeenAt: item.LastSeenAt, Snapshot: item.Snapshot})
	}
	return result, nil
}
