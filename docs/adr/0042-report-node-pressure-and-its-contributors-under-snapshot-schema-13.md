# ADR 0042: Report Node pressure and its contributors under snapshot schema 13

Date: 27 December 2026

Status: accepted by the owner on 27 December 2026, by the merge of the pull
request that added this file. Built so far: the readers and model, and
snapshot schema 13 (the agent's reads, the collector's validation, deltas and
stored Node pressure, the projections for older schemas), node analysis from
the agent's reading, `explain node` and the dashboard's Node view, the CPU
fixture on kind, the `nodePressure` section of `triage` and of the MCP triage
tool, and `explain node --rank cpu|io`. All of this ADR is built.

Measured on 1 January 2027: the `rc-5000` profile passed on `main` at `0a8b090`
with this evidence on
([record](../qualification-results/rc-5000-local-kind-2027-01-01.md)); the agent is
measured whole there, so the cost of these reads alone is not known. The sizes
under Cost were low: `unsafe.Sizeof` gives 104 bytes for a `cpuPressure`
reading, not 64, and 312 bytes for `nodePressure`, not 200 (darwin/arm64,
Go 1.27.5, before strings).

The `triage` section reads one Node list and at most ten analyses. For that,
a Node's status now names each resource under pressure, with no numbers.

The owner also decided, on 27 December 2026, how a default install exposes
this: the Node record, list and analysis routes are served on every install,
and the chart always installs the existing `kube-memlens-node-context-viewer`
role, bound to nobody. Node history stays with the optional component. The
agent gains no permission.

Four things differ from what is written below.

- A container or Pod cgroup with no `cpu.pressure` file carries no reading at
  all, where the Node's three readings each keep a state. That leaves evidence
  from a kernel without PSI exactly as it was before schema 13.
- `cpuPressure` adds 208 bytes to a stored container, measured with
  `unsafe.Sizeof`, not the 64 estimated under Cost: 104 for the container's
  reading and 104 for its Pod cgroup's. `nodePressure` is 312 bytes per Node,
  not 200. The reading reuses the I/O pressure shape, which carries three
  averages, a total and a delta for each of `some` and `full`.
- A Pod's share of use is its share of what the mapped Pods on the Node used,
  not of the whole Node: the agent does not read the Node's own CPU time, and
  the memory of system daemons is outside the mapped Pods. The document says
  so beside each list.
- The CPU fixture pins four busy loops to one CPU instead of running more
  loops than the Node has cores. The Node stalls just the same, and only one
  core of the developer's machine is kept busy.

This serves roadmap item C2 (issue 312): "which Pods are hurting this Node?",
answered without claiming more than the evidence shows. It follows
[ADR 0005](0005-negotiate-resource-snapshot-schemas.md) for the wire,
[ADR 0035](0035-rank-memory-findings-across-a-scope-with-triage.md) for
`triage`, and [ADR 0041](0041-diagnose-cpu-throttling-under-snapshot-schema-12.md)
for the CPU evidence it builds on.

## Context

Read from `main` at `deed0a6`:

| Part | State |
| --- | --- |
| Container memory pressure | Read from `memory.pressure` and carried since the first schema |
| Container I/O pressure | Read from `io.pressure` and carried under snapshot schema 5 |
| Container CPU pressure | Not read |
| Node pressure | Memory only, from the kubelet Summary API, through the optional node context component (`nodeContext.enabled`, off by default; it needs `nodes/stats`) |
| `explain node` | Answers only for a Node with a node context record. With the component off it finds nothing |
| Contributors | `explain node --rank psi` orders Pods by their own memory `full avg10`. No CPU or I/O ranking |
| `triage --node` | Filters Pod findings to one Node. It says nothing about the Node itself |

Issue 312 asks for a `/proc/pressure` reader. The agent does not mount the
host's `/proc`, and adding that mount would be a new default privilege, which
the issue's own product boundary rules out without a reviewed design.

It is not needed. On cgroup v2 the root cgroup carries the same three files.
Read on 27 December 2026 from the root cgroup of a Linux 7.0.14 node, through
the mount the agent already has:

```text
cpu.pressure     some avg10=5.19 avg60=1.02 avg300=0.21 total=778225
                 full avg10=0.00 avg60=0.00 avg300=0.00 total=0
memory.pressure  some avg10=0.00 ... total=16     full ... total=13
io.pressure      some avg10=10.34 ... total=1359245  full avg10=7.10 ...
```

`/proc/pressure/cpu` on the same node gave the same averages. At the root, CPU
`full` is always zero: the kernel does not define it for the whole system.

## Decision

### What the agent reads

- For the Node: `memory.pressure`, `cpu.pressure` and `io.pressure` of the
  root cgroup, once per scan, with the bounded reader the other cgroup files
  use. No `/proc` mount, no new permission.
- For each container and each Pod cgroup: `cpu.pressure`, beside the memory
  and I/O pressure it already reads.

A missing file, or one the kernel refuses to read because PSI is disabled, is
recorded as not known, never as zero.

### Wire contract

Snapshot schema 13 adds:

- `cpuPressure` to a container's evidence and to the Pod cgroup, shaped as
  `ioPressure` is: a state, `some` and `full` averages over 10, 60 and 300
  seconds, and the cumulative totals.
- `nodePressure` to the agent's snapshot, once per post: the same shape for
  `memory`, `cpu` and `io`, each with its own state.

Every schema below 13 projects both out. The collector refuses them below
schema 13, and refuses averages outside 0 to 100. An older agent sends neither
and its Node has no pressure evidence from this source. Incident files drop
both with a caveat, as they do schema 8, 11 and 12 evidence.

### Node pressure

The collector keeps the latest `nodePressure` of each Node with the snapshot
it came in. Node analysis reads it and reports one signal for each resource
that crosses a threshold. The thresholds are the ones node analysis already
uses for memory, applied to each resource:

