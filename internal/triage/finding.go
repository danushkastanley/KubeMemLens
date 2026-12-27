package triage

import (
	"fmt"
	"math"
	"strings"

	"github.com/danushkastanley/kube-memlens/internal/api"
	"github.com/danushkastanley/kube-memlens/internal/explain"
	"github.com/danushkastanley/kube-memlens/internal/nextcommand"
)

// Target is the Pod a finding is shown through.
type Target struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// Affected counts the replicas that share a grouped finding.
type Affected struct {
	Pods     int      `json:"pods"`
	Of       int      `json:"of"`
	Examples []string `json:"examples,omitempty"`
}

// ClosestContainer is the container nearer its own limit than the Pod is to
// the Pod limit.
type ClosestContainer struct {
	Name             string `json:"name"`
	LimitUsedPercent int    `json:"limitUsedPercent"`
}

// Numbers holds at most five known values chosen by diagnosis. An unknown
// value is absent, never zero.
type Numbers struct {
	LimitUsedPercent   *int     `json:"limitUsedPercent,omitempty"`
	AnonBytes          *uint64  `json:"anonBytes,omitempty"`
	FileCacheBytes     *uint64  `json:"fileCacheBytes,omitempty"`
	ShmemBytes         *uint64  `json:"shmemBytes,omitempty"`
	TotalBytes         *uint64  `json:"totalBytes,omitempty"`
	OOMKills           *uint64  `json:"oomKills,omitempty"`
	MemoryHighEvents   *uint64  `json:"memoryHighEvents,omitempty"`
	MemoryMaxEvents    *uint64  `json:"memoryMaxEvents,omitempty"`
	PSISomeAvg10       *float64 `json:"psiSomeAvg10,omitempty"`
	PSIFullAvg10       *float64 `json:"psiFullAvg10,omitempty"`
	Restarts           *int32   `json:"restarts,omitempty"`
	WorkingSetBytes    *uint64  `json:"workingSetBytes,omitempty"`
	NodeMemoryPressure *bool    `json:"nodeMemoryPressure,omitempty"`
	// CPUThrottledPercent and CPULimitMillis are set for cpu-throttled (ADR 0041).
	CPUThrottledPercent *int   `json:"cpuThrottledPercent,omitempty"`
	CPULimitMillis      *int64 `json:"cpuLimitMillis,omitempty"`
}

// Finding is one ranked problem, shown through its worst Pod.
type Finding struct {
	Rank             int                `json:"rank"`
	Target           Target             `json:"target"`
	Workload         *Workload          `json:"workload,omitempty"`
	Node             string             `json:"node,omitempty"`
	Affected         *Affected          `json:"affected,omitempty"`
	Diagnosis        explain.Diagnosis  `json:"diagnosis"`
	Severity         explain.Severity   `json:"severity"`
	Confidence       explain.Confidence `json:"confidence"`
	Summary          string             `json:"summary"`
	Reasons          []string           `json:"reasons"`
	Caveats          []string           `json:"caveats,omitempty"`
	Numbers          Numbers            `json:"numbers"`
	ClosestContainer *ClosestContainer  `json:"closestContainer,omitempty"`
	// NotRunning lists the Pod's containers that are not running (ADR 0037).
	NotRunning   []explain.NotRunningContainer `json:"notRunning,omitempty"`
	Freshness    api.EvidenceFreshness         `json:"freshness"`
	NextCommands []string                      `json:"nextCommands"`
	// Explanation is the full explanation document, added for --detail full.
	Explanation any `json:"explanation,omitempty"`

	worst  assessed
	pods   int
	hidden []hiddenValue
}

// hiddenValue is a field left empty because its value failed its shape.
type hiddenValue struct{ field, what string }

// Pod is the snapshot the finding is shown through, for callers that add
// detail such as the full explanation.
func (f Finding) Pod() api.PodSnapshot { return f.worst.pod }

