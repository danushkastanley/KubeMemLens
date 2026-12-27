# ADR 0043: Price requested and used memory from an operator's price file

Date: 27 December 2026

Status: accepted by the owner on 27 December 2026, by the merge of the pull
request that added this file. Built so far: the price file, the `--prices`
flag on `recommend pod` and `recommend workload`, the `cost` block in text
and structured output, and the container start time read. Not yet built: the
price file for the MCP server and the cost cases in the evaluation corpus.

Four things differ from what is written below.

- `requestedAbovePeak` is worked out for each container and then summed, so a
  container whose peak is above its request does not cancel another's spare
  request. Peak and that amount cover only containers with both a request and
  a peak reading; `containersWithPeak` says how many.
- The block has no top-level list of caveat codes: each caveat is an object
  with a `code` and a `text`.
- The start time is read for at most 20 Pods of a workload, and only over the
  Kubernetes API connection. Past that, or over a direct collector URL or the
  service proxy, the block carries `peak-window-unknown`. The read is also
  discarded when the Pod's UID differs from the evidence's, since a Pod of the
  same name can be a replacement.
- Structured output has no glossary entries for the block's numbers. The
  recommendation document carries no glossary today; the meanings are in
  [the cost guide](../cost-estimates.md).

This serves roadmap item D1 (issue 313): "add a budget reason beside the
incident reason when choosing requests and limits". It follows
[ADR 0034](0034-one-output-contract-for-machine-readable-output.md) for
output and the evaluation corpus in `hack/recommend-evaluation`.

## Context

Issue 313 asks `recommend` to show "the estimated cost difference of its
suggestion". Reading the code changes what that can mean.

- **`recommend` suggests no size.** Every recommendation in
  `internal/recommend` is a next investigation step with conditions. None
  carries a request or limit in bytes, and the safety recommendation says why:
  KubeMemLens "does not know application SLOs, traffic forecasts, or
  deployment policy". There is no suggestion to price.
- **The evidence is too short to size from.** Default Pod history is 15
  minutes and 181 points. A request sized from 15 minutes misses the daily and
  weekly peak. Longer history exists only through the optional remote adapter.
- **What the evidence does hold** for each container: the memory request and
  limit Kubernetes has, current usage, working set, the cgroup's peak since it
  started, and, since schema 12, the CPU request and limit and CPU time used.
- **No price exists anywhere** in the code, and none is fetched.

So there are two honest readings of the issue: price what is observed, or
first build a sizing model and then price its output.

## Decision

### 1. Price facts, not a suggested size

`recommend` gains an optional `cost` block that prices three observed amounts
for the Pod or workload, per month, from the operator's price:

| Amount | Source |
| --- | --- |
| Requested | The memory request Kubernetes has, summed over containers |
| Peak used | The cgroup's `memory.peak` since the container started |
| Requested above peak | Request minus peak, where the request is larger |

It states the third as "requested and not used since the container started",
never as a saving. It carries when the container started where that is known,
because a peak over ten minutes says little. The evidence does not hold a
running container's start time today. The CLI reads it from the Pod in the
Kubernetes API when the caller may `get` that Pod, which is the one extra read
this design makes; where it may not, the block carries `peak-window-unknown`. No recommendation's action, priority or order changes
with price.

KubeMemLens does not propose a new request or limit. A sizing model is a
separate product decision with its own evidence needs; this ADR does not
make it.

### 2. The price file

A local YAML file, named with `--prices <file>` on `recommend pod` and
`recommend workload`. No default path is read, and no environment variable
names one, so a cost never appears unasked.

```yaml
apiVersion: memlens.kubememlens.io/v1
kind: Prices
currency: USD            # a label, three upper-case letters; never converted
memory:
  perGiBMonth: "3.20"    # decimal string, not a float
cpu:
  perCoreMonth: "24.00"  # optional
```

- One price for the cluster. Per-Node-pool or per-namespace prices are left
  out until someone needs them; the version field leaves room.
