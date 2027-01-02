package nodeanalysis

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/capability"
	"github.com/danushkastanley/kube-memlens/internal/nodecontext"
)

// Resource is what a Node can be short of (ADR 0042).
type Resource string

const (
	MemoryResource Resource = "memory"
	CPUResource    Resource = "cpu"
	IOResource     Resource = "io"
)

// ContributionIsCorrelation goes with every contributor list for a pressured
// resource: the Pods used the most, or stalled the most, while the Node was
// under pressure. Neither shows which one caused it.
const ContributionIsCorrelation Caveat = "contribution-is-correlation"

const (
	OrderedByUse   = "use"
	OrderedByStall = "stall"

	memoryUseFormula = "pod memory.current / memory.current of all mapped Pods"
	cpuUseFormula    = "pod CPU time in the last scan interval / CPU time of all mapped Pods"
)

// PressureReading is one resource's PSI as the Node's agent read it from the
// root cgroup. A reading that is not Available was not read, never zero.
type PressureReading struct {
	Available bool
	SomeAvg10 float64
	FullAvg10 float64
	FullAvg60 float64
}

// AgentPressure is a Node's pressure from its agent's latest snapshot.
type AgentPressure struct {
	NodeUID    string
	CapturedAt time.Time
	Memory     PressureReading
	CPU        PressureReading
	IO         PressureReading
}

// ResourcePressure is one resource a Node is under pressure for, with the
// Pods that used it most or stalled on it most at the time.
type ResourcePressure struct {
	Resource   Resource          `json:"resource"`
	Severity   Severity          `json:"severity"`
	Source     capability.Source `json:"source"`
	CapturedAt time.Time         `json:"capturedAt"`
	SomeAvg10  float64           `json:"someAvg10"`
	// FullAvg10 and FullAvg60 are absent for CPU: the kernel reports no full
	// stall for a whole Node's CPU.
	FullAvg10 *float64 `json:"fullAvg10,omitempty"`
	FullAvg60 *float64 `json:"fullAvg60,omitempty"`
	// OrderedBy is "use" where each Pod's use is known and "stall" otherwise.
	OrderedBy  string `json:"orderedBy,omitempty"`
	UseFormula string `json:"useFormula,omitempty"`
	// CoveredUsePercent is the share of use the listed Pods account for.
	CoveredUsePercent *float64              `json:"coveredUsePercent,omitempty"`
	Contributors      []PressureContributor `json:"contributors,omitempty"`
	Truncated         bool                  `json:"truncated,omitempty"`
}

// PressureContributor keeps use and stall apart: they are never one score.
type PressureContributor struct {
	Namespace        string   `json:"namespace"`
	Name             string   `json:"name"`
	UID              string   `json:"uid,omitempty"`
	UsePercent       *float64 `json:"usePercent,omitempty"`
	StalledSomeAvg10 *float64 `json:"stalledSomeAvg10,omitempty"`
	StalledFullAvg10 *float64 `json:"stalledFullAvg10,omitempty"`
}

// classify applies the thresholds node analysis has always used for memory.
// The code has no resource in it; the caller adds one for CPU and I/O.
func classify(reading PressureReading, hasFull bool) (string, float64, Severity) {
	switch {
	case hasFull && reading.FullAvg10 >= FullCriticalPercent:
		return "full-stall-10s", reading.FullAvg10, Critical
	case hasFull && reading.FullAvg60 >= SustainedFullCriticalPercent:
		return "sustained-full-stall-60s", reading.FullAvg60, Critical
	case hasFull && reading.FullAvg10 >= FullWarningPercent:
		return "full-stall-10s", reading.FullAvg10, Warning
	case reading.SomeAvg10 >= SomeWarningPercent:
		return "some-stall-10s", reading.SomeAvg10, Warning
	}
	return "low-reported-stall-10s", reading.FullAvg10, Normal
}

func usable(reading PressureReading) bool {
	return reading.Available && validPercent(reading.SomeAvg10) && validPercent(reading.FullAvg10) && validPercent(reading.FullAvg60)
}

