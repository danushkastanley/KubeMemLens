package cost

import (
	"math/big"
	"math/rand"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func usd(memoryMicros int64) Prices {
	return Prices{Currency: "USD", MemoryMicrosPerGiBMonth: memoryMicros}
}

func TestEstimatePricesTheRequestThePeakAndTheRequestAbovePeak(t *testing.T) {
	block := Estimate(usd(3_200_000), Input{Pods: 1, Now: testNow, StartedAt: testNow.Add(-72 * time.Hour), Containers: []Container{
		{MemoryRequestBytes: 2 << 30, MemoryRequestKnown: true, PeakBytes: 768 << 20, PeakKnown: true},
	}})
	m := block.Memory
	if block.Currency != "USD" || block.HoursPerMonth != 730 || block.Pods != 0 || m.PricePerGiBMonth != "3.20" {
		t.Fatalf("block = %+v", block)
	}
	if m.Requested != (Amount{2 << 30, "6.40"}) || *m.Peak != (Amount{768 << 20, "2.40"}) || *m.RequestedAbovePeak != (Amount{1280 << 20, "4.00"}) {
		t.Fatalf("memory = %+v, peak %+v, above %+v", m, m.Peak, m.RequestedAbovePeak)
	}
	if m.PeakSince == nil || !m.PeakSince.Equal(testNow.Add(-72*time.Hour)) || len(block.Caveats) != 0 || block.CPU != nil || m.ContainersWithPeak != 1 {
		t.Fatalf("since %v, caveats %+v, cpu %+v", m.PeakSince, block.Caveats, block.CPU)
	}
}

// A container whose peak is above its request has nothing spare, and it
// must not cancel another container's spare request.
func TestRequestAbovePeakIsWorkedOutForEachContainer(t *testing.T) {
	block := Estimate(usd(1_000_000), Input{Pods: 1, Now: testNow, StartedAt: testNow.Add(-48 * time.Hour), Containers: []Container{
		{MemoryRequestBytes: 1 << 30, MemoryRequestKnown: true, PeakBytes: 3 << 30, PeakKnown: true},
		{MemoryRequestBytes: 4 << 30, MemoryRequestKnown: true, PeakBytes: 1 << 30, PeakKnown: true},
	}})
	m := block.Memory
	if m.Requested.PerMonth != "5.00" || m.Peak.PerMonth != "4.00" || *m.RequestedAbovePeak != (Amount{3 << 30, "3.00"}) {
		t.Fatalf("requested %+v, peak %+v, above %+v", m.Requested, m.Peak, m.RequestedAbovePeak)
	}
}

func caveatCodes(block Block) []string {
	codes := []string{}
	for _, c := range block.Caveats {
		if c.Text == "" {
			codes = append(codes, "EMPTY-TEXT")
		}
		codes = append(codes, c.Code)
	}
	return codes
}

func TestCaveatsSayWhatAnAmountLeavesOut(t *testing.T) {
	full := Container{MemoryRequestBytes: 1 << 30, MemoryRequestKnown: true, PeakBytes: 1 << 29, PeakKnown: true, CPURequestMillis: 250, CPURequestKnown: true}
	noRequest := Container{PeakBytes: 1 << 29, PeakKnown: true}
	zeroRequest := Container{MemoryRequestKnown: true, PeakBytes: 1 << 29, PeakKnown: true}
	noPeak := Container{MemoryRequestBytes: 1 << 30, MemoryRequestKnown: true}
	old := testNow.Add(-48 * time.Hour)
	for name, tc := range map[string]struct {
		input Input
		want  []string
	}{
		"a young container":       {Input{Pods: 1, StartedAt: testNow.Add(-23 * time.Hour), Containers: []Container{full}}, []string{PeakWindowShort}},
		"exactly a day old":       {Input{Pods: 1, StartedAt: testNow.Add(-24 * time.Hour), Containers: []Container{full}}, []string{}},
		"an unknown start":        {Input{Pods: 1, Containers: []Container{full}}, []string{PeakWindowUnknown}},
		"a start in the future":   {Input{Pods: 1, StartedAt: testNow.Add(time.Minute), Containers: []Container{full}}, []string{PeakWindowUnknown}},
		"a container, no request": {Input{Pods: 1, StartedAt: old, Containers: []Container{full, noRequest, zeroRequest}}, []string{RequestNotSet}},
		"a container, no peak":    {Input{Pods: 1, StartedAt: old, Containers: []Container{full, noPeak}}, []string{PeakUnavailable}},
		"a workload":              {Input{Pods: 3, StartedAt: old, Containers: []Container{full, full, full}}, []string{ReplicasDiffer}},
		"nothing with a peak":     {Input{Pods: 1, StartedAt: testNow.Add(-time.Hour), Containers: []Container{noPeak}}, []string{PeakUnavailable}},
	} {
		tc.input.Now = testNow
		block := Estimate(usd(2_000_000), tc.input)
		got := caveatCodes(block)
		if len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
			t.Errorf("%s: caveats %v, want %v", name, got, tc.want)
		}
	}
	block := Estimate(usd(2_000_000), Input{Pods: 1, Now: testNow, StartedAt: old, Containers: []Container{full, noRequest, zeroRequest, noPeak}})
	m := block.Memory
	if m.ContainersWithoutRequest != 2 || m.ContainersWithoutPeak != 1 || m.ContainersWithPeak != 1 || m.Requested != (Amount{2 << 30, "4.00"}) || *m.Peak != (Amount{1 << 29, "1.00"}) {
		t.Fatalf("memory = %+v, peak %+v", m, m.Peak)
	}
	none := Estimate(usd(2_000_000), Input{Pods: 1, Now: testNow, StartedAt: old, Containers: []Container{noPeak}})
	if none.Memory.Peak != nil || none.Memory.RequestedAbovePeak != nil || none.Memory.PeakSince != nil || none.Memory.Requested.PerMonth != "2.00" {
		t.Fatalf("with no peak reading: %+v", none.Memory)
	}
	if pods := Estimate(usd(1), Input{Pods: 3, Now: testNow}).Pods; pods != 3 {
		t.Fatalf("a workload's block names %d Pods", pods)
	}
}

