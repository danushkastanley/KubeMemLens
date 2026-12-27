package kube

import (
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/api"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// The mapper keeps a container's CPU request and limit from the Pod spec it
// already lists. One the spec does not set is not known.
func TestTheIndexKeepsEachContainersCPURequestAndLimit(t *testing.T) {
	pod := podWithStatuses("api", "uid-api", []corev1.ContainerStatus{
		{Name: "limited", ContainerID: "containerd://aaaaaaaaaaaaaaaa"}, {Name: "request-only", ContainerID: "containerd://bbbbbbbbbbbbbbbb"},
		{Name: "unset", ContainerID: "containerd://cccccccccccccccc"}})
	pod.Spec.Containers = []corev1.Container{
		{Name: "limited", Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m")},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1500m"), corev1.ResourceMemory: resource.MustParse("64Mi")}}},
		{Name: "request-only", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")}}},
		{Name: "unset", Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")}}},
	}
	idx := BuildPodIndexFromPods([]corev1.Pod{pod})
	for id, want := range map[string]api.CPUResources{
		"aaaaaaaaaaaaaaaa": {RequestKnown: true, RequestMillis: 50, LimitKnown: true, LimitMillis: 1500},
		"bbbbbbbbbbbbbbbb": {RequestKnown: true, RequestMillis: 2000},
		"cccccccccccccccc": {},
	} {
		ref, found := idx.ByContainerID[id]
		if !found || ref.Context.CPU != want {
			t.Errorf("%s: CPU resources %+v (found %t), want %+v", ref.ContainerName, ref.Context.CPU, found, want)
		}
		if err := ref.Context.CPU.Validate(); err != nil {
			t.Errorf("%s: %v", ref.ContainerName, err)
		}
	}
}
