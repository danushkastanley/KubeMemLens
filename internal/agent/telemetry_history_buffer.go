package agent

import (
	"fmt"
	"strings"
)

// RecordHistoryBuffer publishes what the agent's Pod history buffer holds.
// It is not called when the buffer is off, and the metrics are then absent.
func (t *Telemetry) RecordHistoryBuffer(stats HistoryBufferStats, replayedSeries uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.historyBuffer, t.historyReplayed, t.historyBufferOn = stats, replayedSeries, true
}

// RecordRemovedBuffer publishes how many removed-container records the agent
// holds for replay and how many collectors have accepted a post for.
func (t *Telemetry) RecordRemovedBuffer(held int, replayed uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.removedHeld, t.removedReplayed = held, replayed
}

func (t *Telemetry) writeHistoryBufferLocked(b *strings.Builder) {
	if !t.historyBufferOn {
		return
	}
	stats := t.historyBuffer
	writeMetricHeader(b, "kubememlens_agent_history_buffer", "Pod history the KubeMemLens agent holds for replay to a new collector.", "gauge")
	fmt.Fprintf(b, "kubememlens_agent_history_buffer{kind=\"pods\"} %d\n", stats.Pods)
	fmt.Fprintf(b, "kubememlens_agent_history_buffer{kind=\"points\"} %d\n", stats.Points)
	fmt.Fprintf(b, "kubememlens_agent_history_buffer{kind=\"estimated_bytes\"} %d\n", stats.Bytes)
	fmt.Fprintf(b, "kubememlens_agent_history_buffer{kind=\"removed_records\"} %d\n", t.removedHeld)
	writeMetricHeader(b, "kubememlens_agent_history_buffer_losses_total", "Pod history the KubeMemLens agent did not keep, by ceiling.", "counter")
	fmt.Fprintf(b, "kubememlens_agent_history_buffer_losses_total{kind=\"pod_samples_over_pod_ceiling\"} %d\n", stats.SkippedPods)
	fmt.Fprintf(b, "kubememlens_agent_history_buffer_losses_total{kind=\"points_over_byte_ceiling\"} %d\n", stats.DroppedPoints)
	writeMetricHeader(b, "kubememlens_agent_history_replay_series_total", "Pod history series a collector accepted from this KubeMemLens agent's replay.", "counter")
	fmt.Fprintf(b, "kubememlens_agent_history_replay_series_total %d\n", t.historyReplayed)
	writeMetricHeader(b, "kubememlens_agent_history_replay_removed_total", "Removed-container records a collector accepted a post for from this KubeMemLens agent's replay.", "counter")
	fmt.Fprintf(b, "kubememlens_agent_history_replay_removed_total %d\n", t.removedReplayed)
}
