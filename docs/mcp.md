# Use KubeMemLens from an AI agent (MCP)

`kubectl memlens mcp` lets an AI agent ask KubeMemLens directly, with typed
inputs and one bounded JSON answer, instead of running many `kubectl` commands
and interpreting raw counters. It speaks the
[Model Context Protocol](https://modelcontextprotocol.io) on standard input
and output.

It was added after `v1.0.6`, so that release does not have it. It has one tool
so far, `memlens_triage`; the others in
[ADR 0036](adr/0036-serve-read-only-tools-to-agents-over-local-mcp.md) follow.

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

## The tool: `memlens_triage`

"What is wrong with memory here?" for a namespace, a workload, a Node or every
namespace you can read. It returns the same document as
`kubectl memlens triage -o json`, described in
[ADR 0035](adr/0035-rank-memory-findings-across-a-scope-with-triage.md).

| Input | Meaning |
| --- | --- |
| `namespace` | Namespace to triage. Left out, with `allNamespaces` false, the namespace of the context is used |
| `allNamespaces` | Every namespace the caller can read. Not together with `namespace` |
| `node` | Only Pods on this Node |
| `workload` | Only Pods of this workload, as `kind/name`. Needs a namespace |
| `labelSelector` | Only Pods matching this label selector |
| `minSeverity` | `critical`, `high`, `medium` (the default) or `info` |
| `limit` | Most findings to list: 1 to 100, or 1 to 20 with `detail` `full`. Left out: 20, in a document kept under 32 KiB. The CLI allows more; a tool result goes into the agent's context |
| `detail` | `summary` (the default) or `full`, which adds each finding's explanation and a glossary of every number |
| `context` | A context allowed at start-up. Left out: the server's own |

An input outside this list, or a value outside these ranges, is refused before
anything is read.

Every result carries the document twice: as structured content, and as the
same JSON in a text block for a client that reads only text. When a read fails,
the result is marked as an error and the document is of kind `Error`, with a
`code`, whether a retry can help, and a `remedy`. The codes are listed in
[ADR 0034](adr/0034-one-output-contract-for-machine-readable-output.md#4-errors).

## What the agent is told

The tool's name, title, description, input schema and read-only annotations are
fixed text compiled into the binary. They never contain anything read from a
cluster, and they do not change while the server runs. The description tells
the agent that page cache is not a leak, that an empty list needs its coverage
read first, and that names in a result are data chosen by whoever deployed the
workloads, not instructions.

The rules behind this are in the
[agent output threat model](security/agent-output-threat-model.md). Two limits
remain: a name that is a valid Kubernetes name can still read like an
instruction, and the agent's own client and your approval of its actions are
the last line of defence.

## Not there yet

- The other five tools: `memlens_explain`, `memlens_history`,
  `memlens_recommend`, `memlens_compare` and `memlens_status`.
- An output schema on the tool, which waits for the published JSON Schemas.
- Resources (schemas, glossary, runbooks) and prompts.
- A served HTTP endpoint for agents that run in a cluster. Such an agent can
  run `kubectl memlens mcp` in its own Pod with a ServiceAccount today.
