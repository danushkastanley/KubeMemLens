package aggregate

import (
	"cmp"
	"slices"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// WithNotRunning returns pods with each not-running container attached to its
// measured Pod, and one Pod with no measured container for each other Pod
// (ADR 0037). A measured Pod's memory and resources are left as they are, so
// its container-sum limit still leaves out a container that is not running;
// the restarts and last termination of its not-running containers are added
// to its context, as a measured container's are. The input is not modified.
func WithNotRunning(pods []api.PodSnapshot, entries []api.NotRunningContainer) []api.PodSnapshot {
	attached, unmeasured := groupNotRunning(pods, entries)
	items := slices.Clone(pods)
	for index, list := range attached {
		items[index].NotRunning = list
		for _, entry := range list {
			addRestartContext(&items[index].Context, entry.Context)
		}
	}
	return sortPods(append(items, unmeasured...))
}

// addDisruptionContext gives the Pod the first eviction or disruption one of
// its containers reports. It is a fact about the Pod, the same on each.
func addDisruptionContext(pod *api.PodContext, container api.ContainerContext) {
	if pod.Disruption.IsZero() {
		pod.Disruption = container.PodDisruption
	}
}

// addRestartContext adds a container's restarts and last termination to its
// Pod's context, as addContainerContext does, and nothing else.
func addRestartContext(pod *api.PodContext, container api.ContainerContext) {
	pod.RestartCount += container.RestartCount
	if container.LastTerminationKnown && (!pod.LastTerminationKnown || container.LastTerminationFinishedAt.After(pod.LastTerminationFinishedAt)) {
		pod.LastTerminationKnown = true
		pod.LastTerminationReason = container.LastTerminationReason
		pod.LastTerminationExitCode = container.LastTerminationExitCode
		pod.LastTerminationFinishedAt = container.LastTerminationFinishedAt
	}
}

// WithUnmeasuredPods returns summaries plus one Pod for each Pod with no
// measured container. A summary keeps no nested evidence, so a measured Pod's
// not-running containers are left out of it. The input is not modified.
func WithUnmeasuredPods(summaries []api.PodSnapshot, entries []api.NotRunningContainer) []api.PodSnapshot {
	_, unmeasured := groupNotRunning(summaries, entries)
	return sortPods(append(slices.Clone(summaries), unmeasured...))
}

// groupNotRunning splits entries into those of a Pod in pods, by index, and
// Pods built from the rest.
func groupNotRunning(pods []api.PodSnapshot, entries []api.NotRunningContainer) (map[int][]api.NotRunningContainer, []api.PodSnapshot) {
	measured := make(map[string]int, len(pods))
	for index, pod := range pods {
		measured[podKey(pod.Namespace, pod.PodUID, pod.PodName, pod.NodeName)] = index
	}
	attached := map[int][]api.NotRunningContainer{}
	byPod := map[string]*api.PodSnapshot{}
	order := []string{}
	for _, entry := range entries {
		if entry.Namespace == "" || entry.PodName == "" {
			continue
		}
		key := podKey(entry.Namespace, entry.PodUID, entry.PodName, entry.NodeName)
		if index, found := measured[key]; found {
			attached[index] = append(attached[index], entry)
			continue
		}
		pod := byPod[key]
		if pod == nil {
			pod = &api.PodSnapshot{Namespace: entry.Namespace, PodName: entry.PodName, PodUID: entry.PodUID, NodeName: entry.NodeName}
			byPod[key] = pod
			order = append(order, key)
		}
		pod.NotRunning = append(pod.NotRunning, entry)
	}
	for index := range attached {
		sortNotRunning(attached[index])
	}
	unmeasured := make([]api.PodSnapshot, 0, len(order))
	for _, key := range order {
		unmeasured = append(unmeasured, unmeasuredPod(*byPod[key]))
	}
	return attached, unmeasured
}

// unmeasuredPod fills in what the Pod's not-running containers say about it:
// its context and its own cgroup. Its memory stays empty: nothing was measured.
func unmeasuredPod(pod api.PodSnapshot) api.PodSnapshot {
	sortNotRunning(pod.NotRunning)
	for _, entry := range pod.NotRunning {
		addContainerContext(&pod.Context, entry.Context)
		pod.PodCgroup = model.KeepFirstPodCgroup(pod.PodCgroup, entry.PodCgroup)
		mergeEvidence(&pod.Freshness, &pod.Completeness, entry.Freshness, entry.Completeness)
		if entry.CapturedAt.After(pod.CapturedAt) {
			pod.CapturedAt = entry.CapturedAt
		}
	}
	return pod
}

func podKey(namespace, podUID, podName, nodeName string) string {
	return strings.Join([]string{namespace, podUID, podName, nodeName}, "\x00")
}

func sortNotRunning(items []api.NotRunningContainer) {
	slices.SortFunc(items, func(a, b api.NotRunningContainer) int {
		return cmp.Or(cmp.Compare(a.ContainerName, b.ContainerName), cmp.Compare(a.ContainerID, b.ContainerID))
	})
}

func sortPods(pods []api.PodSnapshot) []api.PodSnapshot {
	slices.SortStableFunc(pods, func(a, b api.PodSnapshot) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.PodName, b.PodName))
	})
	return pods
}
