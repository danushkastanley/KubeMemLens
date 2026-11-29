# ADR 0035: Rank memory findings across a scope with `triage`

Date: 29 November 2026

Status: accepted by the owner on 29 November 2026; effective after merge.
Nothing here is implemented. The owner's five choices are recorded under
[Decisions for the owner](#decisions-for-the-owner).

This is the design document for roadmap item A5 (issue 455) in the
[2.0.0 plan](../roadmap-2.0.md). It builds on the output contract in
[ADR 0034](0034-one-output-contract-for-machine-readable-output.md). Line
references are to `main` at `df3d42c`.

## Context

Issue 455 asks for one command that answers "what is wrong with memory in
`payments`?", or on this Node, in this workload, or across everything the
caller can see. Today that takes `top` and then one `explain` per Pod. An agent
pays for each call in time and context.

### What already exists

- **A pure diagnosis.** `explain.AnalyzePodAt(pod, now)`
  (`internal/explain/explain.go:52`) reads only its arguments. It checks, in
  order, a recent `OOMKilled` termination (within 15 minutes,
  `explain.go:135-141`), Pod cgroup events (`internal/explain/pod_cgroup.go:38-45`),
  Node memory pressure (`explain.go:74-91`), a container at 90 % of its own
  limit (`explain.go:92-94`), then composition (`explain.go:158-184`).
- **Severity follows the diagnosis** (`internal/explain/metadata.go:90-101`):
  `oom-risk` is critical, `memory-pressure` high, `limit-risk` medium, and
  every composition diagnosis (`rss-heavy`, `cache-heavy`, `tmpfs-heavy`,
  `slab-heavy`, `dirty-writeback-heavy`, `mixed`) and `normal` are info.
- **One read carries every input.** The full Pod list
  (`/namespaces/{ns}/pods` or `/pods`, `internal/client/kubernetes_api.go:91-107`)
  is built by the same code as the single-Pod read
  (`internal/collector/scoped_page.go:67-71`). Running `AnalyzePodAt` on each
  item gives the same answer as `explain pod` for the same snapshot and clock,
  with no call per Pod. The
  `summary=true` list does not: it drops containers, so it misses
  container-level limit risk (`explain.go:92`) and the delta window.
- **A ranking.** The terminal dashboard orders Pods by a risk score
  (`internal/tui/risk.go:23-99`, `:59-99`): 400, 300, 200 or 100 by severity,
  plus points for OOM kills, `memory.max` and `memory.high` events, full PSI, a
  limit at 90 %, Pod cgroup events, Node pressure and a recorded termination,
  each with a reason. Ties go to total memory, then namespace, then name
  (`internal/tui/sort.go:44-97`). It is unexported, and it calls
  `explain.AnalyzePod`, which reads the wall clock (`explain.go:48-50`).
- **Coverage for a namespace user** is only per-Pod freshness and
  completeness. `api.ReliabilityFromPods` (`internal/api/scoped_reliability.go:7-23`)
  turns them into ready, degraded or stale; the dashboard and namespace
  captures already fall back to it (`internal/tui/fetch.go:32-48`,
  `internal/cli/capture.go:62-74`). Node and collector coverage need the
  cluster viewer role (`internal/cli/status.go:112-133`). With no Pods,
  `ReliabilityFromPods` returns ready and complete.
- **Restricted mode has no diagnosis.** It has the Metrics API working set,
  configured limits, restart counts, the last termination reason and Node
  pressure where readable (`docs/restricted-mode.md:28-43`,
  `internal/agentless/metadata.go:43-66`). Its own advice says working set
  alone does not establish OOM risk or a leak
  (`internal/observationview/detail.go:124-133`).
- **Filtering is client-side.** No read sends a label or field selector.
  `top -l` filters on `pod.Context.Labels` after the read
  (`internal/cli/top_rows.go:15-33`), and the agent keeps at most 64 labels per
  Pod (`internal/kube/context_bounds.go:20-21`).
- **Read limits.** Pages of up to 500 items; the containers nested in one page
  may use 8 MiB of the collector's 16 MiB response limit
  (`internal/extension/read_handler.go:158`, `:382-384`). A larger page fails
  with 507 and the client gives up (`internal/client/errors.go:92-103`). In
  `auto` mode `top pods` reads the namespace twice: a discovery summary read,
  then the full read (`internal/client/evidence.go:73-79`).
- **Offline input.** A deep capture holds up to 10,000 Pod snapshots
  (`internal/api/types.go:221-232`, `internal/incident/document.go:100-102`)
  and is already replayed with the capture's clock (`internal/cli/explain.go:149-150`).

## Decision

### 1. The command

```sh
kubectl memlens triage                         # the current namespace
kubectl memlens triage -n payments
kubectl memlens triage -A
kubectl memlens triage -n payments --workload deployment/api
kubectl memlens triage -n payments -l app=api
kubectl memlens triage -A --node node-a
kubectl memlens triage --from incident.json   # offline, deep or restricted capture
```

`-n` or `-A` sets the read; `--workload`, `--node` and `-l` narrow it in the
client, as `top` does. `--workload` needs a namespace. Flags from ADR 0034:
`-o text|json|yaml`, `--limit`, `--detail summary|full`. One more:
`--min-severity critical|high|medium|info`, default `medium`.

The name is `triage` because it sorts by urgency and hands each item to the
command that examines it (`explain`). `diagnose` would suggest it explains,
which it does not. The owner chose `triage` on 29 November 2026.

### 2. How it reads

Deep mode makes one paged full Pod read for the namespace, or for the cluster
with `-A`, and no call per Pod. In `--mode auto` that read is also the deep
probe: discovery today reads a summary list first, because only a scoped read
proves the caller can read the namespace (`internal/client/evidence.go:65-83`).
Triage uses the full read for that instead. If it succeeds, its result is the
evidence; if it is forbidden or the API is not installed, triage falls back to
restricted mode as discovery does. So it reads each Pod once, where `top` reads
twice. With `-A`, it also reads the collector status
for coverage when the caller is allowed to; a 403 falls back to Pod-derived
coverage without failing.

When a page fails with 507, triage retries that page at half the size, down to
25 items, and only then fails with `response-too-large`. This client change
also helps `top`. Whether 500 is the right first size is measured at the scale
profile before release, because item size has not been measured.

### 3. What counts as a finding

Each Pod is diagnosed with `explain.AnalyzePodAt(pod, at)`, where `at` is the
time of the read, or the capture time for `--from`. Triage adds no diagnosis of
its own in deep mode; a Pod's finding always agrees with `explain pod`.

A Pod is a **finding** when its severity is at least `--min-severity`. With the
default `medium` that is `oom-risk`, `memory-pressure` and `limit-risk`.
Composition diagnoses are info: they describe memory, they do not say anything
is wrong. They are **counted** by diagnosis and listed only with
`--min-severity info`. A `normal` Pod is never listed, at any setting. This
keeps `cache-heavy` from ever sitting in a list of
problems, which is the mistake the plan's success measure rules out.

### 4. Grouping and order

- **Group by workload.** Pods of one workload that share a diagnosis become one
  finding, shown through its worst Pod, with `affected: {pods, of}` and up to
  three example Pod names. A Pod with no owner stands alone. `--group-by pod`
  lists every Pod. Fifty replicas with the same OOM loop are one finding, not
  fifty.
- **Order by severity, then risk.** The dashboard's risk score moves to a
  shared package, takes the clock as an argument instead of reading it, and is
  used by both the dashboard and triage. Ties go to total memory, then
  namespace, then name, as in the dashboard. This lands as its own change
  before triage. It is a move plus one fix: the dashboard diagnoses with the
  wall clock but judges staleness with the clock it is given
  (`internal/tui/risk.go:23-24`), so passing the clock can change the order of
  a replayed capture. A test pins that.
- The score is not printed. Output carries `rank` and the score's `reasons`,
  so the order can change later without breaking anyone.

### 5. The document

`kind: TriageReport`, `data.schemaVersion` 1 in deep mode and 2 in restricted
mode, inside the ADR 0034 envelope.

```json
"data": {
  "schemaVersion": 1,
  "summary": {
    "podsSeen": 214,
    "podsWithFindings": 9,
    "findingsBySeverity": {"critical": 1, "high": 0, "medium": 3},
    "notListedByDiagnosis": {"normal": 171, "cache-heavy": 22, "rss-heavy": 9, "tmpfs-heavy": 3}
  },
  "findings": [{
    "rank": 1,
    "target": {"kind": "Pod", "namespace": "payments", "name": "api-7f9c4"},
    "workload": {"kind": "Deployment", "name": "api"},
    "affected": {"pods": 3, "of": 6, "examples": ["api-7f9c4", "api-5d2b1", "api-k8s2m"]},
    "diagnosis": "oom-risk",
    "severity": "critical",
    "confidence": "high",
    "summary": "A container in this Pod was recently terminated by the OOM killer.",
    "reasons": ["2 recent OOM kill event(s)", "a recent container termination is reported"],
    "numbers": {"limitUsedPercent": 97, "oomKills": 2, "restarts": 5},
    "freshness": "fresh",
    "nextCommands": ["kubectl memlens explain pod api-7f9c4 -n payments",
                     "kubectl memlens history trends pod api-7f9c4 -n payments"]
  }]
}
```

- **`numbers`** holds at most five values from a fixed list, chosen by
  diagnosis, and only those that are known: `limitUsedPercent`,
  `anonBytes`, `fileCacheBytes`,
  `shmemBytes`, `totalBytes`, `oomKills`, `memoryHighEvents`,
  `memoryMaxEvents`, `psiSomeAvg10`, `psiFullAvg10`, `restarts`,
  `nodeMemoryPressure`. Unknown is absent, never zero. Every value is a number
  or a boolean.
- **`closestContainer`** `{name, limitUsedPercent}` is a separate field,
  present when a container is nearer its own limit than the Pod is to its limit
  (`internal/explain/pod_limit.go:41-84`).
- **`summary.findingsBySeverity`** counts findings after grouping;
  `podsWithFindings` counts Pods.
- **`summary`** and **`reasons`** are the existing fixed strings from
  `internal/explain` and the risk score. They carry counts, never a
  tenant-controlled string.
- **`nextCommands`** are built only from names that pass `nextcommand.SafeNames`
  (`internal/nextcommand/safe.go:16-37`). A Pod whose name fails is still listed,
  with no commands.
- **Labels** are used to filter and never printed.
- **`--detail full`** adds, per finding, the full explanation document that
  `explain pod -o json` would print, and the evidence window.
- With `-A`, `data.namespaces` lists up to 20 namespaces with their finding
  count and worst severity, so a caller can narrow the next call.

**Coverage** fills the ADR 0034 envelope:

- With the collector status (cluster viewer, `-A`): `nodesExpected`,
  `nodesReporting`, `nodesStale`, the collector state as a reason
  (`collector-rebuilding`, `collector-degraded`), and `completeness`.
- Otherwise from Pod freshness and completeness, with reasons `pods-stale` and
  `pods-partial` and their counts.
- **No Pods observed is never "complete".** With zero Pods, completeness is
  `unknown` and the reason `no-pods-observed`, because an empty namespace and an
  agent that stopped reporting look the same.
- Stale Pods keep their place in the order, as in the dashboard, and their
  finding says `freshness: stale`.
- Unmapped cgroups need a second full read of every container
  (`internal/cli/doctor.go:132-156`), so triage does not count them; its
  `nextCommands` points to `doctor` when coverage is not complete.
- `-l` adds the warning `label-selector-client-side`: a Pod with more than 64
  labels may not match.

### 6. Restricted mode

Restricted mode has no cgroup evidence, so its findings come from three rules
only, each saying where it comes from:

| Diagnosis | Severity | Confidence | Rule |
| --- | --- | --- | --- |
| `oom-killed` | critical | high | Kubernetes reports a last termination `OOMKilled` within 15 minutes, the window `explain` uses |
| `node-memory-pressure` | high | medium | The Pod's Node reports `MemoryPressure=True`, when Node reads are allowed |
| `working-set-near-limit` | medium | low | A container's working set is at least 90 % of that container's configured limit; a container without a limit never matches |

The last rule carries a caveat: working set includes active file cache that the
kernel may reclaim, so it is not proof of OOM risk. These names differ from the
deep ones on purpose, and the document is schema 2, so a deep consumer rejects
it rather than reading a weaker claim as a deep one.

### 7. Output size

Defaults are `--limit 20`, `--detail summary` and `--group-by workload`. A
typical summary finding is under 1 KiB. With every name at its 253-character
bound (target, workload, three examples, two commands) one can reach about
2.5 KiB, so 20 would not fit ADR 0034's 32 KiB. The writer therefore enforces
the budget itself: it drops `examples` first, then stops adding findings before
the document reaches 32 KiB, and reports the cut in `truncation` with
`reason: size`. A cut by `--limit` has `reason: limit`. Either way the entry
says how many were left out and gives the call that raises `--limit` or
narrows the scope. A test builds a 500-Pod fixture with findings in every
severity and names at their bound, and fails if the default JSON is 32 KiB or
more.

### 8. Text output and the terminal dashboard

Text output is a table: rank, severity, diagnosis, target, workload with the
affected count, and the key numbers, followed by the counts and coverage. The
dashboard's risk order becomes triage's order through the shared package, which
meets issue 455's "TUI can open the same ranking". A key that opens a triage
view is left to a later change.

### 9. What triage does not do

- **Growth over time.** "Anon is growing" needs history, which the Pod list
  does not carry. A per-Pod history read for every finding would break the
  one-read design. A later `--since` could read history for the listed findings
  only. Until then, `rss-heavy` is counted and `nextCommands` offers
  `history trends`.
- **A failing exit status for findings.** Findings are a result, not a failure:
  triage exits 0. A `--fail-on` flag for CI is not part of this design. With no
  Pods observed it also exits 0, with coverage `unknown`: an empty namespace is
  a valid answer, unlike `history pod` with no history, which ADR 0034 maps to
  `evidence-unavailable`.
- **Server-side selectors.** Filtering stays client-side, as in `top`.

## Alternatives considered

- **Use `AnalyzeWorkload` for workloads.** Rejected: it diagnoses the summed
  memory and skips OOM terminations, Node pressure, Pod cgroup events and
  container limits (`internal/explain/metadata.go:39-48`). Diagnosing each Pod
  and grouping keeps every signal.
- **List composition diagnoses as findings.** Rejected for the default: it puts
  `cache-heavy` beside real problems. Available with `--min-severity info`.
- **Rank by `top`'s sort keys.** Rejected: `--sort-by diagnosis` is
  alphabetical (`internal/cli/top_options.go:119-149`), not by severity.
- **Use the `summary=true` list to save bytes.** Rejected: it changes the
  diagnosis for container-level limit risk.
- **A per-Pod read for anything the list lacks.** Rejected: it turns one call
  into hundreds, which is the problem triage exists to solve.

## Consequences

- One shared ranking for the dashboard, triage and the MCP tool
  `memlens_triage` (A7, issue 458), which returns the same document.
- The client gains a smaller-page retry on 507.
- The kind harness gains seeded scenarios. Today it seeds only page cache and
  tmpfs (`hack/e2e-tui-kind.sh:136-178`).
- A restricted rule set exists for the first time. It is small and stated in
  this ADR so that it cannot grow without review.

## Verification

When triage is built:

- Unit: the 500-Pod size test; a differential test that every listed Pod's
  diagnosis equals `explain pod` for the same snapshot and clock; the shared
  ranking gives the dashboard the same order before and after the move.
- Replay: `triage --from` over an existing deep capture gives the same findings
  on every run.
- Kind, with seeded workloads and the expected result:

| Scenario | Expected |
| --- | --- |
| OOM loop: anonymous memory past the limit, restarting | Rank 1, `oom-risk`, critical |
| Limit too low: anonymous memory held at about 95 % of the limit | Listed, `limit-risk`, medium |
| tmpfs filling a memory-backed `emptyDir` near the limit | Listed, `limit-risk`; `shmemBytes` among its numbers |
| Page cache heavy, well under the limit | Not listed; counted as `cache-heavy` |
| Large anonymous use, well under the limit | Not listed; counted as `rss-heavy` |
| 20 idle Pods | Not listed; counted as `normal` |
| The same as a namespace viewer | The same findings, coverage from Pods |
| Restricted mode, the OOM loop Pod | `oom-killed`, schema 2 |

## Decisions for the owner

All five were decided on 29 November 2026, as recommended.

1. **The name `triage`,** not `diagnose`. This also settles the question on
   issue 450.
2. **Default `--min-severity medium`:** composition diagnoses are counted, not
   listed.
3. **Group by workload by default,** with `--group-by pod`.
4. **The three restricted rules** above, and nothing more for now.
5. **Growth over time stays out of the first version.**

## Not yet decided

- The first page size, after measuring item size at the scale profile.
- The exact key-number selection per diagnosis; the schema (A3) fixes it.
- Whether a dashboard key opens a triage view.
