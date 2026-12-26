package kube

import (
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/api"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type PodIndex struct {
	ByPodUID      map[string][]PodRef
	ByContainerID map[string]PodRef
	// EvictedWithoutID lists the containers of evicted Pods that Kubernetes
	// reports with no container ID. An evicted Pod's containers usually have
	// none, so without this list the Pod would not be reported at all
	// (ADR 0040).
	EvictedWithoutID []PodRef
	// PodUIDs maps every identity a Pod's cgroup path can carry to the Pod's
	// UID. It includes Pods that have no container ID yet, and a static Pod's
	// configuration hash, which names its cgroup in place of the UID.
	PodUIDs                  map[string]string
	NodeContext              api.NodeContext
	WorkloadContextAvailable bool
	WorkloadContextErrors    int
}

// staticPodHashAnnotation is set by the kubelet on static Pods. Their cgroup
// is named after this hash, not after the mirror Pod's UID.
const staticPodHashAnnotation = "kubernetes.io/config.hash"

func EmptyPodIndex() PodIndex {
	return PodIndex{
		ByPodUID:      map[string][]PodRef{},
		ByContainerID: map[string]PodRef{},
		PodUIDs:       map[string]string{},
	}
}

func NormalizeContainerID(raw string) string {
	value := strings.TrimSpace(raw)
	for _, prefix := range []string{"containerd://", "docker://", "cri-o://", "crio://"} {
		value = strings.TrimPrefix(value, prefix)
	}
	return strings.ToLower(value)
}

func BuildPodIndexFromPods(pods []corev1.Pod) PodIndex {
	idx := EmptyPodIndex()

	for _, pod := range pods {
		podUID := normalizePodUID(string(pod.UID))
		idx.PodUIDs[podUID] = podUID
		if hash := strings.TrimSpace(pod.Annotations[staticPodHashAnnotation]); hash != "" {
			idx.PodUIDs[normalizePodUID(hash)] = podUID
		}
		statuses := make([]corev1.ContainerStatus, 0,
			len(pod.Status.InitContainerStatuses)+
				len(pod.Status.ContainerStatuses)+
				len(pod.Status.EphemeralContainerStatuses),
		)
		statuses = append(statuses, pod.Status.InitContainerStatuses...)
		statuses = append(statuses, pod.Status.ContainerStatuses...)
		statuses = append(statuses, pod.Status.EphemeralContainerStatuses...)

		for _, status := range statuses {
			containerID := NormalizeContainerID(status.ContainerID)
			if containerID == "" && pod.Status.Reason != evictedReason {
				continue
			}

			context, reduced := snapshotContext(containerContext(pod, status), statuses)
			ref := PodRef{
				Namespace:      pod.Namespace,
				PodName:        pod.Name,
				PodUID:         normalizePodUID(string(pod.UID)),
				ContainerName:  status.Name,
				NodeName:       pod.Spec.NodeName,
				ContainerID:    containerID,
				Runtime:        ContainerRuntime(status.ContainerID),
				Running:        status.State.Running != nil,
				State:          containerState(status.State),
				Context:        context,
				ContextReduced: reduced,
			}
			if containerID == "" {
				idx.EvictedWithoutID = append(idx.EvictedWithoutID, ref)
				continue
			}
			idx.ByContainerID[containerID] = ref
			idx.ByPodUID[ref.PodUID] = append(idx.ByPodUID[ref.PodUID], ref)
		}
	}

	return idx
}

// containerState keeps the current state of a container that is waiting or
// has terminated. A reason the collector would refuse is dropped, as context
// text is.
func containerState(state corev1.ContainerState) api.ContainerState {
	switch {
	case state.Waiting != nil:
		return api.ContainerState{Kind: api.ContainerStateWaiting, Reason: boundedText(state.Waiting.Reason, maxContextKindBytes)}
	case state.Terminated != nil:
		return api.ContainerState{
			Kind:       api.ContainerStateTerminated,
			Reason:     boundedText(state.Terminated.Reason, maxContextKindBytes),
			ExitCode:   state.Terminated.ExitCode,
			FinishedAt: state.Terminated.FinishedAt.Time,
		}
	default:
		return api.ContainerState{}
	}
}

