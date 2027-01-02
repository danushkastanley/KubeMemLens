# ADR 0039: Replay a bounded history window from agents

Date: 26 December 2026

Status: accepted on 26 December 2026 by the merge of pull request 545, with the
seven recommendations under [Decisions for the owner](#decisions-for-the-owner)
as written. Implemented: the shared point builder with its differential test,
the agent's buffer with its bounds, chart values and metrics, the `replay`
page under snapshot schema 10, the collector's acceptance rules, and what the
operator sees: the `replay` block in history reliability, shown by `status`,
and replayed points marked by `history pod` and the MCP Pod history tool; and
the replay of removed-container records, up to 20 a page in a `removed` field
of the same page. Measured on 1 January 2027: the agent's memory at the
`rc-5000` profile with the buffer on, under
[Measured: the `rc-5000` profile](#measured-the-rc-5000-profile). Not measured:
the bytes sent during a replay.

A replayed removed record keeps the removal time the agent recorded, which is
the capture time of its first snapshot without the container; the collector's
own records use the time the collector received that snapshot. The agent
builds each entry as the collector stores it, with the same event deltas, so
a record is the same whichever of them made it.

In a Pod history read the `replay` block describes that Pod's series only:
`pointsAccepted` is the replayed points held for it, and `pointsRejected` is
not known per Pod and is zero.

One rule is implemented more strictly than written below. The collector
accepts a point only if it is older than the **node's** first live snapshot in
this generation, not the series' first live point. A series' first live point
is never earlier than its node's, so every point this accepts the written rule
accepts too. It matches what an agent sends, and it means no point can be
accepted once that snapshot has left the history window.

This is stage 3 of [ADR 0033](0033-collector-state-across-restarts.md) and
serves roadmap item B2 (issue 319). ADR 0033 chose the approach on 26 November
2026: agents keep a bounded window of their own node's evidence and replay it
to a new collector generation. It left seven questions open. This ADR answers
them and fixes the wire contract, the bounds and the tests.

## Context

- The collector holds Pod history in memory: 15 minutes, 181 points a series,
  1,000 series (`internal/collector/history.go`). A container restart or a Pod
  replacement empties it, and `history` then reports a new `resetAt` and
  partial completeness until a full window has been collected again.
- An agent posts one snapshot of its node every 5 seconds to `nodesnapshots`,
  with the collector's epoch and a sequence number
  (`internal/agent/publisher.go`). When the epoch changes, the agent learns it
  from an `epoch_mismatch` answer, reads the new epoch and carries on. That
  moment is the signal that a new collector generation has started.
- The collector refuses a snapshot captured more than two minutes ago, so old
  points cannot be sent as ordinary snapshots.
- A request body is limited to 8 MiB. ADR 0033 estimated a full window for 110
  Pods at about 12 MB of JSON, so a replay must be paged.
- Since ADR 0038 the collector also holds removed-container records for an
  hour. They too are lost with the generation.

## Decision

### What an agent keeps

Each agent keeps, in memory only, the Pod history points for its own node: the
same `MemoryHistoryPoint` the collector stores, built by the same code. That
code moves from `internal/collector` to a package both import, so the two
cannot drift; a differential test feeds both the same generated snapshots and
requires identical points.

| Bound | Value | At the limit |
| --- | --- | --- |
| Window | 15 minutes, the collector's own | Older points are dropped |
| Points per Pod | 181, the collector's own | The oldest are dropped |
| Pods | 256 per node | New Pods are not buffered, and the count is reported |
| Bytes | 16 MiB of estimated size | The oldest points across all Pods are dropped |

256 Pods is above the kubelet's default maximum of 110 and its common raised
values. At 110 Pods the estimate is 4.7 MiB (ADR 0033); at 256 it is about
11 MiB, which the byte bound caps at 16 MiB against the agent's 128 Mi limit.
The agent's Go memory limit already follows its container limit.

### How a replay travels

A replay rides on the ordinary snapshot post. No new path, verb, port or RBAC
rule is added.

- Snapshot schema 10 adds an optional `replay` field to `NodeSnapshotRequest`:
  a page of Pod series, each with its Pod identity and points.
- After an agent has adopted a new epoch whose schema is 10 or later, each of
  its following posts carries the live snapshot and one page of at most 20
  Pods, oldest Pods first, until the buffer has been sent once. At 20 Pods a
  page is about 2.2 MB of JSON, under the 8 MiB limit. A 110-Pod node finishes
  in six posts, about 30 seconds.
- An agent whose collector negotiated schema 9 or lower sends no replay and
  keeps its buffer. A collector that does not know the field never sees it.

### What the collector accepts

A replayed page comes from an authenticated agent, so it is as trusted as a
live snapshot from that node and no more. The collector:

- accepts a series only for the node the request is bound to, by the same Node
  UID check as the snapshot beside it;
- accepts points only if they are older than the series' first live point in
  this generation, not older than the history window, and not in the future;
- accepts each series from a node once per generation, so a repeated page
  changes nothing;
- applies its own series and point ceilings to replayed points exactly as to
  live ones, and counts what it drops;
- marks every accepted point as replayed, and never lets a replayed point
  change a current reading, a baseline or a total.

Anything else in a page is dropped and counted; the live snapshot beside it is
still accepted.

### What the operator sees

`resetAt` keeps its meaning: when this collector generation started. The
history reliability block gains a `replay` block:

- `nodesReplayed` and `nodesExpected`;
- `replayedFrom`, the earliest replayed point held;
- `pointsAccepted` and `pointsRejected`.

A series whose window is continuous across the restart, within the existing
30-second continuity gap, is complete. A series with a gap stays partial, and
the gap is where the collector was down. `history pod` marks replayed points
in structured output and says in text how much of the window was replayed.

### What is replayed

Pod history first. The removed-container records of ADR 0038 follow in a
second pull request, by the same page mechanism: the agent keeps the last
entry of each container it stopped reporting, for the same hour and under the
same count and byte ceilings.

Incident sessions are not replayed, as ADR 0033 proposed: their records carry
an owner and namespace binding a replay cannot re-prove.

### What this does not cover

- An agent that restarts loses its buffer. A node that goes away takes its
  buffer with it. `status` reports how many nodes replayed, so a short count is
  visible.
- A chart upgrade that changes the image rolls the agents as it replaces the
  collector. An agent that restarts before the new collector has taken its
  replay loses that node's window. This ADR does not reorder the roll; the
  restart test measures how many nodes kept their window, and the result is
  documented.

## Chart values

| Value | Default | Meaning |
| --- | --- | --- |
| `agent.historyReplay.enabled` | `true` | Keep the buffer and replay it |
| `agent.historyReplay.maxPods` | `256` | Pods buffered per node |

The window and points follow the collector's history settings and have no
separate value, so the two cannot disagree.

## Tests and measurements

- **Differential test:** the shared point builder against the collector's
  current one, on generated snapshot sequences, with no approved differences.
- **Fuzz target** for the `replay` field's decoding and validation, beside the
  existing `Fuzz*` targets.
- **Property test** of the collector's acceptance rules: generated pages,
  including repeated, out-of-window, future and wrong-node series, never
  change a live point, never exceed a ceiling and never double a series.
- **Kind restart test**, as ADR 0033 stage 3 wrote it: record history for a
  fixture Pod for at least two minutes; replace the collector Pod; require a
  new generation, the earlier points present and marked replayed, no point
  older than the window, and the gap reported. Repeat with a collector
  container restart, with an agent restart (that node's window is gone, and
  the output says so), and with a chart upgrade that rolls both, recording how
  many nodes kept their window.
- **Mixed versions on kind:** a schema 10 agent with a schema 9 collector, and
  the reverse, both keep working with no replay.
- **Cost:** agent memory with the buffer full, and bytes sent during a replay,
  measured at the `rc-5000` profile and recorded here before the bounds are
  final, as ADR 0038 did.

### Measured: the agent's buffer

Measured on 26 December 2026 with `HISTORY_BUFFER_MEMORY=1 go test
./internal/agent -run TestHistoryBufferMemory -v`: Go heap in use with a full
15-minute window, on macOS arm64, in process. It includes the previous snapshot
the buffer keeps to take deltas from. It is not the `rc-5000` profile, which
is still to run once the replay exists.

| Node | Measured | The buffer's own estimate |
| --- | --- | --- |
| 110 Pods, one container each | 5.43 MiB | 5.38 MiB |
| 110 Pods, three containers each | 5.86 MiB | 5.74 MiB |
| 256 Pods, one container each | 12.60 MiB | 12.52 MiB |
| 256 Pods, three containers each | 13.62 MiB | 13.35 MiB |

These are above the arithmetic under [What an agent keeps](#what-an-agent-keeps)
(4.7 MiB and about 11 MiB), for two reasons the arithmetic left out: the
allocator rounds each 181-point series up to whole pages, and the buffer keeps
the last snapshot. The 16 MiB ceiling still holds at 256 Pods. The estimate the
ceiling is enforced on is within 2.1% of the measured heap, and the measurement
fails if it leaves 90% to 120%.

### Measured: the `rc-5000` profile

On 1 January 2027 the `rc-5000` profile passed on `main` at `0a8b090`, with the
buffer on as the chart ships it
([record](../qualification-results/rc-5000-local-kind-2027-01-01.md)). The steady window
is 30 minutes, twice the buffer's 15-minute window. Each agent's working set
was 75 MiB at the median and 80 MiB at most, and the p95 across agents was
62.0% of the 128 MiB limit against a budget of 70%.

What that run does not show:

- The buffer's own share. The agent was measured whole, with the Go memory
  limit at 65% of its container limit, which sets how much garbage the runtime
  keeps.
- A node at the buffer's ceiling. Each worker held about 33 Pods of 50
  containers, far below the 110 and 256 Pods measured in process above.
- The bytes sent during a replay. The harness does not record them, so that
  part of the cost is still owed.

## Migration and rollback

No stored data and no migration. Schema 10 is negotiated as earlier versions
were. Rolling back either component returns to schema 9: agents stop sending
pages and collectors stop accepting them. Setting
`agent.historyReplay.enabled` to `false` removes the buffer with the next
agent Pod.

## Decisions for the owner

Each has a recommendation, which merging accepts.

1. **On by default?** Recommended: yes. The owner decided on 26 November that
   evidence must survive both kinds of restart; a default of off would leave
   most installs without it. The cost is about 5 MiB of agent memory on a
   110-Pod node, to be confirmed by measurement.
2. **Buffer bounds.** Recommended: the collector's window and points, 256
   Pods, 16 MiB. A node with more Pods buffers the first 256 and reports the
   rest as not buffered.
3. **What is replayed first.** Recommended: Pod history, then removed
   records in a second pull request.
4. **A combined collector and agent roll.** Recommended: do not reorder the
   chart's roll in this stage; measure the loss in the restart test and
   document it. Ordering the roll is a chart change with its own risks and can
   follow if the measured loss is high.
5. **Incident sessions.** Recommended: never replayed.
6. **Chart value names.** Recommended: `agent.historyReplay.enabled` and
   `agent.historyReplay.maxPods`.
7. **`resetAt`.** Recommended: it keeps its meaning, and a new `replay` block
   reports what was restored.

## Consequences

- The wire contract gains schema 10, and both components change together.
- Every agent uses more memory, bounded as above.
- `docs/reliability.md`, `docs/compatibility.md` and `docs/security-model.md`
  change in the pull request that builds this, since each says today that a
  restart loses history.
- History after a restart can be complete where it was always partial before,
  so scripts that treat a recent `resetAt` as "no history" must read the
  `replay` block instead.
