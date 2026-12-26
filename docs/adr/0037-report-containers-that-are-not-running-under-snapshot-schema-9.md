# ADR 0037: Report containers that are not running under snapshot schema 9

Date: 4 December 2026

Status: accepted by the owner on 5 December 2026; effective after merge.
Nothing here is implemented. The owner's five choices are recorded under
[Decisions for the owner](#decisions-for-the-owner).

This changes the snapshot contract of [ADR 0005](0005-negotiate-resource-snapshot-schemas.md)
in the same way [ADR 0032](0032-observe-the-pod-cgroup-under-snapshot-schema-8.md)
did. It serves roadmap item A7 (issue 458): agents read KubeMemLens through
the MCP tools, and the tools can only be as complete as the snapshot. Line
references are to `main` at `70f2adc`.

Amended on 26 December 2026 by
[ADR 0040](0040-identify-evictions-in-post-mortems-under-snapshot-schema-11.md):
at snapshot schema 11, a container of a Pod the kubelet evicted is reported
even when Kubernetes gives it no container ID. Every other container with no
ID is still left out, as decided here.

## Context

### What goes wrong

A Pod whose only container is waiting to restart after an OOM kill is not in
KubeMemLens at all. On a kind cluster, a Deployment whose container is
OOM-killed every few seconds was seen by `triage` while the container ran and
missing from it in `CrashLoopBackOff` and straight after `OOMKilled`:

| Container state | Pods `triage` saw | Findings |
| --- | --- | --- |
| `running` | 10 | 1 critical, `oom-risk` |
| `waiting`, `CrashLoopBackOff` | 9 | none |
| `terminated`, `OOMKilled` | 9 | none |

`explain pod` and `recommend pod` answered that the Pod was not found. The
restart back-off grows to five minutes, so the Pod is missing for most of the
time it is failing, which is when it matters most. When Claude Code was asked
about the namespace through the MCP tools, it read the not-found answers as
"the Deployment stopped existing". The Deployment was there throughout.

### Why

The agent builds one `ContainerSnapshot` per container cgroup it finds
(`internal/agent/scanner.go:189-246`). It maps each cgroup to Kubernetes by
container ID. When a container exits, its cgroup is removed, and only the Pod
sandbox's cgroup is left in the Pod's cgroup. The scanner classifies that lone
cgroup as infrastructure and skips it (`scanner.go:219-233`), which is right
for the sandbox. The Pod index still holds the exited container, with its ID,
`Running: false` and the last termination in `Context`
(`internal/kube/mapper.go:62-84`), but nothing reads it when no cgroup
matches. The collector and every reader build Pods from containers
(`internal/aggregate/snapshots.go:12`), so a Pod with no measured container
does not exist for them.

Both facts were checked on a kind cluster (Kubernetes 1.37.0, containerd)
with a Pod OOM-killed four times, sampled every five seconds for two and a
half minutes. Between restarts the container status was `terminated`,
`OOMKilled`, and still carried the exited container's ID. The Pod's cgroup
held one child, the sandbox, until the next start, when it held two again.
The earlier cluster run also showed `waiting`, `CrashLoopBackOff`, between
restarts.

### Why the obvious fix is wrong

Reporting the exited container as an ordinary `ContainerSnapshot` with an
empty cgroup path and zero memory looks small, but about thirty readers would
take the zeros as a measurement. The main ones:

- **Event deltas.** `model.WithEventDeltas` marks event deltas known on every
  call (`internal/model/memory.go:220`). A container with no cgroup would
  report "no OOM kill in the window" as measured, in metrics, history, risk
  and triage, for a container that was just OOM-killed.
- **Limits.** `model.AddMemory` keeps a finite limit only when every member
  has one (`internal/model/aggregate.go:8`). One zero container makes the
  Pod's, workload's and namespace's cgroup limit unknown.
- **Completeness.** The collector overwrites each container's completeness
  with its node's on every read (`internal/collector/shard_view.go:45`), so the
  agent cannot mark one container partial.
- **History and metrics.** The collector would store 0-byte history points
  and the metrics endpoint would publish zero gauges.
- **Ranking.** `top`, the TUI, triage and the workload tables sort by total,
  so the failing Pod would sort last and can fall off a row limit.

Some code is right already: the OOM diagnosis comes from `Context`
(`internal/explain/explain.go:52-74`), replica comparisons leave a waiting replica
out (`internal/kube/replica_pod.go:64-69` and `:166`), and the Pod limit code skips a
container with no finite limit.

Released agents, collectors, clients and incident readers decode JSON
strictly (`internal/collector/server.go:224`), so any new field needs a
negotiated schema, as ADR 0032 found.

## Decision

### 1. A separate list, not a marked container

Snapshot schema 9 adds `notRunning` to the agent's post: a list of containers
that Kubernetes reports on this Node but that have no cgroup in this scan.
They never enter `containers`. Each entry carries:

- identity: namespace, Pod name, Pod UID, container name, container ID and
  Node, as a `ContainerSnapshot` does;
- `state`: `waiting` or `terminated`, with the waiting reason, or the
  terminated reason, exit code and finish time;
- `context`: the same `ContainerContext` a measured container carries, which
  already holds the restart count, the last termination, requests, limits and
  the owner;
- `podCgroup`: the Pod's own cgroup (ADR 0032), when the scanner can read it,
  because the Pod cgroup outlives the container and its `memory.events.local`
  counts an OOM at the Pod limit;
- `capturedAt`.

There is no memory breakdown, so there is nothing to misread. Every reader
that sums, ranks, stores or exports container memory keeps reading
`containers` and is unchanged: aggregation, history, deltas, metrics, Node
analysis and replica comparisons.

### 2. Which containers are reported

A container is reported when all of these hold:

- the Pod index has it with a container ID, on this Node;
- Kubernetes says it is not running;
- it is `waiting`, or `terminated` with a non-zero exit code;
- no cgroup in this scan maps to its ID.

An init or regular container that terminated with exit code 0 is not
reported. That leaves out every completed init container and every
successful Job. A container that never started, for example in
`ImagePullBackOff`, has no container ID, so it is not reported: it has no
memory story.

### 3. Pods with no measured container

The collector builds Pods from both lists. A Pod whose containers are all in
`notRunning` is a Pod with an empty `containers` list and a non-empty
`notRunning` list, in place of being absent. Its memory is not measured: a
reader at schema 9 must not show, rank or sum it as zero bytes. A Pod with
some containers running keeps its measured memory from those, and lists the
others under `notRunning`. Its container-sum limit then leaves out the
not-running container's limit, as it does today; the Pod cgroup limit of
ADR 0032 is unaffected.

### 4. Older readers see what they see today

Below schema 9, `notRunning` is removed from every agent post and read
response, and a Pod with no measured container is left out of every list.
An older collector, CLI or incident reader sees exactly what it sees today.

Schema 8 only blanked fields; this removes whole Pods, so where it happens
matters. Released clients refuse a page that is empty but carries a
continuation token (`internal/client/current.go:101-103`,
`internal/client/kubernetes_api.go:337-339`), so removing Pods from a page
after it is cut would break an older CLI whenever a page held only failing
Pods. The collector already chooses a page's Pods from the containers it
visits and then cuts the page by key (`internal/collector/scoped_page.go:54-73`).
Below schema 9 it chooses only from `containers`, as today; at schema 9 it
also chooses from `notRunning`. A measurement-free Pod is never chosen for
an older reader, so its pages are as full as today's and the continue token
is unchanged.

### 5. Validation and bounds

The collector refuses `notRunning` below schema 9, an entry whose container ID
also appears in `containers` or twice in `notRunning`, an entry whose Node is
not the posting Node, and records of one Pod, measured or not, that disagree
on its Pod resources or Pod cgroup. A Pod is identified by namespace, name and
UID, as the `containers` checks identify it, so an old and a new Pod of one
name, as a StatefulSet replacement reports them, are two Pods and are both
accepted. Entries count towards the post's existing
size limit and, together with `containers`, towards the same per-snapshot
container bound (`MaxContainers`, `internal/collector/server.go:299`). Each
field has the length limit its `containers` counterpart has, and text fields
pass the existing text validation.

### 6. Readers at schema 9

`triage`, `explain`, `recommend`, `top`, the TUI and the MCP tools show such a
Pod as not running, with its state, restart count and last termination, in
place of a byte count. Diagnosis comes from Kubernetes status: a recent
`OOMKilled` termination stays `oom-risk`, critical. A container that is
terminated with `OOMKilled` as its current state, such as a failed Job, uses
that termination, so the diagnosis does not fall back to `normal` after the
15-minute window of the last termination. Pod history returns no points while
nothing is measured and says why. The CLI asks the collector for schema 9 only
once every reader handles it.

### 7. Incident files keep none of it

Incident schemas 1, 2 and 5 cannot carry `notRunning`. A capture drops it,
and drops Pods with no measured container, as ADR 0032 does for the Pod
cgroup: schemas 1 and 2 are marked partial with one caveat; volume schema 5
drops it without a caveat, because its readers accept a fixed caveat list.

### 8. Two code changes

1. **Agent and collector.** The agent reports `notRunning`; the collector
   validates and stores it, builds Pods from both lists, and serves it only to
   readers that ask for schema 9. The CLI still asks for schema 8, so nothing
   a person or agent sees changes yet. The older-reader projection and the
   mixed-rollout checks are proven here.
2. **Readers.** The readers in section 6, then the CLI asks for schema 9. This
   is the change that fixes what an agent sees.

## Alternatives considered

- **Mark the container in `containers`.** One list on the wire and no new
  bounds, but about thirty readers would have to learn that zero is not a
  measurement, and each one missed misleads silently. ADR 0032 kept the Pod
  cgroup on each container for the opposite reason: its values are
  measurements that readers already sum.
- **The CLI fills the gap from Kubernetes status.** When the collector lacks a
  Pod that Kubernetes shows as recently OOM-killed, `triage`, `explain` and
  `recommend` would report it, as restricted mode does
  (`internal/triage/restricted.go`). No wire change, but `top`, the TUI,
  history and the collector stay blind, deep and restricted evidence would
  mix, which ADR 0035 keeps apart, and this ADR would replace it. The owner
  chose the agent fix on 4 December 2026.
- **Keep the container's last measured snapshot during back-off.** The values
  would be real but stale, and presented as current. The last scan before
  the kill can be up to a scan interval earlier and says nothing about the
  peak that killed it.
- **One code change.** About the size of ADR 0032's change plus every reader,
  too large to review well.

## Consequences

- A crash-looping or OOM-killed container stays visible for as long as
  Kubernetes reports it, to people and agents alike.
- A Pod can now exist with no measured memory. Every reader at schema 9 has to
  handle that state, which is why the CLI moves to schema 9 only in the second
  change.
- Each post grows by one entry per not-running container: identity, state and
  context, without a memory breakdown. On a healthy Node it is empty.
- No new permission, host mount, endpoint or chart value. The agent already
  lists these Pods.
- Containers that never started stay invisible. That is deliberate here and
  can be revisited separately.

## Verification, migration and rollback

- **Newer agent, older collector.** The agent negotiates the collector's
  schema and projects its post below 9, so `notRunning` is never sent.
- **Newer collector, older agent.** No `notRunning`; behaviour as today.
- **Older CLI.** It asks for schema 8 or lower and gets responses with
  `notRunning` and measurement-free Pods removed.
- **Rolling back the collector.** Nothing stored needs migrating. A schema 9
  post to an older collector is refused as invalid JSON, and the agent
  renegotiates, as ADR 0005 describes.
- **Checks.** Strict decoders of the schema 8 types read every projected post
  and response, and the bytes match today's. A schema 8 read of a store
  where many Pods have no measured container, at page size 1, reaches every
  measured Pod with no empty page. A fuzz target covers the new
  validation. Scanner tests cover each case in section 2. On kind: a
  crash-looping Deployment, a failed OOM-killed Job, an init container that
  OOMs, a completed init container that must not appear, a multi-container Pod
  with one container down, and the mixed-rollout combinations above.

## Decisions for the owner

All five were decided on 5 December 2026, as recommended.

1. **A separate `notRunning` list** (section 1), rather than marking the
   container in `containers`.
2. **The reporting rule** (section 2): not running, and waiting or terminated
   with a non-zero exit code; completed containers and containers that never
   started are left out.
3. **Older readers see today's view** (section 4): Pods with no measured
   container are never chosen for a list below schema 9.
4. **Incident files keep none of it,** with a caveat (section 7). A later
   incident schema can add it together with ADR 0032's Pod cgroup.
5. **Two code changes,** with the CLI moving to schema 9 only in the second
   (section 8).
