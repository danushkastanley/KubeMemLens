package agent_test

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/agent"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/collector"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

// measured is one reading of a container that has every kind of evidence a
// schema 13 agent sends, with counters that grow with tick.
func measured(pod string, tick uint64) api.ContainerSnapshot {
	cpu := model.CPU{
		Known: true, QuotaMicros: 10_000, PeriodMicros: 100_000,
		UsageKnown: true, UsageMicros: 1_000 * tick,
		ThrottlingKnown: true, Periods: 50 * tick, ThrottledPeriods: 20 * tick, ThrottledMicros: 400 * tick,
	}
	pressure := model.PSIReading{
		State: model.IOAvailable,
		Some:  model.PSIWindow{Avg10: 12.5, TotalMicros: 300 * tick},
		Full:  model.PSIWindow{Avg10: 2.5, TotalMicros: 100 * tick},
	}
	memory := model.MemoryBreakdown{TotalBytes: 8 << 20, CPU: cpu, CPUPressure: pressure, IOPressure: pressure}
	return api.ContainerSnapshot{
		Namespace: "team-a", PodName: pod, PodUID: "uid-" + pod, ContainerName: "app", ContainerID: "id-" + pod,
		Memory:    memory,
		PodCgroup: model.PodCgroupMemory{CPU: cpu, CPUPressure: pressure},
	}
}

// TestTheCollectorTakesTheRemovedRecordsAnAgentBuilds builds a removed record
// with the agent's own buffer, from snapshots a schema 13 agent would post,
// and gives it to a collector generation that started after the removal.
//
// The buffer keeps an entry as a holder stores it, deltas included (ADR 0039).
// The collector refused every such record once snapshot schema 12 made it
// refuse CPU deltas in what an agent sends, so no removed Pod with CPU
// evidence survived a collector restart.
func TestTheCollectorTakesTheRemovedRecordsAnAgentBuilds(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	seen := now.Add(-40 * time.Second)
	snapshot := func(at time.Time, tick uint64, pods ...string) api.AgentSnapshot {
		s := api.AgentSnapshot{SchemaVersion: api.CurrentSnapshotSchemaVersion, NodeName: "node-a", CapturedAt: at}
		for _, pod := range pods {
			s.Containers = append(s.Containers, measured(pod, tick))
		}
		return s
	}

	buffer := agent.NewRemovedBuffer()
	buffer.Record(snapshot(seen, 1, "stays", "gone"))
	buffer.Record(snapshot(seen.Add(5*time.Second), 2, "stays", "gone"))
	buffer.Record(snapshot(seen.Add(10*time.Second), 3, "stays"))

	firstLive := now.Add(-5 * time.Second)
	page := buffer.ReplayPage(firstLive, now, nil, api.MaxHistoryReplayRemoved)
	if len(page) != 1 || page[0].Container == nil || page[0].Container.PodName != "gone" {
		t.Fatalf("replay page %+v, want the one container that stopped being listed", page)
	}
	record := page[0].Container
	if !record.Memory.CPU.DeltaKnown || !record.PodCgroup.CPU.DeltaKnown || !record.Memory.CPUPressure.DeltaKnown || !record.PodCgroup.CPUPressure.DeltaKnown {
		t.Fatalf("the buffered record carries no CPU or pressure delta, so this test no longer covers a stored entry: %+v", record.Memory.CPU)
	}

	store := collector.NewStore()
	if _, err := store.ReplaceNodeSnapshot(snapshot(firstLive, 9, "stays")); err != nil {
		t.Fatalf("the new collector generation refused the live snapshot: %v", err)
	}
	opts := collector.DefaultHandlerOptions(time.Minute)
	if err := collector.ValidateReplayedRemoval(page[0], "node-a", now, opts); err != nil {
		t.Fatalf("the collector refuses the record the agent's buffer built: %v", err)
	}
	if result := store.AcceptRemovedReplay("node-a", page, now, opts); result.Accepted != 1 || result.Rejected != 0 {
		t.Fatalf("replay result %+v, want the one record taken", result)
	}
	pod, found := store.RemovedPod("team-a", "gone", now)
	if !found || len(pod.Pod.Containers) != 1 {
		t.Fatalf("the removed Pod is not held after the replay: found=%t", found)
	}
	// What was throttled between its last two scans is the evidence a
	// post-mortem needs, so the record keeps it.
	if held := pod.Pod.Containers[0].Memory.CPU; !held.DeltaKnown || held.PeriodsDelta != 50 || held.ThrottledPeriodsDelta != 20 {
		t.Fatalf("the held record's CPU deltas are %+v, want the agent's: 50 periods, 20 throttled", held)
	}
}
