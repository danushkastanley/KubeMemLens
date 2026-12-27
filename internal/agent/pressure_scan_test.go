package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/kube"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

const somePressure = "some avg10=12.50 avg60=3.00 avg300=1.00 total=4200\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"

// A scan reads the Node's pressure from the cgroup root it already walks, and
// a container's and its Pod's cpu.pressure beside their memory files
// (ADR 0042). A tree with none of the files reports nothing, not zeros.
func TestScanReadsNodeAndContainerPressure(t *testing.T) {
	root := cgroupV2Root(t)
	podUID := "12345678-1234-1234-1234-123456789abc"
	appID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	podDir := filepath.Join(root, "kubepods", "pod"+podUID)
	writeScannerCgroup(t, filepath.Join(podDir, appID), 1024)
	index := kube.EmptyPodIndex()
	ref := kube.PodRef{Namespace: "default", PodName: "api", PodUID: podUID, ContainerName: "app", ContainerID: appID, NodeName: "node-a", Runtime: "containerd", Running: true}
	index.ByContainerID[appID] = ref
	index.ByPodUID[podUID] = []kube.PodRef{ref}

	scan := func() ScanResult {
		t.Helper()
		result, err := (&Scanner{CgroupRoot: root, NodeName: "node-a"}).Scan(context.Background(), index)
		if err != nil || len(result.Snapshot.Containers) != 1 {
			t.Fatalf("scan: %v, %d containers", err, len(result.Snapshot.Containers))
		}
		return result
	}
	bare := scan().Snapshot
	if bare.NodePressure != (model.NodePressure{}) || bare.Containers[0].Memory.CPUPressure != (model.PSIReading{}) || bare.Containers[0].PodCgroup.CPUPressure != (model.PSIReading{}) {
		t.Fatalf("a tree with no pressure files reported pressure: node %+v, container %+v", bare.NodePressure, bare.Containers[0].Memory.CPUPressure)
	}

	for _, path := range []string{filepath.Join(root, "cpu.pressure"), filepath.Join(podDir, "cpu.pressure"), filepath.Join(podDir, appID, "cpu.pressure")} {
		if err := os.WriteFile(path, []byte(somePressure), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "io.pressure"), []byte("not pressure\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	read := scan().Snapshot
	want := model.PSIReading{State: model.IOAvailable, Some: model.PSIWindow{Avg10: 12.5, Avg60: 3, Avg300: 1, TotalMicros: 4200}}
	if read.NodePressure != (model.NodePressure{Memory: model.PSIReading{State: model.IOUnreported}, CPU: want, IO: model.PSIReading{State: model.IOInvalid}}) {
		t.Fatalf("Node pressure = %+v", read.NodePressure)
	}
	container := read.Containers[0]
	if container.Memory.CPUPressure != want || container.PodCgroup.CPUPressure != want || container.Memory.TotalBytes != 1024 {
		t.Fatalf("container pressure %+v, Pod cgroup pressure %+v, total %d", container.Memory.CPUPressure, container.PodCgroup.CPUPressure, container.Memory.TotalBytes)
	}
	// A cpu.pressure that does not parse is said to be invalid and loses no memory evidence.
	if err := os.WriteFile(filepath.Join(podDir, appID, "cpu.pressure"), []byte("some avg10=oops\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if broken := scan().Snapshot.Containers[0]; broken.Memory.CPUPressure != (model.PSIReading{State: model.IOInvalid}) || broken.Memory.TotalBytes != 1024 {
		t.Fatalf("with a broken cpu.pressure: %+v, total %d", broken.Memory.CPUPressure, broken.Memory.TotalBytes)
	}
}

// When the cgroup root is a single cgroup and not a Node's tree, its pressure
// files are that cgroup's, so they are not reported as the Node's.
func TestARootThatIsOneCgroupReportsNoNodePressure(t *testing.T) {
	root := cgroupV2Root(t)
	writeScannerCgroup(t, root, 2048)
	if err := os.WriteFile(filepath.Join(root, "cpu.pressure"), []byte(somePressure), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := (&Scanner{CgroupRoot: root, NodeName: "node-a"}).Scan(context.Background(), kube.EmptyPodIndex())
	if err != nil || !result.RootFallback {
		t.Fatalf("scan: %v, root fallback %t", err, result.RootFallback)
	}
	if result.Snapshot.NodePressure != (model.NodePressure{}) {
		t.Fatalf("a single cgroup's pressure was reported as the Node's: %+v", result.Snapshot.NodePressure)
	}
}
