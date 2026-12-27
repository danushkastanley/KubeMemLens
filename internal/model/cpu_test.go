package model

import (
	"math/rand"
	"testing"
)

func generatedCPU(r *rand.Rand) CPU {
	periods := uint64(r.Intn(1000))
	throttled := uint64(0)
	if periods > 0 {
		throttled = uint64(r.Intn(int(periods) + 1))
	}
	return CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, UsageKnown: r.Intn(10) > 0, UsageMicros: uint64(r.Intn(1 << 20)),
		ThrottlingKnown: r.Intn(10) > 0, Periods: periods, ThrottledPeriods: throttled, ThrottledMicros: throttled * uint64(r.Intn(90000))}
}

// Deltas are known only between two readings of one cgroup that both carry
// the counters, and then they are exactly the differences. A counter that
// went backwards means the cgroup was created again: nothing is claimed.
func TestCPUDeltasOverGeneratedReadings(t *testing.T) {
	for seed := int64(0); seed < 500; seed++ {
		r := rand.New(rand.NewSource(seed))
		previous, current := generatedCPU(r), generatedCPU(r)
		got := current.WithDeltas(previous)
		comparable := current.ThrottlingKnown && previous.ThrottlingKnown && current.UsageKnown && previous.UsageKnown &&
			current.Periods >= previous.Periods && current.ThrottledPeriods >= previous.ThrottledPeriods &&
			current.ThrottledMicros >= previous.ThrottledMicros && current.UsageMicros >= previous.UsageMicros
		if got.DeltaKnown != comparable {
			t.Fatalf("seed %d: deltaKnown = %t for %+v after %+v", seed, got.DeltaKnown, current, previous)
		}
		if !comparable {
			if got.PeriodsDelta != 0 || got.ThrottledPeriodsDelta != 0 || got.ThrottledMicrosDelta != 0 || got.UsageMicrosDelta != 0 {
				t.Fatalf("seed %d: unknown deltas carry values: %+v", seed, got)
			}
			if _, ok := got.ThrottledShare(); ok {
				t.Fatalf("seed %d: a share is known without deltas", seed)
			}
			continue
		}
		if got.PeriodsDelta != current.Periods-previous.Periods || got.ThrottledPeriodsDelta != current.ThrottledPeriods-previous.ThrottledPeriods ||
			got.ThrottledMicrosDelta != current.ThrottledMicros-previous.ThrottledMicros || got.UsageMicrosDelta != current.UsageMicros-previous.UsageMicros {
			t.Fatalf("seed %d: deltas %+v for %+v after %+v", seed, got, current, previous)
		}
		share, ok := got.ThrottledShare()
		switch {
		case got.PeriodsDelta == 0 || got.ThrottledPeriodsDelta > got.PeriodsDelta:
			if ok {
				t.Fatalf("seed %d: share %v is known over %d periods with %d throttled", seed, share, got.PeriodsDelta, got.ThrottledPeriodsDelta)
			}
		case !ok || share < 0 || share > 1 || share != float64(got.ThrottledPeriodsDelta)/float64(got.PeriodsDelta):
			t.Fatalf("seed %d: share %v (known %t) for %d of %d", seed, share, ok, got.ThrottledPeriodsDelta, got.PeriodsDelta)
		}
		// Cumulative values are not changed, and stale deltas do not survive.
		again := got.WithDeltas(CPU{})
		if again.DeltaKnown || again.PeriodsDelta != 0 || again.Periods != current.Periods || again.QuotaMicros != current.QuotaMicros {
			t.Fatalf("seed %d: deltas against an unknown reading: %+v", seed, again)
		}
	}
}

// Five seconds of a container held to a tenth of a CPU: 50 periods, 49
// throttled.
func TestCPUThrottledShareOfOneInterval(t *testing.T) {
	before := CPU{UsageKnown: true, UsageMicros: 1_000_000, ThrottlingKnown: true, Periods: 124, ThrottledPeriods: 124, ThrottledMicros: 9_000_000}
	after := CPU{UsageKnown: true, UsageMicros: 1_500_000, ThrottlingKnown: true, Periods: 174, ThrottledPeriods: 173, ThrottledMicros: 13_400_000}
	got := after.WithDeltas(before)
	if share, ok := got.ThrottledShare(); !ok || share != 0.98 || got.ThrottledMicrosDelta != 4_400_000 || got.UsageMicrosDelta != 500_000 {
		t.Fatalf("interval = %+v, share %v (known %t); want 49 of 50 periods", got, share, ok)
	}
}

// A reading that arrives with numbers but without their known flag, as one
// decoded from the wire may, has no share: the flag decides, not the values.
func TestCPUShareNeedsItsKnownFlag(t *testing.T) {
	unflagged := CPU{Periods: 10, ThrottledPeriods: 5, PeriodsDelta: 10, ThrottledPeriodsDelta: 5}
	if share, ok := unflagged.ThrottledShare(); ok {
		t.Fatalf("a share of %v is known without deltaKnown", share)
	}
	if share, ok := unflagged.ThrottledShareSinceStart(); ok {
		t.Fatalf("a share since start of %v is known without throttlingKnown", share)
	}
}

// Only the comparison of two readings sets deltas. A reading that arrives
// with deltas, and has no earlier reading, loses them.
func TestEventDeltasNeverKeepCPUDeltasThatWereSentIn(t *testing.T) {
	sent := CPU{UsageKnown: true, UsageMicros: 9, ThrottlingKnown: true, Periods: 10, ThrottledPeriods: 5, DeltaKnown: true, PeriodsDelta: 10, ThrottledPeriodsDelta: 5}
	first := WithEventDeltas(MemoryBreakdown{CPU: sent}, MemoryBreakdown{}, false)
	if first.CPU.DeltaKnown || first.CPU.PeriodsDelta != 0 || first.CPU.ThrottledPeriodsDelta != 0 || first.CPU.Periods != 10 {
		t.Fatalf("a first reading kept deltas it was sent: %+v", first.CPU)
	}
	next := WithEventDeltas(MemoryBreakdown{CPU: sent}, MemoryBreakdown{CPU: CPU{UsageKnown: true, UsageMicros: 4, ThrottlingKnown: true, Periods: 6, ThrottledPeriods: 4}}, true)
	if !next.CPU.DeltaKnown || next.CPU.PeriodsDelta != 4 || next.CPU.ThrottledPeriodsDelta != 1 {
		t.Fatalf("the next reading's deltas are %+v, want 1 of 4 periods", next.CPU)
	}
	pod := WithPodCgroupDeltas(PodCgroupMemory{CPU: sent}, PodCgroupMemory{}, false)
	if pod.CPU.DeltaKnown || pod.CPU.PeriodsDelta != 0 {
		t.Fatalf("a first Pod cgroup reading kept deltas it was sent: %+v", pod.CPU)
	}
}
