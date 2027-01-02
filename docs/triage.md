# Triage: rank memory findings across a scope

`kubectl memlens triage` answers "what is wrong with memory here?" for a
namespace, a workload, a Node or every namespace you can read. It makes one
read of the scope, diagnoses every Pod the way [`explain pod`](explanation-schema.md)
does, and lists the Pods that need attention, worst first. Healthy Pods are
counted, not listed.

`triage` was added in `v1.1.0`; `v1.0.6` and earlier do not have it. The design
is [ADR 0035](adr/0035-rank-memory-findings-across-a-scope-with-triage.md).

```sh
kubectl memlens triage                         # the current namespace
kubectl memlens triage -n payments
kubectl memlens triage -A
kubectl memlens triage -n payments --workload deployment/api
kubectl memlens triage -n payments -l app=api
kubectl memlens triage -A --node node-a
kubectl memlens triage --from incident.json    # offline, from a capture
```

`-n` or `-A` sets what is read. `--workload`, `--node` and `-l` narrow the
result afterwards, in the CLI, as `top` does. `--workload` needs a namespace.

## Reading the output

This is the seeded scenario namespace from the kind harness
(`hack/verify-triage-kind.sh`): one Pod in an OOM loop, two near their limit
and 22 that are fine.

```text
RANK  SEVERITY  DIAGNOSIS   POD                                   WORKLOAD  KEY NUMBERS
1     critical  oom-risk    kube-memlens-triage/oom-loop          -         limit=5% restarts=1 anon=2.32Mi total=2.60Mi
2     medium    limit-risk  kube-memlens-triage/tmpfs-near-limit  -         limit=92% anon=120Ki cache=20Ki shmem=58Mi total=58.46Mi
3     medium    limit-risk  kube-memlens-triage/anon-tight        -         limit=92% anon=58.11Mi cache=16Ki shmem=0B total=58.43Mi

Pods seen: 25, with findings: 3. Not listed: normal 20, cache-heavy 1, rss-heavy 1.
Coverage: complete, fresh.
```

- **Key numbers** are the few values that justify the diagnosis. A value that
  is not known is left out; it is never shown as zero. The OOM-loop Pod shows
  5% of its limit because it had just restarted: the finding comes from the
  kill, not from current use.
- **Workload** shows the owner and, when replicas share a diagnosis, how many
  are affected, for example `Deployment/api (3/6)`. `-` means the Pod has no
  owner.
