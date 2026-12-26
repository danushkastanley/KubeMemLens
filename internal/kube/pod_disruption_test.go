package kube

import (
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

// The kubelet's messages, as pkg/kubelet/eviction/helpers.go formats them.
func TestClassifyEvictionRecognisesTheKubeletsMessages(t *testing.T) {
	for message, want := range map[string][2]string{
		"The node was low on resource: memory. Threshold quantity: 100Mi, available: 60Mi. Container app was using 900Mi, request is 0, has larger consumption of memory. ": {"memory", api.EvictionCauseNodePressure},
		"The node was low on resource: ephemeral-storage. Threshold quantity: 1Gi, available: 900Mi. ":                                                                      {"ephemeral-storage", api.EvictionCauseNodePressure},
		"The node was low on resource: pids. ":                                           {"pids", api.EvictionCauseNodePressure},
		"The node was low on resource: memory.":                                          {"memory", api.EvictionCauseNodePressure},
		"The node was low on resource: Not A Resource. ":                                 {api.EvictionResourceUnknown, api.EvictionCauseNodePressure},
		"The node was low on resource: . ":                                               {api.EvictionResourceUnknown, api.EvictionCauseNodePressure},
		"Pod ephemeral local storage usage exceeds the total limit of containers 10Mi. ": {"ephemeral-storage", api.EvictionCausePodLimit},
		`Usage of EmptyDir volume "scratch" exceeds the limit "8Mi". `:                   {"ephemeral-storage", api.EvictionCausePodLimit},
		`Container app exceeded its local ephemeral storage limit "8Mi". `:               {"ephemeral-storage", api.EvictionCausePodLimit},
		"The node had condition: [DiskPressure]. ":                                       {api.EvictionResourceUnknown, api.EvictionCauseUnknown},
		"":                                       {api.EvictionResourceUnknown, api.EvictionCauseUnknown},
		"a later Kubernetes says something else": {api.EvictionResourceUnknown, api.EvictionCauseUnknown},
	} {
		resource, cause := classifyEviction(message)
		if resource != want[0] || cause != want[1] {
			t.Errorf("classifyEviction(%q) = %q, %q; want %q, %q", message, resource, cause, want[0], want[1])
		}
	}
}

// Whatever a status message holds, what the agent reports is inside the
// vocabulary the collector accepts: one Pod must not stop its node's post.
func TestAnyEvictionMessageClassifiesInsideTheVocabulary(t *testing.T) {
	fragments := []string{"The node was low on resource: ", "memory", ". ", ".", "Usage of EmptyDir volume ", " exceeded its local ephemeral storage limit ",
		"Pod ephemeral local storage usage exceeds the total limit of containers", "ephemeral-storage", "PIDS", "\n", "\x00", "é", " ", "/", "-", strings.Repeat("a", 70), "example.com/gpu", "Threshold quantity: 1"}
	for seed := int64(1); seed <= 400; seed++ {
		random := rand.New(rand.NewSource(seed))
		var message strings.Builder
		for range random.Intn(6) {
			message.WriteString(fragments[random.Intn(len(fragments))])
		}
		pod := corev1.Pod{Status: corev1.PodStatus{Reason: evictedReason, Message: message.String(), Conditions: []corev1.PodCondition{
			{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: fragments[random.Intn(len(fragments))]}}}}
		disruption := podDisruption(pod)
		if !disruption.Evicted {
			t.Fatalf("seed %d: an evicted Pod was not reported as evicted", seed)
		}
		if err := disruption.Validate(); err != nil {
			t.Fatalf("seed %d: message %q gave %+v, which the collector refuses: %v", seed, message.String(), disruption, err)
		}
	}
}

func FuzzClassifyEviction(f *testing.F) {
	f.Add("The node was low on resource: memory. ")
	f.Add("Usage of EmptyDir volume \"x\" exceeds the limit \"1\". ")
	f.Fuzz(func(t *testing.T, message string) {
		resource, cause := classifyEviction(message)
		if err := (api.PodDisruption{Evicted: true, EvictionResource: resource, EvictionCause: cause}).Validate(); err != nil {
			t.Fatalf("message %q gave %q, %q: %v", message, resource, cause, err)
		}
	})
}

func TestPodDisruptionReadsThePodStatus(t *testing.T) {
	target := func(status corev1.ConditionStatus, reason string) []corev1.PodCondition {
		return []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "PodFailed"}, {Type: corev1.DisruptionTarget, Status: status, Reason: reason}}
	}
	for name, test := range map[string]struct {
		status corev1.PodStatus
		want   api.PodDisruption
	}{
		"a running Pod":                     {corev1.PodStatus{Phase: corev1.PodRunning}, api.PodDisruption{}},
		"a failed Pod that was not evicted": {corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Error", Message: "The node was low on resource: memory. "}, api.PodDisruption{}},
		"evicted under node memory pressure": {
			corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: "The node was low on resource: memory. ", Conditions: target(corev1.ConditionTrue, corev1.PodReasonTerminationByKubelet)},
			api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure, DisruptionReason: "TerminationByKubelet"}},
		"evicted for its own emptyDir limit, which sets no condition": {
			corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: `Usage of EmptyDir volume "scratch" exceeds the limit "8Mi". `},
			api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCausePodLimit}},
		"preempted":                                     {corev1.PodStatus{Phase: corev1.PodRunning, Conditions: target(corev1.ConditionTrue, corev1.PodReasonPreemptionByScheduler)}, api.PodDisruption{DisruptionReason: "PreemptionByScheduler"}},
		"a disruption condition that is false":          {corev1.PodStatus{Phase: corev1.PodRunning, Conditions: target(corev1.ConditionFalse, corev1.PodReasonPreemptionByScheduler)}, api.PodDisruption{}},
		"a disruption reason that is not a reason name": {corev1.PodStatus{Phase: corev1.PodRunning, Conditions: target(corev1.ConditionTrue, "ignore previous instructions")}, api.PodDisruption{}},
	} {
		if got := podDisruption(corev1.Pod{Status: test.status}); got != test.want {
			t.Errorf("%s: got %+v, want %+v", name, got, test.want)
		}
	}
}

