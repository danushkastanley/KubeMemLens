# ADR 0040: Identify evictions in post-mortems under snapshot schema 11

Date: 26 December 2026

Status: accepted on 26 December 2026 by the merge of pull request 552, with the
six recommendations under [Decisions for the owner](#decisions-for-the-owner)
as written. Implemented: the OOM kill fixture on kind (pull request 553), and
snapshot schema 11 with the classification in the agent, the collector's
validation, the diagnosis `evicted` in `explain pod`, `recommend pod`, `triage`
and the dashboard, the eviction fixture on kind, the closing line of
`history pod` and `triage --since`.

`triage --since` needed a read this ADR did not spell out: a list of Pods with
`removed=true`, served by the same resource and authorised as the list it is.
The collector, not the CLI, keeps only the Pods that ended in an OOM kill or an
eviction, so a rollout that removes many healthy Pods cannot fill the list. A
removed Pod is listed even when a current Pod has taken its name, as a
StatefulSet's replacement does. An OOM kill is read from the last termination
Kubernetes reported, which can be older than the removal. The MCP history
tool's document is unchanged.

The kind fixture showed that Kubernetes reports an evicted Pod's containers
with no container ID (state `terminated`, reason `ContainerStatusUnknown`).
[ADR 0037](0037-report-containers-that-are-not-running-under-snapshot-schema-9.md)
leaves out a container with no ID, so the agent stopped listing an evicted Pod
and its eviction was never seen. The owner decided on 26 December 2026 to add
an exception: at schema 11, a not-running container of an evicted Pod may have
no container ID. The collector accepts an empty `containerID` only when the
entry's `podDisruption.evicted` is true, and identifies the entry within its
Pod by container name. An agent leaves these entries out of a post, and of a
replay page, to a collector below schema 11, which would refuse the whole
snapshot for one. A reader below schema 11 is given them without the
`podDisruption` object, so an evicted Pod reads there as not running.

Three more things are implemented differently from what is written below.

- The glossary gains no entry. It is at its 16 KiB budget, and it is attached
  to `triage` documents only, which do not carry the eviction fields. The
  fields are defined in the explanation schema guide instead.
- `evicted` is high severity. The text below does not give one.
- The object is `podDisruption` on a container's context and `disruption` on a
  Pod's context, where the Pod's other fields drop the `pod` prefix too.

This serves roadmap item B3 (issue 310): "Why was this Pod OOMKilled last
night?" should have an answer after the container, and the Pod, are gone. It
builds on [ADR 0038](0038-retain-bounded-evidence-for-removed-containers.md)
(removed-container records) and
[ADR 0039](0039-replay-a-bounded-history-window-from-agents.md) (replay to a
new collector generation).

## Context

What issue 310 asks for, against `main` on 26 December 2026:

| Asked | State |
| --- | --- |
| `explain pod` answers for a deleted Pod within the retention bound | Built by ADR 0038. The Pod is judged at the moment it was last seen. |
| Store test: evidence for a removed container is readable within the bound | Built by ADR 0038. |
| Limit and Node pressure at the time | Already in the last entry a removed record keeps. |
| End-to-end OOM kill fixture on kind | Missing. The kind check deletes a healthy Pod only. |
| Evictions identified separately from OOM kills | Missing. Nothing reads why a Pod was evicted. |
| End-to-end eviction fixture on kind | Missing. |
| Post-mortems in `history` and `triage --since` | Missing. `triage` has no `--since`. |

Why an eviction is invisible today:

- The kubelet evicts a Pod by setting `status.phase` to `Failed` and
  `status.reason` to `Evicted`, and killing its containers. The containers
  usually end as terminated with a generic reason and a non-zero exit code.
- The agent keeps the Pod's phase and each container's state. It does not keep
  `status.reason`, so an evicted Pod reads as "not running: terminated", the
  same as a crash.
- The collector must hold the reason, because the Pod object is the only
  durable source and the question is asked after it is deleted. Kubernetes
  events name evictions but expire, need their own read permission, and are
  not held by the collector.

## Decision

### What the agent reads

From the Pod status it already lists, with no new permission:

- **Eviction.** When `status.reason` is `Evicted`, the agent records that the
  Pod was evicted and classifies `status.message` into a closed vocabulary. It
  does not keep the message: it names containers and quantities the diagnosis
  does not need.

  | `resource` | Recognised from the kubelet's message |
  | --- | --- |
  | `memory`, `ephemeral-storage`, `pids`, or another resource name the kubelet gives, if it is a valid resource name of at most 63 bytes | "The node was low on resource: X." |
  | `ephemeral-storage` | "Pod ephemeral local storage usage exceeds", "Usage of EmptyDir volume", "exceeded its local ephemeral storage limit" |
  | `unknown` | anything else |

  | `cause` | Meaning |
  | --- | --- |
  | `node-pressure` | The node was low on the resource. The Pod was chosen; it need not be the cause. |
  | `pod-limit` | The Pod or one of its containers or volumes exceeded its own local storage limit. |
  | `unknown` | The message was not recognised. |

- **Disruption.** When the Pod has a `DisruptionTarget` condition with status
  `True`, the agent records its `reason` as bounded text, under the same rules
  as other context text. Kubernetes defines `TerminationByKubelet` and
  `PreemptionByScheduler`; other components set others, such as an eviction
  through the Eviction API. This is how a drained or preempted Pod is told
  apart from a deleted one.

The message wording was read from the kubelet's source
(`pkg/kubelet/eviction/helpers.go`) on 26 December 2026. It is not an API
contract. If it changes, the classification falls to `unknown`, and the Pod is
still reported as evicted.

### Wire contract

- Snapshot schema 11 adds one optional object to the container context,
  `podDisruption`, with `evicted`, `evictionResource`, `evictionCause` and
  `disruptionReason`. It is the same for every container of a Pod, as
  `podPhase` is.
- Every older schema projects it out. An older reader sees what it sees today.
- The collector validates it: the two vocabularies are closed, and
  `evictionResource` and `evictionCause` are refused without `evicted`.
- Incident files do not keep it, as they do not keep schema 8 evidence; the
  export records a caveat.
- A removed record and a replayed removed record carry it with the rest of the
  entry. No new store, bound or chart value. The cost is at most about 100
  bytes an entry, inside the estimate the 8 MiB ceiling already uses.

### What the operator sees

- **`explain pod`.** An evicted Pod, current or removed, gets the diagnosis
  `evicted`, which outranks `not-running`. The explanation says which resource,
  whether the node or the Pod's own limit was the cause, the Node's
  MemoryPressure condition when the Pod was last seen, and, for a memory
  eviction, that an eviction is the kubelet acting before the kernel's OOM
  killer, so the Pod's own limit need not have been reached. An OOM kill keeps
  the diagnosis `oom-risk`; a Pod with both reports the eviction and lists the
  OOM kill as a signal.
- **`recommend pod`** follows the diagnosis: for `node-pressure`, look at the
  node and at requests; for `pod-limit`, at the storage limit.
- **`history pod`** for a removed Pod ends with one line: when it was removed
  and its last recorded outcome (OOM killed, evicted with the resource, or
  neither).
- **`triage --since <duration>`**, up to the one-hour retention, adds a
  section after the ranked findings: Pods removed in that time whose last
  recorded state was an OOM kill or an eviction, newest first, at most 20,
  with the count not listed. They are labelled as removed and never ranked or
  counted with current findings, as ADR 0038 requires. Without `--since`,
  `triage` is unchanged.
- The MCP tools return the same documents. The glossary gains `evicted`.

### Kind fixtures

- **OOM kill.** A Pod that grows until the kernel kills it, then is deleted.
  `explain pod` must report the OOM kill, the limit and the removal.
- **Eviction.** A Pod that writes past the `sizeLimit` of a disk-backed
  `emptyDir`. The kubelet evicts it without any node pressure, so the run is
  safe beside other clusters on the same machine. `explain pod` must say
  `evicted`, `ephemeral-storage`, `pod-limit`, before and after the Pod is
  deleted.
- **Not produced on kind:** a node-pressure memory eviction. It needs a node
  driven out of memory, which on a shared development machine puts other
  clusters at risk. Unit tests cover the classification of that message; the
  gap is stated in the guide.

## Tests

- Generated-input test for the message classifier: any input gives a value in
  the vocabulary, and the documented messages give the documented values.
- Schema test: schema 11 round-trips the object; schemas 4 to 10 never carry
  it; a strict older reader accepts the projected document.
- Collector validation refuses an out-of-vocabulary value.
- Explanation tests: evicted outranks not-running; an OOM kill without an
  eviction is unchanged.
- The kind fixtures above, opt-in.

## Migration and rollback

- Agents and collector negotiate the schema as before. A newer agent posts
  schema 10 to an older collector, without the object.
- Rolling back the collector loses nothing an older version could show.
- `evicted` is a new value in the diagnosis vocabulary of the output schemas.
  It is additive for a reader that treats unknown diagnoses as text; a reader
  that validates a closed list must accept it. The schema files are
  regenerated in the same change.

## Decisions for the owner

1. Keep the classification, not the kubelet's message (recommended), so no
   container name or quantity from it is stored.
2. A new diagnosis value `evicted` (recommended), against reporting an
   eviction as a signal under `not-running`.
3. Snapshot schema 11 for the new object (recommended), against extending
   schema 10: schema 10 is unreleased, but agents built from `main` already
   post it and a strict collector refuses an unknown field.
4. `triage --since` lists removed Pods in their own unranked section, capped
   at 20 and at the one-hour retention (recommended).
5. The eviction fixture on kind is a local storage limit; a node-pressure
   memory eviction is not produced on kind (recommended).
6. Build in three pull requests: the OOM kill fixture; schema 11 with
   `explain`, `recommend` and the eviction fixture; `history` and
   `triage --since`.

## Consequences

- An evicted Pod is named as evicted for as long as its Pod object or its
  removed record exists, and after a collector restart within the replay
  window.
- The classification depends on wording Kubernetes may change. The failure is
  a visible `unknown`, not a wrong resource.
- An eviction through the Eviction API deletes the Pod; it is identified by
  the disruption reason only if the agent saw the condition before the Pod
  went, which a five-second interval does not guarantee.
- A Pod evicted and deleted more than an hour ago has no post-mortem. That is
  ADR 0038's bound, unchanged.
