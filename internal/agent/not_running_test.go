package agent

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/kube"
)

// The scan reports a container as not running only when Kubernetes places it
// on this Node, it is waiting or terminated with a non-zero exit code, and no
// cgroup measured it (ADR 0037 section 3). A Pod whose only container is down
// still carries its own cgroup, read through the sandbox.
func TestScannerReportsNotRunningContainersByTheRule(t *testing.T) {
	root := cgroupV2Root(t)
	waiting := api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}
	oomKilled := api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: time.Unix(1_800_000_000, 0).UTC()}
	completed := api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Completed", FinishedAt: time.Unix(1_800_000_000, 0).UTC()}
	pods := []struct {
		name, uid string
		refs      []notRunningRef
		sandbox   bool
	}{
		{"crashing", uidFor(1), []notRunningRef{{"app", idFor(1), waiting, "node-a", false, false}}, true},
		{"oom-job", uidFor(2), []notRunningRef{{"worker", idFor(2), oomKilled, "node-a", false, false}}, true},
		{"migrated", uidFor(3), []notRunningRef{{"init", idFor(3), completed, "node-a", false, false}, {"app", idFor(4), api.ContainerState{}, "node-a", true, true}}, true},
		{"flapping", uidFor(5), []notRunningRef{{"app", idFor(5), oomKilled, "node-a", false, true}}, true},
		{"elsewhere", uidFor(6), []notRunningRef{{"app", idFor(6), waiting, "node-b", false, false}}, false},
		{"starting", uidFor(7), []notRunningRef{{"app", idFor(7), api.ContainerState{}, "node-a", true, false}}, false},
		{"sidecar-down", uidFor(8), []notRunningRef{{"app", idFor(8), api.ContainerState{}, "node-a", true, true}, {"proxy", idFor(9), waiting, "node-a", false, false}}, true},
	}
	index := kube.EmptyPodIndex()
	for _, pod := range pods {
		podDir := filepath.Join(root, "kubepods", "burstable", "pod"+pod.uid)
		if pod.sandbox {
			writePodCgroup(t, podDir, "268435456")
			writeScannerCgroup(t, filepath.Join(podDir, strings.Repeat("f", 56)+pod.uid[:8]), 64)
		}
		index.PodUIDs[pod.uid] = pod.uid
		for _, container := range pod.refs {
			ref := kube.PodRef{Namespace: "default", PodName: pod.name, PodUID: pod.uid, ContainerName: container.name,
				ContainerID: container.id, NodeName: container.node, Running: container.running, State: container.state}
			index.ByContainerID[container.id] = ref
			index.ByPodUID[pod.uid] = append(index.ByPodUID[pod.uid], ref)
			if container.cgroup {
				writeScannerCgroup(t, filepath.Join(podDir, container.id), 1024)
			}
		}
	}

	result := scanPodCgroups(t, root, index)
	got := map[string]api.NotRunningContainer{}
	for _, entry := range result.Snapshot.NotRunning {
		got[entry.PodName+"/"+entry.ContainerName] = entry
	}
	want := map[string]api.ContainerState{"crashing/app": waiting, "oom-job/worker": oomKilled, "sidecar-down/proxy": waiting}
	if len(got) != len(want) {
		t.Fatalf("reported %d not-running containers, want %d: %v", len(got), len(want), keys(got))
	}
	for name, state := range want {
		entry, found := got[name]
		if !found {
			t.Fatalf("%s was not reported; reported %v", name, keys(got))
		}
		if entry.State != state || entry.NodeName != "node-a" || entry.CapturedAt.IsZero() {
			t.Fatalf("%s reported as %+v", name, entry)
		}
		if entry.PodCgroup != wantPodCgroup {
			t.Fatalf("%s Pod cgroup = %#v, want %#v read through the sandbox", name, entry.PodCgroup, wantPodCgroup)
		}
	}
	for _, container := range result.Snapshot.Containers {
		if container.PodName == "crashing" || container.PodName == "oom-job" {
			t.Fatalf("the sandbox of %s was reported as a container: %+v", container.PodName, container)
		}
	}
}

type notRunningRef struct {
	name, id string
	state    api.ContainerState
	node     string
	running  bool
	cgroup   bool
}

func uidFor(n int) string {
	return strings.Repeat(string(rune('0'+n)), 8) + "-1234-1234-1234-123456789abc"
}

func idFor(n int) string {
	return fmt.Sprintf("%064x", 0xc0de0000+n)
}

func keys(entries map[string]api.NotRunningContainer) []string {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	return names
}
