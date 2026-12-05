package client

import (
	"context"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// At schema 9 a container page can hold only not-running containers and still
// carry a continuation token (ADR 0037). The client must read on, and build a
// Pod with no measured memory from them, not refuse the page or drop the Pod.
func TestCurrentSnapshotReadsPagesOfNotRunningContainers(t *testing.T) {
	crashing := api.NotRunningContainer{Namespace: "default", PodName: "crashing", PodUID: "uid-crashing", ContainerName: "app",
		ContainerID: "id-crashing", NodeName: "node-a", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
		Context: api.ContainerContext{RestartCount: 4}}
	sidecar := api.NotRunningContainer{Namespace: "default", PodName: "api-a", PodUID: "uid-api-a", ContainerName: "proxy",
		ContainerID: "id-proxy", State: api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Error", ExitCode: 2},
		Context: api.ContainerContext{RestartCount: 2}}
	pages := []api.ContainerPage{
		{NotRunning: []api.NotRunningContainer{crashing}, Continue: "one"},
		{Items: []api.ContainerSnapshot{clientTestContainer("api-a", "id-a", 100)}, Continue: "two"},
		{NotRunning: []api.NotRunningContainer{sidecar}},
	}
	read := 0
	get := func(_ context.Context, _ string, out any) error {
		*out.(*api.ContainerPage) = pages[read]
		read++
		return nil
	}
	snapshot, err := loadCurrentSnapshot(context.Background(), get)
	if err != nil {
		t.Fatalf("loadCurrentSnapshot: %v", err)
	}
	if read != len(pages) || len(snapshot.Containers) != 1 || len(snapshot.Pods) != 2 {
		t.Fatalf("read %d pages, %d containers, %d Pods", read, len(snapshot.Containers), len(snapshot.Pods))
	}
	for _, pod := range snapshot.Pods {
		switch pod.PodName {
		case "crashing":
			if api.PodIsMeasured(pod) || len(pod.NotRunning) != 1 || pod.Context.RestartCount != 4 {
				t.Fatalf("Pod with no measured container: %+v", pod)
			}
		case "api-a":
			if !api.PodIsMeasured(pod) || len(pod.NotRunning) != 1 || pod.Context.RestartCount != 2 || pod.Memory.TotalBytes != 100 {
				t.Fatalf("measured Pod with a down sidecar: %+v", pod)
			}
		}
	}
	if len(snapshot.Namespaces) != 1 || snapshot.Namespaces[0].PodCount != 1 || len(snapshot.Workloads) != 1 || snapshot.Workloads[0].PodCount != 1 {
		t.Fatalf("rollups count a Pod with no measured memory: %+v %+v", snapshot.Namespaces, snapshot.Workloads)
	}
}
