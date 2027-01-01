# ADR 0041: Diagnose CPU throttling under snapshot schema 12

Date: 26 December 2026

Status: accepted by the owner on 26 December 2026, by the merge of the pull
request that added this file. Built so far: the parsers and model, and
snapshot schema 12 (the agent's read, the collector's deltas and validation,
the projections for older schemas), and the diagnosis with its output in
`explain`, `triage`, `recommend` and the dashboard, the glossary entries, the
evaluation cases and the kind fixtures. The thresholds of 20 periods, 25% and
75% did not move: on kind the busy fixture under a 100m limit is throttled in
nearly every period and the idle one in none.

Three things differ from what is written below.

- The object has four flags, not one: `known` for `cpu.max`, `usageKnown`,
  `throttlingKnown` and `deltaKnown`. A kind node showed that a cgroup can
  report usage without throttling counters.
- The Kubernetes request and limit are one `cpu` object in the container's
  context (`requestMillis`, `limitMillis` and their flags), not four fields.
- The new fields add 256 bytes to a stored container, measured with
  `unsafe.Sizeof`, not the 100 estimated under Cost: 2.6 MiB at 10,000
  containers. The agent's extra CPU time has not been measured, and neither
  has the `rc-5000` profile; both are owed before 2.0.0 is released.

Measured on 1 January 2027: the `rc-5000` profile passed on `main` at `0a8b090`
with this evidence on
([record](../qualification-results/rc-5000-local-kind-2027-01-01.md)). Each
agent used about 76 millicores over the steady window and the collector's
memory p95 was 61.2% of its limit. The profile measures the agent whole, so the
CPU time of the reads this ADR adds, apart from the rest of the scan, is still
not known.

This serves roadmap item C1 (issue 311): "slow despite low CPU usage" is as
common a question as an OOM kill, and its evidence sits in the same cgroup the
agent already reads. It follows
[ADR 0005](0005-negotiate-resource-snapshot-schemas.md) for the wire and
[ADR 0035](0035-rank-memory-findings-across-a-scope-with-triage.md) for where a
finding appears.

## Context

Read from `main` at `6aad95a`:

| Part | State |
| --- | --- |
| CPU evidence | None. `internal/cgroup` parses memory, memory pressure and I/O pressure only |
| Kubernetes CPU request and limit | Not read. The agent's mapper keeps memory resources only |
| Counter deltas | `model` already turns cumulative memory event counters into a delta between two accepted snapshots |
| A Pod's diagnosis | Exactly one. `explain.Result` has a single `Diagnosis` |
| Glossary | Every number in triage output needs a definition; the glossary is about 90 bytes under its 16 KiB budget |
| Agent scan interval | 5 seconds by default |
| cgroup v1 | The agent does not measure a v1 node |

What the kernel offers on cgroup v2 (kernel cgroup v2 documentation; to be
confirmed on a kind node before the parser is merged):

- `cpu.stat` always has `usage_usec`, `user_usec` and `system_usec`. With the
  cpu controller enabled it also has `nr_periods`, `nr_throttled` and
  `throttled_usec`, all cumulative since the cgroup was created.
- `cpu.max` holds the quota and the period in microseconds, or `max` and the
  period when there is no quota.

A container is throttled when it uses its whole quota inside a period and
still wants to run. Average CPU use can be far under the limit while this
happens, which is why usage graphs do not show it.

## Decision

### What the agent reads

For each container cgroup, and for the Pod cgroup it already reads under
schema 8, the agent reads `cpu.stat` and `cpu.max` with the bounded reader the
other cgroup files use. A missing file, or a `cpu.stat` without the throttling
fields, is recorded as not known, never as zero.

From the Pod spec it already lists, the agent also keeps each container's CPU
request and limit. No new permission, mount or host access is needed.

`cpu.pressure` is left to roadmap item C2 (issue 312).

### Wire contract

Snapshot schema 12 adds one optional object, `cpu`, to a container and to the
Pod cgroup:

| Field | Meaning |
| --- | --- |
| `quotaMicros`, `periodMicros`, `unlimited` | `cpu.max` as read |
| `periods`, `throttledPeriods`, `throttledMicros` | Cumulative counters from `cpu.stat` |
| `periodsDelta`, `throttledPeriodsDelta`, `throttledMicrosDelta` | The change since the previous accepted snapshot of the same container, set by the collector as it sets memory event deltas |
| `usageMicros`, `usageMicrosDelta` | CPU time used, cumulative and since the previous snapshot |
| `known` | False when the files could not be read or lack the fields |

and `cpuRequestMillis`, `cpuLimitMillis` with their `known` flags to the
container context. Every schema below 12 projects all of it out. The collector
refuses the object below schema 12. An older agent sends none and its Pods are
diagnosed as before. Incident files drop it with a caveat, as they do schema 8
and 11 evidence.

