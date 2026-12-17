package tui

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/triage"
)

// generatedPod switches each signal the risk order reads on or off at random:
// use against the limit, cgroup events, pressure, Node pressure, a container
// that is not running, a recent termination and Pod cgroup events.
func generatedPod(random *rand.Rand, index int, now time.Time) api.PodSnapshot {
	const mib = 1 << 20
	on := func() bool { return random.Intn(2) == 0 }
	used := uint64(20 + random.Intn(10))
	if on() {
		used = uint64(90 + random.Intn(9))
	}
	memory := model.MemoryBreakdown{TotalBytes: used * mib, MaxKnown: on(), MaxBytes: 100 * mib, EventDeltasKnown: true}
	if on() {
		memory.AnonBytes = used * mib * 9 / 10
	} else {
		memory.FileBytes = used * mib * 9 / 10
	}
	if random.Intn(4) == 0 {
		memory.OOMKillEventsDelta = 1
	}
	if random.Intn(4) == 0 {
		memory.OOMEventsDelta = 1
	}
	if on() {
		memory.MaxEventsDelta = 1
	}
	if on() {
		memory.HighEventsDelta = 1
	}
	if on() {
		memory.PressureKnown, memory.PSIFullAvg10 = true, 2
	}
	namespace, name := fmt.Sprintf("ns-%d", random.Intn(3)), fmt.Sprintf("pod-%03d", index)
	pod := api.PodSnapshot{Namespace: namespace, PodName: name, NodeName: "node-a", CapturedAt: now,
		Freshness: api.EvidenceFreshnessFresh, Memory: memory}
	if on() {
		pod.Context.NodeMemoryPressure = "True"
	}
	if on() {
		pod.NotRunning = []api.NotRunningContainer{{Namespace: namespace, PodName: name, ContainerName: "sidecar"}}
	}
	if on() {
		pod.Context.LastTerminationKnown = true
		pod.Context.LastTerminationReason = []string{"OOMKilled", "Error"}[random.Intn(2)]
		pod.Context.LastTerminationFinishedAt = now.Add(-time.Minute)
	}
	if random.Intn(4) == 0 {
		pod.PodCgroup.LocalEventDeltasKnown, pod.PodCgroup.LocalMaxEventsDelta = true, 1
	}
	return pod
}

// The dashboard's risk sort and `triage --group-by pod` are two readers of one
// ranking (ADR 0035, section 8). Every Pod triage lists must stand in the same
// order in the dashboard, on any mix of signals. Approved difference: the
// dashboard also shows the Pods triage does not list.
func TestDashboardRiskOrderMatchesTriageOnGeneratedPods(t *testing.T) {
	now := time.Date(2026, time.March, 2, 9, 30, 0, 0, time.UTC)
	const staleAfter = time.Minute
	for seed := int64(1); seed <= 200; seed++ {
		random := rand.New(rand.NewSource(seed))
		pods := make([]api.PodSnapshot, 40)
		for index := range pods {
			pods[index] = generatedPod(random, index, now)
		}
		report := triage.Build(pods, triage.Options{AllNamespaces: true, MinSeverity: explain.SeverityInfo,
			GroupBy: triage.GroupByPod, Limit: 1000, StaleAfter: staleAfter}, now).Report
		listed := map[string]bool{}
		var fromTriage []string
		for _, finding := range report.Findings {
			key := finding.Target.Namespace + "/" + finding.Target.Name
			listed[key] = true
			fromTriage = append(fromTriage, key)
		}

		sorted := append([]api.PodSnapshot{}, pods...)
		SortPodsAt(sorted, sortRisk, now, staleAfter)
		var fromDashboard []string
		for _, pod := range sorted {
			if key := pod.Namespace + "/" + pod.PodName; listed[key] {
				fromDashboard = append(fromDashboard, key)
			}
		}

		if len(fromTriage) < 2 {
			continue
		}
		for index := range fromTriage {
			if fromTriage[index] != fromDashboard[index] {
				t.Fatalf("seed %d: the dashboard and triage disagree at rank %d: triage has %s, the dashboard has %s\ntriage:    %s\ndashboard: %s",
					seed, index+1, fromTriage[index], fromDashboard[index], strings.Join(fromTriage, " "), strings.Join(fromDashboard, " "))
			}
		}
	}
}
