package glossary

const (
	sourcePodSpec      = "Kubernetes Pod spec"
	sourcePodStatus    = "Kubernetes Pod status"
	sourceQoS          = "container cgroup controls"
	sourceCPUStat      = "cpu.stat"
	sourceNodePressure = "memory.pressure, cpu.pressure, io.pressure"
)

// kubernetesEntries covers what Kubernetes reports and configures, the
// MemoryQoS boundaries, and the numbers triage works out from both.
var kubernetesEntries = map[string]Entry{
	// Triage numbers.
	"limitUsedPercent": {
		Definition:   "Memory in use as a percentage of the limit. Deep evidence: total charged memory against the Pod's effective limit. Restricted evidence: the working set of the container nearest its own configured limit.",
		DoesNotProve: "OOM risk by itself. The deep figure includes page cache the kernel can reclaim; OpenTelemetry's limit utilisation uses working set instead.",
		Source:       sourceDerived,
	},
	"closestContainer.limitUsedPercent": {
		Definition: "That container's memory as a percentage of its own limit, when it is nearer its limit than the Pod is to the Pod's.",
		Source:     sourceDerived,
	},
	"workingSetBytes": {
		Definition:   "Working set from the Kubernetes Metrics API: memory in use minus inactive file-backed pages.",
		DoesNotProve: "OOM risk or a leak. It includes active file cache that the kernel may reclaim, and it is not RSS.",
		Source:       "Kubernetes Metrics API", OTel: "k8s.pod.memory.working_set, container.memory.working_set",
	},
	"restarts": {
		Definition:   "Container restarts that Kubernetes reports for the Pod. Absent when there are none.",
		DoesNotProve: "That memory caused the restarts.",
		Source:       sourcePodStatus,
	},
	"nodeMemoryPressure": {
		Definition:   "The MemoryPressure condition of the Pod's Node, as Kubernetes reports it.",
		DoesNotProve: "That this Pod causes the pressure. It is a kubelet eviction signal, not PSI stall time.",
		Source:       "Kubernetes Node status",
	},

	// CPU throttling (ADR 0041).
	"cpuThrottledPercent": {
		Definition:   "Percentage of CPU enforcement periods, between the last two scans, in which the kernel stopped the most throttled cgroup of the Pod at its quota.",
		DoesNotProve: "How much slower the workload ran, or that it is throttled in other intervals.",
		Source:       sourceCPUStat,
	},
	"cpuLimitMillis": {Definition: "That container's Kubernetes CPU limit, in millicores.", Source: sourcePodSpec},
	"cpuThrottling.throttledPercent": {
		Definition:   "Percentage of CPU periods throttled between the last two scans, for the cgroup named beside it.",
		DoesNotProve: "How much slower the workload ran.",
		Source:       sourceCPUStat,
	},
	"resources.someAvg10": {
		Definition:   "Percentage of the last 10 seconds in which at least one task on the Node waited for this resource (PSI some avg10).",
		DoesNotProve: "That any listed Pod caused the wait.",
		Source:       sourceNodePressure,
	},
	"resources.fullAvg10": {Definition: "Percentage of the last 10 seconds in which every non-idle task on the Node waited for this resource at once. Absent for CPU.", Source: sourceNodePressure},
	"contributors.usePercent": {
		Definition:   "The Pod's share of what the Pods mapped on the Node used: charged memory, or CPU time in the last scan interval.",
		DoesNotProve: "A share of the whole Node, or that the Pod caused the pressure. System daemons are outside the total.",
		Source:       sourceDerived,
	},
	"contributors.stalledSomeAvg10":            {Definition: "Percentage of the last 10 seconds in which a task of the Pod waited for this resource.", DoesNotProve: "That the Pod caused the pressure: a Pod can stall because of another.", Source: sourceNodePressure},
	"contributors.stalledFullAvg10":            {Definition: "Percentage of the last 10 seconds in which all of the Pod's non-idle tasks waited for this resource at once.", Source: sourceNodePressure},
	"cpuThrottling.periods":                    {Definition: "CPU enforcement periods that elapsed between the last two scans.", Source: sourceCPUStat},
	"cpuThrottling.throttledPeriods":           {Definition: "Of those periods, how many the cgroup was stopped in.", Source: sourceCPUStat},
	"cpuThrottling.throttledMillis":            {Definition: "Time the cgroup spent stopped at its quota between the last two scans, in milliseconds.", Source: sourceCPUStat},
	"cpuThrottling.throttledPercentSinceStart": {Definition: "The same percentage since the cgroup was created. Context only; it does not decide the diagnosis.", Source: sourceCPUStat},
	"cpuThrottling.quotaMicros":                {Definition: "CPU time the cgroup may use in each period, in microseconds.", Source: "cpu.max"},
	"cpuThrottling.periodMicros":               {Definition: "Length of one enforcement period, in microseconds.", Source: "cpu.max"},
	"cpuThrottling.limitMillis":                {Definition: "The container's Kubernetes CPU limit, in millicores.", Source: sourcePodSpec},

	// Containers that are not running (ADR 0037).
	"notRunning.restarts": {
		Definition:   "Restarts Kubernetes reports for this container, which is not running.",
		DoesNotProve: "That memory caused the restarts.",
		Source:       sourcePodStatus,
	},
	"notRunning.exitCode": {
		Definition:   "Exit code of the current terminated state. Absent while waiting.",
		DoesNotProve: "An OOM kill: 137 is any SIGKILL. Read the reason.",
		Source:       sourcePodStatus,
	},
	"notRunning.lastTerminationExitCode": {
		Definition:   "Exit code of the container's previous run.",
		DoesNotProve: "An OOM kill: 137 is any SIGKILL. Read lastTerminationReason.",
		Source:       sourcePodStatus,
	},

	// Kubernetes context in an explanation.
	"restartCount": {
		Definition:   "Container restarts that Kubernetes reports for the Pod.",
		DoesNotProve: "That memory caused the restarts.",
		Source:       sourcePodStatus,
	},
	"memoryRequestBytes": {Definition: "Sum of the containers' configured memory requests.", Source: sourcePodSpec},
	"memoryLimitBytes": {
		Definition:   "Sum of the containers' configured memory limits.",
		DoesNotProve: "The limit the kernel enforces: see memory.limit and podCgroup.limit.",
		Source:       sourcePodSpec,
	},
	"nodeMemoryAllocatable":    {Definition: "Memory the Pod's Node offers to Pods, in bytes.", Source: "Kubernetes Node status"},
	"memoryEmptyDirCount":      {Definition: "Memory-backed emptyDir volumes in the Pod. Their contents are charged as shmem.", Source: sourcePodSpec},
	"memoryEmptyDirLimited":    {Definition: "How many of the memory-backed emptyDir volumes have a size limit.", Source: sourcePodSpec},
	"memoryEmptyDirLimitBytes": {Definition: "Sum of the size limits of the memory-backed emptyDir volumes that have one.", Source: sourcePodSpec},

	// Configured, allocated and applied resources.
	"configured.request.bytes": {
		Definition: "The Pod-level memory request in the Pod spec (spec.resources)." + whenKnown,
		Source:     sourcePodSpec, OTel: "k8s.pod.memory.request.desired",
	},
	"configured.limit.bytes": {
		Definition:   "The Pod-level memory limit in the Pod spec (spec.resources)." + whenKnown,
		DoesNotProve: "That the kernel enforces this value yet. Configured values describe intent.",
		Source:       sourcePodSpec, OTel: "k8s.pod.memory.limit.desired",
	},
	"configuredResources.request.bytes": {
		Definition: "The container's memory request in the Pod spec." + whenKnown,
		Source:     sourcePodSpec, OTel: "k8s.container.memory.request.desired",
	},
	"configuredResources.limit.bytes": {
		Definition: "The container's memory limit in the Pod spec." + whenKnown,
		Source:     sourcePodSpec, OTel: "k8s.container.memory.limit.desired",
	},
	"allocatedRequest.bytes": {
		Definition: "The memory request the kubelet has allocated, for the Pod or container it sits under (status allocatedResources)." + whenKnown,
		Source:     sourcePodStatus,
	},
	"applied.request.bytes": {
		Definition: "The memory request the kubelet reports as applied, for the Pod or container it sits under (status resources)." + whenKnown,
		Source:     sourcePodStatus, OTel: "k8s.pod.memory.request.current, k8s.container.memory.request.current",
	},
	"applied.limit.bytes": {
		Definition:   "The memory limit the kubelet reports as applied, for the Pod or container it sits under (status resources)." + whenKnown,
		DoesNotProve: "That every container's cgroup has this limit. The kernel's own limit is memory.limit.",
		Source:       sourcePodStatus, OTel: "k8s.pod.memory.limit.current, k8s.container.memory.limit.current",
	},
	"effectiveResources.request.bytes": {
		Definition: "The configured request used for the Pod: the Pod spec value when set, otherwise the sum over containers. Its source field says which.",
		Source:     sourcePodSpec,
	},
	"effectiveResources.limit.bytes": {
		Definition: "The configured limit used for the Pod: the Pod spec value when set, otherwise the sum over containers. Its source field says which.",
		Source:     sourcePodSpec,
	},

	// MemoryQoS observations.
	"reclaimProtectionMin.bytes": {Definition: "memory.min: memory the kernel will not reclaim from this cgroup. A protection, not usage.", Source: sourceQoS},
	"reclaimProtectionLow.bytes": {Definition: "memory.low: memory the kernel reclaims only when nothing unprotected is left. A protection, not usage.", Source: sourceQoS},
	"throttleHigh.bytes":         {Definition: "memory.high: above this the kernel throttles the cgroup and reclaims from it.", Source: sourceQoS},
	"hardLimitMax.bytes":         {Definition: "memory.max: the hard limit on the container's cgroup.", Source: sourceQoS},
	"highDelta": {
		Definition:   "Times the cgroup went over memory.high in the window from deltaStart to observedAt. Valid only when deltaKnown is true.",
		DoesNotProve: "A kubelet misconfiguration. A crossing is evidence to investigate.",
		Source:       sourceEvents,
	},
	"requestReference.bytes":   {Definition: "The memory request the MemoryQoS reading is compared with; requestSource says where it came from." + whenKnown, Source: sourcePodStatus},
	"limitReference.bytes":     {Definition: "The memory limit the MemoryQoS reading is compared with; limitSource says where it came from." + whenKnown, Source: sourcePodStatus},
	"podConfiguredLimit.bytes": {Definition: "The Pod-level configured memory limit, kept separate from the container's own." + whenKnown, Source: sourcePodSpec},
}

var entries = merged(memoryEntries, kubernetesEntries)

func merged(groups ...map[string]Entry) map[string]Entry {
	all := map[string]Entry{}
	for _, group := range groups {
		for key, entry := range group {
			all[key] = entry
		}
	}
	return all
}
