package cgroup

import (
	"math"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

// The two files in the form a kind v1.37.0 node (kernel 7.0.14) wrote them on
// 26 December 2026, for a container with a 100m CPU limit running a busy loop
// and for one with no CPU limit. The keys, their order, cpu.max and the usage
// and throttling values are as read; the user and system split is filled in.
const (
	throttledCPUMax  = "10000 100000\n"
	throttledCPUStat = "usage_usec 1749788\nuser_usec 1731000\nsystem_usec 18788\nnice_usec 0\nnr_periods 174\nnr_throttled 173\nthrottled_usec 9446361\nnr_bursts 0\nburst_usec 0\n"
	unlimitedCPUMax  = "max 100000\n"
	idleCPUStat      = "usage_usec 13394\nuser_usec 5458\nsystem_usec 7936\nnice_usec 0\nnr_periods 0\nnr_throttled 0\nthrottled_usec 0\nnr_bursts 0\nburst_usec 0\n"
	// A cgroup without the cpu controller has only the usage lines.
	noControllerCPUStat = "usage_usec 5372296\nuser_usec 3802778\nsystem_usec 1569518\n"
)

func cpuFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, content := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return fsys
}

func TestReadCPUReadsAThrottledAndAnUnlimitedCgroup(t *testing.T) {
	throttled, err := ReadCPU(cpuFS(map[string]string{"cpu.max": throttledCPUMax, "cpu.stat": throttledCPUStat}))
	want := model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000, UsageKnown: true, UsageMicros: 1749788,
		ThrottlingKnown: true, Periods: 174, ThrottledPeriods: 173, ThrottledMicros: 9446361}
	if err != nil || throttled != want {
		t.Fatalf("throttled cgroup = %+v (%v), want %+v", throttled, err, want)
	}
	if share, ok := throttled.ThrottledShareSinceStart(); !ok || math.Abs(share-173.0/174.0) > 1e-9 {
		t.Fatalf("share since start = %v (known %t), want 173 of 174", share, ok)
	}
	idle, err := ReadCPU(cpuFS(map[string]string{"cpu.max": unlimitedCPUMax, "cpu.stat": idleCPUStat}))
	want = model.CPU{Known: true, PeriodMicros: 100000, Unlimited: true, UsageKnown: true, UsageMicros: 13394, ThrottlingKnown: true}
	if err != nil || idle != want {
		t.Fatalf("unlimited idle cgroup = %+v (%v), want %+v", idle, err, want)
	}
	if _, ok := idle.ThrottledShareSinceStart(); ok {
		t.Fatal("a cgroup with no elapsed period has a throttled share")
	}
}

// What was not read is not known. It is never reported as zero throttling.
func TestReadCPULeavesWhatItCouldNotReadUnknown(t *testing.T) {
	for name, test := range map[string]struct {
		files map[string]string
		want  model.CPU
	}{
		"no CPU files":                      {map[string]string{"memory.current": "1\n"}, model.CPU{}},
		"cpu.stat without the controller":   {map[string]string{"cpu.max": unlimitedCPUMax, "cpu.stat": noControllerCPUStat}, model.CPU{Known: true, PeriodMicros: 100000, Unlimited: true, UsageKnown: true, UsageMicros: 5372296}},
		"cpu.stat alone":                    {map[string]string{"cpu.stat": throttledCPUStat}, model.CPU{UsageKnown: true, UsageMicros: 1749788, ThrottlingKnown: true, Periods: 174, ThrottledPeriods: 173, ThrottledMicros: 9446361}},
		"cpu.max alone":                     {map[string]string{"cpu.max": throttledCPUMax}, model.CPU{Known: true, QuotaMicros: 10000, PeriodMicros: 100000}},
		"throttling counters without usage": {map[string]string{"cpu.stat": "nr_periods 9\nnr_throttled 3\nthrottled_usec 70\n"}, model.CPU{ThrottlingKnown: true, Periods: 9, ThrottledPeriods: 3, ThrottledMicros: 70}},
		"two of three throttling counters":  {map[string]string{"cpu.stat": "usage_usec 5\nnr_periods 9\nnr_throttled 3\n"}, model.CPU{UsageKnown: true, UsageMicros: 5}},
	} {
		got, err := ReadCPU(cpuFS(test.files))
		if err != nil || got != test.want {
			t.Errorf("%s: %+v (%v), want %+v", name, got, err, test.want)
		}
	}
}

