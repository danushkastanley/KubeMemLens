# Machine-readable Explanation Schema

`kubectl memlens explain pod ... -o json|yaml` and `explain workload ... -o json|yaml` emit explanation schema version `3`, version `6` when the document carries Pod cgroup, zswap or `oom_group_kill` evidence, or version `7` for a Pod with no measured memory. Version 2 introduced Pod resources; version 3 adds per-container MemoryQoS interpretation; version 6 adds the Pod cgroup (see [below](#pod-cgroup-in-version-6)); version 7 leaves `memory` out for a Pod none of whose containers is running (see [below](#containers-that-are-not-running-in-version-7)).

The contract contains:

- `schemaVersion`, generation time, and a namespaced target;
- explicit non-overlapping anonymous/file-cache/shmem/residual composition, overlapping kernel/slab/socket/page-table/mapped-file/THP detail, finite/unknown peak and limit state, PSI, recent event evidence, and scan/steal/refault/major-fault deltas;
- diagnosis, investigation severity, independent confidence and reason, summary, evidence, suggested checks, and explicit caveats;
- exact UTC observation bounds for point-in-time gauges and, when a prior container observation exists, exact counter-delta bounds plus complete/uniform flags and a distinct-window count;
- a restrained Kubernetes context for Pods, including requests/limits, QoS, runtime class, restart/termination state, node pressure/allocatable memory, owner, and bounded memory-backed `emptyDir` counts/limits;
- per-container or per-replica evidence without hiding outliers;
- copyable, read-only next commands.

The contract intentionally excludes Pod UID, container ID, cgroup path, arbitrary labels, image, file names, and raw Kubernetes objects. A name, kind or reason chosen by whoever deployed the workload is written as the empty string when it is not a plain Kubernetes name, kind or reason (for example an owner reference with spaces in its name); `finding.caveats` then says which field was not shown. Text output still shows the value. See the [agent output threat model](security/agent-output-threat-model.md). Consumers must reject unsupported `schemaVersion` values rather than guessing. Consumers should select the decoder by schema version. Older binaries retain their original explanation schemas. Snapshot negotiation is separate from explanation output, so existing live readers remain compatible.

`severity` is investigation urgency (`info`, `medium`, `high`, or `critical`); it is not confidence or a claim about business impact. Gauge values are instantaneous. `evidenceWindow.observationStart` and `observationEnd` are equal for a single collector snapshot and form explicit cross-snapshot bounds for a workload roll-up. Counter fields are intentionally separate:

- `counterDeltaKnown=false` means there is no elapsed counter window, normally on the first observation or after container identity changes;
- `counterDeltaComplete=false` means at least one included container had no prior observation;
- `counterDeltaUniform=false` means a roll-up spans multiple exact sampling windows; `counterDeltaStart` and `counterDeltaEnd` are the outer bounds, while per-container or per-replica findings retain their own window;
- `counterDeltaWindowCount` reports the number of distinct exact start/end pairs.

CLI and TUI text views surface the same timestamps and caveats. Incident capture preserves these collector-derived timestamps, so offline replay does not invent a new evidence window.

Example:

```sh
kubectl memlens explain pod api-abc -n production -o json > explanation.json
kubectl memlens explain workload deployment/api -n production -o yaml
```

`kubectl memlens recommend pod|workload` exports the same versioned target/finding contract plus composition-aware recommendations. The document always sets `automaticMutation: false`; it never emits an unreviewed resource patch.

## Resource context in version 2

`kubernetes.resources` reports configured Pod budgets, allocated request, applied
budgets, spec/observed generations and independent `pending`/`applying` resize
observations. Each resource value contains `bytes` and `known`; false means the
source did not report a value. Resize observations include a typed state, source,
and available generation/UTC transition time.

`kubernetes.effectiveResources` selects each configured request/limit with source
`pod-spec`, `container-sum`, `partial-container-sum`, `unset` or `unreported`.
The original `memoryRequestBytes` and `memoryLimitBytes` remain container totals.
Per-container `configuredResources` and `resources` retain container contributions
and kubelet observations. Workload replicas retain their own Pod resource context.
Cgroup evidence under `memory` keeps its existing meaning.

Snapshot API clients negotiate the same extension using
`X-KubeMemLens-Snapshot-Schema: 2`. Missing headers receive the original schema-1
representation. See [ADR 0005](adr/0005-negotiate-resource-snapshot-schemas.md).

Capture chooses incident schema 2 when resource metadata is present. Use
`kubectl memlens capture -n production --pod api-abc --schema-version=1 -o incident.json`
for an older replay binary; the export records that resource context was omitted.
Current replay accepts deep schemas 1/2, [restricted schema 3](restricted-incidents.md),
[Node schema 4](node-incidents.md), [volume schema 5](volume-context.md) and
[memory trend schema 6](memory-change-markers.md).
Unknown or mismatched schemas are rejected.

## MemoryQoS in version 3

Each container has `memoryQoS`; workload replicas carry named container
observations. `scope` is always `container-cgroup`. Protection (`memory.min`,
`memory.low`), throttle (`memory.high`) and hard limit (`memory.max`) each have
an explicit unavailable, zero, finite or unlimited state. These are controls,
not additional memory usage.

The observation preserves the high-event source and exact available delta
window, PSI, applied-or-configured container references and the separate Pod
configured limit. `state` distinguishes observed, unavailable, stale,
resize-unsettled and potentially-stale-or-inconsistent evidence. Confidence is
about this interpretation and is independent from the main composition finding.
A crossing with stalls is stronger evidence than a configured boundary alone.

An unlimited leaf `memory.high` does not prove that an ancestor is unlimited.
Parent protection and throttle controls, kubelet policy and kernel/runtime
versions are not collected; only the Pod cgroup's `memory.max` is, under
version 6.
The contract carries those caveats instead of guessing feature-gate state or a
throttling factor. Recommendations retain schema 1 and remain read-only.
Existing incident schemas preserve the raw controls and replay recomputes the
interpretation; no capture migration is required.


## Pod cgroup in version 6

Agents of snapshot schema 8 read the Pod's own cgroup and the `zswap` and
`oom_group_kill` kernel keys. A document that carries any of them is written as
version `6`: version 3 plus three optional fields. A document without them is
written as version 3, byte for byte as before, which is what readers get for
replayed incident files and for older agents and collectors.

- `podCgroup`, on a Pod document and on each workload replica, present only when
  the Pod cgroup was read. `current` and `limit` use the existing boundary shape:
  `known=false` means not read, and `limit.unlimited=true` means `max`.
  `recentEvents` holds the Pod cgroup's own `memory.events.local` `oom`,
  `oomKill` and `max` deltas for the sample window; `recentEvents.known=false`
  means no delta was computed, and then no count is recent.
  `effectiveLimitSource` is `pod-cgroup` when the diagnosis used the Pod
  cgroup's finite `memory.max` as the Pod limit, otherwise `container-sum`.
- `memory.zswap` (`poolBytes`, `swappedBytes`), present only when the kernel
  reports both keys.
- `memory.recentEvents.oomGroupKill`, present only when the kernel reports the
  key, read like `oomKill`.

`memory.limit` keeps its meaning: for a Pod, the sum of the container limits.
The Pod cgroup is a kernel measurement and stays separate from the Kubernetes
API budget under `kubernetes.resources` and `kubernetes.effectiveResources`.
MemoryQoS keeps `scope: container-cgroup`; the Pod cgroup's `memory.min`,
`memory.low` and `memory.high` are not collected.

## Containers that are not running in version 7

Collectors of snapshot schema 9 report the containers that Kubernetes places on
a Node but that are waiting, such as in `CrashLoopBackOff`, or that terminated
with a non-zero exit code, and that have no cgroup to measure
([ADR 0037](adr/0037-report-containers-that-are-not-running-under-snapshot-schema-9.md)).

- `notRunning`, on a Pod document, lists each such container in the Pod's
  order: `name`; `state`, `waiting` or `terminated`; `reason`; `exitCode` and
  `finishedAt` for a terminated container; `restarts`; and
  `lastTerminationReason`, `lastTerminationExitCode` and
  `lastTerminationFinishedAt` when Kubernetes reports a last termination.
  `name`, `reason` and `lastTerminationReason` are written as the empty string,
  with a caveat, when they are not a plain Kubernetes name or reason. The field
  is optional and additive: a measured Pod's document that carries it keeps
  version 3 or 6.
- A Pod whose containers are all not running has no measured memory. Its
  document is version `7` and has no `memory` object, so a reader cannot take
  the missing values as zero bytes. Version 7 is otherwise version 6: `podCgroup`
  is present when the agent read the Pod's own cgroup through its sandbox. Its diagnosis comes from Kubernetes status,
  and `finding.caveats` says nothing was measured.

The `not-running` diagnosis is medium severity with high confidence, and
applies only when no stronger diagnosis exists. A container whose current state
is `terminated` with `OOMKilled`, however old, and a last termination with
`OOMKilled` in the past 15 minutes still give `oom-risk`; memory pressure and
limit risk also win. Workload documents never include a Pod with no measured
memory. `kubectl memlens recommend pod` adds `investigate-container-restarts`
for `not-running` and adds the same `notRunning` field, without changing the
recommendation schema version.

## Evictions

A Pod the kubelet evicted gets the diagnosis `evicted`, at high severity and
high confidence, in every explanation version
([ADR 0040](adr/0040-identify-evictions-in-post-mortems-under-snapshot-schema-11.md)).
It outranks every other diagnosis, including `oom-risk`: what was found before
the eviction stays in `finding.signals`. Two optional fields are added to
`kubernetes`, without a new explanation version:

- `eviction` has `resource` and `cause`. `resource` is the resource the
  kubelet named, such as `memory`, `ephemeral-storage` or `pids`, or `unknown`.
  `cause` is `node-pressure` (the node was low on the resource), `pod-limit`
  (the Pod exceeded its own local storage limit) or `unknown`.
- `disruptionReason` is the reason of the Pod's `DisruptionTarget` condition
  when that condition is true, such as `TerminationByKubelet` or
  `PreemptionByScheduler`. It can be present without an eviction, and does not
  change the diagnosis.

Both are absent for a Pod that was neither evicted nor disrupted. The agent
classifies the kubelet's eviction message and does not keep it, so no container
name or quantity from it is stored. The wording is not a Kubernetes API
contract: a message KubeMemLens does not recognise gives `unknown` for both
values, and the Pod is still reported as evicted.

Under `node-pressure` the kubelet chose this Pod; the Pod need not be the
cause. A memory eviction happens before the kernel's OOM killer acts, so the
Pod's own memory limit need not have been reached. The same fields are kept
for a Pod that has been deleted, for as long as its removed record is held.
`kubectl memlens recommend pod` gives `investigate-eviction` for `evicted`.

## CPU throttling

A Pod stopped by its CPU quota gets the diagnosis `cpu-throttled`
([ADR 0041](adr/0041-diagnose-cpu-throttling-under-snapshot-schema-12.md)).
The rule reads the interval between the last two scans, about five seconds:

- at least 20 enforcement periods elapsed; and
- at least 25% of them were throttled, which is medium severity, or at least
  75%, which is high.

`oom-risk`, `memory-pressure`, `limit-risk`, `not-running` and `evicted`
outrank it. `cpu-throttled` outranks the diagnoses that only describe what
memory is made of, and `normal`.

One optional object, `finding.cpuThrottling`, is added without changing the
schema version. It is present whenever the rule holds, including beside a
memory diagnosis, and absent otherwise:

- `container` names the container that decided it, or `podCgroup` is `true`
  when the Pod's own cgroup did. The most throttled one is shown.
- `throttledPercent`, `periods`, `throttledPeriods` and `throttledMillis`
  cover the last interval.
- `throttledPercentSinceStart` is the share since the cgroup was created. It
  is context and never decides the diagnosis.
- `quotaMicros` and `periodMicros` are the kernel's quota, and `limitMillis`
  the container's Kubernetes CPU limit, each when known.

A bursty workload can be listed in one read and not the next. Throttling shows
that the quota stopped the cgroup; it does not say how much slower a request
became. `kubectl memlens recommend pod` gives `review-cpu-limit` and never
names a value to set. The dashboard's Pod detail shows the same share.

## Restricted evidence

The development build emits explanation schema **4** and recommendation schema
**2** for restricted queries. Deep output remains explanation **3** and
recommendation **1**, including its existing fields and meanings.

Restricted documents contain `mode: restricted`, a namespaced `target`, a typed
`observation`, optional `children`, `sources`, `unavailable` query reasons,
`details`, read-only `recommendations` and `automaticMutation: false`. Working
set appears under `observation.workingSet`; its nullable `bytes`, API version,
sample/receive times, window, freshness and coverage retain their reader meaning.
Optional configured, Pod and container resource context is labelled separately.

Absent cgroup `memory` and `finding` fields are omitted. Consumers must reject
versions they do not support rather than supplying zero composition or a clean
diagnosis. These explanation versions do not change collector snapshots.
Restricted capture separately uses incident schema 3.
See [restricted workflows](restricted-mode.md) for commands, privacy and limits.

## Volume correlation output

`volumes pod|workload` and `explain pod|workload --volumes` emit explanation
schema 5. Pod output contains a named `context` and pure `analysis`; workload
output contains the authorised server composition under `evidence`, with
per-Pod analyses and deduplicated filesystem groups. Memory and storage severity,
usage/health/configuration source labels, I/O coverage and timestamp bounds remain
separate. Names and binding references are intentional in this authenticated
interactive output. They are removed from default incident exports.

`recommend pod|workload --volumes` emits recommendation schema 3 and retains
`automaticMutation: false`. Consumers must select the corresponding document
kind and schema; existing memory and restricted output versions are unchanged.
Snapshot schema 6 and incident schema 5 are separate contracts. See the
[volume workflow](volume-context.md) for bounds, permissions and legacy export.

## Explicit profiler handoffs

`recommend pod|workload --profilers` emits recommendation schema **4**: the
ordinary recommendation fields plus `profilerHandoffs`. Each item identifies the
authorised container and an `available` or `unavailable` state with a reason.
Available items contain a typed `handoff` with profile/runtime, declaration basis,
prerequisites, risks, fixed local commands, verification steps and official
references. Unavailable items omit it. Commands are never executed. Default
recommendations remain schema1; restricted schema2 and volume schema3 are unchanged.
See [profiler handoffs](profiler-handoffs.md) for the declaration and evidence gates.