- Decimal strings parsed to fixed-point micro-units, so output does not carry
  binary rounding. Negative, non-numeric, over 12 digits or over 6 decimal
  places is an `invalid-argument` error (exit 2). So is an unknown field, a
  file over 64 KiB, or a file that is not regular.
- A month is 730 hours. The document says so.
- The file is read once by the CLI. Its contents never go to the collector,
  the agent or any log, and are not written into incident captures.

### 3. CPU

When `cpu.perCoreMonth` is present, the block also prices the CPU request.
It prices no "CPU used" figure: the evidence has CPU time over the last scan
interval only, which is not a basis for a monthly amount.

### 4. Output

Text adds one short section after the recommendations. Structured output adds
an optional `cost` object, so `Recommendation` keeps its version:

```json
"cost": {
  "currency": "USD", "hoursPerMonth": 730,
  "memory": {"pricePerGiBMonth": "3.20",
    "requested": {"bytes": 2147483648, "perMonth": "6.40"},
    "peak": {"bytes": 805306368, "perMonth": "2.40"},
    "requestedAbovePeak": {"bytes": 1342177280, "perMonth": "4.00"},
    "peakSince": "2026-12-27T09:14:00Z"},
  "caveats": ["peak-window-short"]
}
```

Amounts are strings with two decimal places, rounded half up. Each number
gets a glossary entry.

Caveats, as codes with text:

- `peak-window-short`: the youngest container started under 24 hours ago.
- `peak-window-unknown`: the start time could not be read, so `peakSince` is
  absent.
- `request-not-set`: a container has no memory request; nothing is priced for
  it and the block says how many.
- `peak-unavailable`: a container has no peak reading (not running, or a
  kernel without `memory.peak`).
- `replicas-differ` (workloads): amounts are summed over the replicas observed
  now, which is stated with the count.

### 5. MCP

`memlens_recommend` takes no price argument and reads no file path from the
agent. The server takes `--prices <file>` at start, set by the operator, and
then returns the same `cost` block. An agent cannot supply or alter a price.

### 6. Tests and verification

- The price parser gets a fuzz target beside the existing ones.
- The evaluation corpus gains cost cases with labels written first: request
  above peak, peak above request, no request, no peak, a young container, a
  workload with replicas, and a CPU price.
- A test fails the build if the cost package imports `net`, `net/http` or
  `os/exec`, which is how "no network call anywhere in the cost path" is
  checked from a diff.
- A sample run with a price file is the real-path check; no cluster is needed.

## Decisions for the owner

1. Price observed amounts and propose no size (recommended). The alternative
   is a sizing model first, which needs longer history than a default install
   keeps and a decision on how KubeMemLens would stand behind a number. It
   would not fit 2.0.0. The cost of the recommended option is that the issue's
   words "cost difference of its suggestion" are met as "cost of what is
   requested and not used", and issue 313 should say so.
2. Prices come only from `--prices <file>`; no default path (recommended).
3. One cluster-wide price per resource in version 1 (recommended).
4. CPU request is priced when a CPU price is given; CPU use is not
   (recommended).
5. The MCP server reads the price file at start; agents cannot pass prices
   (recommended).
6. A month is 730 hours and amounts round half up to two decimal places
   (recommended).

## Consequences

- `recommend` can say what a request costs and how much of it has gone unused
  since the container started, in the operator's own currency.
- It still does not say what the request should be. An operator who lowers a
  request on this figure alone is warned by the caveats and by the existing
  safety recommendation.
- No new permission, no stored state and no outbound call. The one new read
  is the Pod's own status, for the container start time, with the caller's
  existing access. Older collectors need no change; the block is computed in
  the CLI from evidence it already reads.
- A workload figure covers the replicas seen now, not a monthly average.

## Not decided here

- A sizing model and the history it would need.
- Node cost, idle Node capacity and cluster-wide totals.
- `triage` ranking by cost.
