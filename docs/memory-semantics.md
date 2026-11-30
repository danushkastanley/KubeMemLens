# Memory Semantics

Kubernetes memory incidents often start with a single number from `kubectl top`. That number is useful, but it does not explain what kind of memory is charged to the pod or container.

KubeMemLens starts from cgroup v2 memory files and presents one primary, non-overlapping composition plus explicitly overlapping secondary detail.

## Definitions delivered with the data

`kubectl memlens triage -o json --detail full` (and `-o yaml`) adds a
`glossary` to the document: for each number it carries, what the number means,
where it comes from and what it does not prove. A script or an AI agent can
then read `fileCacheBytes` beside "the kernel can reclaim clean cache under
pressure" without looking this page up. The entries follow this page and name
the OpenTelemetry metric where the definition is the same. The default document
carries no glossary. See
[ADR 0034](adr/0034-one-output-contract-for-machine-readable-output.md).

## Primary Composition

The compact CLI and TUI tables show:

- total charged memory;
- anonymous memory;
- filesystem cache excluding shmem;
- shmem/tmpfs; and
- residual/other.

The last four rows partition `memory.current`: `other = total - anon - (file - shmem) - shmem`. The independently sampled cgroup files can briefly disagree, so both subtractions floor at zero instead of wrapping. Residual/other includes kernel memory and any charge not represented by the first three buckets.

Kernel, slab, sockets, page tables, mapped-file, THP, active/inactive file, and dirty/writeback values are secondary evidence. They overlap the primary composition and must not be added to it.

## Total Charged Memory

`memory.current` is the total memory currently charged to the cgroup. It can include application memory, page cache, tmpfs, slab/kernel memory, and other accounted memory.

`memory.peak` preserves transient high-water usage that may no longer be visible in `memory.current`. `memory.min`, `memory.low`, `memory.high`, and `memory.max` describe protection and limit boundaries; `max` is represented explicitly as unlimited rather than converted to a byte value.

Limits are enforced per cgroup: each container's own `memory.max`, and the Pod cgroup's `memory.max` over all of the Pod's containers and its sandbox together. A Pod's figure can therefore show ample headroom while one container is about to be OOM-killed. The Pod diagnosis reports `limit-risk` when any container is at 90% or more of its own `memory.max`, and names that container.

The Pod limit in `top pods`, `explain pod`, the TUI and the Pod diagnosis is the Pod cgroup's own `memory.max` when an agent of snapshot schema 8 has read it and it is finite. Usage against it is then the Pod cgroup's `memory.current`, which includes the sandbox, so it can be a little higher than the sum of the containers. Otherwise the Pod limit is the sum of the container limits, as before: it is shown only when every container's limit was read, one unread limit makes it `unknown`, and one unlimited container makes it `unlimited`. A Pod that uses pod-level resources, with a container that has no limit of its own, is therefore measured against its Pod limit. The container sum is wrong for such a Pod: depending on the runtime, that container's own `memory.max` holds the Pod limit, which the sum then counts again, or `max`, which makes the sum `unlimited`. Where the source can differ from what older releases showed, the output names it: `limitSource` in `top pods` JSON and YAML, `Limit source` in `explain pod`, and the Limit line of the TUI detail panes. Older agents, replayed incident files and samples never carry the Pod cgroup, so their output is unchanged.

## Anonymous memory (anon)

`anon` in `memory.stat` is memory charged to the cgroup that is not backed by a file. It often lines up with application heap, native allocations, runtime memory, and memory retained directly by the process. The CLI and TUI label it "Anonymous (anon)" and `ANON`; releases up to v1.0.2 labelled it "RSS / anon".

It is not process RSS. RSS also counts file pages a process has mapped and shared memory, and it is measured per process rather than per cgroup.

High anon memory can suggest heap growth or native memory retention, but it is not proof of a leak by itself. Most processes are anon-dominant, so the `rss-heavy` diagnosis needs two conditions: anon is at least 65% of the charge, and it is material, meaning at least half of a finite `memory.max` or at least 512 MiB when no finite limit is known. Smaller anon-dominant cgroups are reported as `normal`. The diagnosis keeps the `rss-heavy` name because it is part of the metrics and JSON contracts.

## File Cache

The raw cgroup `file` value includes shmem/tmpfs. KubeMemLens therefore displays filesystem cache as `file - shmem`, floored at zero, while retaining raw `file` in metrics and snapshots. A pod can look high-memory because it is reading or caching files heavily even when application heap is stable.

## Active File

`active_file` is file-backed memory the kernel considers active. A high value can suggest recently used page cache.

