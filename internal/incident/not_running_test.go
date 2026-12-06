package incident

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// Incident schemas 1 and 2 cannot carry not-running containers or a Pod with
// no measured container (ADR 0037 section 7): a capture drops both, keeps the
// measured Pod, and says what it left out. Volume schema 5 refuses a Pod with
// nothing measured rather than record it as zero bytes.
func TestIncidentFilesKeepNoContainerThatIsNotRunning(t *testing.T) {
	now := time.Now().UTC()
	crashLoop := func(pod, container string) api.NotRunningContainer {
		return api.NotRunningContainer{Namespace: "team", PodName: pod, ContainerName: container,
			State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}
	}
	measured := api.PodSnapshot{Namespace: "team", PodName: "web", CapturedAt: now,
		Containers: []api.ContainerSnapshot{{Namespace: "team", PodName: "web", ContainerName: "web", CapturedAt: now}},
		NotRunning: []api.NotRunningContainer{crashLoop("web", "proxy")}}
	unmeasured := api.PodSnapshot{Namespace: "team", PodName: "worker", CapturedAt: now, NotRunning: []api.NotRunningContainer{crashLoop("worker", "worker")}}

	path := filepath.Join(t.TempDir(), "capture.json")
	bundle := api.IncidentBundle{SchemaVersion: api.CurrentIncidentSchemaVersion, CapturedAt: now, ToolVersion: "v-test", Pods: []api.PodSnapshot{measured, unmeasured}}
	if err := Write(io.Discard, path, false, bundle); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if body := string(data); strings.Contains(body, `"notRunning"`) || strings.Contains(body, `"worker"`) {
		t.Fatalf("incident file keeps a container that is not running: %s", body)
	}
	document, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(document.Deep.Pods) != 1 || document.Deep.Pods[0].PodName != "web" {
		t.Fatalf("Pods = %#v, want only the measured web Pod", document.Deep.Pods)
	}
	if !document.Deep.Partial || !slices.Contains(document.Deep.Caveats, api.NotRunningIncidentCaveat) {
		t.Fatalf("omission not recorded: partial=%t caveats=%q", document.Deep.Partial, document.Deep.Caveats)
	}

	pod, volumes, history, _ := volumeCaptureFixture(t)
	pod.Containers, pod.NotRunning = nil, []api.NotRunningContainer{crashLoop(pod.PodName, "app")}
	if _, err := NewVolume(pod, volumes, history, "v-test", now, true); !errors.Is(err, ErrNothingMeasured) {
		t.Fatalf("volume capture of a Pod with nothing measured: err = %v, want ErrNothingMeasured", err)
	}
}
