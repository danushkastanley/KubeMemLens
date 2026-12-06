package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// The TUI shows a Pod with no measured container as not running: its row says
// so in place of a total, it follows the measured Pods when sorted by size,
// and its detail shows the container's state rather than zero-byte figures
// or the byte-based Pod dashboard (ADR 0037 section 6).
func TestTUIShowsAPodWithNothingMeasuredAsNotRunning(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	m := loadedFixtureModel(t, 180, 50)
	crashing := api.PodSnapshot{Namespace: "default", PodName: "worker-0", NodeName: "node-a", CapturedAt: time.Now().UTC(),
		Context: api.PodContext{RestartCount: 7},
		NotRunning: []api.NotRunningContainer{{ContainerName: "worker", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"},
			Context: api.ContainerContext{RestartCount: 7, LastTerminationKnown: true, LastTerminationReason: "OOMKilled", LastTerminationExitCode: 137}}}}
	// A measured Pod that reads zero bytes still ranks above one with no figure.
	idle := api.PodSnapshot{Namespace: "default", PodName: "idle-0", NodeName: "node-a", CapturedAt: crashing.CapturedAt,
		Containers: []api.ContainerSnapshot{{ContainerName: "idle", CapturedAt: crashing.CapturedAt}}}
	m.data.Pods = append([]api.PodSnapshot{crashing, idle}, m.data.Pods...)

	pods := append([]api.PodSnapshot(nil), m.data.Pods...)
	SortPods(pods, sortTotal)
	if pods[len(pods)-1].PodName != "worker-0" {
		t.Fatalf("sorted by total, the not-running Pod is not last: %v", podNames(pods))
	}
	row := ""
	for _, line := range strings.Split(m.viewString(), "\n") {
		if strings.Contains(line, "worker-0") {
			row = line
		}
	}
	if !strings.Contains(row, "not running") || strings.Contains(row, "0B") {
		t.Fatalf("the Pods table row should say not running in place of a total: %q", row)
	}

	m.detail = entityRef{kind: entityPod, namespace: "default", podName: "worker-0"}
	m.view, m.detailSection = viewDetail, detailMemory
	if m.isPodDashboard() {
		t.Fatal("a Pod with nothing measured opened the byte-based Pod dashboard")
	}
	detail := strings.Join(m.podDetailLines(crashing, 120, "Recent Pod history"), "\n")
	for _, want := range []string{"Memory: not measured", "worker: waiting CrashLoopBackOff · restarts 7 · last OOMKilled (exit 137)", "Diagnosis: not-running"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail lacks %q:\n%s", want, detail)
		}
	}
	if strings.Contains(detail, "Total charged memory") || strings.Contains(detail, "Anonymous (anon)") {
		t.Errorf("detail shows byte figures for a Pod with none:\n%s", detail)
	}
}

// A Pod that was not running at one refresh and runs at the next has no
// earlier figure, so its trend is flat, not rising from zero.
func TestTUITrendHasNoBaselineFromAPodThatWasNotRunning(t *testing.T) {
	waiting := api.PodSnapshot{Namespace: "default", PodName: "worker-0",
		NotRunning: []api.NotRunningContainer{{ContainerName: "worker", State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}}}
	running := api.PodSnapshot{Namespace: "default", PodName: "worker-0", Containers: []api.ContainerSnapshot{{ContainerName: "worker"}}}
	running.Memory.TotalBytes = 300 << 10
	var m appModel
	m.data.Pods = []api.PodSnapshot{waiting}
	m.updatePodTrends([]api.PodSnapshot{running})
	if trend := m.podTrends[podKey("default", "worker-0")]; trend != 0 {
		t.Fatalf("trend after the Pod started running = %d, want 0", trend)
	}
}
