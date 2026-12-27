package main

import (
	"encoding/json"
	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/model"
	"github.com/danushkastanley/kube-memlens/internal/recommend"
	"time"
)

var fixtureTime = time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC)

func memoryValue(in Memory) model.MemoryBreakdown {
	m := model.MemoryBreakdown{TotalBytes: in.Charge, AnonBytes: in.Anon, FileBytes: in.File,
		ShmemBytes: in.Shmem, SlabBytes: in.Slab, SlabUnreclaimableBytes: in.SlabUnreclaimable, DirtyBytes: in.Dirty, WritebackBytes: in.Writeback,
		SocketBytes: in.Socket, PageTableBytes: in.PageTables}
	for _, c := range []struct {
		value *uint64
		bytes *uint64
		known *bool
	}{
		{in.Min, &m.MinBytes, &m.MinKnown}, {in.Low, &m.LowBytes, &m.LowKnown},
		{in.High, &m.HighBytes, &m.HighKnown}, {in.Max, &m.MaxBytes, &m.MaxKnown},
	} {
		if c.value != nil {
			*c.bytes, *c.known = *c.value, true
		}
	}
	m.LocalEventsKnown = in.LocalEvents
	if in.LocalEvents {
		m.LocalEventDeltasKnown = in.DeltasKnown
		m.LocalOOMEvents, m.LocalOOMKillEvents, m.LocalMaxEvents, m.LocalHighEvents = in.OOM, in.OOMKill, in.MaxEvents, in.HighEvents
		m.LocalOOMEventsDelta, m.LocalOOMKillEventsDelta, m.LocalMaxEventsDelta, m.LocalHighEventsDelta = in.OOM, in.OOMKill, in.MaxEvents, in.HighEvents
	} else {
		m.EventDeltasKnown = in.DeltasKnown
		m.OOMEvents, m.OOMKillEvents, m.MaxEvents, m.HighEvents = in.OOM, in.OOMKill, in.MaxEvents, in.HighEvents
		m.OOMEventsDelta, m.OOMKillEventsDelta, m.MaxEventsDelta, m.HighEventsDelta = in.OOM, in.OOMKill, in.MaxEvents, in.HighEvents
	}
	if in.PSISome != nil && in.PSIFull != nil {
		m.PressureKnown = true
		m.PSISomeAvg10, m.PSIFullAvg10 = *in.PSISome, *in.PSIFull
	}
	return m
}

func fixturePod(in Memory) api.PodSnapshot {
	m := memoryValue(in)
	c := api.ContainerSnapshot{ContainerName: "fixture", ContainerID: "fixture-runtime", Memory: m, CapturedAt: fixtureTime,
		DeltaWindowKnown: in.DeltasKnown, DeltaStartedAt: fixtureTime.Add(-5 * time.Second)}
	if in.Stale {
		c.Freshness = api.EvidenceFreshnessStale
	}
	pod := api.PodSnapshot{Namespace: "fixture", PodName: "fixture", PodUID: "fixture-pod", NodeName: "fixture-node",
		CapturedAt: fixtureTime, Memory: m, Containers: []api.ContainerSnapshot{c}, Freshness: c.Freshness}
	if in.TerminationAgeSeconds != nil {
		pod.Context.LastTerminationKnown = true
		pod.Context.LastTerminationReason = "OOMKilled"
		pod.Context.LastTerminationFinishedAt = fixtureTime.Add(-time.Duration(*in.TerminationAgeSeconds) * time.Second)
	}
	if in.NodePressure {
		pod.Context.NodeMemoryPressure = "True"
	}
	return withEviction(withNotRunning(withThrottling(pod, in), in), in)
}

