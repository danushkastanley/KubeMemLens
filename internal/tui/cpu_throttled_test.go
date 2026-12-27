package tui

import (
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/api"
	memmodel "github.com/danushkastanley/kube-memlens/internal/model"
)

// The Pod detail shows the throttling lines only for a throttled Pod.
func TestPodContextShowsThrottlingOnlyWhenThrottled(t *testing.T) {
	pod := func(throttled uint64) api.PodSnapshot {
		container := api.ContainerSnapshot{ContainerName: "app", Context: api.ContainerContext{CPU: api.CPUResources{LimitKnown: true, LimitMillis: 250}}}
		container.Memory.CPU = memmodel.CPU{ThrottlingKnown: true, Periods: 500, ThrottledPeriods: 400, DeltaKnown: true, PeriodsDelta: 50, ThrottledPeriodsDelta: throttled}
		return api.PodSnapshot{PodName: "api", Containers: []api.ContainerSnapshot{container}}
	}
	lines := strings.Join(podContextLines(pod(30)), "\n")
	if !strings.Contains(lines, "CPU throttled:         60% of periods in the last interval (30 of 50)") || !strings.Contains(lines, "CPU limit:             250m") {
		t.Fatalf("a throttled Pod's detail lacks its lines:\n%s", lines)
	}
	if quiet := strings.Join(podContextLines(pod(2)), "\n"); strings.Contains(quiet, "CPU throttled") || strings.Contains(quiet, "CPU limit") {
		t.Fatalf("a Pod that is not throttled shows throttling lines:\n%s", quiet)
	}
}
