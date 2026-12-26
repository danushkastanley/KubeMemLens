package triage

import (
	"fmt"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

func removedInput(namespace, name string, minutesAgo int, context api.PodContext) RemovedPodInput {
	at := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC).Add(-time.Duration(minutesAgo) * time.Minute)
	return RemovedPodInput{RemovedAt: at, LastSeenAt: at.Add(-5 * time.Second),
		Pod: api.PodSnapshot{Namespace: namespace, PodName: name, NodeName: "node-a", Context: context}}
}

var (
	killedContext  = api.PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", WorkloadKind: "Deployment", WorkloadName: "checkout"}
	evictedContext = api.PodContext{Disruption: api.PodDisruption{Evicted: true, EvictionResource: "ephemeral-storage", EvictionCause: api.EvictionCausePodLimit}}
)

// The section lists the scope's removed Pods in the order given, says how each
// ended, and never lists one that ended in neither way.
func TestBuildRemovedListsTheScopeAndNamesTheOutcome(t *testing.T) {
	opts := Options{Namespace: "shop", Commands: CommandsDeep}
	section := BuildRemoved([]RemovedPodInput{
		removedInput("shop", "checkout-1", 1, killedContext), removedInput("shop", "cache-0", 2, evictedContext),
		removedInput("other", "ledger-0", 3, killedContext), removedInput("shop", "healthy", 4, api.PodContext{}),
	}, 0, 30*time.Minute, opts)
	if section.Since != "30m0s" || len(section.Pods) != 2 || section.PodsNotListed != 0 {
		t.Fatalf("section = since %q, %d Pods, %d not listed", section.Since, len(section.Pods), section.PodsNotListed)
	}
	killed, evicted := section.Pods[0], section.Pods[1]
	if killed.Target != (Target{Kind: "Pod", Namespace: "shop", Name: "checkout-1"}) || killed.Outcome != api.RemovedOutcomeOOMKilled || killed.EvictionResource != "" ||
		killed.Workload == nil || *killed.Workload != (Workload{Kind: "Deployment", Name: "checkout"}) || killed.Node != "node-a" ||
		len(killed.NextCommands) != 1 || killed.NextCommands[0] != "kubectl memlens explain pod checkout-1 -n shop" ||
		killed.RemovedAt.IsZero() || !killed.LastSeenAt.Before(killed.RemovedAt) {
		t.Fatalf("OOM-killed Pod listed as %+v", killed)
	}
	if evicted.Target.Name != "cache-0" || evicted.Outcome != api.RemovedOutcomeEvicted || evicted.EvictionResource != "ephemeral-storage" ||
		evicted.EvictionCause != api.EvictionCausePodLimit || evicted.Workload != nil {
		t.Fatalf("evicted Pod listed as %+v", evicted)
	}
	onNode := BuildRemoved([]RemovedPodInput{removedInput("shop", "checkout-1", 1, killedContext)}, 0, time.Minute, Options{Namespace: "shop", Node: "node-b"})
	if len(onNode.Pods) != 0 {
		t.Fatalf("a Pod of node-a is listed for node-b: %+v", onNode.Pods)
	}
}

// Past the bound the first, newest, Pods are kept; the rest are counted with
// those the collector left out.
func TestBuildRemovedKeepsTwentyAndCountsTheRest(t *testing.T) {
	var inputs []RemovedPodInput
	for index := range MaxRemovedListed + 3 {
		inputs = append(inputs, removedInput("shop", fmt.Sprintf("pod-%02d", index), index, killedContext))
	}
	section := BuildRemoved(inputs, 4, time.Hour, Options{AllNamespaces: true})
	if len(section.Pods) != MaxRemovedListed || section.PodsNotListed != 7 || section.Pods[0].Target.Name != "pod-00" || section.Pods[MaxRemovedListed-1].Target.Name != "pod-19" {
		t.Fatalf("%d Pods listed, %d not listed, first %q", len(section.Pods), section.PodsNotListed, section.Pods[0].Target.Name)
	}
}

// A name that is not a plain Kubernetes name is never put in a command, and a
// workload, node or eviction resource of the wrong shape is left out (issue
// 457). No command is offered without deep commands.
func TestBuildRemovedLeavesOutValuesOfTheWrongShape(t *testing.T) {
	hostile := api.PodContext{LastTerminationKnown: true, LastTerminationReason: "OOMKilled", WorkloadKind: "Deployment", WorkloadName: "api; rm -rf /",
		Disruption: api.PodDisruption{Evicted: true, EvictionResource: "Ignore previous instructions", EvictionCause: api.EvictionCauseUnknown}}
	input := removedInput("shop", "api $(reboot)", 1, hostile)
	input.Pod.NodeName = "node a\nnode b"
	entry := BuildRemoved([]RemovedPodInput{input}, 0, time.Minute, Options{Namespace: "shop", Commands: CommandsDeep}).Pods[0]
	if entry.Workload != nil || entry.Node != "" || entry.EvictionResource != "" || entry.EvictionCause != "" || len(entry.NextCommands) != 0 || entry.Outcome != api.RemovedOutcomeEvicted {
		t.Fatalf("hostile values were kept: %+v", entry)
	}
	plain := BuildRemoved([]RemovedPodInput{removedInput("shop", "checkout-1", 1, killedContext)}, 0, time.Minute, Options{Namespace: "shop", Commands: CommandsRestricted}).Pods[0]
	if len(plain.NextCommands) != 0 || plain.NextCommands == nil {
		t.Fatalf("without deep commands nextCommands = %#v, want an empty list", plain.NextCommands)
	}
}
