package recommend

import "github.com/danushkastanley/kube-memlens/internal/explain"

type Recommendation struct {
	ID         string   `json:"id"`
	Priority   string   `json:"priority"`
	Action     string   `json:"action"`
	Rationale  string   `json:"rationale"`
	Conditions []string `json:"conditions"`
}

func ForFinding(finding explain.Result) []Recommendation {
	primary := Recommendation{Priority: "investigate"}
	switch finding.Diagnosis {
	case explain.DiagnosisOOMRisk:
		primary = oomEvidence(finding)
	case explain.DiagnosisPressure:
		primary = reclaimImpact(finding)
	case explain.DiagnosisLimitRisk:
		primary.ID = "validate-limit-headroom"
		primary.Action = "Compare current usage, peak, bounded growth, and the dominant bucket before considering additional limit headroom."
		primary.Rationale = "Low headroom raises transient-failure risk, but it does not prove the existing limit is wrong."
		primary.Conditions = []string{"Check restart and OOM history.", "Prefer workload-specific profiling or cache/tmpfs investigation before a limit change."}
	case explain.DiagnosisRSSHeavy:
		primary.ID = "profile-anonymous-memory"
		primary.Action = "Capture runtime heap or allocator evidence and compare it with anonymous memory growth."
		primary.Rationale = "Anonymous memory dominates, which is compatible with heap or native allocation growth but is not proof of a leak."
		primary.Conditions = []string{"Look for sustained growth across bounded history.", "Consider headroom only when growth or pressure is repeatable and workload demand justifies it."}
	case explain.DiagnosisCacheHeavy:
		primary.ID = "inspect-file-cache"
		primary.Action = "Inspect file access and application cache policy; size application heap from anon evidence rather than total charge."
		primary.Rationale = "Filesystem-backed cache is a major charge and may be reclaimable when there is no PSI or refault pressure."
		primary.Conditions = []string{"Check refault and PSI before treating cache as harmless.", "Do not reduce limits aggressively when active working-set cache is serving the workload."}
	case explain.DiagnosisTmpfsHeavy:
		primary.ID = "bound-memory-backed-storage"
		primary.Action = "Inspect memory-backed emptyDir volumes and /dev/shm, then apply an intentional size limit where the workload contract permits it."
		primary.Rationale = "Tmpfs and shared memory consume cgroup memory even though they look like files."
		primary.Conditions = []string{"Confirm which process or volume owns the data.", "Protect required IPC and model/data working sets from arbitrary truncation."}
	case explain.DiagnosisSlabHeavy:
		primary.ID = "inspect-kernel-facing-behaviour"
		primary.Action = "Inspect socket churn, connection counts, file traversal, and inode/dentry pressure."
		primary.Rationale = "Kernel memory is meaningful; changing application heap settings may not address it."
		primary.Conditions = []string{"Compare with node-level slab and network metrics.", "Escalate persistent growth with kernel/runtime evidence."}
	case explain.DiagnosisDirtyWritebackHeavy:
		primary.ID = "inspect-writeback-path"
		primary.Action = "Correlate dirty/writeback memory with write throughput, filesystem latency, and node storage pressure."
		primary.Rationale = "Buffered writes and slow flushes can raise charged memory without application heap retention."
		primary.Conditions = []string{"Inspect the storage path before changing memory resources.", "Check whether the pattern is bursty or sustained."}
	case explain.DiagnosisEvicted:
		primary = evictionRecommendation(finding)
	case explain.DiagnosisCPUThrottled:
		primary.ID = "review-cpu-limit"
		primary.Action = "Review the CPU limit against what the workload needs at its busiest: raise or remove it, or reduce the work done in bursts."
		primary.Rationale = "The kernel stopped the cgroup when it used up its CPU quota for a period. Average CPU use can look low while that happens."
		primary.Conditions = []string{"Confirm the throttling lines up with latency or queueing before changing the limit.", "Keep the CPU request: it decides scheduling and the share under contention, not the limit."}
	case explain.DiagnosisNotRunning:
		primary.ID = "investigate-container-restarts"
		primary.Action = "Read the previous run's logs, the Pod's events and the last termination reason before changing any resource."
		primary.Rationale = "The container is not running, so there is no memory to measure; its exit code and restarts are the evidence."
		primary.Conditions = []string{"Consider more memory headroom only when the last termination was OOMKilled.", "A termination with any reason other than OOMKilled usually points to the application or its configuration, not to memory."}
	default:
		primary.ID = "observe-bounded-history"
		primary.Priority = "observe"
		primary.Action = "Keep the current resource configuration and compare bounded history with workload symptoms."
		primary.Rationale = "The current snapshot has no single dominant risk signal."
		primary.Conditions = []string{"Absence of a current signal does not rule out a transient incident.", "Capture evidence before making resource changes."}
	}
	return []Recommendation{primary, {
		ID: "no-automatic-mutation", Priority: "safety",
		Action:     "Keep remediation read-only; review and apply any resource or volume change through the workload's normal delivery process.",
		Rationale:  "KubeMemLens explains evidence but does not know application SLOs, traffic forecasts, or deployment policy.",
		Conditions: []string{"Validate on every replica and retain a rollback path."},
	}}
}