## Inactive File

`inactive_file` is file-backed memory the kernel considers less recently used. It may be reclaimable, depending on pressure and workload behaviour.

## Shmem / Tmpfs

`shmem` includes shared memory and tmpfs-backed memory. In Kubernetes this can include memory-backed `emptyDir`, `/dev/shm`, and workloads that write intermediate data to memory-backed filesystems.

## Kernel Detail

Raw `kernel` includes slab. KubeMemLens exposes total kernel, total slab, slab reclaimable/unreclaimable, socket memory, page tables (including secondary page tables where the kernel reports them), and `kernel - slab` as overlapping secondary detail. These values help distinguish reclaimable caches from unreclaimable or workload-facing kernel charges; they do not form another additive partition of total memory.

Every process carries a few hundred KiB of slab, page tables and socket buffers, so in an idle container they can make up most of a small charge. The `slab-heavy` diagnosis therefore also needs slab, socket memory and page tables together to reach at least 4 MiB. Smaller cgroups are reported on their other composition, usually as `normal`.

Linux added the `kernel` total to `memory.stat` in 5.18. On an older node kernel the total is not reported, although slab and page tables are. KubeMemLens recognises this when the total is zero while slab or page tables are not, which cannot happen on a kernel that reports the total. Text views then show "not reported by this kernel" for the kernel total and for `kernel - slab`, and the `kernel` and `kernel_other` metrics are omitted. Structured output keeps `kernelBytes` and `kernelOtherBytes` at `0` in that case; apply the same rule when reading them.

Mapped-file and transparent huge page counters (`file_mapped`, `anon_thp`, `file_thp`, and `shmem_thp`) are also retained as overlapping secondary evidence.

## Pressure, events, and swap

`memory.pressure` provides PSI `some` and `full` rolling averages and cumulative stall time. A recent `memory.events.local:high` delta means the local cgroup crossed `memory.high` and its processes were routed into direct reclaim. KubeMemLens prefers local event deltas for leaf-container diagnosis while retaining the hierarchical `memory.events` counters.

PSI is optional evidence. When `memory.pressure` is missing, cannot be read (for example on a kernel with PSI disabled at boot) or does not parse, pressure is reported as unknown and the rest of the memory sample is kept. Unknown pressure is not zero pressure.

`memory.swap.current`, `memory.swap.peak`, `memory.swap.max`, and swap-event deltas show whether anonymous memory is being swapped or swap allocation is being throttled or rejected. When the kernel reports both `zswap` and `zswapped` in `memory.stat`, the compressed pool size and the swapped-out memory it holds are shown beside swap; when either key is missing, zswap is left out rather than shown as zero.

`oom_group_kill` in `memory.events` and `memory.events.local` counts OOM kills of a whole cgroup with `memory.oom.group` set. It is listed beside `oom_kill`, as a recent delta when one was computed, and only when the kernel reports the key. Each process it kills also counts in `oom_kill`, so it is not scored a second time.

The Pod cgroup's own `memory.events.local` counts `oom`, `oom_kill` and `max` events at the Pod-level limit, which no container reports. A recent increment of any of them (a collector-computed delta above zero) is OOM evidence for the Pod, as a container's recent `memory.max` events are. The raw counters may predate the first sample and are never reported as recent. Reclaim/refault counters from `memory.stat` are collected as evidence; they are not presented as root cause without a time-window comparison.

The collector records the previous node-snapshot timestamp only when the same container ID is observed again. Explanations therefore keep the instantaneous gauge timestamp separate from the exact counter-delta start/end. First observations and replaced containers explicitly report an unavailable or incomplete delta window; multi-node workload roll-ups expose outer bounds and report whether their per-container windows are uniform. This prevents a cumulative counter or mixed sampling interval from being presented as a single recent event window.

## Dirty / Writeback

`file_dirty` and `file_writeback` represent file-backed pages waiting to be written or actively being written back. They overlap file-backed memory. Elevated values can suggest a write-heavy workload, slow writeback, or storage pressure.

## Memory Events

`memory.events` reports pressure and limit counters such as `high`, `max`, `oom`, and `oom_kill`. These counters are useful when deciding whether high memory is only noisy or has already caused pressure.

## Why High Pod Memory Is Not Always A Heap Leak

A pod can be charged for page cache, tmpfs, and kernel memory as well as application heap. KubeMemLens avoids saying "definitely a leak" and instead reports what the available cgroup stats suggest. The right next step depends on which bucket is high.

## Pod budgets and in-place resize

