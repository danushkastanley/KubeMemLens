package glossary

const (
	sourceCurrent   = "memory.current"
	sourceStat      = "memory.stat"
	sourceEvents    = "memory.events.local, else memory.events"
	sourcePressure  = "memory.pressure"
	sourceDerived   = "derived"
	sourcePodEvents = "Pod memory.events.local"

	overlaps    = " Overlaps the composition; do not add."
	deltaWindow = " Recent only when evidenceWindow.counterDeltaKnown is true; otherwise it can be a lifetime total."
	whenKnown   = " Valid only when known is true."
)

// memoryEntries covers what the kernel reports for a container or Pod cgroup.
// Every source is a cgroup v2 file.
// The wording follows docs/memory-semantics.md.
var memoryEntries = map[string]Entry{
	// Composition: these four partition totalBytes.
	"totalBytes": {
		Definition:   "Memory charged now: anonymous memory, page cache, shmem and kernel memory together. For a container, its cgroup; for a Pod, the sum over its containers (podCgroup.current is the Pod cgroup itself).",
		DoesNotProve: "That the application needs this much. Page cache the kernel can reclaim is included.",
		Source:       sourceCurrent, OTel: "container.memory.usage",
	},
	"anonBytes": {
		Definition:   "Memory not backed by a file (anon): usually heap, stacks and native allocations.",
		DoesNotProve: "A leak, and it is not process RSS. RSS is counted per process and also includes mapped file pages and shared memory.",
		Source:       sourceStat,
	},
	"fileCacheBytes": {
		Definition:   "Filesystem page cache charged to the cgroup, with shmem excluded (file minus shmem).",
		DoesNotProve: "A leak, or memory the application needs. The kernel can reclaim clean cache under pressure.",
		Source:       sourceStat,
	},
	"shmemBytes": {
		Definition:   "Shared memory and tmpfs (shmem), including memory-backed emptyDir volumes and /dev/shm.",
		DoesNotProve: "That it can be reclaimed like page cache. tmpfs pages stay until the files are removed or swapped out.",
		Source:       sourceStat,
	},
	"residualBytes": {
		Definition: "The part of totalBytes that is not anon, file cache or shmem: mostly kernel memory. Floors at zero.",
		Source:     sourceDerived,
	},

	// Overlapping detail.
	"kernelBytes": {
		Definition:   "Kernel memory charged to the cgroup, slab included (kernel)." + overlaps,
		DoesNotProve: "No kernel memory when it is 0 while slab or page tables are not: kernels before Linux 5.18 do not report the total.",
		Source:       sourceStat,
	},
	"kernelOtherBytes":       {Definition: "kernelBytes minus slabBytes, floored at zero." + overlaps, Source: sourceDerived},
	"slabBytes":              {Definition: "Kernel slab caches (slab), part of kernelBytes." + overlaps, Source: sourceStat},
	"slabReclaimableBytes":   {Definition: "Slab the kernel can reclaim, such as dentry and inode caches (slab_reclaimable). Part of slabBytes.", Source: sourceStat},
	"slabUnreclaimableBytes": {Definition: "Slab the kernel cannot reclaim under pressure (slab_unreclaimable). Part of slabBytes.", Source: sourceStat},
	"socketBytes":            {Definition: "Network transmission buffers (sock)." + overlaps, Source: sourceStat},
	"pageTableBytes":         {Definition: "Page tables, with secondary page tables where the kernel reports them (pagetables plus sec_pagetables)." + overlaps, Source: sourceStat},
	"fileMappedBytes":        {Definition: "File pages mapped into process address spaces (file_mapped). Part of file-backed memory." + overlaps, Source: sourceStat},
	"anonTHPBytes":           {Definition: "The part of anonymous memory backed by transparent huge pages (anon_thp).", Source: sourceStat},
	"fileTHPBytes":           {Definition: "The part of file-backed memory backed by transparent huge pages (file_thp).", Source: sourceStat},
	"shmemTHPBytes":          {Definition: "The part of shmem backed by transparent huge pages (shmem_thp).", Source: sourceStat},
	"dirtyBytes":             {Definition: "File pages modified and waiting to be written to storage (file_dirty). Part of file-backed memory.", Source: sourceStat},
	"writebackBytes":         {Definition: "File pages being written to storage now (file_writeback). Part of file-backed memory.", Source: sourceStat},
	"swapBytes":              {Definition: "Swap charged to the cgroup. It is not part of totalBytes.", Source: "memory.swap.current"},
	"zswap.poolBytes":        {Definition: "Memory the compressed zswap pool uses for this cgroup (zswap).", Source: sourceStat},
	"zswap.swappedBytes":     {Definition: "Uncompressed size of the memory held in zswap (zswapped).", Source: sourceStat},

	// Boundaries.
	"memory.peak.bytes": {Definition: "Highest charged memory the kernel has recorded for the cgroup." + whenKnown, Source: "memory.peak"},
	"memory.limit.bytes": {
		Definition:   "The hard limit the kernel enforces on this cgroup. Valid only when known is true and unlimited is false.",
		DoesNotProve: "What Kubernetes was asked for: configured limits are reported under kubernetes.",
		Source:       "memory.max",
	},
	"podCgroup.current.bytes": {Definition: "Charged memory of the Pod cgroup: all containers and the sandbox together, so it can exceed the sum of the containers." + whenKnown, Source: sourceCurrent, OTel: "k8s.pod.memory.usage"},
	"podCgroup.limit.bytes":   {Definition: "The hard limit on the Pod cgroup, over all of the Pod's containers together. Valid only when known is true and unlimited is false.", Source: "memory.max"},

	// Pressure.
	"pressure.someAvg10": {
		Definition:   "Percentage of the last 10 seconds in which at least one task in the cgroup stalled on memory (some avg10)." + whenKnown,
		DoesNotProve: "Which workload or allocation caused the stall. Unknown pressure is not zero pressure.",
		Source:       sourcePressure,
	},
	"pressure.fullAvg10": {
		Definition: "Percentage of the last 10 seconds in which all non-idle tasks in the cgroup stalled on memory at once (full avg10)." + whenKnown,
		Source:     sourcePressure,
	},
	"psiSomeAvg10": {
		Definition:   "Percentage of the last 10 seconds in which at least one task in the cgroup stalled on memory (some avg10). Inside memoryQoS, valid only when psiKnown is true.",
		DoesNotProve: "Which workload or allocation caused the stall. Unknown pressure is not zero pressure.",
		Source:       sourcePressure,
	},
	"psiFullAvg10": {Definition: "Percentage of the last 10 seconds in which all non-idle tasks in the cgroup stalled on memory at once (full avg10). Inside memoryQoS, valid only when psiKnown is true.", Source: sourcePressure},

	// Events.
	"recentEvents.oom": {Definition: "Times the cgroup was at its limit with nothing left to reclaim (oom)." + deltaWindow, Source: sourceEvents},
	"recentEvents.oomKill": {
		Definition:   "Processes in the cgroup killed by the OOM killer (oom_kill)." + deltaWindow,
		DoesNotProve: "Which allocation triggered the kill.",
		Source:       sourceEvents,
	},
	"recentEvents.high": {
		Definition: "Times the cgroup went over memory.high and its tasks were put into reclaim (high). Counted only over a known counter window; 0 otherwise.",
		Source:     sourceEvents,
	},
	"recentEvents.max": {
		Definition:   "Times the cgroup reached memory.max and the kernel tried to reclaim (max)." + deltaWindow,
		DoesNotProve: "An OOM kill. Reclaim may have succeeded.",
		Source:       sourceEvents,
	},
	"recentEvents.oomGroupKill": {
		Definition: "OOM kills of the whole cgroup, with memory.oom.group set (oom_group_kill). Every process it kills also counts in oomKill.",
		Source:     sourceEvents,
	},
	"podCgroup.recentEvents.oom":     {Definition: "Times the Pod cgroup was at its own limit with nothing left to reclaim, over a known counter window only." + whenKnown, Source: sourcePodEvents},
	"podCgroup.recentEvents.oomKill": {Definition: "Processes killed by the OOM killer at the Pod cgroup's own limit, over a known counter window only." + whenKnown, Source: sourcePodEvents},
	"podCgroup.recentEvents.max":     {Definition: "Times the Pod cgroup reached its own memory.max, over a known counter window only." + whenKnown, Source: sourcePodEvents},
	"oomKills": {
		Definition:   "OOM kills in the recent counter window, in the Pod's containers and at the Pod cgroup together. Absent when none is known.",
		DoesNotProve: "Which allocation triggered the kill.",
		Source:       sourceEvents,
	},
	"memoryHighEvents": {Definition: "Times a cgroup went over memory.high in the recent counter window. Absent when none is known.", Source: sourceEvents},
	"memoryMaxEvents": {
		Definition:   "Times a cgroup reached memory.max in the recent counter window. Absent when none is known.",
		DoesNotProve: "An OOM kill. Reclaim may have succeeded.",
		Source:       sourceEvents,
	},
	"evidenceWindow.counterDeltaWindowCount": {Definition: "Number of distinct counter windows behind the event counts. More than one means a roll-up mixes sampling intervals.", Source: sourceDerived},

	// Reclaim.
	"recentReclaim.refaultAnon": {Definition: "Anonymous pages read back after being reclaimed (workingset_refault_anon), over the counter window." + whenKnown, Source: sourceStat},
	"recentReclaim.refaultFile": {Definition: "File pages read back after being reclaimed (workingset_refault_file), over the counter window." + whenKnown, Source: sourceStat},
	"recentReclaim.pageScan":    {Definition: "Pages the kernel scanned looking for memory to reclaim (pgscan), over the counter window." + whenKnown, Source: sourceStat},
	"recentReclaim.pageSteal":   {Definition: "Pages the kernel reclaimed (pgsteal), over the counter window." + whenKnown, Source: sourceStat},
	"recentReclaim.majorFaults": {
		Definition:   "Page faults that needed I/O (pgmajfault), over the counter window." + whenKnown,
		DoesNotProve: "A cause. Reclaim counters are evidence to compare across time, not a diagnosis.",
		Source:       sourceStat,
	},
}