func newFinding(members []assessed, workloadSize int, opts Options) Finding {
	worst := members[0]
	pod := worst.pod
	finding := Finding{
		Target:    Target{Kind: "Pod", Namespace: pod.Namespace, Name: pod.PodName},
		Diagnosis: worst.result.Diagnosis, Severity: worst.result.Severity, Confidence: worst.result.Confidence,
		Summary: worst.result.Summary, Reasons: append([]string{}, worst.assessment.Reasons...),
		Caveats: worst.caveats, Numbers: worst.numbers, Freshness: api.EvidenceFreshnessFresh,
		worst: worst, pods: len(members),
	}
	if worst.assessment.Stale {
		finding.Freshness = api.EvidenceFreshnessStale
	}
	finding.setTarget(pod)
	finding.setWorkload(pod)
	finding.setNode(pod)
	finding.setClosestContainer(worst.closest)
	finding.setNotRunning(pod)
	if opts.GroupBy != GroupByPod && finding.Workload != nil {
		finding.Affected = &Affected{Pods: len(members), Of: workloadSize, Examples: examples(members)}
	}
	finding.NextCommands = findingCommands(pod, finding.Workload, opts.Commands)
	return finding
}

// Names are shown only when they are plain Kubernetes names; otherwise the
// field is left empty and a value-not-shown warning names it (threat model
// R2). The API server validates Pod and namespace names, but what is shown
// here came through an agent and a collector, so they are checked like the
// rest.
func (f *Finding) setTarget(pod api.PodSnapshot) {
	if !nextcommand.SafeNames(pod.Namespace) {
		f.Target.Namespace = ""
		f.hide("target.namespace", nameShape)
	}
	if !nextcommand.SafeNames(pod.PodName) {
		f.Target.Name = ""
		f.hide("target.name", nameShape)
	}
}

func (f *Finding) setWorkload(pod api.PodSnapshot) {
	if pod.Context.WorkloadKind == "" && pod.Context.WorkloadName == "" {
		return
	}
	if !nextcommand.SafeKind(pod.Context.WorkloadKind) || !nextcommand.SafeNames(pod.Context.WorkloadName) {
		f.hide("workload", nameShape)
		return
	}
	f.Workload = &Workload{Kind: pod.Context.WorkloadKind, Name: pod.Context.WorkloadName}
}

func (f *Finding) setNode(pod api.PodSnapshot) {
	if pod.NodeName == "" {
		return
	}
	if !nextcommand.SafeNames(pod.NodeName) {
		f.hide("node", nameShape)
		return
	}
	f.Node = pod.NodeName
}

func (f *Finding) setClosestContainer(usage *explain.ContainerLimitUsage) {
	if usage == nil {
		return
	}
	if !nextcommand.SafeNames(usage.ContainerName) {
		f.hide("closestContainer", nameShape)
		return
	}
	f.ClosestContainer = &ClosestContainer{Name: usage.ContainerName, LimitUsedPercent: usage.Percent}
}

func examples(members []assessed) []string {
	names := []string{}
	for _, member := range members {
		if len(names) == MaxExamples {
			break
		}
		if !nextcommand.SafeNames(member.pod.PodName) {
			continue
		}
		names = append(names, member.pod.PodName)
	}
	return names
}

func findingCommands(pod api.PodSnapshot, workload *Workload, set Commands) []string {
	commands := []string{}
	if set == CommandsNone || !nextcommand.SafeNames(pod.Namespace, pod.PodName) {
		return commands
	}
	if set == CommandsRestricted {
		return append(commands, fmt.Sprintf("kubectl memlens explain pod %s -n %s --mode=restricted", pod.PodName, pod.Namespace))
	}
	commands = append(commands,
		fmt.Sprintf("kubectl memlens explain pod %s -n %s", pod.PodName, pod.Namespace),
		fmt.Sprintf("kubectl memlens history trends pod %s -n %s", pod.PodName, pod.Namespace))
	if workload != nil {
		commands = append(commands, fmt.Sprintf("kubectl memlens explain workload %s/%s -n %s", strings.ToLower(workload.Kind), workload.Name, pod.Namespace))
	}
	return commands
}