func TestCPURequestIsPricedOnlyWhenACPUPriceIsGiven(t *testing.T) {
	input := Input{Pods: 1, Now: testNow, StartedAt: testNow.Add(-48 * time.Hour), Containers: []Container{
		{MemoryRequestBytes: 1 << 30, MemoryRequestKnown: true, PeakBytes: 1, PeakKnown: true, CPURequestMillis: 250, CPURequestKnown: true},
		{MemoryRequestBytes: 1 << 30, MemoryRequestKnown: true, PeakBytes: 1, PeakKnown: true, CPURequestMillis: 500, CPURequestKnown: true},
		{CPURequestMillis: 900}, {CPURequestKnown: true},
	}}
	if block := Estimate(usd(1), input); block.CPU != nil {
		t.Fatalf("CPU priced with no CPU price: %+v", block.CPU)
	}
	prices := usd(1)
	prices.CPUMicrosPerCoreMonth, prices.CPUKnown = 24_000_000, true
	cpu := Estimate(prices, input).CPU
	if cpu == nil || *cpu != (CPU{PricePerCoreMonth: "24.00", RequestedMillis: 750, RequestedPerMonth: "18.00", ContainersWithoutRequest: 2}) {
		t.Fatalf("cpu = %+v", cpu)
	}
}

func TestAmountsRoundHalfUpToTwoPlaces(t *testing.T) {
	for _, tc := range []struct {
		micros int64
		bytes  uint64
		want   string
	}{
		{5_000, 1 << 30, "0.01"}, {4_999, 1 << 30, "0.00"}, {15_000, 1 << 30, "0.02"}, {1_005_000, 1 << 30, "1.01"},
		{1_000_000, 1 << 29, "0.50"}, {1_000_000, 0, "0.00"}, {0, 1 << 40, "0.00"},
		{999_999_999_999_999_999, 1 << 62, "4294967295999999995705.03"},
	} {
		got := Estimate(usd(tc.micros), Input{Now: testNow, Containers: []Container{{MemoryRequestBytes: tc.bytes, MemoryRequestKnown: true}}}).Memory.Requested.PerMonth
		if tc.bytes == 0 {
			got = Estimate(usd(tc.micros), Input{Now: testNow}).Memory.Requested.PerMonth
		}
		if got != tc.want {
			t.Errorf("%d micros per GiB for %d bytes = %s, want %s", tc.micros, tc.bytes, got, tc.want)
		}
	}
	for micros, want := range map[int64]string{3_200_000: "3.20", 1_234_567: "1.234567", 0: "0.00", 5: "0.000005", 24_000_000: "24.00", 100_000: "0.10"} {
		if got := formatMicros(micros); got != want {
			t.Errorf("formatMicros(%d) = %s, want %s", micros, got, want)
		}
	}
}

