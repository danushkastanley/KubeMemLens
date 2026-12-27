package cgroup

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strconv"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

type pressureSample struct {
	Avg10       float64
	Avg60       float64
	Avg300      float64
	TotalMicros uint64
}

type memoryPressure struct {
	Some pressureSample
	Full pressureSample
}

func readMemorySignals(fsys fs.FS, breakdown *model.MemoryBreakdown) error {
	breakdown.IOPressure = readIOPressure(fsys)
	breakdown.CPUPressure = readCPUPressureIfPresent(fsys)
	var err error
	if breakdown.PeakBytes, breakdown.PeakKnown, _, err = readOptionalScalar(fsys, "memory.peak", false); err != nil {
		return err
	}
	if breakdown.MinBytes, breakdown.MinKnown, breakdown.MinUnlimited, err = readOptionalScalar(fsys, "memory.min", true); err != nil {
		return err
	}
	if breakdown.LowBytes, breakdown.LowKnown, breakdown.LowUnlimited, err = readOptionalScalar(fsys, "memory.low", true); err != nil {
		return err
	}
	if breakdown.HighBytes, breakdown.HighKnown, breakdown.HighUnlimited, err = readOptionalScalar(fsys, "memory.high", true); err != nil {
		return err
	}
	if breakdown.MaxBytes, breakdown.MaxKnown, breakdown.MaxUnlimited, err = readOptionalScalar(fsys, "memory.max", true); err != nil {
		return err
	}
	if breakdown.SwapCurrentBytes, breakdown.SwapCurrentKnown, _, err = readOptionalScalar(fsys, "memory.swap.current", false); err != nil {
		return err
	}
	if breakdown.SwapPeakBytes, breakdown.SwapPeakKnown, _, err = readOptionalScalar(fsys, "memory.swap.peak", false); err != nil {
		return err
	}
	if breakdown.SwapMaxBytes, breakdown.SwapMaxKnown, breakdown.SwapMaxUnlimited, err = readOptionalScalar(fsys, "memory.swap.max", true); err != nil {
		return err
	}

	local, known, err := readOptionalEvents(fsys, "memory.events.local", knownEventKeys)
	if err != nil {
		return err
	}
	breakdown.LocalEventsKnown = known
	breakdown.LocalOOMEvents = local["oom"]
	breakdown.LocalOOMKillEvents = local["oom_kill"]
	breakdown.LocalHighEvents = local["high"]
	breakdown.LocalMaxEvents = local["max"]
	breakdown.OOMGroupKill.LocalEvents, breakdown.OOMGroupKill.LocalKnown = groupKillEvents(local)

	swap, known, err := readOptionalEvents(fsys, "memory.swap.events", knownSwapEventKeys)
	if err != nil {
		return err
	}
	breakdown.SwapEventsKnown = known
	breakdown.SwapHighEvents = swap["high"]
	breakdown.SwapMaxEvents = swap["max"]
	breakdown.SwapFailEvents = swap["fail"]

	readMemoryPressure(fsys, breakdown)
	return nil
}

// Pressure is enrichment: a file that cannot be read or parsed leaves pressure
// unknown and must not discard an otherwise valid memory sample. A kernel with
// PSI compiled in but disabled at boot has the file and fails every read of it.
func readMemoryPressure(fsys fs.FS, breakdown *model.MemoryBreakdown) {
	data, err := readBounded(fsys, "memory.pressure")
	if err != nil {
		return
	}
	pressure, err := ParseMemoryPressure(data)
	if err != nil {
		return
	}
	breakdown.PressureKnown = true
	breakdown.PSISomeAvg10 = pressure.Some.Avg10
	breakdown.PSISomeAvg60 = pressure.Some.Avg60
	breakdown.PSISomeAvg300 = pressure.Some.Avg300
	breakdown.PSISomeTotalMicros = pressure.Some.TotalMicros
	breakdown.PSIFullAvg10 = pressure.Full.Avg10
	breakdown.PSIFullAvg60 = pressure.Full.Avg60
	breakdown.PSIFullAvg300 = pressure.Full.Avg300
	breakdown.PSIFullTotalMicros = pressure.Full.TotalMicros
}

