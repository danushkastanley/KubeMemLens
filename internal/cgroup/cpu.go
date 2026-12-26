package cgroup

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

const (
	cpuMaxFile  = "cpu.max"
	cpuStatFile = "cpu.stat"
	// maxCPUMaxBytes bounds cpu.max, which is two numbers on one line.
	maxCPUMaxBytes = 64
)

// CPUMax is cpu.max: the quota and the period in microseconds, or no quota.
type CPUMax struct {
	QuotaMicros  uint64
	PeriodMicros uint64
	Unlimited    bool
}

// ParseCPUMax parses cpu.max: "<quota> <period>" or "max <period>". The
// kernel always writes both fields.
func ParseCPUMax(data []byte) (CPUMax, error) {
	if len(data) > maxCPUMaxBytes {
		return CPUMax{}, fmt.Errorf("cpu.max is larger than %d bytes", maxCPUMaxBytes)
	}
	fields := strings.Fields(string(data))
	if len(fields) != 2 {
		return CPUMax{}, errors.New("cpu.max: expected a quota and a period")
	}
	period, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || period == 0 {
		return CPUMax{}, fmt.Errorf("cpu.max: invalid period %q", fields[1])
	}
	if fields[0] == "max" {
		return CPUMax{PeriodMicros: period, Unlimited: true}, nil
	}
	quota, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || quota == 0 {
		return CPUMax{}, fmt.Errorf("cpu.max: invalid quota %q", fields[0])
	}
	return CPUMax{QuotaMicros: quota, PeriodMicros: period}, nil
}

// CPUStat is what the agent keeps of cpu.stat. The throttling counters are
// present only with the cpu controller enabled for the cgroup.
type CPUStat struct {
	UsageMicros      uint64
	UsageKnown       bool
	Periods          uint64
	ThrottledPeriods uint64
	ThrottledMicros  uint64
	ThrottlingKnown  bool
}

var knownCPUStatKeys = map[string]struct{}{
	"usage_usec": {}, "nr_periods": {}, "nr_throttled": {}, "throttled_usec": {},
}

// ParseCPUStat parses cpu.stat. Keys it does not use, such as nr_bursts, are
// ignored. Throttling is known only when all three of its counters are
// present and agree: no more periods throttled than elapsed.
func ParseCPUStat(data []byte) (CPUStat, error) {
	values, _, err := parseKeyValues(data, knownCPUStatKeys)
	if err != nil {
		return CPUStat{}, fmt.Errorf("cpu.stat: %w", err)
	}
	stat := CPUStat{}
	stat.UsageMicros, stat.UsageKnown = values["usage_usec"], hasKey(values, "usage_usec")
	if hasKey(values, "nr_periods") && hasKey(values, "nr_throttled") && hasKey(values, "throttled_usec") {
		if values["nr_throttled"] > values["nr_periods"] {
			return CPUStat{}, errors.New("cpu.stat: more periods throttled than elapsed")
		}
		stat.Periods, stat.ThrottledPeriods, stat.ThrottledMicros = values["nr_periods"], values["nr_throttled"], values["throttled_usec"]
		stat.ThrottlingKnown = true
	}
	return stat, nil
}

func hasKey(values map[string]uint64, key string) bool {
	_, ok := values[key]
	return ok
}

// ReadCPU reads a cgroup's cpu.max and cpu.stat. A file that does not exist
// leaves its part not known, which is what a cgroup without the cpu
// controller looks like; a file that cannot be parsed is an error.
func ReadCPU(fsys fs.FS) (model.CPU, error) {
	cpu := model.CPU{}
	data, err := readBounded(fsys, cpuMaxFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return model.CPU{}, err
	default:
		limit, err := ParseCPUMax(data)
		if err != nil {
			return model.CPU{}, err
		}
		cpu.Known, cpu.QuotaMicros, cpu.PeriodMicros, cpu.Unlimited = true, limit.QuotaMicros, limit.PeriodMicros, limit.Unlimited
	}
	data, err = readBounded(fsys, cpuStatFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return model.CPU{}, err
	default:
		stat, err := ParseCPUStat(data)
		if err != nil {
			return model.CPU{}, err
		}
		cpu.UsageKnown, cpu.UsageMicros = stat.UsageKnown, stat.UsageMicros
		cpu.ThrottlingKnown, cpu.Periods, cpu.ThrottledPeriods, cpu.ThrottledMicros = stat.ThrottlingKnown, stat.Periods, stat.ThrottledPeriods, stat.ThrottledMicros
	}
	return cpu, nil
}

// readCPUOrUnknown reads the CPU files beside the memory files. CPU evidence
// that cannot be read or parsed is not known; it never fails the memory read
// it accompanies.
func readCPUOrUnknown(fsys fs.FS) model.CPU {
	cpu, _ := ReadCPU(fsys) // ReadCPU returns nothing known beside an error
	return cpu
}
