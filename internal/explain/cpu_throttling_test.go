package explain

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/model"
)

func throttledCPU(periods, throttled uint64) model.CPU {
	return model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, UsageKnown: true, ThrottlingKnown: true,
		Periods: 1000, ThrottledPeriods: 100, DeltaKnown: true, PeriodsDelta: periods, ThrottledPeriodsDelta: throttled, ThrottledMicrosDelta: throttled * 80000}
}

func podWithCPU(memory model.MemoryBreakdown, container, podCgroup model.CPU) api.PodSnapshot {
	now := time.Unix(1_800_000_000, 0).UTC()
	memory.CPU = container
	measured := api.ContainerSnapshot{Namespace: "shop", PodName: "api", PodUID: "uid", ContainerName: "worker", ContainerID: "id", CapturedAt: now,
		Memory: memory, Context: api.ContainerContext{CPU: api.CPUResources{LimitKnown: true, LimitMillis: 100}}}
	summed := memory
	summed.CPU = model.CPU{}
	return api.PodSnapshot{Namespace: "shop", PodName: "api", PodUID: "uid", CapturedAt: now, Memory: summed,
		Containers: []api.ContainerSnapshot{measured}, PodCgroup: model.PodCgroupMemory{CPU: podCgroup}}
}

var balanced = model.MemoryBreakdown{TotalBytes: 100 * mib, AnonBytes: 55 * mib, FileBytes: 30 * mib, SlabBytes: 5 * mib}

// The rule of ADR 0041: at least 20 periods in the last interval, a quarter
// throttled is medium and three quarters is high. The share since the cgroup
// was created decides nothing.
func TestCPUThrottledRuleAtItsBoundaries(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	for name, test := range map[string]struct {
		cpu       model.CPU
		diagnosis Diagnosis
		severity  Severity
	}{
		"49 of 50":                        {throttledCPU(50, 49), DiagnosisCPUThrottled, SeverityHigh},
		"exactly three quarters":          {throttledCPU(40, 30), DiagnosisCPUThrottled, SeverityHigh},
		"just under three quarters":       {throttledCPU(40, 29), DiagnosisCPUThrottled, SeverityMedium},
		"exactly a quarter":               {throttledCPU(40, 10), DiagnosisCPUThrottled, SeverityMedium},
		"just under a quarter":            {throttledCPU(41, 10), DiagnosisNormal, SeverityInfo},
		"exactly 20 periods":              {throttledCPU(20, 20), DiagnosisCPUThrottled, SeverityHigh},
		"19 periods, all throttled":       {throttledCPU(19, 19), DiagnosisNormal, SeverityInfo},
		"no interval yet":                 {model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, ThrottlingKnown: true, Periods: 500, ThrottledPeriods: 499}, DiagnosisNormal, SeverityInfo},
		"throttled at start, quiet since": {func() model.CPU { c := throttledCPU(50, 0); c.ThrottledPeriods = 990; return c }(), DiagnosisNormal, SeverityInfo},
		"nothing read":                    {model.CPU{}, DiagnosisNormal, SeverityInfo},
	} {
		result := AnalyzePodAt(podWithCPU(balanced, test.cpu, model.CPU{}), now)
		if result.Diagnosis != test.diagnosis || result.Severity != test.severity {
			t.Errorf("%s: %s/%s, want %s/%s", name, result.Diagnosis, result.Severity, test.diagnosis, test.severity)
		}
		if (result.CPUThrottling != nil) != (test.diagnosis == DiagnosisCPUThrottled) {
			t.Errorf("%s: typed throttling evidence present=%t", name, result.CPUThrottling != nil)
		}
	}
}