func readOptionalScalar(fsys fs.FS, name string, allowMax bool) (value uint64, known bool, unlimited bool, err error) {
	data, err := readBounded(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, false, nil
	}
	if err != nil {
		return 0, false, false, fmt.Errorf("read %s: %w", name, err)
	}
	raw := strings.TrimSpace(string(data))
	if allowMax && raw == "max" {
		return 0, true, true, nil
	}
	value, err = ParseMemoryCurrent(data)
	if err != nil {
		return 0, false, false, fmt.Errorf("parse %s: %w", name, err)
	}
	return value, true, false, nil
}

func readOptionalEvents(fsys fs.FS, name string, keys map[string]struct{}) (map[string]uint64, bool, error) {
	data, err := readBounded(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]uint64{}, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", name, err)
	}
	values, _, err := parseKeyValues(data, keys)
	if err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", name, err)
	}
	return values, true, nil
}

func ParseMemoryPressure(data []byte) (memoryPressure, error) {
	var pressure memoryPressure
	seen := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for lineNo := 1; scanner.Scan(); lineNo++ {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		if fields[0] != "some" && fields[0] != "full" {
			return memoryPressure{}, fmt.Errorf("line %d: unknown pressure class %q", lineNo, fields[0])
		}
		if seen[fields[0]] {
			return memoryPressure{}, fmt.Errorf("line %d: duplicate pressure class %q", lineNo, fields[0])
		}
		seen[fields[0]] = true
		sample, err := parsePressureSample(fields[1:])
		if err != nil {
			return memoryPressure{}, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if fields[0] == "some" {
			pressure.Some = sample
		} else {
			pressure.Full = sample
		}
	}
	if err := scanner.Err(); err != nil {
		return memoryPressure{}, err
	}
	if !seen["some"] || !seen["full"] {
		return memoryPressure{}, errors.New("expected some and full pressure lines")
	}
	return pressure, nil
}

func parsePressureSample(fields []string) (pressureSample, error) {
	values := map[string]string{}
	for _, field := range fields {
		parts := strings.SplitN(field, "=", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return pressureSample{}, fmt.Errorf("invalid pressure field %q", field)
		}
		values[parts[0]] = parts[1]
	}
	for _, key := range []string{"avg10", "avg60", "avg300", "total"} {
		if values[key] == "" {
			return pressureSample{}, fmt.Errorf("missing %s", key)
		}
	}
	avg10, err := parsePressurePercent(values["avg10"])
	if err != nil {
		return pressureSample{}, fmt.Errorf("invalid avg10: %w", err)
	}
	avg60, err := parsePressurePercent(values["avg60"])
	if err != nil {
		return pressureSample{}, fmt.Errorf("invalid avg60: %w", err)
	}
	avg300, err := parsePressurePercent(values["avg300"])
	if err != nil {
		return pressureSample{}, fmt.Errorf("invalid avg300: %w", err)
	}
	total, err := strconv.ParseUint(values["total"], 10, 64)
	if err != nil {
		return pressureSample{}, fmt.Errorf("invalid total: %w", err)
	}
	return pressureSample{Avg10: avg10, Avg60: avg60, Avg300: avg300, TotalMicros: total}, nil
}

// PSI averages are percentages of wall time. NaN and infinities parse as
// floats but cannot be encoded as JSON, so one would fail the whole publish.
func parsePressurePercent(raw string) (float64, error) {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(value) || value < 0 || value > 100 {
		return 0, fmt.Errorf("%q is not a percentage", raw)
	}
	return value, nil
}

var knownSwapEventKeys = map[string]struct{}{
	"high": {},
	"max":  {},
	"fail": {},
}