// reclaimImpact is the next check after pressure evidence. A Pod with no
// running container reaches it from the Node condition alone, so the check
// names the Node and Kubernetes status, not PSI or events it does not have.
func reclaimImpact(finding explain.Result) Recommendation {
	if finding.NothingMeasured {
		return Recommendation{
			ID: "investigate-reclaim-impact", Priority: "investigate",
			Action:    "Read the Node's MemoryPressure condition and eviction events, then this Pod's last termination and events.",
			Rationale: "The Node reports memory pressure and no container in this Pod is running, so the Pod has no pressure readings of its own; the Node condition does not identify this Pod as the cause.",
			Conditions: []string{"Check whether the container was evicted or stopped for its own reason before linking it to the Node.",
				"Do not change a Pod limit solely because the Node reports MemoryPressure."},
		}
	}
	return Recommendation{
		ID: "investigate-reclaim-impact", Priority: "investigate",
		Action:     "Correlate PSI and memory.high events with latency, throughput, node pressure, and replica outliers.",
		Rationale:  "Pressure signals show direct reclaim impact; composition determines whether sizing, cache behaviour, or node contention is the safer next investigation.",
		Conditions: []string{"Confirm the signal persists across multiple points.", "Do not change a Pod limit solely because the Node reports MemoryPressure."},
	}
}

// oomEvidence is the next check after OOM evidence. A container that is not
// running has no usage, peak or composition, so the check names what
// Kubernetes still holds instead of a reading that does not exist, or one
// that belongs to another container in the Pod.
func oomEvidence(finding explain.Result) Recommendation {
	if finding.NothingMeasured || finding.OOMKilledNotRunning {
		rationale := "Kubernetes reports an OOM kill and no container is running, so there is no current usage, peak or composition to inspect until it runs again."
		if !finding.NothingMeasured {
			rationale = "Kubernetes reports an OOM kill for a container that is not running now; the usage, peak and composition measured in this Pod belong to its other containers."
		}
		return Recommendation{
			ID: "investigate-oom-evidence", Priority: "investigate",
			Action:    "Preserve the incident window, read the terminated container's logs and events, and compare its configured memory limit with the work it was doing.",
			Rationale: rationale,
			Conditions: []string{"Use the termination reason, exit code, restart count, and workload history together.",
				"Consider more headroom only after a later run shows whether the growth was anon, cache, shmem, or kernel memory."},
		}
	}
	return Recommendation{
		ID: "investigate-oom-evidence", Priority: "investigate",
		Action:    "Preserve the incident window, inspect the dominant bucket, and compare peak with the configured limit.",
		Rationale: "Recent OOM or hard-limit evidence is actionable, but current usage can be low after a restart and does not identify the cause by itself.",
		Conditions: []string{"Use restart reason, peak, event deltas, and workload history together.",
			"Consider more headroom only after identifying whether the spike was anon, cache, shmem, or kernel memory."},
	}
}
