package agent

import (
	"strings"
	"testing"

	"github.com/danushkastanley/kube-memlens/internal/metrics/expositiontest"
)

func TestHistoryBufferMetricsAppearOnlyWhenTheBufferIsOn(t *testing.T) {
	telemetry := &Telemetry{}
	if off := telemetry.Render(); strings.Contains(off, "kubememlens_agent_history_buffer") {
		t.Fatalf("an agent with no history buffer reports one:\n%s", off)
	}
	telemetry.RecordHistoryBuffer(HistoryBufferStats{Pods: 3, Points: 40, Bytes: 9000, SkippedPods: 2, DroppedPoints: 5}, 7)
	on := telemetry.Render()
	for _, want := range []string{
		`kubememlens_agent_history_buffer{kind="pods"} 3`,
		`kubememlens_agent_history_buffer{kind="points"} 40`,
		`kubememlens_agent_history_buffer{kind="estimated_bytes"} 9000`,
		`kubememlens_agent_history_buffer_losses_total{kind="pod_samples_over_pod_ceiling"} 2`,
		`kubememlens_agent_history_buffer_losses_total{kind="points_over_byte_ceiling"} 5`,
		`kubememlens_agent_history_replay_series_total 7`,
	} {
		if !strings.Contains(on, want+"\n") {
			t.Errorf("metrics lack %q:\n%s", want, on)
		}
	}
	for _, problem := range expositiontest.CounterFamilyProblems(on) {
		t.Error(problem)
	}
	if !strings.HasSuffix(on, "# EOF\n") {
		t.Errorf("the history buffer metrics were written after the end marker:\n%s", on)
	}
}

func TestTelemetryReportsTheRemovedRecordsHeldForReplay(t *testing.T) {
	telemetry := &Telemetry{}
	telemetry.RecordHistoryBuffer(HistoryBufferStats{}, 0)
	telemetry.RecordRemovedBuffer(3, 2)
	text := telemetry.Render()
	for _, want := range []string{
		"kubememlens_agent_history_buffer{kind=\"removed_records\"} 3\n",
		"kubememlens_agent_history_replay_removed_total 2\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("agent metrics lack %q:\n%s", want, text)
		}
	}
}
