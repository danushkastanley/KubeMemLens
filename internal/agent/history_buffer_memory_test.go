package agent

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// TestHistoryBufferMemory measures what a full history buffer holds on the Go
// heap, for ADR 0039, and checks the buffer's size estimate against it. The
// measurement includes the previous snapshot the buffer keeps for deltas. A
// heap reading depends on the platform and on what else is running, so it
// runs only when asked:
// HISTORY_BUFFER_MEMORY=1 go test ./internal/agent -run TestHistoryBufferMemory -v
func TestHistoryBufferMemory(t *testing.T) {
	if os.Getenv("HISTORY_BUFFER_MEMORY") == "" {
		t.Skip("set HISTORY_BUFFER_MEMORY=1 to measure")
	}
	for _, shape := range []struct{ pods, containers int }{{110, 1}, {110, 3}, {256, 1}, {256, 3}} {
		// The byte ceiling is lifted so that every shape holds a full window.
		opts := DefaultHistoryBufferOptions()
		opts.MaxBytes = 1 << 30
		buffer := NewHistoryBuffer(opts)
		empty := bufferHeapInUse()
		at := time.Unix(1_800_000_000, 0).UTC()
		for scan := 0; scan < opts.MaxPoints+5; scan++ {
			at = at.Add(4 * time.Second)
			snapshot := api.AgentSnapshot{NodeName: "kind-worker", CapturedAt: at}
			for pod := 0; pod < shape.pods; pod++ {
				for container := 0; container < shape.containers; container++ {
					snapshot.Containers = append(snapshot.Containers, api.ContainerSnapshot{
						Namespace: fmt.Sprintf("team-%02d-namespace", pod%20), PodName: fmt.Sprintf("workload-%04d-7c9d8f6b5-x%04d", pod, pod),
						PodUID:        fmt.Sprintf("0b3c1f6e-5a1d-4f0e-9d0a-%012d", pod),
						ContainerName: fmt.Sprintf("container-%d", container), ContainerID: fmt.Sprintf("containerd://%064d", pod*10+container),
						CgroupPath: fmt.Sprintf("/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod%036d.slice/cri-containerd-%064d.scope", pod, pod*10+container),
						Memory:     model.MemoryBreakdown{TotalBytes: uint64(scan), AnonBytes: uint64(pod)},
					})
				}
			}
			buffer.Record(snapshot)
		}
		full := bufferHeapInUse()
		stats := buffer.Stats()
		if stats.Pods != shape.pods || stats.Points != shape.pods*opts.MaxPoints {
			t.Fatalf("%d Pods: holds %d Pods and %d points, want a full window", shape.pods, stats.Pods, stats.Points)
		}
		measured := full - empty
		t.Logf("%d Pods x %d containers: measured %.2f MiB, estimate %.2f MiB (%+.1f%%)",
			shape.pods, shape.containers, float64(measured)/(1<<20), float64(stats.Bytes)/(1<<20), 100*(float64(stats.Bytes)-float64(measured))/float64(measured))
		if ratio := float64(stats.Bytes) / float64(measured); ratio < 0.9 || ratio > 1.2 {
			t.Errorf("%d Pods x %d containers: the estimate is %.0f%% of the measured heap; the byte ceiling relies on 90%% to 120%%", shape.pods, shape.containers, 100*ratio)
		}
		runtime.KeepAlive(buffer)
	}
}

func bufferHeapInUse() int64 {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc)
}