The effective configured request and limit use the Pod's `spec.resources`
value when present, independently for request and limit. Otherwise they use
reported container values, with complete or partial coverage shown. Pod budgets
are never added to container contributions. The existing container totals remain
available as separate evidence. These are Kubernetes API configuration; the Pod
cgroup's `memory.max` and `memory.current` are kernel measurements and are shown
separately, never added to or replaced by a configured budget.

Configured values describe intent. `status.allocatedResources` describes the
kubelet's allocated request; `status.resources` describes its applied request
and limit. Missing status fields mean “not reported”, not zero or success.
Actual cgroup limits and charged memory remain separate measurements. An applied
Kubernetes limit is not evidence that every container has that same cgroup limit.

Pod and container changes arrive through the existing node-filtered informer.
Resize allocation can be pending, deferred, infeasible or unknown. Application
can be in progress, errored or unknown. The two tracks may refer to different
generations and are shown separately, alongside the Pod spec and observed
generations. Modern resize conditions take precedence over deprecated resize
status. No free-form kubelet message is copied into snapshots.

Ordinary container-only Pods retain their existing output. Additional context
appears for a Pod budget, an active resize or a reported allocation/application
that differs from container configuration. Comparisons report resource changes
even when charged memory is unchanged; workload changes stay per replica.

Memory-backed `emptyDir` limits follow the observed Pod specification, including
size changes where the cluster enables the optional resize feature. They do not
claim that the underlying mount has resized. See Kubernetes' guides to
[Pod resource resize](https://kubernetes.io/docs/tasks/configure-pod-container/resize-pod-resources/)
and [container resource resize](https://kubernetes.io/docs/tasks/configure-pod-container/resize-container-resources/).

## MemoryQoS observations

Detailed views and `doctor` interpret observed container cgroup controls.
`memory.min` is hard reclaim protection; `memory.low` is best-effort reclaim
protection. Zero means no protection at that cgroup, while an unavailable file
is unknown. Neither value is usage. `memory.high` is a reclaim/throttle boundary;
`memory.max` is the hard limit. An unlimited high boundary is ordinary and does
not produce a warning by itself.

Only a recorded high-event delta with an exact elapsed window is treated as a
recent crossing. Cumulative high counts retain their raw value in captures but
are not labelled as recent pressure. PSI strengthens a crossing observation;
PSI without a recent high crossing can reflect contention or an ancestor.
Unavailable or stale controls and unsettled resize reduce interpretation
confidence. Boundary/reference mismatches are evidence for investigation, not
proof of a kubelet misconfiguration or permission to change a limit.

The interpreter prefers kubelet-applied container resources when available and
otherwise uses container configuration. Pod budgets remain separate. In the
released kubelet, a container without an explicit limit inside a limited Pod can
leave its own high boundary unlimited while the Pod cgroup throttles
hierarchically. Agents of snapshot schema 8 read the Pod cgroup's `memory.max`,
`memory.current` and `memory.events.local`; the MemoryQoS lines then state the
Pod cgroup's `memory.max`. The Pod cgroup's `memory.min`, `memory.low` and
`memory.high` are not collected, so parent protection and throttling are still
not observed.

Kubernetes 1.37 defaults to an enabled gate, an unset throttling factor and
`memoryReservationPolicy: None`. Gate state therefore does not establish whether
throttling or protection is configured. Finite high limits require corrected
kernel reclaim behaviour (Linux 5.9+) and a compatible runtime. Hard protection
at the hard limit can prevent page-cache reclaim and reduce allocation headroom.
These are caveats, not checks of versions or kubelet configuration.

Sources: the [released kubelet implementation](https://github.com/kubernetes/kubernetes/blob/v1.37.0/pkg/kubelet/kuberuntime/kuberuntime_container_linux.go)
and [MemoryQoS KEP](https://github.com/kubernetes/enhancements/blob/master/keps/sig-node/2570-memory-qos/README.md).

Local verification:

```sh
E2E_RUN_MEMORY_QOS_SMOKE=true hack/e2e-kind.sh
E2E_CLUSTER_NAME=kube-memlens-qos-throttling \
E2E_KIND_CONFIG=hack/kind-profiles/memory-qos.yaml \
E2E_RUN_MEMORY_QOS_SMOKE=true E2E_MEMORY_QOS_PROFILE=throttling hack/e2e-kind.sh
```

The explicit profile sets a factor of 0.5 and TieredReservation in a disposable
local kubelet. Its time-bounded file-cache fixture generates high-event deltas and PSI below
the hard limit. The product never reads configz or changes kubelet policy.