// numbersFor picks at most five known values, in an order that leads with
// what justifies the diagnosis.
func numbersFor(pod api.PodSnapshot, result explain.Result) Numbers {
	diagnosis := result.Diagnosis
	memory := pod.Memory
	// Without a delta window the counters are lifetime totals, not recent
	// events, so they are left out. Pod cgroup events carry their own window.
	var kills, high, maxEvents uint64
	if result.EvidenceWindow.DeltaKnown {
		_, kills, high, maxEvents = memory.RecentEventCounts()
	}
	kills += explain.RecentPodCgroupEvents(pod.PodCgroup).OOMKill
	// Each setter reports how many values it added; unknown values add none.
	values := map[string]func(*Numbers) int{
		"limit": func(n *Numbers) int { return setPercent(&n.LimitUsedPercent, pod) },
		"anon":  func(n *Numbers) int { n.AnonBytes = &memory.AnonBytes; return 1 },
		"cache": func(n *Numbers) int { cache := memory.FileCacheBytes(); n.FileCacheBytes = &cache; return 1 },
		"shmem": func(n *Numbers) int { n.ShmemBytes = &memory.ShmemBytes; return 1 },
		"total": func(n *Numbers) int { n.TotalBytes = &memory.TotalBytes; return 1 },
		"kills": func(n *Numbers) int { return setCount(&n.OOMKills, kills) },
		"high":  func(n *Numbers) int { return setCount(&n.MemoryHighEvents, high) },
		"max":   func(n *Numbers) int { return setCount(&n.MemoryMaxEvents, maxEvents) },
		"psi": func(n *Numbers) int {
			if !memory.PressureKnown {
				return 0
			}
			n.PSISomeAvg10, n.PSIFullAvg10 = &memory.PSISomeAvg10, &memory.PSIFullAvg10
			return 2
		},
		"restarts": func(n *Numbers) int {
			if pod.Context.RestartCount <= 0 {
				return 0
			}
			n.Restarts = &pod.Context.RestartCount
			return 1
		},
		"pressure": func(n *Numbers) int {
			if pod.Context.NodeMemoryPressure != "True" && pod.Context.NodeMemoryPressure != "False" {
				return 0
			}
			value := pod.Context.NodeMemoryPressure == "True"
			n.NodeMemoryPressure = &value
			return 1
		},
	}
	values["throttled"] = func(n *Numbers) int {
		if result.CPUThrottling == nil {
			return 0
		}
		percent := result.CPUThrottling.Percent()
		n.CPUThrottledPercent = &percent
		return 1
	}
	values["cpulimit"] = func(n *Numbers) int {
		if result.CPUThrottling == nil || !result.CPUThrottling.LimitKnown {
			return 0
		}
		n.CPULimitMillis = &result.CPUThrottling.LimitMillis
		return 1
	}
	var numbers Numbers
	chosen := 0
	for _, name := range numberOrder(pod, diagnosis) {
		if chosen >= 4 && name == "psi" {
			continue
		}
		if chosen >= 5 {
			break
		}
		chosen += values[name](&numbers)
	}
	return numbers
}

func numberOrder(pod api.PodSnapshot, diagnosis explain.Diagnosis) []string {
	if !api.PodIsMeasured(pod) {
		// Nothing was measured: a byte count or limit percentage would read
		// as zero. Restarts and the Pod cgroup's own OOM kills remain.
		return []string{"restarts", "kills", "pressure"}
	}
	switch diagnosis {
	case explain.DiagnosisNotRunning:
		return []string{"restarts", "total", "anon", "cache", "limit"}
	case explain.DiagnosisOOMRisk:
		return []string{"kills", "limit", "restarts", "max", "anon", "total"}
	case explain.DiagnosisPressure:
		return []string{"psi", "high", "pressure", "limit", "total"}
	case explain.DiagnosisLimitRisk:
		return []string{"limit", "anon", "cache", "shmem", "total"}
	case explain.DiagnosisCPUThrottled:
		return []string{"throttled", "cpulimit", "total", "limit", "restarts"}
	default:
		return []string{"total", "anon", "cache", "shmem", "limit"}
	}
}

func setPercent(target **int, pod api.PodSnapshot) int {
	limit := pod.EffectiveLimit()
	if !limit.Known || limit.Unlimited || limit.LimitBytes == 0 {
		return 0
	}
	percent := int(math.Round(limit.UsageRatio() * 100))
	*target = &percent
	return 1
}

func setCount(target **uint64, count uint64) int {
	if count == 0 {
		return 0
	}
	*target = &count
	return 1
}