// withThrottling sets the measured container's CPU evidence as the collector
// would after two scans (ADR 0041). Like withEviction it goes through JSON, so
// the evaluator also builds against a base revision without the fields.
func withThrottling(pod api.PodSnapshot, in Memory) api.PodSnapshot {
	deltas := map[string]string{
		"high":            `"periods":400,"throttledPeriods":120,"periodsDelta":50,"throttledPeriodsDelta":49,"throttledMicrosDelta":4000000`,
		"medium":          `"periods":400,"throttledPeriods":120,"periodsDelta":50,"throttledPeriodsDelta":20,"throttledMicrosDelta":900000`,
		"below-threshold": `"periods":400,"throttledPeriods":300,"periodsDelta":50,"throttledPeriodsDelta":5,"throttledMicrosDelta":100000`,
		"few-periods":     `"periods":10,"throttledPeriods":10,"periodsDelta":10,"throttledPeriodsDelta":10,"throttledMicrosDelta":900000`,
	}[in.Throttled]
	if deltas == "" || len(pod.Containers) == 0 {
		return pod
	}
	cpu := `{"known":true,"quotaMicros":10000,"periodMicros":100000,"usageKnown":true,"throttlingKnown":true,"deltaKnown":true,` + deltas + `}`
	container := &pod.Containers[0]
	if err := json.Unmarshal([]byte(`{"cpu":`+cpu+`}`), &container.Memory); err != nil {
		panic(err) // the documents above are constants
	}
	if err := json.Unmarshal([]byte(`{"cpu":{"limitKnown":true,"limitMillis":100}}`), &container.Context); err != nil {
		panic(err)
	}
	return pod
}

// withEviction marks the Pod as evicted, as the agent would classify the
// kubelet's message (ADR 0040). The context is set through its JSON form so
// that this evaluator also builds against a base revision from before the
// field existed: compare_revision.py runs it there, and that revision then
// shows how it diagnosed the same Pod.
func withEviction(pod api.PodSnapshot, in Memory) api.PodSnapshot {
	disruption := map[string]string{
		"node-pressure-memory": `{"evicted":true,"evictionResource":"memory","evictionCause":"node-pressure","disruptionReason":"TerminationByKubelet"}`,
		"pod-limit-storage":    `{"evicted":true,"evictionResource":"ephemeral-storage","evictionCause":"pod-limit"}`,
		"unclassified":         `{"evicted":true,"evictionResource":"unknown","evictionCause":"unknown"}`,
	}[in.Evicted]
	if disruption == "" {
		return pod
	}
	if err := json.Unmarshal([]byte(`{"disruption":`+disruption+`}`), &pod.Context); err != nil {
		panic(err) // the three documents above are constants
	}
	return pod
}

func predict(c Case) (Prediction, error) {
	switch c.Family {
	case "memory":
		finding := explain.AnalyzePodAt(fixturePod(*c.Memory), fixtureTime)
		return Prediction{Diagnosis: string(finding.Diagnosis), Confidence: string(finding.Confidence),
			Recommendations: recommend.ForFinding(finding), Abstain: finding.Diagnosis == explain.DiagnosisNormal || finding.Diagnosis == explain.DiagnosisMixed}, nil
	case "qos":
		pod := fixturePod(*c.Memory)
		finding := explain.InterpretMemoryQoS(pod.Containers[0])
		checks := recommend.ForPodMemoryQoS([]api.PodSnapshot{pod})
		return Prediction{Diagnosis: string(finding.State), Confidence: string(finding.Confidence), Recommendations: checks, Abstain: len(checks) == 0}, nil
	case "volume":
		return predictVolume(c)
	default:
		return predictReplica(c)
	}
}

// withNotRunning adds a sidecar that Kubernetes reports as not running, and
// drops the measured container when nothing is measured (ADR 0037).
func withNotRunning(pod api.PodSnapshot, in Memory) api.PodSnapshot {
	if in.NotRunning == "" {
		return pod
	}
	state := api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}
	var last api.ContainerContext
	switch in.NotRunning {
	case "terminated-error":
		state = api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "Error", ExitCode: 1, FinishedAt: fixtureTime.Add(-time.Minute)}
	case "terminated-oom-killed":
		state = api.ContainerState{Kind: api.ContainerStateTerminated, Reason: "OOMKilled", ExitCode: 137, FinishedAt: fixtureTime.Add(-time.Minute)}
	case "waiting-after-oom":
		last = api.ContainerContext{LastTerminationKnown: true, LastTerminationReason: pod.Context.LastTerminationReason,
			LastTerminationFinishedAt: pod.Context.LastTerminationFinishedAt}
	}
	pod.NotRunning = []api.NotRunningContainer{{Namespace: pod.Namespace, PodName: pod.PodName, PodUID: pod.PodUID, ContainerName: "fixture-sidecar",
		ContainerID: "fixture-sidecar-runtime", NodeName: pod.NodeName, State: state, Context: last}}
	if in.NothingMeasured {
		pod.Containers, pod.Memory, pod.Freshness = nil, model.MemoryBreakdown{}, ""
	}
	return pod
}