| Condition | Severity |
| --- | --- |
| `full avg10` at least 10%, or `full avg60` at least 1% | critical |
| `full avg10` at least 1%, or `some avg10` at least 10% | warning |

CPU has no `full` at Node level, so CPU pressure is at most a warning, from
`some avg10`.

Where the node context component is also on, its memory PSI from the kubelet
stays the source for memory, as today, and the agent's reading is used for CPU
and I/O. Where it is off, the agent's reading is the source for all three, and
`explain node` answers from it. The rest of that document (kubelet working
set, system containers, accounting) stays unavailable and says so.

### Contributors

A Pod's own PSI says the Pod is stalled. It does not say the Pod is the cause:
the heaviest user of a resource is often the one that stalls least. So each
contributor is shown with two numbers that are never merged into a score:

| Resource | Stalled | Uses |
| --- | --- | --- |
| Memory | The Pod's memory `some avg10` and `full avg10` | Its share of the charged memory the agent mapped on the Node |
| CPU | The Pod's CPU `some avg10` | Its share of the CPU time used on the Node in the last scan interval, from schema 12's usage counters |
| I/O | The Pod's I/O `some avg10` and `full avg10` | Not known: the agent reads no I/O volume |

For a pressured resource the list is ordered by use, largest first, where use
is known, and by stall otherwise. Every list carries the caveat
`contribution-is-correlation`: these Pods were the largest users, or the most
stalled, while the Node was under pressure; neither proves which one caused
it. System daemons and the kernel are outside the list, and the document says
what share of use the listed Pods cover.

`explain node --rank` gains `cpu` and `io` beside the existing values.

### What the operator sees

- `explain node <name>` prints a line for each pressured resource with its
  averages and severity, then the contributors for it, then the caveat.
- `triage --node <name>` and `triage --all-namespaces` gain a `nodePressure`
  section after the summary and before the findings: for each Node under
  pressure in scope, the resource, the severity, and up to five contributors.
  It is not a ranked finding, because a finding names a Pod and a diagnosis.
  A Node with no pressure is not listed. Namespace-scoped `triage` shows no
  such section: a namespace viewer may not see other tenants' Pods.
- The MCP tools return the same documents.
- The dashboard's Node view shows the same lines. No new column.

Contributors are subject to the reader's access, as they are in
`explain node` today: a reader who may not list Pods cluster-wide gets the
Node's pressure and no contributor list.

### Kind fixtures

- **CPU.** More busy loops with no CPU limit than the Node has cores. The
  Node's CPU `some avg10` must cross the warning threshold, and the busy Pods
  must lead the contributors by use.
- **Memory.** Real memory pressure on a whole Node is not safe to produce on
  a developer machine: it can take down other clusters on the same Docker VM.
  The memory ranking is covered by generated-input tests of node analysis, and
  by a Pod stalled at its own limit, which shows in the stalled column without
  the Node being pressured. This was the same finding as for the agent
  evaluation's noisy-neighbour scenario.

## Tests

- A parser test and a fuzz target for the Node reader and for `cpu.pressure`,
  beside the existing `Fuzz*` targets.
- Generated-input tests of node analysis with pressure fixtures: thresholds
  at their boundaries for each resource, the source rule with the node context
  on and off, and the ordering by use and by stall.
- Projection tests for every schema below 13, and the collector's refusal.
- The kind fixture above.

## Cost

Three more small reads per Node per scan, and one more per container and per
Pod. `cpuPressure` adds about 64 bytes to a stored container and `nodePressure`
about 200 bytes per Node. These are estimates; the implementation PR measures
them, as ADR 0041's turned out low.

## Migration and rollback

Additive. An agent or collector from before schema 13 negotiates down and
nothing changes for it. Rolling back the collector drops the evidence; no
stored state depends on it.

## Decisions for the owner

1. Node pressure is read from the root cgroup's pressure files, not from
   `/proc/pressure` (recommended). It is the same data with no new mount. The
   alternative is to mount the host's `/proc` read-only into the agent, which
   is a new default privilege.
2. `explain node` answers from the agent's reading when the node context
   component is off (recommended). Today it finds nothing in that case, which
   is the default install. The alternative keeps node pressure behind
   `nodeContext.enabled`.
3. Contributors show use and stall as two numbers, ordered by use, with the
   correlation caveat (recommended). The alternative is one blended score,
   which would claim more than the evidence shows.
4. Thresholds are the existing memory ones, applied to CPU and I/O
   (recommended), to be confirmed on the kind fixture. CPU pressure is at most
   a warning.
5. `triage` shows Node pressure as its own section, not as a ranked finding
   (recommended), and only for Node and cluster scopes.
6. The kind check proves CPU pressure only; Node memory pressure is proven by
   generated inputs (recommended). The alternative is a memory fixture that is
   run only on a dedicated machine.
7. On by default with no chart value, once the cost is measured (recommended),
   as for ADR 0041.

## Consequences

- KubeMemLens reports CPU and I/O pressure for a Node. That is a second step
  outside memory, after throttling; the reason is the same: an operator asking
  why a workload is slow needs to tell the three apart.
- A namespace viewer learns nothing new about other tenants.
- The agent's CPU cost and the `rc-5000` measurement owed for ADR 0041 now
  also cover this evidence.

## Implementation plan

Three pull requests, each verified on its own:

1. The Node reader and `cpu.pressure` parser, the model, and fuzz targets. No
   behaviour change.
2. Snapshot schema 13: the agent's reads, the collector's validation and
   storage, the projections for older schemas, and the cost measurement.
3. Node analysis, `explain node`, the `triage` section, the dashboard lines,
   glossary entries, the kind fixture, and the guides.
