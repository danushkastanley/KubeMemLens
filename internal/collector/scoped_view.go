package collector

import (
	"time"

	"github.com/danushkastanley/kube-memlens/internal/aggregate"
	"github.com/danushkastanley/kube-memlens/internal/api"
)

// ReadScope is fixed by the authorised Kubernetes resource path. An empty
// namespace is a cluster-scoped view and must only be supplied after a
// cluster-scoped SubjectAccessReview has allowed the request.
type ReadScope struct {
	Namespace string
}

func (s *Store) ListContainersScoped(scope ReadScope, now time.Time, ttl time.Duration) []api.ContainerSnapshot {
	items := make([]api.ContainerSnapshot, 0)
	visitScopedShards(s.readShards(now, ttl), scope, func(container api.ContainerSnapshot) {
		items = append(items, container)
	})
	sortContainers(items)
	return items
}

// ListNotRunningScoped returns the not-running containers in scope, stamped
// with their node's freshness and completeness, in a stable order.
func (s *Store) ListNotRunningScoped(scope ReadScope, now time.Time, ttl time.Duration) []api.NotRunningContainer {
	items := make([]api.NotRunningContainer, 0)
	visitScopedNotRunning(s.readShards(now, ttl), scope, func(entry api.NotRunningContainer) {
		items = append(items, entry)
	})
	sortNotRunning(items)
	return items
}

// ListPodsWithNotRunning returns the Pods a schema 9 reader sees: measured
// Pods with their not-running containers, and Pods with no measured container.
// SnapshotView takes both out for an older reader.
func (s *Store) ListPodsWithNotRunning(now time.Time, ttl time.Duration) []api.PodSnapshot {
	return aggregate.WithNotRunning(s.ListPods(now, ttl), s.ListNotRunningScoped(ReadScope{}, now, ttl))
}

func (s *Store) ListPodsScoped(scope ReadScope, now time.Time, ttl time.Duration) []api.PodSnapshot {
	return aggregate.Pods(s.ListContainersScoped(scope, now, ttl))
}

func (s *Store) ListNamespacesScoped(scope ReadScope, now time.Time, ttl time.Duration) []api.NamespaceSnapshot {
	return aggregate.Namespaces(s.ListPodsScoped(scope, now, ttl))
}

func (s *Store) ListWorkloadsScoped(scope ReadScope, now time.Time, ttl time.Duration) []api.WorkloadSnapshot {
	return aggregate.Workloads(s.ListPodsScoped(scope, now, ttl))
}

func (s *Store) GetPod(namespace, name string, now time.Time, ttl time.Duration) (api.PodSnapshot, bool) {
	containers := s.ListContainersScoped(ReadScope{Namespace: namespace}, now, ttl)
	matching := make([]api.ContainerSnapshot, 0)
	for _, container := range containers {
		if container.PodName == name {
			matching = append(matching, container)
		}
	}

	pods := aggregate.Pods(matching)
	if len(pods) == 0 {
		return api.PodSnapshot{}, false
	}
	latest := pods[0]
	for _, pod := range pods[1:] {
		if pod.CapturedAt.After(latest.CapturedAt) ||
			(pod.CapturedAt.Equal(latest.CapturedAt) && pod.PodUID < latest.PodUID) {
			latest = pod
		}
	}
	return latest, true
}

func (s *Store) GetNode(name string, now time.Time, ttl time.Duration) (api.NodeSnapshotStatus, bool) {
	for _, node := range s.ListNodes(now, ttl) {
		if node.NodeName == name {
			return node, true
		}
	}
	return api.NodeSnapshotStatus{}, false
}
