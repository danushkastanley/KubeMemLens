package collector

import (
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

// restartedStore is a collector generation that started at first, has taken
// live snapshots of the given Pods on node-a every five seconds up to now,
// and holds whatever each replay series gives it from before first.
func restartedStore(t *testing.T, opts HistoryOptions, first time.Time, now *time.Time, replay ...api.PodHistory) *Store {
	t.Helper()
	store := replayStore(opts, now)
	for at := first; !at.After(*now); at = at.Add(5 * time.Second) {
		if _, err := store.ReplaceNodeSnapshot(liveSnapshot("node-a", at, "api", "worker")); err != nil {
			t.Fatal(err)
		}
	}
	if len(replay) > 0 {
		store.AcceptHistoryReplay("node-a", api.HistoryReplayPage{Series: replay}, *now)
	}
	return store
}

func everyFiveSeconds(from, before time.Time) []time.Time {
	var times []time.Time
	for at := from; at.Before(before); at = at.Add(5 * time.Second) {
		times = append(times, at)
	}
	return times
}

func TestReliabilityReportsWhatAgentsReplayed(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(20 * time.Second)
	opts := HistoryOptions{Duration: 2 * time.Minute, MaxSeries: 10, MaxPoints: 50}

	untouched := restartedStore(t, opts, first, &now)
	if replay := untouched.HistoryReliability(now).Replay; replay != nil {
		t.Fatalf("a collector nothing was replayed to reports %+v", replay)
	}
	if _, scoped := untouched.ListPodHistoryWithReliability("team-a", "api", "", now, replaySchema); scoped.Replay != nil {
		t.Fatalf("a Pod nothing was replayed for reports %+v", scoped.Replay)
	}

	// Every point of this page is at or after the first live snapshot.
	refused := restartedStore(t, opts, first, &now, replaySeries("api", first, first.Add(5*time.Second)))
	if replay := refused.HistoryReliability(now).Replay; replay == nil || replay.PointsAccepted != 0 || replay.PointsRejected != 2 || !replay.ReplayedFrom.IsZero() {
		t.Fatalf("a collector that refused both replayed points reports %+v, want 0 accepted, 2 refused and no replayedFrom", replay)
	}

	from := first.Add(-30 * time.Second)
	store := restartedStore(t, opts, first, &now,
		replaySeries("api", append(everyFiveSeconds(from, first), first)...), // the last point is not older than the first live snapshot
		replaySeries("worker", everyFiveSeconds(first.Add(-10*time.Second), first)...))
	whole := store.HistoryReliability(now).Replay
	if want := (api.HistoryReplay{NodesReplayed: 1, NodesExpected: 1, ReplayedFrom: from, PointsAccepted: 8, PointsRejected: 1}); whole == nil || *whole != want {
		t.Fatalf("collector-wide replay block %+v, want %+v", whole, want)
	}
	if viaStatus := store.Reliability(now, time.Minute).History.Replay; viaStatus == nil || *viaStatus != *whole {
		t.Fatalf("status reads %+v, the history reliability %+v", viaStatus, whole)
	}
	_, scoped := store.ListPodHistoryWithReliability("team-a", "worker", "", now, replaySchema)
	if want := (api.HistoryReplay{NodesReplayed: 1, NodesExpected: 1, ReplayedFrom: first.Add(-10 * time.Second), PointsAccepted: 2}); scoped.Replay == nil || *scoped.Replay != want {
		t.Fatalf("the worker Pod's replay block %+v, want %+v: it counts that Pod's replayed points only", scoped.Replay, want)
	}
	if !scoped.ResetAt.Equal(store.HistoryReliability(now).ResetAt) || scoped.AvailableFrom.Before(first) {
		t.Fatalf("resetAt %s and availableFrom %s must still describe this generation, which started at %s", scoped.ResetAt, scoped.AvailableFrom, first)
	}
}

func TestHistoryIsCompleteAcrossARestartOnlyWhenTheReplayJoinsIt(t *testing.T) {
	first := time.Unix(1_800_000_000, 0).UTC()
	now := first.Add(20 * time.Second)
	opts := HistoryOptions{Duration: time.Minute, MaxSeries: 10, MaxPoints: 50, ContinuityGap: 10 * time.Second}
	windowStart := now.Add(-opts.Duration)
	completeness := func(store *Store, pod string) api.EvidenceCompleteness {
		_, reliability := store.ListPodHistoryWithReliability("team-a", pod, "", now, replaySchema)
		return reliability.Completeness
	}

	joined := restartedStore(t, opts, first, &now, replaySeries("api", everyFiveSeconds(windowStart, first)...))
	if got := completeness(joined, "api"); got != api.EvidenceComplete {
		t.Fatalf("a series replayed every 5 s from the start of the window up to the restart is %q, want complete", got)
	}
	if got := completeness(joined, "worker"); got != api.EvidencePartial {
		t.Fatalf("a series nothing was replayed for is %q 20 s into a 1 m window, want partial", got)
	}
	if got := joined.HistoryReliability(now).Completeness; got != api.EvidencePartial {
		t.Fatalf("the collector's history is %q while one series is partial", got)
	}

	// The same points, but the agent's buffer stops 15 s before the restart:
	// longer than the continuity gap, so the window has a hole in it.
	gap := restartedStore(t, opts, first, &now, replaySeries("api", everyFiveSeconds(windowStart, first.Add(-15*time.Second))...))
	if got := completeness(gap, "api"); got != api.EvidencePartial {
		t.Fatalf("a series with a 20 s hole before the restart is %q, want partial", got)
	}

	// A hole inside the replayed points: only the part that joins counts.
	holed := append(everyFiveSeconds(windowStart, first.Add(-30*time.Second)), everyFiveSeconds(first.Add(-10*time.Second), first)...)
	inner := restartedStore(t, opts, first, &now, replaySeries("api", holed...))
	if got := completeness(inner, "api"); got != api.EvidencePartial {
		t.Fatalf("a series whose replayed points have a 20 s hole is %q, want partial", got)
	}
}