func containerContext(pod corev1.Pod, status corev1.ContainerStatus) api.ContainerContext {
	context := api.ContainerContext{
		Resources:        memoryResourceContext(pod, status),
		QoSClass:         string(pod.Status.QOSClass),
		RestartCount:     status.RestartCount,
		PodPhase:         string(pod.Status.Phase),
		PodCreatedAt:     pod.CreationTimestamp.Time,
		RuntimeClassName: runtimeClassName(pod),
		Labels:           copyLabels(pod.Labels),
		PodDisruption:    podDisruption(pod),
	}
	context.MemoryEmptyDirCount, context.MemoryEmptyDirLimited, context.MemoryEmptyDirLimitBytes = memoryEmptyDirContext(pod)
	if owner := controllerOwner(pod); owner != nil {
		context.OwnerKind = owner.Kind
		context.OwnerName = owner.Name
		if owner.Kind != "ReplicaSet" && owner.Kind != "Job" {
			context.WorkloadKind = owner.Kind
			context.WorkloadName = owner.Name
		}
	}
	if resources, ok := containerResources(pod, status.Name); ok {
		if request, exists := resources.Requests[corev1.ResourceMemory]; exists {
			context.MemoryRequestKnown = true
			context.MemoryRequestBytes = quantityBytes(request)
		}
		if limit, exists := resources.Limits[corev1.ResourceMemory]; exists {
			context.MemoryLimitKnown = true
			context.MemoryLimitBytes = quantityBytes(limit)
		}
		if request, exists := resources.Requests[corev1.ResourceCPU]; exists {
			context.CPU.RequestKnown, context.CPU.RequestMillis = true, max(request.MilliValue(), 0)
		}
		if limit, exists := resources.Limits[corev1.ResourceCPU]; exists {
			context.CPU.LimitKnown, context.CPU.LimitMillis = true, max(limit.MilliValue(), 0)
		}
	}
	if status.LastTerminationState.Terminated != nil {
		terminated := status.LastTerminationState.Terminated
		context.LastTerminationKnown = true
		context.LastTerminationReason = terminated.Reason
		context.LastTerminationExitCode = terminated.ExitCode
		context.LastTerminationFinishedAt = terminated.FinishedAt.Time
	}
	return context
}

func runtimeClassName(pod corev1.Pod) string {
	if pod.Spec.RuntimeClassName == nil {
		return ""
	}
	return strings.TrimSpace(*pod.Spec.RuntimeClassName)
}

func memoryEmptyDirContext(pod corev1.Pod) (count, limited int, limitBytes uint64) {
	for _, volume := range pod.Spec.Volumes {
		if volume.EmptyDir == nil || volume.EmptyDir.Medium != corev1.StorageMediumMemory {
			continue
		}
		count++
		if volume.EmptyDir.SizeLimit != nil {
			limited++
			limitBytes += quantityBytes(*volume.EmptyDir.SizeLimit)
		}
	}
	return count, limited, limitBytes
}

func copyLabels(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return nil
	}
	copy := make(map[string]string, len(labels))
	for key, value := range labels {
		copy[key] = value
	}
	return copy
}

func containerResources(pod corev1.Pod, name string) (corev1.ResourceRequirements, bool) {
	for _, container := range pod.Spec.InitContainers {
		if container.Name == name {
			return container.Resources, true
		}
	}
	for _, container := range pod.Spec.Containers {
		if container.Name == name {
			return container.Resources, true
		}
	}
	for _, container := range pod.Spec.EphemeralContainers {
		if container.Name == name {
			return container.Resources, true
		}
	}
	return corev1.ResourceRequirements{}, false
}

func controllerOwner(pod corev1.Pod) *metav1.OwnerReference {
	return preferredOwner(pod.OwnerReferences)
}

func preferredOwner(owners []metav1.OwnerReference) *metav1.OwnerReference {
	for i := range owners {
		if owners[i].Controller != nil && *owners[i].Controller {
			return &owners[i]
		}
	}
	if len(owners) > 0 {
		return &owners[0]
	}
	return nil
}

func quantityBytes(value resource.Quantity) uint64 {
	bytes := value.Value()
	if bytes <= 0 {
		return 0
	}
	return uint64(bytes)
}

func ContainerRuntime(raw string) string {
	value := strings.TrimSpace(raw)
	for _, item := range []struct {
		prefix  string
		runtime string
	}{
		{prefix: "containerd://", runtime: "containerd"},
		{prefix: "docker://", runtime: "docker"},
		{prefix: "cri-o://", runtime: "cri-o"},
		{prefix: "crio://", runtime: "cri-o"},
	} {
		if strings.HasPrefix(value, item.prefix) {
			return item.runtime
		}
	}
	return "unknown"
}

// Lookup maps a cgroup's container ID to its container. There is no fallback
// by Pod UID: the cgroup walker only reports cgroups that carry a container ID.
func (idx PodIndex) Lookup(containerID string) (PodRef, bool) {
	normalizedID := NormalizeContainerID(containerID)
	if normalizedID != "" {
		if ref, ok := idx.ByContainerID[normalizedID]; ok {
			return ref, true
		}

		if ref, ok := idx.lookupByPrefix(normalizedID); ok {
			return ref, true
		}
	}

	return PodRef{}, false
}

func normalizePodUID(value string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(value), "_", "-"))
}

func (idx PodIndex) lookupByPrefix(containerID string) (PodRef, bool) {
	if len(containerID) < 12 {
		return PodRef{}, false
	}

	var match PodRef
	matches := 0
	for knownID, ref := range idx.ByContainerID {
		if len(knownID) < 12 {
			continue
		}
		if strings.HasPrefix(knownID, containerID) || strings.HasPrefix(containerID, knownID) {
			match = ref
			matches++
			if matches > 1 {
				return PodRef{}, false
			}
		}
	}

	if matches == 1 {
		return match, true
	}
	return PodRef{}, false
}
