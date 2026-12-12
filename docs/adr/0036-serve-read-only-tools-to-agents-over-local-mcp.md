# ADR 0036: Serve read-only tools to agents over local MCP

Date: 29 November 2026

Status: accepted by the owner on 29 November 2026. The command, the protocol
choices, context pinning, the six tools (`memlens_explain` for Pods and
workloads, `memlens_history` without change markers, and `memlens_status`
without the `doctor` checks), the resources and the two prompts are
implemented; see [What is built](#what-is-built). Each tool has an output
schema, smaller than the one section 4 describes, as the owner chose on
12 December 2026. The owner's four choices are recorded under
[Decisions for the owner](#decisions-for-the-owner). The owner accepted the
threat model's rules the same day.

This is the design document and dependency review for roadmap item A7
(issue 458) in the [2.0.0 plan](../roadmap-2.0.md). Its security rules are in
the [agent output threat model](../security/agent-output-threat-model.md)
(A10, issue 457). It builds on [ADR 0034](0034-one-output-contract-for-machine-readable-output.md)
(output contract) and [ADR 0035](0035-rank-memory-findings-across-a-scope-with-triage.md)
(`triage`). Line references are to `main` at `df3d42c`; MCP and SDK facts were
read on 29 November 2026.

## Context

### What an agent has today

An agent runs the CLI and parses its output. No MCP code or JSON-RPC library is
in the repository (`go.mod`). The CLI's builders are unexported in package
`cli`, and each command keeps its flags in closure variables
(`internal/cli/explain.go:23-25`), so the cobra tree cannot serve concurrent
calls. Some builders are already separable and return a value:

- `buildStatusReport` (`internal/cli/status.go:86`) and `buildDoctorReport`
  (`internal/cli/doctor.go:76`);
- `podExplanationDocument` and `workloadExplanationDocument`
  (`internal/cli/explanation_output.go:165`, `:213`), once a snapshot is read;
- `client.ReadNodeEvidence` (`internal/client/node_evidence.go:24`), the
  history and replica readers (`internal/cli/history_trends.go:34-85`,
  `internal/cli/replicas.go:28-57`).

Others write to the command's output as they build: the restricted report
(`internal/cli/restricted_report.go:41-97`), the volume documents, `recommend`'s
assembly (`internal/cli/recommend.go:66-73`), and the text-only `history pod`
and live `compare`.

### Credentials

`kube.BuildConfig` (`internal/kube/config.go:11-28`) uses the kubeconfig when
`--kubeconfig` or `--context` is given, and otherwise tries the in-cluster
ServiceAccount first. So the CLI already works inside a Pod. The kubeconfig is
reloaded for every reader and clients hold no shared mutable state
(`internal/client/kubernetes_api.go:38-58`), so one process can serve calls for
different namespaces at once. `Options.WithDefaults` turns an empty scope into
namespace `default` (`internal/client/options.go:84-86`), so a server must
always set the scope.

### The protocol

MCP revision 2026-07-28 removes the `initialize` handshake and sessions. Every
request carries its protocol version and client capabilities in `_meta`, and a
server must answer `server/discover`. A server that speaks only this revision
fails a client on 2025-11-25 or earlier; to serve both it must also answer
`initialize` (the specification calls this dual-era). On stdio, a client probes
with `server/discover` and falls back to `initialize`. Roots, Sampling and
Logging are deprecated, and Tasks moved to an extension.

For tools, `outputSchema` is optional but a server must return results that
match it. A tool with `structuredContent` should also return the same JSON as a
text block. Bad input values and failed reads are tool results with `isError`,
not protocol errors. `tools/list` should be in a deterministic order. Tool names
are 1 to 128 characters from ASCII letters, digits, `_`, `-` and `.`.

### The official Go SDK

[`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk):
v1.8.0 (14 September 2026) is the latest stable release, after v1.7.0
(28 July 2026), which added revision 2026-07-28. v1.9.0-pre.1 came out on
17 November 2026.

## Decision

### 1. The command

```sh
kubectl memlens mcp                                  # current kubeconfig context
kubectl memlens mcp --context prod-readonly
kubectl memlens mcp --context dev --allow-context staging --allow-context prod-readonly
```

Stdio only. stdout carries only MCP messages; diagnostics go to stderr. The
server exits when stdin closes, and `notifications/cancelled` cancels the call's
context. For Claude Code:

```sh
claude mcp add memlens -- kubectl memlens mcp --context prod-readonly
```

### 2. Protocol

- **Dual-era.** The server answers `server/discover` (2026-07-28) and
  `initialize` (2025-11-25), so today's clients work. Before A7 adopts the SDK,
  it confirms that v1.8.0 serves both from one server on stdio; if it cannot,
  that is a reason to revisit this ADR, not to drop older clients.
- **Not used:** Roots, Sampling, Logging, server-initiated input requests, and
  the Tasks extension. Every call is bounded to seconds, so nothing needs to run
  in the background.
- `tools/list`, `resources/list` and `prompts/list` return fixed lists in a
  fixed order, compiled into the binary.

### 3. Identity and scope

- The server runs as the user who started it, with that user's kubeconfig and
  RBAC, or with the Pod's ServiceAccount inside a cluster. It holds no
  credential of its own, adds no permission, and sends no token anywhere but the
  Kubernetes API the kubeconfig names.
- **Context is pinned.** At start-up the server resolves the context name it
  will use: `--context`, or the kubeconfig's current context at that moment. It
  passes that name explicitly on every call. The kubeconfig is reloaded for
  every reader (`internal/client/kube_config.go:24`), so without this, switching
  the current context in another terminal would move the server too. A tool's
  `context` parameter may name only a context given with `--allow-context`; any
  other value is an `invalid-argument` error. An agent steered by injected text
  cannot move to a production context the user did not list. Inside a Pod with
  no kubeconfig flags, the ServiceAccount is the only identity and `context` is
  refused.
- **Connection.** The server reads through the Kubernetes aggregated API, or in
  restricted mode through the core APIs. The CLI's hidden HTTP and kube-proxy
  modes and the `MEMLENS_COLLECTOR_*` variables (`internal/client/options.go:47-64`)
  are not available to it.
- **Namespace is a parameter on every call,** with `allNamespaces` as a separate
  boolean. With neither, the context's namespace is used, as the CLI does
  (`internal/cli/context_namespace.go:28-39`). RBAC decides on every call, as for
  the CLI; nothing is cached between calls.
- **No file or URL inputs.** `triage --from`, `compare` over incident files and
  `capture` are not exposed. No tool reads or writes a local path.

### 4. Tools

Six tools, in this order. Each is annotated `readOnlyHint: true`,
`idempotentHint: true`, `destructiveHint: false` and `openWorldHint: false`.
Each `inputSchema` uses enums where the CLI does and sets
`additionalProperties: false`. Each `outputSchema` is the A3 schema for the
ADR 0034 kinds it can return.

| Tool | Answers | Inputs | Returns | Backed by |
| --- | --- | --- | --- | --- |
| `memlens_triage` | What is wrong in this scope, ranked? | namespace or allNamespaces, node, workload, labelSelector, minSeverity, limit, detail | `TriageReport` | ADR 0035 |
| `memlens_explain` | Why is this Pod, workload or Node using this memory? | target kind (`pod`, `workload`, `node`), name, namespace | `Explanation`, `NodeExplanation` | `explain` |
| `memlens_history` | How did it change, and what happened around then? | target kind, name, namespace, window, markers | `MemoryTrendReport`, `MemoryTrendContext` | `history trends` |
| `memlens_recommend` | What should be checked before the request or limit changes? Values wait for D1 ([#313](https://github.com/danushkastanley/KubeMemLens/issues/313)) | target kind (`pod`, `workload`), name, namespace | `Recommendation` | `recommend` |
| `memlens_compare` | How does this Pod differ from its replicas? | target kind (`pod`, `workload`), name, namespace | `ReplicaComparison`, a bounded view of `ReplicaBaselineReport` named by Pod, not UID | `replicas` |
| `memlens_status` | What can I see, how fresh is it, what is missing? | namespace or allNamespaces | `CollectorStatus`, with the `doctor` checks when the caller may read cluster scope | `status`, `doctor` |

- Every result has `structuredContent` (the ADR 0034 document) and one text
  block with the same JSON.
- An `Error` document becomes a result with `isError: true` and the document as
  `structuredContent`, so the agent sees `code`, `remedy` and `nextCommands`.
  Unknown tool names and malformed requests are JSON-RPC errors, as the
  specification requires.
- Tool titles and descriptions are static strings. They describe what the tool
  reads and what it cannot prove (for example, that cache is not a leak), and
  never contain cluster data.
- `doctor` always reads at cluster scope (`internal/cli/doctor.go:51`). For a
  caller without that access, `memlens_status` returns the namespace status
  without the checks and adds a warning; it does not fail.
- `memlens_compare` covers replica comparison only. Before-and-after comparison
  of captures needs file inputs, which section 3 rules out.

### 5. Resources and prompts

- **Resources,** read-only and compiled in: the JSON Schemas
  (`memlens://schema/<kind>/<version>`), the glossary from A8 (issue 456), and
  the runbooks under `docs/runbooks` (`memlens://runbook/<name>`), so an agent
  can look up meaning without a tool call.
- **Prompts:** `diagnose-namespace` (triage, then explain the top finding, then
  history) and `oomkill-postmortem` (explain, history with markers, recommend).
  Their text is static and matches the agent skill (A9, issue 459). A prompt's
  argument, such as the namespace, appears in the prompt text only after it
  passes the threat model's shape rule for its kind (a DNS name for a
  namespace); otherwise the prompt request is refused.

### 6. Code structure

- A new package `internal/mcpserver` holds the protocol surface: tool, resource
  and prompt definitions and the mapping to builders. Only it imports the SDK.
- The CLI and the server call the same builders. The builders that write to
  the command's output today move behind functions that take options and return
  an ADR 0034 document. That extraction is part of A1 and A2, where the one
  writer replaces the four helpers; the server then adds no logic of its own.
- Each call builds its own `client.Options` with an explicit scope. At most four
  calls run at once; a fifth waits on its own deadline. A call's total deadline
  is 30 seconds, with the CLI's request timeout per read.

### 7. Dependency review

CONTRIBUTING.md asks for maintenance, licence, transitive footprint, security
history, runtime cost, least-privilege impact and removal path.

| Question | Finding |
| --- | --- |
| Why a dependency | Dual-era protocol support, schema handling and JSON-RPC framing are what the SDK does. The advisories below show that getting JSON parsing right is where a hand-written server would go wrong. |
| Maintenance | The official SDK under the `modelcontextprotocol` organisation. Stable releases v1.7.0 (28 July 2026) and v1.8.0 (14 September 2026), a pre-release on 17 November 2026, commits in the last week. It promised API stability at v1.0.0. |
| Licence | Apache-2.0, with older contributions still MIT while the project relicenses. Both are permissive and compatible with this repository's Apache-2.0. |
| Security history | Four advisories in 2026, all fixed by v1.4.1. Two affect HTTP servers only (CVE-2026-34742, CVE-2026-33252) and do not apply to stdio. Two are JSON parsing flaws (CVE-2026-27896, case sensitivity; GHSA-q382-vc8q-7jhj, the null character) and are fixed in the version we would pin. |
| Transitive footprint | Its `go.mod` at v1.8.0 requires Go 1.25 (this repository uses 1.27.4) and adds modules we do not have: `google/jsonschema-go`, `yosida95/uritemplate/v3`, `segmentio/encoding` with `segmentio/asm`, `golang-jwt/jwt/v5`, `golang.org/x/tools` and `google/go-cmp`. `x/oauth2`, `x/time`, `x/sync` and `x/sys` are already here. Which of these are linked depends on the packages imported; A7 records `go mod why -m` for each and drops any that only the SDK's HTTP or auth packages need. |
| Runtime cost | None unless `kubectl memlens mcp` runs. A7 records the change in binary size. |
| Least privilege | No new permission, port, file or network destination. Stdio only. |
| Removal path | Only `internal/mcpserver` imports the SDK. Replacing it means reimplementing stdio framing, `server/discover`, `initialize` and the list and call methods behind the same tool definitions. |
| Pinning | v1.8.0 exactly, through `go.mod` and `go.sum`; no pre-release. Updates come through Dependabot and `make vuln`. |

## Alternatives considered

- **A hand-written stdio server.** Rejected for the reasons in the review: the
  protocol now has two eras, and JSON parsing is where the SDK's own advisories
  were.
- **One tool per CLI command.** Rejected: more tools cost the agent context and
  choice. Six question-shaped tools cover the workflow, and the CLI stays for
  everything else.
- **A free `context` parameter.** Rejected: injected text could move the agent
  to any context in the user's kubeconfig. The allow-list keeps that choice with
  the user.
- **Streamable HTTP in this release.** Rejected: it needs OAuth, a listening
  port and its own threat model. That is A12 (issue 461), design first.
- **Shelling out to the CLI from the server.** Rejected: it would parse its own
  output and add process start-up to every call. CVE-2026-47250, in another
  Kubernetes MCP server, came from passing agent-supplied text to `kubectl` as
  flags; this server builds no command line from tool input.

## Consequences

- Agents get typed, bounded, read-only answers in a few calls, from the same
  code as the CLI.
- The CLI refactor in A1 and A2 must leave builders callable without cobra.
- A new dependency, reviewed above and confined to one package.
- The security rules in the threat model apply to the CLI's JSON output as well
  as to the server.

## Verification

When the server is built:

- Contract tests: `tools/list` order and content, input and output schemas,
  every result validates against its `outputSchema`, `isError` results carry an
  `Error` document, and a `context` outside the allow-list is refused.
- A test that no tool definition, title or description changes with cluster
  data, and that no tool accepts a path or URL.
- A real client against a disposable kind cluster: Claude Code and one other
  client, both eras, answering the A11 questions (issue 460).
- The threat model's fuzz test and hostile-name kind run.
- `go mod why -m` for every new module, the binary size change, and `make vuln`.

## What is built

Recorded on 30 November 2026, with the first tool.

- **Dual-era check (section 2).** One server built on SDK v1.8.0 answered, on
  stdio, a client using the `initialize` handshake at `2025-06-18` and
  `2025-11-25` and a client using `server/discover` at `2026-07-28`, with no
  handshake. The contract tests run the tool list on both revisions.
- **Modules linked (section 7).** `go mod why -m` and the built binary agree:
  besides the SDK, `google/jsonschema-go`, `segmentio/encoding`,
  `segmentio/asm` and `yosida95/uritemplate/v3` are linked. `golang-jwt/jwt/v5`
  and `golang.org/x/tools` are needed only by the SDK's own tests and are not
  linked; `x/oauth2` was already a dependency.
- **Binary size.** `kubectl-memlens` for darwin/arm64 grew from 45,423,202 to
  47,864,562 bytes (5.4%).
- **Output schemas (section 4),** recorded on 12 December 2026. Section 4
  says each `outputSchema` is the A3 schema for the kinds the tool can
  return. Inlined, those come to about 523 KiB across the six tools, 332 KiB
  of it for `memlens_explain`, and a client is sent all of it in `tools/list`
  when it connects. The owner chose a smaller schema instead: each tool lists
  the envelope schema with `kind` limited to the kinds it returns and
  `Error`, about 2.3 KiB a tool, and names the
  `memlens://schema/<kind>/<version>` resources that hold the schema of
  `data`. `tools/list` grew from 12,083 to 26,017 bytes. The server checks
  every document against the tool's schema before it sends it, so the
  envelope and the kind are checked on every call; `data` is checked against
  its own schema by the tests in `internal/cli`, not at run time. The server
  writes `structuredContent` and the text block itself: given an output
  schema, SDK v1.8.0 decodes and encodes a result again, which sorts its keys
  and takes numbers through a float64, so 2^53+1 bytes would be sent as 2^53.
- **Not yet as designed.** `memlens_triage` refuses `namespace`
  together with `allNamespaces`, where the CLI lets `-A` win. Its `limit` is
  at most 100, and at most 20 with full detail, where the CLI allows 1000,
  because a tool result goes into the agent's context (threat model, rule R9).

- **Resources and prompts (section 5),** recorded on 12 December 2026. The
  server lists `memlens://glossary`, one `memlens://schema/<kind>/<version>`
  for each published schema and one `memlens://runbook/<name>` for each file
  in `docs/runbooks`, all compiled in. The two prompts take `namespace`, and
  `oomkill-postmortem` also `pod`; an argument that is not a DNS label, or a
  DNS subdomain for the Pod, is refused with fixed text. Two things differ
  from the design: `oomkill-postmortem` asks for history without markers,
  because `memlens_history` does not return them yet, and the prompt text is
  written here first, so the agent skill (A9, issue 459) will follow it
  rather than the other way round.

- **Tool order.** The SDK lists tools by name, so clients see
  `memlens_explain`, `memlens_history`, `memlens_status`, `memlens_triage`. The order is fixed, as
  section 2 requires, but it is not the order of the table in section 4.
- **Envelope for existing documents.** `memlens_explain` and `memlens_status`
  return the documents their commands write as the `data` of an ADR 0034
  envelope (`Explanation`, `CollectorStatus`), ahead of the commands themselves,
  which keep their 1.x output until 2.0.0 (ADR 0034, section 7).

- **History for agents.** Section 4 backs `memlens_history` with `history
  trends`. A cluster run showed that this API exists only where an operator
  has enabled the optional `memoryHistory` adapter, so on a default install
  every call returned not-found. The owner chose on 1 December 2026 that a
  Pod's history comes from what every collector keeps: a new kind,
  `PodMemoryHistory` (schema 1), with the points `history pod` prints, thinned
  to at most 30 without losing an event between points. `history pod -o json`
  (A2, issue 451) can reuse it. A workload, a container or the `prometheus`
  source still return a `MemoryTrendReport` from the adapter, with at most 30
  points per series and a window of at most 24 hours, because the history
  API's step is at most an hour. Both leave out Pod, container and Node
  identifiers. Change markers (`MemoryTrendContext`) are not returned yet:
  they carry object UIDs, and what an agent should see of them is not decided.

## Decisions for the owner

All four were decided on 29 November 2026, as recommended.

1. **Adopt the official Go SDK at v1.8.0,** after the dual-era check, rather
   than writing the protocol by hand.
2. **Pin the context,** with `--allow-context` for any other.
3. **The six tools above,** with no file inputs, so capture comparison stays in
   the CLI.
4. **Dual-era support** for clients on 2025-11-25 and on 2026-07-28.

## Not yet decided

- The exact parameter names and descriptions; the schemas (A3) fix them.
- Whether to ship a third prompt.
- Setup instructions for clients other than Claude Code, written when A7 is
  tested with them.
