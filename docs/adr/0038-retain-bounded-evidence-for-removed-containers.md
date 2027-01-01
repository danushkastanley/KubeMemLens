# ADR 0038: Retain bounded evidence for removed containers

Date: 26 December 2026

Status: accepted on 26 December 2026 by the merge of pull request 534, with the
four recommendations under [Decisions for the owner](#decisions-for-the-owner)
as written. Implemented: the store, its bounds, the counts in `status`,
`explain pod` and `recommend pod` for a removed Pod, the same documents from
the MCP tools `memlens_explain` and `memlens_recommend`, the `history pod`
notice and the count in `triage` coverage. The count is cluster-wide and reported only by an
all-namespaces triage, which is narrower than "in the scope" below. Not yet
done: the memory measurement at scale-qualification size.

This is stage 2 of [ADR 0033](0033-collector-state-across-restarts.md) and
serves roadmap item B1 (issue 462). Issue 310 (post-mortems) builds on it, and
stage 3 of ADR 0033 (issue 319) replays what this ADR defines. Line references
are to `main` at `2d11440`.

## Context

### What goes wrong

A container's last snapshot leaves the collector at its node's next accepted
post. `ReplaceNodeSnapshot` replaces everything a node reported
(`internal/collector/store.go:107-111`), so a container that was killed and
whose Pod was then deleted is gone about five seconds later, at the default
agent interval. The same holds for a schema 9 not-running entry
([ADR 0037](0037-report-containers-that-are-not-running-under-snapshot-schema-9.md)).

What stays is the Pod's history series, keyed by Pod UID, until its newest
point is older than the 15-minute window
(`internal/collector/history.go:247-257`). The series holds Pod-level totals
and event deltas. It does not hold the container's composition, its limit, its
last termination reason or its restart count.

So "why was this Pod killed?" has an answer while the Pod exists, and only a
Pod-level curve for at most 15 minutes after it is gone. `explain pod` for a
deleted Pod answers that the Pod was not found.

### What already bounds the store

| State | Bound |
| --- | --- |
| Current snapshots | 5,000 nodes, 100,000 container records (`store.go:29`) |
| Pod history | 15 minutes, 181 points per Pod, 1,000 series (`history.go:22`) |
| Incident sessions (optional) | 64 sessions, 1 hour (`internal/incidentsession/model.go:66`) |

Everything is in the collector process. Nothing is written to disk, and a
collector restart loses all of it (`docs/reliability.md`, "History and restart
semantics").

### Constraints

- Issue 462's product boundaries: read-only, no outbound calls, no unbounded
  storage, no new default privilege.
- ADR 0033's goals: every bound explicit in count, bytes and time, and missing
  evidence labelled, never presented as continuous or current.
- No snapshot wire change is needed. The agent already sends everything this
  ADR keeps; the collector only stops discarding it at once.

## Decision

### What is kept

The collector keeps one **removed record** for a container when an accepted
snapshot from its node no longer lists it. The record is the container's last
stored entry, unchanged:

- the last `ContainerSnapshot`, if the container was last seen running and
  measured; or
- the last `NotRunningContainer` entry, if it was last seen not running.

It gains two fields set by the collector: `removedAt`, the collector's receive
time of the snapshot that no longer listed it, and `lastSeenAt`, the capture
time of the last snapshot that did.

A record is also made for each container of a node that a successful Node
inventory refresh removes (`docs/reliability.md`).

A record is **not** made when the collector merely stops hearing from a node.
That node's last snapshot is already kept and marked stale
(`docs/reliability.md`); nothing was removed.

### Key and replacement

Records are keyed by Pod UID and container name. A newer record for the same
key replaces the older one. A container that restarts inside a living Pod
therefore never accumulates records: while the Pod exists its current entry is
in the node snapshot, and only the last instance is kept once it goes.

If a container with the same key appears again in a node snapshot, its removed
record is deleted. This covers an agent that missed a container for one scan.

### Bounds

| Bound | Value | On reaching it |
| --- | --- | --- |
| Time | 1 hour after `removedAt` | The record is deleted at the next prune |
| Count | 2,000 records | The record with the oldest `removedAt` is deleted and counted |
| Bytes | 8 MiB of estimated record size (added 26 December 2026; see Measured below) | The records with the oldest `removedAt` are deleted and counted |

The count is separate from the 100,000 live container records, so retention
can never cause a live snapshot to be refused.

Estimated memory: a `ContainerSnapshot` is 1,696 bytes before its strings and
slices (`unsafe.Sizeof` on `main`, darwin/arm64). With names, identifiers and
the cgroup path the working estimate is 2.5 KiB a record, so 2,000 records are
about 5 MiB against the collector's 256 Mi limit. This is an estimate. Issue
462 requires the cost to be measured at scale-qualification size before the
bound is documented as final, and the count is lowered if the measurement says
so.

#### Measured on 26 December 2026

`TestRemovedRecordMemory` in `internal/collector` fills the store with 2,000
records and reads the Go heap after a collection, with the store full and
again after every record has expired (darwin/arm64, Go 1.27.5; run it with
`REMOVED_MEMORY=1`). Two runs agreed to 0.01 MiB.

| Record shape | Heap held by 2,000 records | Per record |
| --- | --- | --- |
| Density profile: sleeping Pod, 2 labels | 5.80 MiB | 2.97 KiB |
| Typical workload: 8 labels | 6.62 MiB | 3.39 KiB |
| Label-heavy workload: 25 labels | 11.49 MiB | 5.88 KiB |
| Largest record the collector accepts: 64 labels of 253-byte keys and values, a 4,096-byte cgroup path | 87.07 MiB | 44.58 KiB |

What this says:

- The 2.5 KiB estimate was low. A record of the density profile's shape costs
  about 3 KiB, so a full store is about 5.8 MiB of heap.
- Against the last `rc-5000` result (collector p95 159.7 MiB, 62.4% of the
  256 MiB limit, budget 70%, so 19.5 MiB of headroom), 5.8 MiB of live heap
  fits. The collector set no `GOMEMLIMIT` when this was written, so the runtime
  could hold up to about twice that before it collected; 11.6 MiB still fits.
  This is arithmetic on a published result and an in-process measurement, not
  an `rc-5000` run.
- **Amended on 1 January 2027.** The chart now gives the collector a
  `GOMEMLIMIT` of 65% of its memory limit, 166 MiB at the default 256 MiB. The
  allowance of twice the live heap no longer applies: the runtime collects
  harder as the whole process nears that figure, and the store's live heap is
  counted inside it. One `rc-5000` run on `main` at `fc75617` with that setting
  held the collector's p95 at 63.0% of its limit against the 70% budget. That
  run made at most 500 removed records, for the reason given under Not
  measured below, so it does not show the store full.
- **The count does not bound the bytes.** A record is as large as the
  container entry it copies, and labels dominate. A label-heavy workload
  already uses the `rc-5000` headroom, and the largest records the collector
  accepts would hold 87 MiB in the removed store alone, a third of the
  collector's limit. The table under Bounds says bytes are "not enforced
  separately"; this measurement says they need to be.

**Decision, 26 December 2026.** The owner left the choice to the implementer
after seeing the three options: a byte ceiling, dropping labels from removed
records, or a lower count. A byte ceiling of 8 MiB was added beside the count.
The store estimates each record's size from its strings and labels, and drops
the oldest removals while either ceiling is exceeded. The estimate is within
8% of the measured heap for the four shapes above, and the measurement fails
if it drifts below 90% of it. With ordinary records the store still holds
2,000; with the largest records the collector accepts it holds about 190.

Not measured: the `rc-5000` profile itself with the store full. Its reviewed
workload replaces 10 Pods of 50 containers, so it can make 500 removed records
and no more; filling the store needs a change to that profile, which is a
reviewed artefact.

### How it is reported

Removed evidence is always labelled as removed. It is never summed into a
namespace, workload or node total, never ranked as a current finding, and
never exported as a metric series.

- **`explain pod`** for a Pod that is not in any current snapshot answers from
  its removed records when they exist: the last composition, limit, last
  termination reason and restart count, headed by "removed", `lastSeenAt` and
  `removedAt`. Without records the answer stays "not found".
- **`history pod`** is unchanged for 15 minutes. After that, and until the
  removed record expires, it says the series has aged out and points at
  `explain pod`.
- **`triage`** does not rank removed containers. Its coverage block gains a
  count of removed records retained in the scope, so a reader knows there is
  evidence to ask for.
- **`status`** reports the number of removed records held, the number dropped
  at the count ceiling in this generation, and the oldest `removedAt`.

Scoped reads apply the same namespace authorisation as live reads. A record
keeps the namespace and Pod name it had, so a reader allowed to read namespace
`a` can read removed records of namespace `a` and no other.

### Restart and replay

Removed records live only in the collector process and are lost on a collector
restart, like everything else today. Stage 3 of ADR 0033 decides whether the
agent buffer replays them; this ADR only defines what exists to replay.

## Alternatives considered

- **Keep nothing beyond Pod history (today).** No cost. Issue 310 cannot be
  built: the evidence a post-mortem needs is exactly what is discarded.
- **Extend the history window instead.** History is Pod-level and costs 181
  points for every Pod, removed or not. Raising it to an hour multiplies the
  largest in-memory structure to keep a few numbers for the few Pods that went
  away.
- **Keep every instance of a restarting container.** A crash loop would fill
  the store with near-identical records. The live snapshot already carries the
  restart count and last termination reason.
- **Write records to disk.** Rejected by ADR 0033 for the default install: a
  resting place for Pod names and a recovery promise the collector does not
  make.

## Consequences

- Names of deleted Pods stay readable for up to an hour instead of about five
  seconds. `docs/security-model.md` and `docs/reliability.md` must say so.
- The collector holds up to about 5 MiB more (estimate).
- A large rollout can exceed 2,000 removals inside an hour. The oldest records
  go first, and `status` shows that records were dropped, so the loss is
  visible.
- A removed record can outlive its Pod's history series by 45 minutes. The
  output says which evidence is present.

## Verification, migration and rollback

- Store tests: a removed container is readable inside the bound and gone after
  it; the count ceiling drops the oldest record and counts it; a reappearing
  container deletes its record; a stale node creates none. A property test
  generates sequences of node snapshots and checks that the record count never
  exceeds the bound and that no record is counted in a total.
- Kind: delete a Pod, read its evidence with `explain pod` inside the bound,
  and confirm "not found" after expiry, with the bound shortened by a test
  flag. A scoped identity for another namespace is refused.
- Measurement: collector memory at the `rc-5000` scale profile with the
  removed store full, compared with empty.
- No migration. An older CLI ignores the new fields. Rollback is the previous
  collector image; nothing is persisted.

## Decisions for the owner

1. **Retention time.** Recommended: 1 hour, the same as an incident session.
   The count ceiling bounds memory whatever the time, and 15 minutes is often
   shorter than the time between an alert and someone looking. The alternative
   is 15 minutes, one number shared with history. "Last night" is out of reach
   for any in-memory bound; that stays the job of a capture.
2. **Count ceiling.** Recommended: 2,000 records, to be confirmed or lowered by
   the measurement.
3. **Triage.** Recommended: count removed records in coverage and do not rank
   them. Ranking a Pod that no longer exists beside live Pods changes what the
   ranking means.
4. **Chart values.** Recommended: none in the first version. The bounds are
   constants, as the history bounds are.
