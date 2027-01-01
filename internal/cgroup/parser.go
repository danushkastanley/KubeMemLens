package cgroup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/model"
)

type MemoryStat struct {
	Values  map[string]uint64
	Unknown map[string]uint64
}

type MemoryEvents struct {
	Values  map[string]uint64
	Unknown map[string]uint64
}

// ParseDirectory parses the cgroup v2 memory files in dir. The directory is
// opened as a root, so no name it reads can resolve outside it.
func ParseDirectory(name, dir string) (model.MemoryBreakdown, error) {
	if direct, ok := openDirectDir(dir); ok {
		defer direct.Close()
		return ParseFS(name, direct)
	}
	return parseDirectoryRoot(name, dir)
}

// parseDirectoryRoot is ParseDirectory through os.Root alone: the path every
// platform but Linux takes, and the reference the Linux reader is tested
// against.
func parseDirectoryRoot(name, dir string) (model.MemoryBreakdown, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return model.MemoryBreakdown{}, fmt.Errorf("open cgroup directory: %w", err)
	}
	defer root.Close()
	return ParseFS(name, root.FS())
}

// ParseFS parses cgroup v2 memory files at the root of fsys. It lets bundled
// samples share the agent's parser without a copy on disk.
func ParseFS(name string, fsys fs.FS) (model.MemoryBreakdown, error) {
	currentBytes, err := readBounded(fsys, "memory.current")
	if err != nil {
		return model.MemoryBreakdown{}, fmt.Errorf("read memory.current: %w", err)
	}

	total, err := ParseMemoryCurrent(currentBytes)
	if err != nil {
		return model.MemoryBreakdown{}, fmt.Errorf("parse memory.current: %w", err)
	}

	statBytes, err := readBounded(fsys, "memory.stat")
	if err != nil {
		return model.MemoryBreakdown{}, fmt.Errorf("read memory.stat: %w", err)
	}

	stat, err := ParseMemoryStat(statBytes)
	if err != nil {
		return model.MemoryBreakdown{}, fmt.Errorf("parse memory.stat: %w", err)
	}

	events := MemoryEvents{Values: map[string]uint64{}, Unknown: map[string]uint64{}}
	eventBytes, err := readBounded(fsys, "memory.events")
	if err == nil {
		events, err = ParseMemoryEvents(eventBytes)
		if err != nil {
			return model.MemoryBreakdown{}, fmt.Errorf("parse memory.events: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return model.MemoryBreakdown{}, fmt.Errorf("read memory.events: %w", err)
	}

	slab := stat.value("slab")
	if slab == 0 {
		slab = stat.value("slab_reclaimable") + stat.value("slab_unreclaimable")
	}

	breakdown := model.MemoryBreakdown{
		Name:                   name,
		TotalBytes:             total,
		AnonBytes:              stat.value("anon"),
		FileBytes:              stat.value("file"),
		ActiveFileBytes:        stat.value("active_file"),
		InactiveFileBytes:      stat.value("inactive_file"),
		ShmemBytes:             stat.value("shmem"),
		SlabBytes:              slab,
		SlabReclaimableBytes:   stat.value("slab_reclaimable"),
		SlabUnreclaimableBytes: stat.value("slab_unreclaimable"),
		KernelBytes:            stat.value("kernel"),
		SocketBytes:            stat.value("sock"),
		PageTableBytes:         stat.value("pagetables") + stat.value("sec_pagetables"),
		FileMappedBytes:        stat.value("file_mapped"),
		AnonTHPBytes:           stat.value("anon_thp"),
		FileTHPBytes:           stat.value("file_thp"),
		ShmemTHPBytes:          stat.value("shmem_thp"),
		DirtyBytes:             stat.value("file_dirty"),
		WritebackBytes:         stat.value("file_writeback"),
		OOMEvents:              events.value("oom"),
		OOMKillEvents:          events.value("oom_kill"),
		HighEvents:             events.value("high"),
		MaxEvents:              events.value("max"),
		WorkingsetRefaultAnon:  stat.value("workingset_refault_anon"),
		WorkingsetRefaultFile:  stat.value("workingset_refault_file"),
		PageScan:               stat.value("pgscan"),
		PageSteal:              stat.value("pgsteal"),
		MajorPageFaults:        stat.value("pgmajfault"),
		ReclaimCountersKnown:   stat.has("pgscan") && stat.has("pgsteal") && (stat.has("workingset_refault_anon") || stat.has("workingset_refault_file")),
		Zswap:                  zswapFromStat(stat),
	}
	breakdown.OOMGroupKill.Events, breakdown.OOMGroupKill.Known = groupKillEvents(events.Values)
	if err := readMemorySignals(fsys, &breakdown); err != nil {
		return model.MemoryBreakdown{}, err
	}
	breakdown.CPU = readCPUOrUnknown(fsys)
	return breakdown, nil
}

func ParseMemoryCurrent(data []byte) (uint64, error) {
	value := strings.TrimSpace(string(data))
	if value == "" {
		return 0, errors.New("empty memory.current")
	}

	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid byte value %q: %w", value, err)
	}

	return parsed, nil
}

func ParseMemoryStat(data []byte) (MemoryStat, error) {
	values, unknown, err := parseKeyValues(data, knownStatKeys)
	if err != nil {
		return MemoryStat{}, err
	}

	return MemoryStat{Values: values, Unknown: unknown}, nil
}

func ParseMemoryEvents(data []byte) (MemoryEvents, error) {
	values, unknown, err := parseKeyValues(data, knownEventKeys)
	if err != nil {
		return MemoryEvents{}, err
	}

	return MemoryEvents{Values: values, Unknown: unknown}, nil
}

func parseKeyValues(data []byte, known map[string]struct{}) (map[string]uint64, map[string]uint64, error) {
	values := make(map[string]uint64)
	unknown := make(map[string]uint64)
	reader := lines{rest: data}

	lineNo := 0
	for {
		raw, ok, err := reader.next()
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			break
		}
		lineNo++
		line := strings.TrimSpace(string(raw))
		if line == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, nil, fmt.Errorf("line %d: expected key/value pair", lineNo)
		}

		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return nil, nil, fmt.Errorf("line %d: invalid value for %s: %w", lineNo, fields[0], err)
		}

		if _, ok := known[fields[0]]; ok {
			values[fields[0]] = value
			continue
		}
		unknown[fields[0]] = value
	}

	return values, unknown, nil
}

