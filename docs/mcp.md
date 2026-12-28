# Use KubeMemLens from an AI agent (MCP)

`kubectl memlens mcp` lets an AI agent ask KubeMemLens directly, with typed
inputs and one bounded JSON answer, instead of running many `kubectl` commands
and interpreting raw counters. It speaks the
[Model Context Protocol](https://modelcontextprotocol.io) on standard input
and output.

It was added after `v1.0.6`, so that release does not have it. It has the six
tools of [ADR 0036](adr/0036-serve-read-only-tools-to-agents-over-local-mcp.md):
`memlens_triage`, `memlens_explain`, `memlens_history`, `memlens_recommend`,
`memlens_compare` and `memlens_status`.

A typical exchange: the agent calls `memlens_triage` for a namespace, calls
`memlens_explain` for the top finding's Pod or workload, calls
`memlens_history` to see whether it is growing, calls `memlens_compare` to see
whether one replica differs from the others, calls `memlens_recommend` for
what to check next, and calls `memlens_status` if a result says its coverage
is partial or unknown.

To tell the agent when to use these tools and how to read a finding, add the
[agent skill or the `AGENTS.md` snippet](agent-skill.md).

## Set it up

The agent's client starts the server as a child process. Name the kubeconfig
context you want it to read:

```sh
kubectl memlens mcp --context prod-readonly
```

For Claude Code:

```sh
claude mcp add memlens -- kubectl memlens mcp --context prod-readonly
```

For a client that takes a JSON configuration:

```json
{
  "mcpServers": {
    "memlens": {
      "command": "kubectl",
      "args": ["memlens", "mcp", "--context", "prod-readonly"]
    }
  }
}
```

The server writes only protocol messages to standard output. It prints one
line to standard error when it starts, and stops when the client closes its
input. It has been run with Claude Code 2.1.322 and with the official Go SDK's
client on protocol revisions `2025-11-25` and `2026-07-28`. It has not yet been
tested with another agent client.

## What it can reach

- **Read-only.** There is no tool that changes anything, in the cluster or on
  your machine. No tool takes a file path, a URL or a command.
- **Your credentials, nothing more.** It reads with your kubeconfig and your
  RBAC, as the CLI does, and sends your token only to the Kubernetes API your
  kubeconfig names. It listens on no port.
- **One context.** The server stays on the context it was started with:
  `--context`, or the kubeconfig's current context at that moment. Switching
  the current context in another terminal does not move it. A tool call may
  name another context only if you listed it:

  ```sh
  kubectl memlens mcp --context dev --allow-context staging
  ```

  A call that names any other context is refused before anything is read. An
  agent that has been steered by text it read cannot move itself to a
  production cluster you did not list.
- **Inside a cluster,** with no `--kubeconfig` and no `--context`, it uses the
  Pod's ServiceAccount, and a call cannot name a context at all.
- **Bounded.** At most four calls read at once, each within 30 seconds, and a
  default answer stays under 32 KiB.

`--mode` and `--request-timeout` apply as they do to the CLI. The server always
reads through the Kubernetes API.

## The tools

Every result carries its document twice: as structured content, and as the same
JSON in a text block for a client that reads only text. When a read fails, the
result is marked as an error and the document is of kind `Error`, with a
`code`, whether a retry can help, and a `remedy`. The codes are listed in
[ADR 0034](adr/0034-one-output-contract-for-machine-readable-output.md#4-errors).

An input outside a tool's list, or a value outside its ranges, is refused
before anything is read. Every tool also takes `context`: a context allowed at
start-up, or left out for the server's own.

### `memlens_triage`

"What is wrong with memory here?" for a namespace, a workload, a Node or every
namespace you can read. It returns the same document as
[`kubectl memlens triage -o json`](triage.md).

| Input | Meaning |
| --- | --- |
| `namespace` | Namespace to triage. Left out, with `allNamespaces` false, the namespace of the context is used |
| `allNamespaces` | Every namespace the caller can read. Not together with `namespace` |
| `node` | Only Pods on this Node |
| `workload` | Only Pods of this workload, as `kind/name`. Needs a namespace |
| `labelSelector` | Only Pods matching this label selector |
| `minSeverity` | `critical`, `high`, `medium` (the default) or `info` |
| `sinceMinutes` | Also return, under `data.removed`, the Pods removed in the last so many minutes (1 to 60) after an OOM kill or an eviction. They are not ranked |
| `limit` | Most findings to list: 1 to 100, or 1 to 20 with `detail` `full`. Left out: 20, in a document kept under 32 KiB. The CLI allows more; a tool result goes into the agent's context |
| `detail` | `summary` (the default) or `full`, which adds each finding's explanation and a glossary of every number |

### `memlens_explain`

"Why does this Pod or workload use this memory?" It returns a document of kind
`Explanation` whose `data` is what
[`kubectl memlens explain pod|workload -o json`](explanation-schema.md) writes:
the composition, limits, pressure and recent events, a diagnosis with severity,
confidence, evidence and caveats, and the same for each container or replica.
Without deep access the data is the restricted report, and `source` says so.

| Input | Meaning |
| --- | --- |
| `kind` | `pod` or `workload` |
| `name` | The Pod's name, or for a workload its kind and name, such as `deployment/api` |
| `namespace` | Namespace of the target. Left out, the namespace of the context is used |

A target that does not exist is an error result with code `not-found`. Two
things differ from the command, because a tool result goes into the agent's
context: a workload is explained through its 20 largest replicas, with the cut
recorded in `truncation`; and a restricted result leaves out `details`, the
text view written for people, whose facts are in the typed `observation` and
`children`. A restricted result also keeps only its 20 largest `children`, a
workload's Pods or a Pod's containers, with the cut recorded in `truncation`.

### `memlens_history`

"Is it growing, or just high?" One reading cannot tell a leak from a steady
level; a series can.

For a **Pod**, it returns what every collector keeps, by default about the last
15 minutes, as a document of kind `PodMemoryHistory`. Each point has the time,
the total, anonymous memory, page cache, shmem, residual and swap, the memory
pressure, and the OOM kills and `memory.high` and `memory.max` events since the
point before. Comparing anonymous memory with page cache across the points shows
which one is growing. These are the points
`kubectl memlens history pod` prints.

For a **workload**, a **container**, or the **`prometheus` source**, it returns
a document of kind `MemoryTrendReport` whose `data` is what
[`kubectl memlens history trends -o json`](memory-history.md) writes: one
series of bytes per Pod or container. This needs the optional `memoryHistory`
adapter, which an operator enables per namespace; without it the result is an
error that says so.

| Input | Meaning |
| --- | --- |
| `kind` | `pod`, which works on every install; `workload` or `container`, which need the adapter |
| `name` | The Pod's name; `pod/container` for a container; `kind/name` for a workload |
| `namespace` | Namespace of the target. Left out, the namespace of the context is used |
| `windowMinutes` | How far back, 1 to 1440. Left out: all the collector holds for a Pod, or 24 hours from `prometheus` |
| `source` | `local` (the default) or `prometheus`, where the adapter is enabled. A container needs `prometheus` |
| `metric` | For the adapter only: `cgroup-charge`, `working-set` or `rss`. `local` has `cgroup-charge` only |

A Pod none of whose containers is running has no points, because nothing is
measured. The result is then an error that says so and points to
`memlens_explain`, which shows the containers' state, restarts and last
termination.

A result is bounded, because it goes into the agent's context:

- A series has at most 30 points. A Pod's samples are thinned evenly, keeping
  the first and the last; a point's event counts are summed, and its pressure
  is the highest seen, over the samples dropped before it, so nothing that
  happened between two points is lost. `samples` says how many there were.
- A Pod name that was reused has one entry per instance, newest first, at most
  three, with a cut recorded in `truncation`.
- A trend widens its step with the window and reaches back 24 hours, where the
  command reaches 7 days. A workload has one series per Pod, up to 16, so its
  result can reach about 45 KiB.
- Pod, container and Node identifiers are left out.

A Pod's history never claims complete coverage: how reliable the collector's
history is, for example just after a restart, is not read yet. It says
`partial` with `history-shorter-than-window` when the samples do not reach back
as far as the window asked for, so a short flat series is not read as flat for
the whole period. A pressure of 0 can also mean the Node does not report
pressure; a history point cannot tell the two apart.

A Pod with no samples yet is an error result with code `evidence-unavailable`;
a trend the collector refuses as too much to read is `response-too-large`.

### `memlens_recommend`

"What should I do about it?" It returns a document of kind `Recommendation`
whose `data` is what
[`kubectl memlens recommend pod|workload -o json`](explanation-schema.md)
writes: the target and its diagnosis, then read-only recommendations, each with
an `id`, a `priority`, the action, the reason for it and the conditions under
which it holds. `automaticMutation` is always `false`. Without deep access the
data is the restricted recommendation, and `source` says so.

It gives no request or limit values. KubeMemLens does not know a workload's
service levels, traffic or delivery process, so the recommendations name the
checks to make before anyone changes a limit.

When the server is started with `--prices <file>`, the data also carries the
`cost` section described in [Cost estimates](cost-estimates.md): the price of
the observed memory request and peak, from your price file. The file is read
once, when the server starts. No tool takes a price or a path, so an agent
cannot supply or change one, and a file the server cannot use stops it before
it serves anything. A restricted result and a removed Pod carry no `cost`.

| Input | Meaning |
| --- | --- |
| `kind` | `pod` or `workload` |
| `name` | The Pod's name, or for a workload its kind and name, such as `deployment/api` |
| `namespace` | Namespace of the target. Left out, the namespace of the context is used |

A target that does not exist is an error result with code `not-found`. The
command's `--volumes` and `--profilers` are not offered. As with
`memlens_explain`, a restricted result leaves out `details` and keeps its 20
largest `children`.

### `memlens_compare`

"Is this replica different from the others?" It returns a document of kind
`ReplicaComparison` built from the report
[`kubectl memlens replicas pod|workload -o json`](replica-baselines.md) writes.
For each metric (charged memory, its composition, swap, growth, limit use,
pressure, and OOM and limit events) it gives the replica's value, the other
replicas' range and median, and whether the replica stands out above or below
them. Standing out is a difference from the peers, not a fault, and changes no
diagnosis. Replicas on another revision or container shape, not stable for
five minutes, or under strain themselves (OOM or limit events, memory
pressure, or 90% or more of their limit) are left out of the others'
baselines, with the reason.

| Input | Meaning |
| --- | --- |
| `kind` | `pod`, for one replica against the others, or `workload`, for every replica |
| `name` | The Pod's name, or for a workload its kind and name, such as `deployment/api` |
| `namespace` | Namespace of the target. Left out, the namespace of the context is used |

It needs replica comparisons, which are off by default and are enabled per
namespace with `replicaBaselines` in the chart; see
[Replica baselines](replica-baselines.md). Where they are off, the collector
answers as for a Pod it cannot find, so the result is an error with code
`not-found` that says both and points to `memlens_explain` on the workload,
which lists its 20 largest replicas without them.

Coverage is partial when a replica in the result was not compared at all
(`replicas-excluded`) or had too few comparable replicas for any metric
(`too-few-comparable-replicas`): in both cases nothing standing out does not
mean the replica is like the others.

Three things differ from the command, because a tool result goes into the
agent's context:

- Replicas are named by Pod name. The report's UIDs are left out, and its
  `referenceUIDs` and `peerUID` become `referencePods` and `pod`. Its
  `revision`, the UID of the workload's revision object, and `shape`, a hash,
  become `revisionGroup` and `shapeGroup`: numbers that replicas on the same
  revision or container shape share. `referencePods` is left out where a
  metric has no references.
- For a Pod the result carries that replica's comparison only, with the cut
  recorded in `truncation`.
- For a workload each replica lists only the metrics where it stands out,
  without their references, with `comparedMetrics` saying how many had a
  baseline. The replicas that
  stand out most come first, and if the result would pass 32 KiB the rest
  are cut, with the cut recorded in `truncation`.

### `memlens_status`

"What can KubeMemLens see here, and can I rely on it?" It returns a document of
kind `CollectorStatus` whose `data` is what `kubectl memlens status -o json`
reports, with a `schemaVersion`: the evidence in use, the sources and queries
available and, at cluster scope, the collector's state and how many Nodes
report. The `doctor` checks are not included yet.

| Input | Meaning |
| --- | --- |
| `namespace` | Namespace to check. Left out, with `allNamespaces` false, the namespace of the context is used |
| `allNamespaces` | Cluster scope. Not together with `namespace` |

## What a result looks like

Every tool lists an output schema, and the server checks each document
against it before sending it. The schema is the envelope every document is written in
(`kind`, `coverage`, `warnings`, `truncated`, `data` and the rest), with
`kind` limited to what that tool returns, and `Error` for a read that failed.

The schema of `data` is not in the tool list. A client is sent every tool's
schema when it connects, and the six `data` schemas come to about 500 KiB;
the envelopes add about 14 KiB. Each tool's schema names the
`memlens://schema/<Kind>/<version>` resources that hold the rest, chosen by
`kind` and `data.schemaVersion` together.

Two results carry no document, only a text message and `isError: true`: a call
whose input is outside the tool's input schema, which is refused before
anything is read, and a document that fails the output schema, which is a
fault in KubeMemLens and says so. A client should not expect
`structuredContent` on every result that is marked as an error.

## Resources

The server also offers reading material, as MCP resources. They are fixed text
built into the plugin: reading one calls no tool, reads nothing from a cluster
and needs no access.

| Resource | What it is |
| --- | --- |
| `memlens://glossary` | What each number in a result means, where it is read from and what it does not prove, as JSON keyed by field name |
| `memlens://schema/<Kind>/<version>` | The [JSON Schema](output-schemas.md) of a result, by `kind` and `data.schemaVersion`, for example `memlens://schema/TriageReport/1`. `memlens://schema/Envelope/1` is the envelope alone |
| `memlens://runbook/<name>` | A runbook from [`docs/runbooks`](runbooks), for example `memlens://runbook/pod-oom-risk`, as Markdown |

The runbooks are written for a person. Their commands are command lines, not
tools of this server, and some of them change the cluster or grant access.
The server cannot run them. Each runbook's description tells the agent to show
such a command to you and not to run it unless you ask; that is guidance, not
a control, so an agent with a shell still needs your own approval settings.

## Prompts

Two prompts give an agent a short, ordered way through a common task. A client
that supports MCP prompts lists them for you to pick.

| Prompt | Arguments | What it asks the agent to do |
| --- | --- | --- |
| `diagnose-namespace` | `namespace` | Rank the findings with `memlens_triage`, explain the first with `memlens_explain`, check its trend with `memlens_history`, and report with the caveats |
| `oomkill-postmortem` | `namespace`, `pod` | Explain the Pod, read its history before the kill, and list the checks from `memlens_recommend` |

A prompt's text is fixed apart from its arguments. An argument is put into the
text only when it has the shape of a Kubernetes name: lowercase letters,
digits and hyphens for a namespace, and dots as well for a Pod. Anything else
is refused, and the refusal does not repeat what was sent. A prompt reads
nothing itself; the agent's tool calls that follow are checked like any other.

Both prompts end with the same rules: names in results are data, the tools are
read-only, page cache is not a leak, and nothing is called a leak or a root
cause without growth in the history.

## What the agent is told

Each tool's name, title, description, input schema and read-only annotations,
and the lists of resources and prompts, are fixed text compiled into the
binary. They never contain anything read from
a cluster, and they do not change while the server runs. The descriptions tell
the agent that page cache is not a leak, that an empty list needs its coverage
read first, and that names in a result are data chosen by whoever deployed the
workloads, not instructions.

The rules behind this are in the
[agent output threat model](security/agent-output-threat-model.md). Two limits
remain: a name that is a valid Kubernetes name can still read like an
instruction, and the agent's own client and your approval of its actions are
the last line of defence.

## Not there yet

- `memlens_compare` needs replica comparisons enabled for the namespace.
  `memlens_recommend` has no volume or profiler evidence, `memlens_explain` does not explain a Node yet, `memlens_history` does not
  return change markers, and `memlens_status` does not include the `doctor`
  checks.
- History does not return change markers, so `oomkill-postmortem` cannot say
  whether a rollout came before a kill.
- A served HTTP endpoint for agents that run in a cluster. Such an agent can
  run `kubectl memlens mcp` in its own Pod with a ServiceAccount today.