func TestCPUThrottledSaysWhatWasCountedAndNamesNoContainer(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	result := AnalyzePodAt(podWithCPU(balanced, throttledCPU(50, 49), model.CPU{}), now)
	text := strings.Join(result.Signals, "\n")
	for _, want := range []string{"a container was throttled in 98% of its CPU periods in the last interval (49 of 50), for 3.92s in total",
		"its CPU quota is 10ms in each 100ms period; the Kubernetes CPU limit is 100m", "since the cgroup was created, 10% of its CPU periods were throttled"} {
		if !strings.Contains(text, want) {
			t.Errorf("signals lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text+result.Summary+result.LikelyExplanation, "worker") {
		t.Fatal("the container's name, which its owner chose, is in a sentence")
	}
	throttling := result.CPUThrottling
	if throttling.Container != "worker" || throttling.PodCgroup || throttling.Percent() != 98 || !throttling.LimitKnown || throttling.LimitMillis != 100 ||
		throttling.Periods != 50 || throttling.ThrottledPeriods != 49 || throttling.QuotaMicros != 10000 {
		t.Fatalf("typed evidence = %+v", throttling)
	}
	if result.Confidence != ConfidenceHigh || !slices.Contains(result.Caveats, cpuThrottledCaveat) || result.EvidenceWindow.ObservationEnd.IsZero() {
		t.Fatalf("confidence %s, caveats %q, window %+v", result.Confidence, result.Caveats, result.EvidenceWindow)
	}

	// The Pod cgroup decides when it is the more throttled, and names itself.
	pod := AnalyzePodAt(podWithCPU(balanced, throttledCPU(50, 20), throttledCPU(50, 45)), now)
	if pod.CPUThrottling == nil || !pod.CPUThrottling.PodCgroup || pod.CPUThrottling.Container != "" || pod.CPUThrottling.LimitKnown ||
		!strings.Contains(pod.Signals[0], "the Pod cgroup was throttled in 90%") || pod.Severity != SeverityHigh ||
		!strings.Contains(pod.Signals[1], "its CPU quota is 10ms") || strings.Contains(strings.Join(pod.Signals, "\n"), "Kubernetes CPU limit") {
		t.Fatalf("Pod cgroup result = %+v, %q", pod.CPUThrottling, pod.Signals)
	}
	// A tie goes to the container, which a reader can act on.
	if tie := AnalyzePodAt(podWithCPU(balanced, throttledCPU(50, 45), throttledCPU(50, 45)), now); tie.CPUThrottling.PodCgroup {
		t.Fatal("a tie went to the Pod cgroup")
	}
	// A cgroup with no quota of its own can be throttled through its parent.
	unlimited := throttledCPU(50, 49)
	unlimited.Unlimited, unlimited.QuotaMicros = true, 0
	if result := AnalyzePodAt(podWithCPU(balanced, unlimited, model.CPU{}), now); result.Diagnosis != DiagnosisCPUThrottled ||
		strings.Contains(strings.Join(result.Signals, "\n"), "quota is") || result.CPUThrottling.PeriodMicros != 0 {
		t.Fatalf("an unlimited cgroup: %s, %q", result.Diagnosis, result.Signals)
	}
	// No quota known: the share still decides, and no quota line is invented.
	noQuota := throttledCPU(50, 49)
	noQuota.Known, noQuota.QuotaMicros, noQuota.PeriodMicros = false, 0, 0
	if result := AnalyzePodAt(podWithCPU(balanced, noQuota, model.CPU{}), now); result.Diagnosis != DiagnosisCPUThrottled || strings.Contains(strings.Join(result.Signals, "\n"), "quota is") {
		t.Fatalf("without cpu.max: %s, %q", result.Diagnosis, result.Signals)
	}
}

// Precedence, against every diagnosis the memory rules can produce: a memory
// problem keeps its diagnosis and severity and gains one line; a composition
// diagnosis or normal becomes cpu-throttled and keeps its earlier signals.
func TestCPUThrottledPrecedenceAgainstEveryMemoryDiagnosis(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	random := rand.New(rand.NewPCG(41, 12))
	seen := map[Diagnosis]int{}
	for range 4000 {
		total := (10 + random.Uint64N(500)) * mib
		memory := model.MemoryBreakdown{TotalBytes: total, AnonBytes: random.Uint64N(total), SlabBytes: random.Uint64N(total / 4)}
		memory.FileBytes = random.Uint64N(total - memory.AnonBytes + 1)
		memory.ShmemBytes = random.Uint64N(memory.FileBytes + 1)
		memory.DirtyBytes = random.Uint64N(memory.FileBytes + 1)
		switch random.IntN(6) {
		case 0:
			memory.MaxKnown, memory.MaxBytes = true, total+random.Uint64N(total/5+1)
		case 1:
			memory.EventDeltasKnown, memory.OOMKillEventsDelta = true, 1
		case 2:
			memory.PressureKnown, memory.PSISomeAvg10, memory.PSIFullAvg10 = true, 30, 5
		}
		plain := podWithCPU(memory, model.CPU{}, model.CPU{})
		throttled := podWithCPU(memory, throttledCPU(50, 20+random.Uint64N(31)), model.CPU{})
		if random.IntN(8) == 0 {
			entry := api.NotRunningContainer{Namespace: "shop", PodName: "api", PodUID: "uid", ContainerName: "sidecar", ContainerID: "id-2",
				State: api.ContainerState{Kind: api.ContainerStateWaiting, Reason: "CrashLoopBackOff"}}
			plain.NotRunning, throttled.NotRunning = []api.NotRunningContainer{entry}, []api.NotRunningContainer{entry}
		}
		if random.IntN(12) == 0 {
			plain.Context.NodeMemoryPressure, throttled.Context.NodeMemoryPressure = "True", "True"
		}
		before, after := AnalyzePodAt(plain, now), AnalyzePodAt(throttled, now)
		seen[before.Diagnosis]++
		if before.CPUThrottling != nil || after.CPUThrottling == nil {
			t.Fatalf("typed evidence: before %v, after %v", before.CPUThrottling, after.CPUThrottling)
		}
		if before.Severity != SeverityInfo {
			if after.Diagnosis != before.Diagnosis || after.Severity != before.Severity || after.Summary != before.Summary ||
				!slices.Equal(after.Signals, append(slices.Clone(before.Signals), alsoThrottledSignal)) {
				t.Fatalf("%s was changed by throttling: now %s/%s, signals %q", before.Diagnosis, after.Diagnosis, after.Severity, after.Signals)
			}
			continue
		}
		wantSeverity := SeverityMedium
		if after.CPUThrottling.Share >= 0.75 {
			wantSeverity = SeverityHigh
		}
		if after.Diagnosis != DiagnosisCPUThrottled || after.Severity != wantSeverity {
			t.Fatalf("%s with %d%% throttled became %s/%s, want cpu-throttled/%s", before.Diagnosis, after.CPUThrottling.Percent(), after.Diagnosis, after.Severity, wantSeverity)
		}
		for _, signal := range before.Signals {
			if !slices.Contains(after.Signals, signal) {
				t.Fatalf("cpu-throttled over %s lost the signal %q", before.Diagnosis, signal)
			}
		}
	}
	for _, diagnosis := range []Diagnosis{DiagnosisOOMRisk, DiagnosisPressure, DiagnosisLimitRisk, DiagnosisNotRunning, DiagnosisNormal, DiagnosisRSSHeavy, DiagnosisCacheHeavy} {
		if seen[diagnosis] == 0 {
			t.Errorf("the generated Pods never produced %s, so its precedence is not checked (%v)", diagnosis, seen)
		}
	}
}

// An evicted Pod stays evicted; its eviction outranks everything.
func TestAnEvictedPodIsNotDiagnosedAsThrottled(t *testing.T) {
	pod := podWithCPU(balanced, throttledCPU(50, 49), model.CPU{})
	pod.Context.Disruption = api.PodDisruption{Evicted: true, EvictionResource: "memory", EvictionCause: api.EvictionCauseNodePressure}
	if result := AnalyzePodAt(pod, pod.CapturedAt); result.Diagnosis != DiagnosisEvicted || result.Severity != SeverityHigh {
		t.Fatalf("an evicted, throttled Pod is %s/%s", result.Diagnosis, result.Severity)
	}
}
