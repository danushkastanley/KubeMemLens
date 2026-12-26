package client

import (
	"context"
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
	// A collector from before removed records ignores the parameter and
	// answers with the current Pod, if one has appeared since the caller's
	// own read. That is not removed evidence.
	if removed.Kind != removedPodKind || removed.RemovedAt.IsZero() {
		return RemovedPod{}, &ReadError{Kind: ReadErrorNotFound, Operation: "get removed Pod"}
	}
	return RemovedPod{RemovedAt: removed.RemovedAt, LastSeenAt: removed.LastSeenAt, Snapshot: removed.Snapshot}, nil
}