Schema 12 assumes schema 11 (ADR 0040) is on `main` first.

### Diagnosis

A new diagnosis, `cpu-throttled`, with this rule over the interval between the
last two snapshots:

- at least 20 enforcement periods elapsed, so a container that has just
  started or a missed scan decides nothing; and
- at least 25% of those periods were throttled: severity medium; at least 75%:
  severity high.

The share since the cgroup was created is shown beside it as context and never
decides the diagnosis: a container throttled at start-up and quiet since is not
a finding.

The numbers 20, 25% and 75% are starting values. The first implementation PR
must show them against the kind fixtures below and say so if they move.

A Pod keeps one diagnosis. Order of precedence:

1. `evicted`, `oom-risk`, memory pressure, `limit-risk` and `not-running`
   outrank `cpu-throttled`. Their evidence gains a line saying the Pod is also
   throttled.
2. `cpu-throttled` outranks the composition diagnoses (`cache-heavy` and the
   like) and `normal`, which are not problems by themselves.

A Pod is throttled if any of its containers is, or its Pod cgroup is; the
finding names the container.

### What the operator sees

- `explain pod` prints the quota, the Kubernetes limit, the share of periods
  throttled in the last interval and since start, and the time throttled. The
  explanation says in plain words that the container was stopped by its CPU
  limit while average use may look low.
- `triage` lists `cpu-throttled` as a finding with those numbers.
- `recommend pod` gives one step, `review-cpu-limit`: raise or remove the CPU
  limit, or reduce what the container does in bursts. It never names a value
  to set. The recommendation evaluation gains labelled cases for it.
- The dashboard shows the same lines in the Pod detail. No new column.
- The MCP tools return the same documents.

### Kind fixtures

- **Throttled.** A Pod with a 100m CPU limit running a busy loop. `triage`
  must list it as `cpu-throttled`; `explain pod` must show a share near 100%.
- **Not throttled.** An idle Pod with the same limit, and a busy Pod with no
  limit. Neither may be listed.

They join the triage kind check, which already seeds its Pods.

## Tests

- A fuzz target for each parser beside the existing `Fuzz*` targets.
- Generated-input tests for the delta rule (counter reset, missed scan, new
  container) and for the precedence order against every existing diagnosis.
- Projection tests for every schema below 12, and the collector's refusal.
- The kind fixtures above.

## Cost

Two more small reads per container per scan, and two per Pod. At the
`rc-5000` profile that is of the order of 2,000 extra reads a second across
the cluster, a few per node per scan. The object adds about 100 bytes to a
stored container. Both are estimates. The first implementation PR measures the
agent's CPU and the collector's memory at scale-qualification size before the
feature is on by default.

## Migration and rollback

Additive. An agent or collector from before schema 12 negotiates down and
nothing changes for it. Rolling back the collector drops the object; no stored
state depends on it.

## Decisions for the owner

1. KubeMemLens reads CPU evidence, for throttling only, and keeps its name and
   its memory focus (recommended). The alternative is to close issue 311 as
   out of scope.
2. The diagnosis is made from the last scan interval, with the share since
   start as context (recommended). It can flicker: a container throttled in
   bursts is listed in one read and not the next. The alternative is a longer
   window from history points, which adds about 24 bytes to every stored
   history point and is better decided once the short window has been seen on
   real workloads.
3. A Pod keeps one diagnosis, in the order above (recommended). The
   alternative, several findings for one Pod, changes the shape of
   `TriageReport` and `Explanation` and belongs with the 2.0.0 break if wanted.
4. Thresholds start at 20 periods, 25% (medium) and 75% (high), to be
   confirmed on the fixtures (recommended).
5. The agent also keeps the Kubernetes CPU request and limit (recommended).
   Without them the output can show the quota but not what was configured.
6. The glossary budget rises from 16 KiB to 24 KiB (recommended). The new
   numbers need definitions and there is no room. The glossary is attached
   only with `--detail full`. The alternative is to shorten existing entries
   first.
7. cgroup v1 nodes get no CPU evidence, as they get no memory evidence
   (recommended).
8. The feature is on by default once the cost above is measured, with no chart
   value to turn it off (recommended). The alternative is a value such as
   `agent.cpuThrottling.enabled`.

## Consequences

- KubeMemLens answers a question that is not about memory. The README and the
  product description need one sentence saying so, in the implementation PR.
- A fourth schema since 1.0.6 (9, 10, 11, 12) reaches users together in 2.0.0.
- The diagnosis can flicker until a longer window exists (decision 2).
- A throttling scenario can then be added to the agent evaluation (issue 460).

## Plan

1. Parsers, model and fuzz targets. No behaviour change.
2. Schema 12: the agent reads, the collector validates and computes deltas,
   projections, cost measurement.
3. Diagnosis, `explain`, `triage`, `recommend`, the dashboard, the glossary and
   the kind fixtures.
