# ADR 0034: One output contract for machine-readable output

Date: 29 November 2026

Status: accepted by the owner on 29 November 2026; effective after merge.
Nothing here is implemented. The owner's five choices are recorded under
[Decisions for the owner](#decisions-for-the-owner).

This ADR covers roadmap items A1 (output envelope, issue 309), A4 (typed errors
and exit codes, issue 453) and A6 (output budget, issue 454) from the
[2.0.0 plan](../roadmap-2.0.md). Line references are to `main` at `df3d42c`.

## Context

Scripts and AI agents read KubeMemLens through `-o json` and `-o yaml`, and the
planned MCP server (A7, issue 458) will return the same documents as
structured tool results. Today each command chooses its own shape, its own
version number and its own way of failing.

### Output today

| Command | `-o` | Top-level shape | Version marker |
| --- | --- | --- | --- |
| `top pods\|containers\|workloads\|ns` | table, json, yaml, csv (`internal/cli/top_options.go:71`) | Bare list of rows (`top_options.go:31`) | None |
| `explain pod\|workload` | text, json, yaml (`internal/cli/explain.go:64`, `:115`) | Document (`internal/cli/explanation_output.go:16`) | `schemaVersion` 3 or 6, chosen by the evidence present (`internal/cli/explain_pod_cgroup.go:67-83`); 4 in restricted mode (`internal/api/types.go:16`) |
| `explain node` | text, json, yaml (`internal/cli/node_commands.go:45`) | `{record, analysis}` (`internal/api/node_evidence.go:13`) | Only `analysis.schemaVersion` 1 (`internal/nodeanalysis/types.go:13`) |
| `recommend pod\|workload` | text, json, yaml (`internal/cli/recommend.go:77`) | Document (`recommend.go:19`) | `schemaVersion` 1, 4 with `--profilers`, 2 restricted, 3 with volumes |
| `volumes pod\|workload`, `explain --volumes` | text, json, yaml | Document | `schemaVersion` 5 and a `kind` (`internal/cli/volumes.go:66`, `internal/cli/workload_volumes.go:63`) |
| `status` | text, json (`internal/cli/status.go:81`) | Document with an `error` string (`status.go:17-24`) | None |
| `doctor` | text, json (`internal/cli/doctor.go:71`) | Document (`doctor.go:19`) | None |
| `version` | text, json (`internal/cli/version.go:33`) | Build information | None |
| `history node` | text, json, yaml (`node_commands.go:82`) | Server object | `apiVersion` `memory.kubememlens.io/v1alpha1`, `kind` `NodeContextHistory` |
| `history trends` | text, json, yaml (`internal/cli/history_trends.go:96`) | Report | `schemaVersion` 1 |
| `replicas` | text, json, yaml (`internal/cli/replicas.go:59`) | Report | `schemaVersion` 1 and `policyVersion` 1 |
| `session …` | text, json, compact (`internal/cli/incident_sessions.go:69`, `:73`) | Summary | None |
| `trace preflight` | always JSON (`internal/cli/trace_target.go:71`) | Document | `schemaVersion` 1, `kind` `TracePreflight` |
| `history pod`, `compare`, `sample`, `session show`, `replay` | no structured output | Text only | — |
| `capture`, `capture trends`, `session export`, `replay` (legacy export) | `-o` is a **file path** (`internal/cli/capture.go:127`, `internal/cli/replay.go:105`) | Incident, history and session files | Their own file schemas, read back strictly by `replay` and `compare` (`internal/incident/document.go:106-108`) |

What follows from the table:

- **One integer means several things.** Explanation schema 5 (volumes) and
  incident schema 5 (volumes) are different documents; so are explanation 6
  (Pod cgroup) and incident 6 (memory trends). On stdout only the two volume
  explanations, `TracePreflight` and `NodeContextHistory` carry a `kind`. A
  consumer cannot tell what it holds without knowing which command
  produced it.
- **No shared writer.** Four near-identical helpers
  (`explanation_output.go:289`, `node_commands.go:118`, `recommend.go:156`,
  `internal/cli/restricted_report.go:84-95`) plus inline encoding in `status`,
  `doctor`, `version` and `session`.
- **Truncation is reported six ways, or not at all.** `rankings.truncated`
  (`internal/nodeanalysis/types.go:216`), `changes.truncated`,
  `omittedReferences`, `coverageLost`, `partial`, `limitReached`. `top`,
  `doctor` and `explain workload` lists have no cap.
- **Operational warnings never reach JSON.** The connection notice is printed
  to stderr even with `-o json` (`internal/cli/root.go:59-62`); restricted hints
  are text only (`internal/cli/restricted_hint.go:13-37`).
- **`internal/cli/output_consistency_test.go:14-33`** checks that `-o` exists on
  eight commands. Nothing checks JSON shapes across commands.

### Errors and exit codes today

- The CLI exits 0, 1 or 130 and nothing else (`cmd/kubectl-memlens/main.go:11-20`).
  SIGTERM also exits 130 (`internal/cli/interrupt.go:13-17`). Usage errors exit
  1 like every other failure.
- Errors are plain text on stderr. No error is printed as JSON, even with
  `-o json`. `status -o json` and `doctor -o json` print a full document and then
  exit 1 (`status.go:63-71`, `doctor.go:56-67`).
- The client has typed errors: `ReadError` with kinds forbidden, not found,
  unavailable and unexpected (`internal/client/errors.go:10-103`),
  `KubeConfigError` (`internal/client/kube_config.go:13-22`) and
  `capability.SelectionError` with eleven reasons
  (`internal/capability/types.go:89-100`, `:177-190`). The central mapper
  `client.ConnectionError` (`internal/client/options.go:159-209`) turns most of
  them into untyped text, so the type is lost before `main` prints it.
- The aggregated API returns a Kubernetes `Status` with a reason
  (`internal/extension/read_handler.go:403-408`), but the client discards the
  body and classifies by HTTP code alone (`internal/client/kubernetes_api.go:247-253`).
  So 409 (selection changed), 410 (expired page token), 413 and 507 (response
  too large) and 422 surface as "invalid response" or "could not reach", and a
  timeout cannot be told from an outage (`errors.go:88-90`).
- Suggested next commands exist only on success (`internal/cli/explain.go:184-211`),
  built from names that pass `nextcommand.SafeNames`
  (`internal/nextcommand/safe.go:16-37`).
- Every readiness gate tests zero against non-zero only:
  `doctor --strict` in `hack/e2e-kind.sh:297`, `hack/release/verify_consumer.sh:152`,
  `hack/lib/provider-qualification-live.sh:10` and `hack/soak-live-density.sh:445`,
  and the revoked-access watch in `hack/verify-tenant-scoped-reads-kind.sh:349-353`,
  which also matches the words "forbidden" or "permission" in the output.

### Constraints already decided

- Explanation, recommendation, incident and snapshot schemas keep their own
  numbers and negotiation ([explanation schema](../explanation-schema.md),
  [ADR 0005](0005-negotiate-resource-snapshot-schemas.md)). Consumers reject a
  version they do not know.
- Incident, history, session and trace files are read back strictly by older
  binaries. Wrapping them would break every reader.
- Output stays read-only and never carries Pod UIDs, container IDs, cgroup
  paths, labels, images or file names (`docs/explanation-schema.md:15`).

## Decision

### 1. What the contract covers

Every document a command writes to stdout for `-o json` or `-o yaml` is one
**output document** in the envelope below, and so is every structured result of
the MCP server. YAML is the same document through `sigs.k8s.io/yaml`. JSON is
indented by two spaces and ends with one newline.

Not covered: text and table output, CSV, `top --watch` (table only,
`top_options.go:86`), and the incident, history, session and trace **files**.
Those files keep their schemas and strict readers. Whether `-o` keeps meaning a
file path on `capture`, `capture trends` and `session export` is for A2
(issue 451), not this ADR.

### 2. The envelope

```json
{
  "apiVersion": "output.kubememlens.io/v1",
  "kind": "Explanation",
  "generatedAt": "2026-11-29T10:15:04Z",
  "source": "deep",
  "scope": {"namespace": "production", "target": {"kind": "Pod", "name": "api-abc"}},
  "coverage": {"completeness": "complete", "freshness": "fresh"},
  "warnings": [],
  "truncated": false,
  "data": {"schemaVersion": 6, "...": "the existing explanation document, unchanged"}
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `apiVersion` | yes | The envelope's own version. `output.kubememlens.io/v1`. Not a served Kubernetes API, in the same way as `client.authentication.k8s.io/v1` for exec credentials. |
| `kind` | yes | What `data` holds. See [Kinds](#3-kinds-and-versions). |
| `generatedAt` | yes | UTC time the CLI wrote the document. Evidence times stay in `data`. |
| `source` | yes | `deep`, `restricted`, `replay` or `sample`. |
| `scope` | yes | What was asked for: `namespace`, `allNamespaces`, `node`, `selector`, `target {kind, name}`, whichever apply. Never the kube context or cluster name. |
| `coverage` | yes | `completeness` (`complete`, `partial`, `unknown`) and `freshness` (`fresh`, `stale`, `missing`, `unknown`): the values in `internal/api/types.go:359-372`, plus `unknown` for a command that cannot tell. Optional counts when the command knows them: `nodesExpected`, `nodesReporting`, `nodesStale`. Optional `reasons`, a list of codes such as `collector-rebuilding` or `history-partial`. |
| `warnings` | yes, may be empty | Operational conditions as `{code, message}`: the connection notice, restricted hints, stale agents. Domain caveats about the evidence stay in `data` where they are today. |
| `truncated` | yes | True when any list in `data` was cut. See [Output budget](#6-output-budget). |
| `truncation` | when `truncated` is true | One item per cut list: `field`, `returned`, `limit`, `nextCommands`, and `available` when known. |
| `data` | yes | The document. Always an object, always with a `schemaVersion`. |
| `glossary` | with `--detail full` | What each number in `data` means and what it does not prove, for the fields present only. Each entry has `definition`, `source`, and where they apply `doesNotProve` and `otel` (the OpenTelemetry metrics with the same definition). A key is a field name, or a dotted path ending in one where the name alone is ambiguous, such as `memory.limit.bytes`. The text is static and never carries cluster data. |

Rules for change:

- **Additive changes stay in the same version.** A new optional field in the
  envelope or in `data` does not change `apiVersion` or `schemaVersion`.
  Consumers of output documents ignore fields they do not know. The published
  schemas (A3, issue 452) allow additional properties.
- **Removing a field, or changing its meaning or type,** raises `data.schemaVersion`
  for that kind, or `apiVersion` for an envelope field.
- Consumers select a decoder by `kind` and `data.schemaVersion` together and
  reject a pair they do not know, as the explanation schema already requires.
- Free text in `warnings`, `message` and `remedy` is bounded and never carries a
  tenant-controlled string unless it passes `SafeNames`. A10 (issue 457)
  owns the full rule.

The Go type for the envelope should not be called `Envelope`:
`capability.Envelope` (`internal/capability/types.go:103-116`) already means
per-measurement metadata in restricted mode.

### 3. Kinds and versions

`data` keeps each existing document unchanged. Documents with no version today
start at `schemaVersion` 1 inside `data`; a bare list becomes `{schemaVersion,
items}`.

| Command | `kind` | `data.schemaVersion` |
| --- | --- | --- |
| `top …` | `MemoryTopList` (`data.rowKind`: pod, container, workload, namespace) | 1 deep, 2 restricted (different rows, `internal/observationview/rows.go:14`) |
| `explain pod\|workload` | `Explanation` | unchanged: 3 or 6 deep, 4 restricted |
| `volumes …`, `explain --volumes` | `PodVolumeExplanation`, `WorkloadVolumeExplanation` | unchanged: 5 |
| `explain node` | `NodeExplanation` | 1 |
| `recommend pod\|workload` | `Recommendation` | unchanged: 1, 2, 3 or 4 |
| `status` | `CollectorStatus` | 1 |
| `doctor` | `DoctorReport` | 1 |
| `version` | `VersionInfo` | 1 |
| `history node` | `NodeContextHistory` | the server object keeps its own `apiVersion` |
| `history trends` | `MemoryTrendReport`, or `MemoryTrendContext` with `--markers` | unchanged: 1 |
| `replicas` | `ReplicaBaselineReport` | unchanged: 1 |
| `session …` | `IncidentSessionSummary` | 1 |
| `trace preflight` | `TracePreflight` | unchanged: 1 |
| any command, on failure | `Error` | 1 |

New commands (`triage`, `schema`, A2's new outputs) add their own kinds.

### 4. Errors

With `-o json` or `-o yaml`, a command that fails before it has anything to
report writes one output document of kind `Error` to stdout, and its existing
one-line message to stderr. Stdout holds exactly one document whatever the
outcome, except after an interrupt (exit 130 or 143), when it may be empty or
cut short. Stderr stays for people.

`status` and `doctor` exist to report problems, so they always write their own
document (`CollectorStatus`, `DoctorReport`), as they do today
(`internal/cli/status.go:63-71`, `internal/cli/doctor.go:56-67`), and never an
`Error`. Their exit status says what went wrong: the class of a failed read,
such as 3 for `forbidden` or 5 for `collector-unavailable`
(`status.go:107-120`), otherwise 6 when a `doctor` check fails.

```json
{
  "apiVersion": "output.kubememlens.io/v1",
  "kind": "Error",
  "generatedAt": "2026-11-29T10:15:04Z",
  "source": "deep",
  "scope": {"namespace": "production"},
  "coverage": {"completeness": "unknown", "freshness": "unknown"},
  "warnings": [],
  "truncated": false,
  "data": {
    "schemaVersion": 1,
    "code": "forbidden",
    "message": "You do not have permission to read KubeMemLens data in the requested scope",
    "retryable": false,
    "remedy": "Ask for read access in this namespace, or try restricted mode.",
    "nextCommands": ["kubectl memlens top pods -n production --mode=restricted"],
    "httpStatus": 403,
    "reason": "Forbidden"
  }
}
```

`code`, `message`, `retryable` and `nextCommands` (possibly empty) are always
present. `remedy`, `httpStatus` and `reason` are present when known. An
interrupt writes no document, as today (`docs/incident-sessions.md:99`).

| `code` | Exit | Comes from today | Retryable |
| --- | --- | --- | --- |
| `invalid-argument` | 2 | Cobra and flag errors; option checks such as `top_options.go:84-88` and `internal/cli/context_namespace.go:17-21`; an input file that cannot be read or has a schema this binary does not know | no |
| `kubeconfig` | 3 | `KubeConfigError` | no |
| `unauthenticated` | 3 | HTTP 401; `SelectionError` `authentication-failed` | no |
| `forbidden` | 3 | HTTP 403; `SelectionError` `access-denied` | no |
| `not-found` | 4 | HTTP 404 on an object; per-command messages (`explain.go:111`, `capture.go:59`, `restricted_report.go:97`) | no |
| `api-not-installed` | 5 | `IsAPINotInstalled` (`internal/client/api_installed.go:11-27`) | no |
| `collector-unavailable` | 5 | HTTP 503 and other 5xx; transport errors | yes |
| `timeout` | 5 | A deadline on the request; HTTP 408; `discovery-timed-out`, `request-timed-out` | yes |
| `rate-limited` | 5 | HTTP 429 | yes |
| `response-too-large` | 5 | HTTP 413 and 507 `ResponseTooLarge` | no; narrow the scope |
| `selection-changed` | 5 | HTTP 409 Conflict | yes |
| `cursor-expired` | 5 | HTTP 410 Expired: a page token from an older collector generation (`docs/reliability.md:52`) | yes, from the first page |
| `evidence-unavailable` | 5 | No data yet (`internal/cli/history.go:45`); `SelectionError` `source-absent`, `not-observed`, `requires-deep-evidence`, `query-not-implemented` | sometimes |
| `unsupported-schema` | 5 | A response schema from the server that this binary cannot read; upgrade the CLI | no |
| `check-failed` | 6 | `doctor` ran and a check failed, or warned under `--strict` (`doctor.go:260-267`). Exit status only: the `DoctorReport` is the output, so no `Error` document carries this code | no |
| `internal` | 1 | Anything not classified, including HTTP responses outside the rows above | no |

Two client changes are needed for this table to be honest, and they are part of
implementing A4: read the bounded `Status` body the client already drains
(`kubernetes_api.go:247-253`) and use its `reason`; and keep a timeout separate
from an outage instead of folding both into `unavailable` (`errors.go:88-90`).

### 5. Exit codes

| Exit | Meaning |
| --- | --- |
| 0 | Success, including partial evidence. Partial evidence is reported in `coverage` and `warnings`, not as a failure. |
| 1 | Internal or unclassified failure. |
| 2 | Invalid usage or input. |
| 3 | Access: kubeconfig, authentication or permission. |
| 4 | The target does not exist in the authorised scope. |
| 5 | Evidence unavailable: the API, the collector or the data could not be read. |
| 6 | Checks failed: `doctor` ran and a check failed. |
| 130 | Interrupted by SIGINT, as today. |
| 143 | Terminated by SIGTERM (128 + 15), instead of 130 today. |

The classes are coarse on purpose: a script branches on "fix the command",
"fix access", "wait and retry" or "the cluster is unhealthy"; the detail is in
`data.code`. Every gate listed under [Context](#errors-and-exit-codes-today)
tests only zero against non-zero, so none of them changes. The revoked-access
watch exits 3 and keeps its stderr wording.

### 6. Output budget

- **`--limit N`** caps the primary list of a command (rows, findings,
  contributors). `explain node --limit` already means this for each ranking
  group (`node_commands.go:47`) and keeps it. One name everywhere replaces the
  plan's separate `--max-findings`.
- **`--detail summary|full`.** `full` is today's document. `summary` keeps, per
  item: the target, diagnosis, severity, confidence, the one-line summary, at
  most five numbers that justify it, and `nextCommands`. Single-target commands
  (`explain`, `recommend`) default to `full`, so their output does not change.
  New multi-target commands and MCP tools default to `summary`.
- **Truncation is explicit.** When a list is cut, `truncated` is true and
  `truncation` lists each cut:

  ```json
  "truncation": [{"field": "data.items", "returned": 20, "available": 143, "limit": 20,
                  "nextCommands": ["kubectl memlens triage -n production --limit 143"]}]
  ```

  Existing in-document markers (`rankings.truncated`, `changes.truncated`,
  `omittedReferences`, `limitReached`) stay and also set the envelope fields.
- **No cursor for ranked lists.** A ranked list needs the whole set to rank.
  The client already reads every server page before sorting
  (`internal/client/current.go:85-108`), so a CLI cursor would page a snapshot
  that changes between calls. A truncated ranked list instead reports how much
  was left out and the call that narrows the scope or raises the limit. A cursor
  for an unranked list can be added later as an additive field.
- **Size target.** A document from a command that has a default limit
  (`triage`, the MCP tools) stays under 32 KiB of JSON at that limit and its
  default detail. At a rough three to four bytes per token, that is
  about a third of Claude Code's default 25,000-token limit for one tool result.
  The `triage` design (A5, issue 455) sets its default limit to meet this and
  adds a test on a 500-Pod fixture. `top` keeps no default limit, in 1.x or
  2.0.0 (decision 5).

### 7. When each part ships

The plan lets additive phases ship as 1.x minors. This ADR splits the contract
along that line.

| Part | 1.x minor | 2.0.0 |
| --- | --- | --- |
| Envelope on new commands (`triage`, `schema`) and MCP results | yes | — |
| `Error` documents and the new exit codes on new commands | yes; they have no earlier contract | — |
| Client reads `Status` reasons; timeout kept apart from outage | yes, as clearer text on stderr; the words "forbidden" and "permission" stay | — |
| Envelope on every existing `-o json\|yaml` output | — | yes |
| `Error` documents and new exit codes on existing commands | — | yes |
| SIGTERM exits 143 | — | yes |

The envelope changes the top-level shape of **every** existing structured
output, `explain` and `recommend` included, not only `top`, `status` and
`doctor` as the plan's breaking-change table says. The documents themselves are
unchanged inside `data`: `jq .data` on 2.0.0 output gives a 1.x document, and
`jq .data.items` gives the old `top` list. E1 (issue 463) should list it that
way, and the migration guide (E2, issue 464) should show both filters.

## Alternatives considered

- **Add the envelope fields at the top level of each existing document.** Most
  documents would only gain fields, so this could ship in 1.x without a break,
  except for the bare `top` list. Rejected because the names collide:
  explanation already has `generatedAt` and `schemaVersion`, restricted reports
  have `mode`, `sources` and `unavailable`, volume documents have `kind`. The
  metadata and the payload would be mixed for good. The owner chose the nested
  envelope on 29 November 2026; see below.
- **Error object on stderr,** as the plan first proposed. Rejected by the owner
  on 29 November 2026, because stderr also carries the connection notice,
  restricted hints and trace progress (`internal/cli/trace_result.go:96-104`),
  so a consumer would have to separate them. The cost of the chosen stdout
  document: `cmd -o json > out.json` writes an `Error` document
  into the file on failure, so a consumer must check the exit status or
  `kind`. `status` and `doctor` already behave this way.
- **Fine-grained exit codes,** as in the qualification tool's bridge
  (`hack/node-qualification/api-bridge/failure.go:12-42`, codes 10 to 18).
  Rejected: scripts need a few classes, and `data.code` carries the detail.
- **An opt-in switch in 1.x** (a flag or environment variable) for the 2.0.0
  shapes. Rejected: every command would carry two writers for a release, and
  release candidates already let people try the new shapes.
- **Cursor pagination for every list,** as the plan proposed. Rejected for
  ranked lists by the owner on 29 November 2026, for the reason under
  [Output budget](#6-output-budget).

## Consequences

- One writer replaces the four helpers and the inline encoders; each command
  builds `data` and the writer adds the envelope, warnings and truncation.
- A3 publishes one schema for the envelope and one per `kind` and
  `schemaVersion`, and CI validates every command's output against them.
  `output_consistency_test.go` grows to cover every command with `-o`.
- The MCP server returns the same documents as `structuredContent`, and maps an
  `Error` document to an `isError` result with the same `code`.
- The words in stderr messages remain for people and are not a contract.
  Scripts should use the exit status and, in JSON mode, `data.code`.
- Every existing JSON consumer must change at 2.0.0, by one `jq` filter. That
  includes this repository: about 50 calls in 23 scripts under `hack/`, and
  `.github/workflows/candidate.yml`, parse `kubectl-memlens` JSON (for example
  `doctor --strict --output json` in `hack/lib/provider-qualification-live.sh:10`).
  They change in the same pull request as the envelope, and the kind harness
  checks them.

## Verification, migration and rollback

This pull request changes documentation only; its check is that local links
resolve. When each part is built:

- Every command with `-o json|yaml` runs on a disposable kind cluster, and its
  output validates against the A3 schemas.
- The exit-code table is checked by running the built binary for each class: an
  unknown flag (2), revoked access through the tenant-isolation harness (3), a
  Pod that does not exist (4), a cluster before the chart is installed (5), and
  `doctor` against a broken install (6).
- `doctor --strict` gates in the kind harness, release consumer check and
  cluster qualification pass unchanged.

Migration is the E2 guide. Rollback before 2.0.0 is reverting the change; after
2.0.0 it is staying on the last 1.x release, whose output is unchanged.

## Decisions for the owner

1. **Decided on 29 November 2026: the nested envelope, at 2.0.0.** It is one
   clean shape and breaks every existing JSON consumer once, at 2.0.0. Flat
   fields in 1.x would have avoided most of the break but mixed metadata into
   every document for good.
2. **Decided on 29 November 2026: errors as a document on stdout,** not as
   JSON on stderr.
3. **Decided on 29 November 2026: the exit-code table above,** including 143
   for SIGTERM.
4. **Decided on 29 November 2026: `--limit` in place of `--max-findings`,**
   and no cursor for ranked lists.
5. **Decided on 29 November 2026: `top -o json` stays unlimited at 2.0.0.**
   Scripts that expect every row keep getting it; agents use `triage`, which
   has a default limit.
6. **Decided on 30 November 2026: the glossary of A8 (issue 456) is an
   envelope field,** `glossary`, present with `--detail full` and covering only
   the fields in the document. The default document carries none, so it stays
   within the output budget. The MCP resource follows with the MCP server (A7,
   issue 458) and serves the same entries.

## Not yet decided

- The exact `coverage.reasons` and `warnings[].code` vocabularies. A3 fixes
  them in the schemas.
- Whether `history pod`, `compare`, `sample` and `session show` (A2) need new
  kinds or reuse existing ones.