// Generated inputs against exact rational arithmetic: every amount is the
// exact product rounded half up to a cent, whatever the sizes.
func TestEstimateMatchesExactArithmeticOnGeneratedInputs(t *testing.T) {
	exact := func(bytes *big.Int, micros int64) string {
		value := new(big.Rat).SetFrac(new(big.Int).Mul(bytes, big.NewInt(micros)), new(big.Int).Mul(big.NewInt(1<<30), big.NewInt(1_000_000)))
		value.Mul(value, big.NewRat(100, 1)).Add(value, big.NewRat(1, 2))
		cents := new(big.Int).Div(value.Num(), value.Denom())
		whole, fraction := new(big.Int).DivMod(cents, big.NewInt(100), new(big.Int))
		text := whole.String() + "."
		if fraction.Int64() < 10 {
			text += "0"
		}
		return text + fraction.String()
	}
	for seed := int64(0); seed < 300; seed++ {
		r := rand.New(rand.NewSource(seed))
		prices := usd(r.Int63n(1_000_000_000_000))
		input := Input{Pods: 1 + r.Intn(3), Now: testNow, StartedAt: testNow.Add(-48 * time.Hour)}
		requested, peak, above := new(big.Int), new(big.Int), new(big.Int)
		for i := r.Intn(8); i > 0; i-- {
			c := Container{MemoryRequestBytes: uint64(r.Int63n(1 << 38)), MemoryRequestKnown: r.Intn(5) > 0, PeakBytes: uint64(r.Int63n(1 << 38)), PeakKnown: r.Intn(5) > 0}
			input.Containers = append(input.Containers, c)
			if !c.MemoryRequestKnown || c.MemoryRequestBytes == 0 {
				continue
			}
			requested.Add(requested, new(big.Int).SetUint64(c.MemoryRequestBytes))
			if !c.PeakKnown {
				continue
			}
			peak.Add(peak, new(big.Int).SetUint64(c.PeakBytes))
			if c.MemoryRequestBytes > c.PeakBytes {
				above.Add(above, new(big.Int).SetUint64(c.MemoryRequestBytes-c.PeakBytes))
			}
		}
		m := Estimate(prices, input).Memory
		if m.Requested.Bytes != requested.Uint64() || m.Requested.PerMonth != exact(requested, prices.MemoryMicrosPerGiBMonth) {
			t.Fatalf("seed %d: requested %+v, want %s bytes at %s", seed, m.Requested, requested, exact(requested, prices.MemoryMicrosPerGiBMonth))
		}
		if m.Peak == nil {
			if m.ContainersWithPeak != 0 || m.RequestedAbovePeak != nil {
				t.Fatalf("seed %d: no peak but %+v", seed, m)
			}
			continue
		}
		if m.Peak.Bytes != peak.Uint64() || m.Peak.PerMonth != exact(peak, prices.MemoryMicrosPerGiBMonth) ||
			m.RequestedAbovePeak.Bytes != above.Uint64() || m.RequestedAbovePeak.PerMonth != exact(above, prices.MemoryMicrosPerGiBMonth) {
			t.Fatalf("seed %d: peak %+v above %+v, want %s and %s bytes", seed, m.Peak, m.RequestedAbovePeak, peak, above)
		}
		if m.RequestedAbovePeak.Bytes > m.Requested.Bytes {
			t.Fatalf("seed %d: more spare than requested: %+v", seed, m)
		}
	}
}