- **Not listed** counts the Pods below the requested severity, by diagnosis.
- **Coverage** says what the read could see. Read it before you trust an
  empty list; see [Coverage](#coverage).

To look further at one finding, run `kubectl memlens explain pod <pod> -n <namespace>`.

## What counts as a finding

With deep evidence, `triage` adds no diagnosis of its own. A Pod's finding is
always the diagnosis `explain pod` gives for the same Pod at the same moment.

| Diagnosis | Severity | Listed by default |
| --- | --- | --- |
| `oom-risk` | critical | yes |
| `memory-pressure` | high | yes |
| `evicted` | high | yes |
| `limit-risk` | medium | yes |
| `not-running` | medium | yes |
| `cpu-throttled` | medium, or high from 75% of periods | yes |
| `cache-heavy`, `rss-heavy`, `tmpfs-heavy`, `dirty-writeback-heavy`, `slab-heavy`, `mixed` | info | no; counted |
| `normal` | info | never; counted |

`not-running` is a Pod with a container that Kubernetes reports as waiting,
such as in `CrashLoopBackOff`, or as terminated with a non-zero exit code, and
that has no cgroup to measure. Its row shows `notRunning=<container>:<reason>/<exit code>`
for each such container. When none of the Pod's containers is running, the row
shows its restarts and no byte values: nothing was measured, which is not zero.
In JSON, the finding carries the same `notRunning` list as
[`explain pod`](explanation-schema.md#containers-that-are-not-running-in-version-7).
A crash loop straight after an OOM kill is `oom-risk`, not `not-running`.

`evicted` is a Pod the kubelet evicted and Kubernetes still lists. Its
`explain pod` output says which resource and whether the node or the Pod's own
limit was the cause; see [Evictions](explanation-schema.md#evictions).

`cpu-throttled` is a Pod whose container, or whose Pod cgroup, the kernel
stopped at its CPU quota in at least a quarter of the periods between the last
two scans, with at least 20 periods to judge by. Its row shows
`throttled=<percent>` and, when Kubernetes sets one, `cpuLimit=<millicores>`.
Any memory finding above outranks it: such a Pod keeps its memory diagnosis and
its `explain pod` evidence says it is also throttled. It needs agents and a
collector at snapshot schema 12, on cgroup v2. See
[CPU throttling](explanation-schema.md#cpu-throttling).

The info diagnoses describe what memory is made of. They do not say anything
is wrong, so a cache-heavy Pod never sits in a list of problems unless you ask
for it with `--min-severity info`. `--min-severity` takes `critical`, `high`,
`medium` (the default) or `info`.

## Grouping and order

Pods of one workload that share a diagnosis are one finding, shown through the
worst Pod, with the number affected and up to three example Pod names. Fifty
replicas in the same OOM loop are one line, not fifty. `--group-by pod` lists
every Pod.

Findings are ordered by severity, then by the same risk score the terminal
dashboard uses. The score is not printed; the output carries `rank` and the
`reasons` behind it.

`--limit` sets the most findings listed, from 1 to 1000. The default is 20.
When the list is cut, the output says how many were left out and gives the
command that returns more.

## Coverage

`triage` cannot tell an empty namespace from an agent that has stopped
reporting, so it never calls a read with no Pods complete.

| Coverage shows | Meaning |
| --- | --- |
| `complete, fresh` | Every Pod read was fresh and complete |
| `unknown` with `no-pods-observed` | No Pods were seen in the scope |
| `pods-stale`, `pods-partial` | Some Pods have old or incomplete evidence; their findings say `freshness: stale` and keep their place |
| `N of M Nodes reporting`, `nodes-stale`, `nodes-missing`, `collector-<state>` | With `-A`, the collector's own view of its Nodes, when you may read the collector status |
| `collector-status-not-read` | With `-A`, the collector status could not be read; coverage comes from the Pods alone |
| `restricted-sources-partial` | In restricted mode, a source could not be read |
| `capture-partial` | With `--from`, the capture itself was partial |

When coverage is not complete, the output ends with the command that explains
it: `doctor` for `-A`, `status -n <namespace>` otherwise, and `status` with
`--mode=restricted` for restricted evidence.

## Pods that are already gone

A Pod that was OOM killed or evicted is often deleted before anyone looks.
`--since` adds them:

```sh
kubectl memlens triage -n payments --since 30m
```

After the findings, the output lists the Pods in the scope that no node
reports any more, were removed in that time, and whose last recorded state
was an OOM kill or an eviction. Each line gives when the Pod was removed, how
it ended, its workload and its Node. In JSON and YAML they are
`data.removed.pods`, each with `outcome` (`oom-killed` or `evicted`),
`removedAt`, `lastSeenAt` and, for an eviction, `evictionResource` and
`evictionCause`.

- They are **not ranked** and not counted in the summary. Nothing about them
  is a current reading.
- The newest 20 are listed; `data.removed.podsNotListed` counts the rest.
- `--since` goes back at most one hour, which is how long the collector keeps
  a removed Pod's last state.
- A Pod deleted while healthy is not listed.
- "OOM killed" is the last termination Kubernetes reported for one of the
  Pod's containers. It can be older than the removal: a Pod killed once last
  week and deleted in today's rollout is listed.
- `--node`, `--workload` and `-l` apply to them as they do to findings.

Run `kubectl memlens explain pod <name> -n <namespace>` for one Pod's last
recorded state.

Removed Pods are kept by the collector. In restricted mode, with `--from`,
over a direct collector URL or against a collector older than this command,
`--since` is not answered: the output carries the warning
`removed-pods-not-available` and no removed section. No section is not the
same as none removed.

## Nodes under pressure

With `--node` or `--all-namespaces`, `triage` adds a section for each Node in
scope whose agent read memory, CPU or I/O pressure at node analysis's
thresholds (see
[Node memory analysis](node-memory-analysis.md#node-pressure-from-the-agent)).
A calm Node is not listed, and a namespace scope has no such section.

```text
Nodes under pressure (not ranked; PSI is the share of time tasks waited):
  worker-a: cpu warning, some avg10 46.4%
    shop/batch-7c9d: uses 23.6%, stalled 24.4%
    shop/batch-k2x8: uses 23.6%, stalled 33.1%
  Listed Pods used the most, or stalled the most, at the time. That does not show which Pod caused the pressure.
```

- **It is not a finding.** A finding names a Pod and a diagnosis. A Pod here
  only used the most, or stalled the most, while the Node was under pressure.
  In JSON the section is `data.nodePressure`, apart from `data.findings`, and
  its severities are node analysis's `warning` and `critical`.
- **Two numbers, never a score.** `usePercent` is the Pod's share of what the
  mapped Pods on the Node used. `stalledSomeAvg10` and `stalledFullAvg10` are
  the Pod's own stall. The heaviest user is often the one that stalls least.
- **Bounds.** At most ten Nodes, critical first, and five Pods for each
  resource. `nodesNotListed` counts the rest; `explain node` shows the full
  list for one Node.
- **Permissions.** The section needs `list` on `nodes`. The averages and the
  Pods also need `get` on `nodecontexts/analysis`, and the Pods need
  permission to list Pods in every namespace. Without those you get the
  resource and severity only, or no section.
- **Older collectors** do not say which Nodes are under pressure, so there is
  no section.

The MCP `memlens_triage` tool returns the same section.

## Without deep access

In the default `--mode auto`, `triage` falls back to
[restricted evidence](restricted-mode.md) when the KubeMemLens API is not
installed or you are not allowed to read it in the scope. It does not fall back
when credentials are rejected or the collector is down. `--mode restricted`
asks for restricted evidence directly.

Restricted evidence has no cgroup composition, so its findings come from three
rules only, and their names differ from the deep ones on purpose:

| Diagnosis | Severity | Confidence | Rule |
| --- | --- | --- | --- |
| `oom-killed` | critical | high | Kubernetes reports a last termination `OOMKilled` within 15 minutes |
| `node-memory-pressure` | high | medium | The Pod's Node reports `MemoryPressure=True`, when Node reads are allowed |
| `working-set-near-limit` | medium | low | A container's working set is at least 90% of that container's own limit |

Working set includes active file cache that the kernel may reclaim, so
`working-set-near-limit` is not proof of OOM risk; the finding carries that
caveat. A container without a limit never matches. Text output starts with a
line that says the evidence is restricted.

## From a capture

`--from` ranks a file written by `kubectl memlens capture`, deep or
[restricted](restricted-incidents.md), without a cluster. Evidence is judged at the time the capture was
taken, not now. It covers every namespace in the capture unless you give `-n`.
A capture may come from another cluster, so no follow-up commands are offered.

## JSON and YAML

`-o json` and `-o yaml` write one document in the output contract of
[ADR 0034](adr/0034-one-output-contract-for-machine-readable-output.md).
`triage` is the first command to use it, and
`kubectl memlens schema TriageReport --schema-version 1` prints the
[JSON Schema](output-schemas.md) of its document. The run above, with the second and
third findings removed and the Node name shortened:

```json
{
  "apiVersion": "output.kubememlens.io/v1",
  "kind": "TriageReport",
  "generatedAt": "2026-11-30T13:51:33.197308Z",
  "source": "deep",
  "scope": {"namespace": "kube-memlens-triage"},
  "coverage": {"completeness": "complete", "freshness": "fresh"},
  "warnings": [],
  "truncated": false,
  "data": {
    "schemaVersion": 1,
    "summary": {
      "podsSeen": 25,
      "podsWithFindings": 3,
      "podsStale": 0,
      "podsPartial": 0,
      "findingsBySeverity": {"critical": 1, "medium": 2},
      "notListedByDiagnosis": {"cache-heavy": 1, "normal": 20, "rss-heavy": 1}
    },
    "findings": [
      {
        "rank": 1,
        "target": {"kind": "Pod", "namespace": "kube-memlens-triage", "name": "oom-loop"},
        "node": "node-a",
        "diagnosis": "oom-risk",
        "severity": "critical",
        "confidence": "high",
        "summary": "A container in this Pod was recently terminated by the OOM killer.",
        "reasons": [
          "1 recent Pod cgroup OOM event(s)",
          "40 recent Pod cgroup memory.max event(s)",
          "a recent container termination is reported",
          "counter delta window is unavailable"
        ],
        "numbers": {"limitUsedPercent": 5, "anonBytes": 2428928, "totalBytes": 2727936, "restarts": 1},
        "freshness": "fresh",
        "nextCommands": [
          "kubectl memlens explain pod oom-loop -n kube-memlens-triage",
          "kubectl memlens history trends pod oom-loop -n kube-memlens-triage"
        ]
      }
    ]
  }
}
```

- `source` is `deep`, `restricted` or `replay` (for `--from`).
  `data.schemaVersion` is 1 for deep evidence and 2 for restricted, so a
  consumer of deep findings rejects a restricted document instead of reading a
  weaker claim as a deep one.
- `numbers` holds at most five known values, chosen by diagnosis:
  `limitUsedPercent`, `anonBytes`, `fileCacheBytes`, `shmemBytes`,
  `totalBytes`, `oomKills`, `memoryHighEvents`, `memoryMaxEvents`,
  `psiSomeAvg10`, `psiFullAvg10`, `restarts`, `workingSetBytes`,
  `nodeMemoryPressure`, `cpuThrottledPercent` and `cpuLimitMillis`. An unknown
  value is absent.
- A grouped finding has `workload` and `affected` (`pods`, `of`, `examples`).
  `closestContainer` appears when one container is nearer its own limit than
  the Pod is to its limit. `caveats` appears when the finding has one.
- With `-A`, `data.namespaces` lists up to 20 namespaces with their finding
  count and worst severity, so the next call can be narrower.
- `--detail full` adds each finding's full explanation document, as
  `explain pod -o json` prints it. It needs `-o json` or `-o yaml`, and
  restricted evidence has none to add.
- Names appear only in typed fields. A Pod, namespace, workload, Node or
  container name that is not a plain Kubernetes name is left out, with a
  `value-not-shown` warning. Labels are used to filter and are never printed. See the
  [agent output threat model](security/agent-output-threat-model.md).

**Size.** With the default `--limit` and `--detail`, a document stays under
32 KiB so that an AI agent can keep it in context: example names are dropped
first, then findings from the end. Every cut is listed in `truncation` with
its reason (`limit` or `size`), how many were returned and available, and the
command that returns more. If you set `--limit` yourself you get that many.

**Warnings** are operational notes, not findings:
`deep-evidence-not-available` (restricted evidence was used),
`label-selector-client-side` (with `-l`; a Pod with more than 64 labels may
not match), `detail-not-available` and `value-not-shown`.

## Exit status and errors

Findings are a result, not a failure: `triage` exits 0 whether or not it lists
anything, including when no Pods were seen. When it fails with `-o json` or
`-o yaml`, it writes a document of kind `Error` to stdout with a `code`, a
fixed `message`, `retryable`, a `remedy` and the HTTP status when there was
one. The detailed message goes to stderr.

| `code` | Exit | Retry |
| --- | --- | --- |
| `invalid-argument` | 2 | no |
| `kubeconfig`, `unauthenticated`, `forbidden` | 3 | no |
| `not-found` | 4 | no |
| `api-not-installed` | 5 | no |
| `collector-unavailable`, `timeout` | 5 | yes |
| `response-too-large` | 5 | no; read one namespace, or raise `collector.maxResponseBytes` |
| `evidence-unavailable` | 5 | no |
| `internal` | 1 | no |

An interrupt exits 130 and writes no document.

`kubectl memlens triage --help` prints the same statuses and codes.

## Permissions

`triage` is read-only and needs nothing that `top pods` does not: `list` on
`pods.memory.kubememlens.io` in the namespace, or across the cluster for `-A`.
With `-A` it also reads the collector status for coverage when you are allowed
to, and carries on without it when you are not. Restricted evidence uses the
permissions described in [restricted mode](restricted-mode.md#evidence-and-permissions).
See the [tenant-scoped read runbook](runbooks/tenant-scoped-reads.md) for the
grants.

## What triage does not do

- **Growth over time.** "Anonymous memory is growing" needs history, which one
  read does not carry. With deep evidence, each finding offers `history trends`
  as a next command.
- **Fail a pipeline on findings.** There is no `--fail-on` flag.
- **Filter on the server.** `--workload`, `--node` and `-l` are applied after
  the read.
- **Count unmapped cgroups.** `doctor` does that.