func TestCPUFilesThatCannotBeParsedAreErrors(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"an empty cpu.max":                   {"cpu.max": ""},
		"cpu.max with one field":             {"cpu.max": "max\n"},
		"cpu.max with three fields":          {"cpu.max": "10000 100000 7\n"},
		"a zero period":                      {"cpu.max": "10000 0\n"},
		"a zero quota":                       {"cpu.max": "0 100000\n"},
		"a negative quota":                   {"cpu.max": "-1 100000\n"},
		"a period that is max":               {"cpu.max": "10000 max\n"},
		"an oversized cpu.max":               {"cpu.max": strings.Repeat(" ", maxCPUMaxBytes) + "max 100000\n"},
		"a cpu.stat value that is no number": {"cpu.stat": "usage_usec many\n"},
		"more throttled than elapsed":        {"cpu.stat": "usage_usec 1\nnr_periods 2\nnr_throttled 3\nthrottled_usec 4\n"},
	} {
		if got, err := ReadCPU(cpuFS(files)); err == nil || got != (model.CPU{}) {
			t.Errorf("%s: read as %+v with no error", name, got)
		}
	}
}

func FuzzParseCPUMax(f *testing.F) {
	for _, seed := range []string{throttledCPUMax, unlimitedCPUMax, "max", "", "0 0", "18446744073709551615 1", "max max", " 5\t7 \n", "1 2 3"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		limit, err := ParseCPUMax(data)
		if err != nil {
			if limit != (CPUMax{}) {
				t.Fatalf("a failed parse returned %+v", limit)
			}
			return
		}
		if limit.PeriodMicros == 0 || limit.Unlimited == (limit.QuotaMicros != 0) || len(data) > maxCPUMaxBytes {
			t.Fatalf("%q parsed as %+v", data, limit)
		}
	})
}

func FuzzParseCPUStat(f *testing.F) {
	for _, seed := range []string{throttledCPUStat, idleCPUStat, noControllerCPUStat, "", "nr_periods 1\nnr_throttled 2\nthrottled_usec 3\n", "usage_usec x\n", "nr_periods 18446744073709551615\nnr_throttled 0\nthrottled_usec 0\n"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxFuzzCgroupBytes {
			return
		}
		stat, err := ParseCPUStat(data)
		if err != nil {
			if stat != (CPUStat{}) {
				t.Fatalf("a failed parse returned %+v", stat)
			}
			return
		}
		if stat.ThrottledPeriods > stat.Periods {
			t.Fatalf("%q parsed with %d of %d periods throttled", data, stat.ThrottledPeriods, stat.Periods)
		}
		if !stat.ThrottlingKnown && (stat.Periods != 0 || stat.ThrottledPeriods != 0 || stat.ThrottledMicros != 0) {
			t.Fatalf("throttling is not known but has values: %+v", stat)
		}
		if !stat.UsageKnown && stat.UsageMicros != 0 {
			t.Fatalf("usage is not known but is %d", stat.UsageMicros)
		}
	})
}

// The agent reads the CPU files beside the memory files, for a container and
// for a Pod cgroup. CPU files that cannot be parsed leave CPU not known and
// never lose the memory evidence.
func TestMemoryReadsCarryCPUAndSurviveABadCPUFile(t *testing.T) {
	container := statFS("anon 4096")
	container["cpu.max"], container["cpu.stat"] = &fstest.MapFile{Data: []byte(throttledCPUMax)}, &fstest.MapFile{Data: []byte(throttledCPUStat)}
	memory, err := ParseFS("container", container)
	if err != nil || memory.TotalBytes != 1048576 || memory.CPU.QuotaMicros != 10000 || memory.CPU.ThrottledPeriods != 173 || !memory.CPU.ThrottlingKnown || memory.CPU.DeltaKnown {
		t.Fatalf("container read = total %d, cpu %+v (%v)", memory.TotalBytes, memory.CPU, err)
	}
	container["cpu.max"] = &fstest.MapFile{Data: []byte("not a quota\n")}
	memory, err = ParseFS("container", container)
	if err != nil || memory.TotalBytes != 1048576 || memory.CPU != (model.CPU{}) {
		t.Fatalf("with a bad cpu.max: total %d, cpu %+v (%v); want the memory and no CPU", memory.TotalBytes, memory.CPU, err)
	}
	if plain, err := ParseFS("container", statFS("anon 4096")); err != nil || plain.CPU != (model.CPU{}) {
		t.Fatalf("without CPU files: cpu %+v (%v)", plain.CPU, err)
	}

	pod := cpuFS(map[string]string{"memory.current": "300\n", "cpu.max": throttledCPUMax, "cpu.stat": throttledCPUStat})
	got, err := readPodCgroupFS(pod)
	if err != nil || !got.CurrentKnown || got.CPU.QuotaMicros != 10000 || got.CPU.Periods != 174 {
		t.Fatalf("Pod cgroup read = %+v (%v)", got, err)
	}
	pod["cpu.stat"] = &fstest.MapFile{Data: []byte("usage_usec many\n")}
	if got, err := readPodCgroupFS(pod); err != nil || !got.CurrentKnown || got.CurrentBytes != 300 || got.CPU != (model.CPU{}) {
		t.Fatalf("with a bad cpu.stat: %+v (%v); want the memory and no CPU", got, err)
	}
}