func (s MemoryStat) value(key string) uint64 {
	return s.Values[key]
}

func (s MemoryStat) has(key string) bool {
	_, exists := s.Values[key]
	return exists
}

func (e MemoryEvents) value(key string) uint64 {
	return e.Values[key]
}

var knownStatKeys = map[string]struct{}{
	"anon":                     {},
	"file":                     {},
	"kernel":                   {},
	"kernel_stack":             {},
	"pagetables":               {},
	"sec_pagetables":           {},
	"percpu":                   {},
	"sock":                     {},
	"vmalloc":                  {},
	"shmem":                    {},
	"zswap":                    {},
	"zswapped":                 {},
	"file_mapped":              {},
	"file_dirty":               {},
	"file_writeback":           {},
	"swapcached":               {},
	"anon_thp":                 {},
	"file_thp":                 {},
	"shmem_thp":                {},
	"inactive_anon":            {},
	"active_anon":              {},
	"inactive_file":            {},
	"active_file":              {},
	"unevictable":              {},
	"slab_reclaimable":         {},
	"slab_unreclaimable":       {},
	"slab":                     {},
	"workingset_refault_anon":  {},
	"workingset_refault_file":  {},
	"workingset_activate_anon": {},
	"workingset_activate_file": {},
	"workingset_restore_anon":  {},
	"workingset_restore_file":  {},
	"workingset_nodereclaim":   {},
	"pgfault":                  {},
	"pgmajfault":               {},
	"pgrefill":                 {},
	"pgscan":                   {},
	"pgsteal":                  {},
	"pgactivate":               {},
	"pgdeactivate":             {},
	"pglazyfree":               {},
	"pglazyfreed":              {},
	"thp_fault_alloc":          {},
	"thp_collapse_alloc":       {},
}

var knownEventKeys = map[string]struct{}{
	"low":            {},
	"high":           {},
	"max":            {},
	"oom":            {},
	"oom_kill":       {},
	"oom_group_kill": {},
}