// kubeletMemory returns the kubelet's memory PSI when pressure() used it, so
// the kubelet stays the source for memory wherever the node context is on.
func kubeletMemory(input Input) (PressureReading, time.Time, bool) {
	if input.Current == nil || input.Current.Stats == nil || input.Current.Stats.Memory == nil {
		return PressureReading{}, time.Time{}, false
	}
	memory := input.Current.Stats.Memory
	if !fresh(memory.CapturedAt, input.Now, nodecontext.StaleAfter) || memory.PSI == nil {
		return PressureReading{}, time.Time{}, false
	}
	reading := PressureReading{Available: true, SomeAvg10: memory.PSI.Some.Avg10, FullAvg10: memory.PSI.Full.Avg10, FullAvg60: memory.PSI.Full.Avg60}
	return reading, memory.CapturedAt, usable(reading)
}

// resourcePressure adds the Node's pressure for each resource. Memory comes
// from the kubelet where pressure() already read it and from the agent
// otherwise; CPU and I/O always come from the agent.
func resourcePressure(input Input, result *Analysis) {
	agent := input.AgentPressure
	if agent != nil && agent.NodeUID != input.NodeUID {
		agent = nil
		addCaveat(result, IdentityMismatch)
	}
	if agent != nil && !fresh(agent.CapturedAt, input.Now, CgroupStaleAfter) {
		agent = nil
		addCaveat(result, AgentStale)
	}
	add := func(resource Resource, reading PressureReading, at time.Time, source capability.Source, hasFull bool) {
		_, _, severity := classify(reading, hasFull)
		if severity != Warning && severity != Critical {
			return
		}
		entry := ResourcePressure{Resource: resource, Severity: severity, Source: source, CapturedAt: at, SomeAvg10: reading.SomeAvg10}
		if hasFull {
			full10, full60 := reading.FullAvg10, reading.FullAvg60
			entry.FullAvg10, entry.FullAvg60 = &full10, &full60
		}
		result.Pressure = append(result.Pressure, entry)
	}
	if reading, at, ok := kubeletMemory(input); ok {
		add(MemoryResource, reading, at, nodecontext.Source, true)
	} else if agent != nil && usable(agent.Memory) {
		code, value, severity := classify(agent.Memory, true)
		result.Signals = append(result.Signals, Signal{Code: "node-" + code, Source: capability.Cgroup, CapturedAt: agent.CapturedAt, Severity: severity, Value: &value, Unit: "percent"})
		promote(result, severity)
		add(MemoryResource, agent.Memory, agent.CapturedAt, capability.Cgroup, true)
		if input.Current == nil && result.Confidence == Low {
			result.Confidence = Medium
		}
	}
	if agent == nil {
		return
	}
	for _, item := range []struct {
		resource Resource
		reading  PressureReading
		hasFull  bool
	}{{CPUResource, agent.CPU, false}, {IOResource, agent.IO, true}} {
		if !usable(item.reading) {
			continue
		}
		code, value, severity := classify(item.reading, item.hasFull)
		if severity == Normal {
			continue
		}
		result.Signals = append(result.Signals, Signal{Code: "node-" + string(item.resource) + "-" + code, Source: capability.Cgroup, CapturedAt: agent.CapturedAt, Severity: severity, Value: &value, Unit: "percent"})
		promote(result, severity)
		add(item.resource, item.reading, agent.CapturedAt, capability.Cgroup, item.hasFull)
	}
}

type podPressure struct {
	contributor PressureContributor
	use         uint64
	useKnown    bool
}