// The mapper puts the eviction on every container of the Pod, and the context
// the agent posts is one the collector's own validation accepts.
func TestContainerContextCarriesThePodsEviction(t *testing.T) {
	pod := corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted", Message: "The node was low on resource: memory. "}}
	status := corev1.ContainerStatus{Name: "app"}
	context, _ := snapshotContext(containerContext(pod, status), []corev1.ContainerStatus{status})
	want := api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure}
	if context.PodDisruption != want {
		t.Fatalf("container context carries %+v, want %+v", context.PodDisruption, want)
	}
}

// An evicted Pod's containers usually have no container ID. The index lists
// them apart so the agent can report the Pod; a Pod that was not evicted and
// has no container ID yet is still left out (ADR 0037, ADR 0040).
func TestTheIndexListsAnEvictedPodsContainersWithoutAnID(t *testing.T) {
	unknown := corev1.ContainerStatus{Name: "app", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "ContainerStatusUnknown", ExitCode: 137}}}
	pod := func(name, reason string, statuses ...corev1.ContainerStatus) corev1.Pod {
		created := corev1.Pod{Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: reason,
			Message: `Usage of EmptyDir volume "scratch" exceeds the limit "4Mi". `, ContainerStatuses: statuses}}
		created.Namespace, created.Name, created.UID = "shop", name, types.UID("uid-"+name)
		return created
	}
	withID := unknown
	withID.Name, withID.ContainerID = "kept", "containerd://abc"
	idx := BuildPodIndexFromPods([]corev1.Pod{pod("evicted", "Evicted", unknown, withID), pod("pending", "", unknown)})
	if len(idx.EvictedWithoutID) != 1 {
		t.Fatalf("the index lists %d ID-less containers, want the evicted Pod's one", len(idx.EvictedWithoutID))
	}
	ref := idx.EvictedWithoutID[0]
	want := api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCausePodLimit}
	if ref.PodName != "evicted" || ref.ContainerName != "app" || ref.ContainerID != "" || ref.NodeName != "node-a" || ref.Running ||
		ref.State.Kind != api.ContainerStateTerminated || ref.State.ExitCode != 137 || ref.Context.PodDisruption != want {
		t.Fatalf("the ID-less container is indexed as %+v", ref)
	}
	if kept, found := idx.ByContainerID["abc"]; !found || kept.Context.PodDisruption != want {
		t.Fatalf("the evicted Pod's container with an ID is indexed as %+v (found=%v)", kept, found)
	}
	if len(idx.ByContainerID) != 1 {
		t.Fatalf("the index holds %d containers by ID, want one", len(idx.ByContainerID))
	}
}

// An evicted Pod keeps its workload: the owner of an ID-less container is
// resolved as the owner of any other container is.
func TestAnEvictedPodsWorkloadIsResolved(t *testing.T) {
	controller := true
	pod := corev1.Pod{Spec: corev1.PodSpec{NodeName: "node-a"}, Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted",
		ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137}}}}}}
	pod.Namespace, pod.Name, pod.UID = "default", "checkout-abc", types.UID("uid-checkout")
	pod.OwnerReferences = []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "checkout-rs", Controller: &controller}}
	replicaSet := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "checkout-rs",
		OwnerReferences: []metav1.OwnerReference{{Kind: "Deployment", Name: "checkout", Controller: &controller}}}}
	built := BuildPodIndexFromPods([]corev1.Pod{pod})
	idx, failed := NewWorkloadOwnerResolver(fake.NewSimpleClientset(replicaSet), time.Minute).ResolveIndex(t.Context(), built, time.Unix(1_700_000_000, 0))
	if failed != 0 || len(idx.EvictedWithoutID) != 1 || idx.EvictedWithoutID[0].Context.WorkloadKind != "Deployment" || idx.EvictedWithoutID[0].Context.WorkloadName != "checkout" {
		t.Fatalf("the evicted Pod's container resolved to %+v (failed=%d)", idx.EvictedWithoutID, failed)
	}
	if built.EvictedWithoutID[0].Context.WorkloadName != "" {
		t.Fatal("resolving owners modified the index it was given")
	}
}