// pressureContributors lists, for each pressured resource, the mapped Pods on
// the Node by what they used, or by how much they stalled where use is not
// known. It runs only for a reader who may see every Pod, on a cgroup frame
// aggregateContributors accepted.
func pressureContributors(input Input, result *Analysis) {
	if len(result.Pressure) == 0 || result.Rankings == nil {
		return
	}
	for index := range result.Pressure {
		entry := &result.Pressure[index]
		pods := map[string]*podPressure{}
		var total uint64
		seen := map[string]bool{}
		for _, container := range input.Cgroup.Containers {
			if container.ID == "" || seen[container.ID] || container.Namespace == "" || container.PodName == "" || container.PodUID == "" || container.ContainerName == "" {
				continue
			}
			seen[container.ID] = true
			key := strings.Join([]string{container.Namespace, container.PodName, container.PodUID}, "\x00")
			pod := pods[key]
			if pod == nil {
				pod = &podPressure{contributor: PressureContributor{Namespace: container.Namespace, Name: container.PodName, UID: container.PodUID}}
				pods[key] = pod
			}
			var use *uint64
			var some, full *float64
			switch entry.Resource {
			case MemoryResource:
				use, some, full = &container.Charge.Total, container.MemorySomeAvg10, container.PSIFullAvg10
			case CPUResource:
				use, some = container.CPUUsageMicros, container.CPUSomeAvg10
			case IOResource:
				some, full = container.IOSomeAvg10, container.IOFullAvg10
			}
			if use != nil {
				sum, ok := add(pod.use, *use)
				grand, okTotal := add(total, *use)
				if !ok || !okTotal {
					addCaveat(result, Overflow)
					entry.Contributors = nil
					return
				}
				pod.use, pod.useKnown, total = sum, true, grand
			}
			pod.contributor.StalledSomeAvg10 = largerPercent(pod.contributor.StalledSomeAvg10, some)
			pod.contributor.StalledFullAvg10 = largerPercent(pod.contributor.StalledFullAvg10, full)
		}
		rows := make([]podPressure, 0, len(pods))
		for _, pod := range pods {
			stalled := positive(pod.contributor.StalledSomeAvg10) || positive(pod.contributor.StalledFullAvg10)
			if total > 0 && pod.useKnown && pod.use > 0 {
				share := float64(pod.use) / float64(total) * 100
				pod.contributor.UsePercent = &share
			} else if !stalled {
				continue
			}
			rows = append(rows, *pod)
		}
		entry.OrderedBy = OrderedByStall
		if total > 0 {
			entry.OrderedBy = OrderedByUse
			entry.UseFormula = memoryUseFormula
			if entry.Resource == CPUResource {
				entry.UseFormula = cpuUseFormula
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			left, right := rows[i].contributor, rows[j].contributor
			for _, pair := range [][2]*float64{{left.UsePercent, right.UsePercent}, {left.StalledFullAvg10, right.StalledFullAvg10}, {left.StalledSomeAvg10, right.StalledSomeAvg10}} {
				if a, b := valueOrZero(pair[0]), valueOrZero(pair[1]); a != b {
					return a > b
				}
			}
			return left.Namespace+"\x00"+left.Name+"\x00"+left.UID < right.Namespace+"\x00"+right.Name+"\x00"+right.UID
		})
		entry.Truncated = len(rows) > input.Limit
		rows = rows[:min(input.Limit, len(rows))]
		covered := 0.0
		for _, row := range rows {
			entry.Contributors = append(entry.Contributors, row.contributor)
			covered += valueOrZero(row.contributor.UsePercent)
		}
		if total > 0 {
			covered = min(covered, 100)
			entry.CoveredUsePercent = &covered
		}
		if len(entry.Contributors) > 0 {
			addCaveat(result, ContributionIsCorrelation)
		}
	}
}

func largerPercent(current, candidate *float64) *float64 {
	if candidate == nil || !validPercent(*candidate) || current != nil && *current >= *candidate {
		return current
	}
	return copyFloat(candidate)
}

func positive(value *float64) bool { return value != nil && *value > 0 }

func valueOrZero(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}

// WithoutResourcePressure returns the analysis as a reader from before
// snapshot schema 13 knows it: no pressure section, and no CPU or I/O column
// on a contributor (ADR 0042). The receiver is not modified.
func (a Analysis) WithoutResourcePressure() Analysis {
	a.Pressure = nil
	if a.Rankings == nil {
		return a
	}
	rankings := *a.Rankings
	rankings.Pods, rankings.Workloads = slices.Clone(rankings.Pods), slices.Clone(rankings.Workloads)
	for _, contributors := range [][]Contributor{rankings.Pods, rankings.Workloads} {
		for index := range contributors {
			contributor := &contributors[index]
			contributor.CPUUsageMicros, contributor.CPUSomeAvg10, contributor.IOSomeAvg10, contributor.IOFullAvg10 = nil, nil, nil, nil
		}
	}
	a.Rankings = &rankings
	return a
}
