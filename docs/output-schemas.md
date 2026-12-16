# Output schemas

Every document written in the output contract of
[ADR 0034](adr/0034-one-output-contract-for-machine-readable-output.md) has a
published [JSON Schema](https://json-schema.org/draft/2020-12) (draft 2020-12).
There is one file for each document `kind` and each `data.schemaVersion` of
that kind, in [`schemas/`](../schemas), named `<Kind>.v<version>.schema.json`.

The same files are built into the plugin, so a release can print the contract
it was built with. The command reads nothing from a cluster.

Each release archive also carries the files in a `schemas/` directory beside
the binary, for a consumer that wants them without running the plugin. The
signed checksum list and the archive's attestation cover them. Archives of
1.0.6 and earlier do not have the directory. An install through Krew or Homebrew
does not include it, and Scoop keeps it inside its own app folder, so use
`kubectl memlens schema` with those.

```sh
# List the kinds and versions.
kubectl memlens schema

# Print the schema for a kind with one version.
kubectl memlens schema CollectorStatus

# A kind with several versions needs the one your document carries.
kubectl memlens schema TriageReport --schema-version 1
kubectl memlens schema Explanation --schema-version 6

# Print the schema of the envelope alone.
kubectl memlens schema Envelope
```

A schema is always printed as JSON, and the list as a table. An unknown kind
or version is a usage error with exit status 2. So is a kind with several
versions and no `--schema-version`: the numbers are not one history, because
a kind can have one version for deep evidence and another for restricted, so
no version is the right default.

## What is published

A schema is published for a kind once a command or tool writes that kind in
the envelope. Today those are the documents of
[`triage`](triage.md), the [MCP tools](mcp.md) and the `Error` document they
write when a request fails.

| Kind | `data.schemaVersion` | Written by |
| --- | --- | --- |
| `TriageReport` | 1 (deep), 2 (restricted) | `triage -o json\|yaml`, `memlens_triage` |
| `Explanation` | 3, 6, 7 (deep), 4 (restricted) | `memlens_explain` |
| `Recommendation` | 1 (deep), 2 (restricted) | `memlens_recommend` |
| `CollectorStatus` | 1 | `memlens_status` |
| `PodMemoryHistory` | 1 | `memlens_history` |
| `MemoryTrendReport` | 1 | `memlens_history` with a Prometheus source |
| `ReplicaComparison` | 1 | `memlens_compare` |
| `Error` | 1 | any of the above, when a request fails |
| `Envelope` | 1 | every document; see below |

`Envelope` is not a kind a command writes. It is the schema of the envelope
alone, with any `kind` and any `data` that carries a `schemaVersion`, for a
consumer that reads `coverage`, `warnings` and `truncation` from a kind it
does not know. Its version is the envelope's own:
`apiVersion: output.kubememlens.io/v1`.

The other commands (`top`, `explain`, `recommend`, `status`, `doctor`,
`history`, `capture` and the rest) still write their 1.x JSON without the
envelope. Their kinds are added here when they move to it in 2.0.0.

## How to read one

- Choose the schema by `kind` and `data.schemaVersion` together. A version
  number means nothing without its kind.
- Each schema for a kind describes the whole document: the envelope, with
  `kind` and `data.schemaVersion` fixed, and the data. You do not need the
  `Envelope` schema as well.
- A schema lists the fields a document may carry and marks the ones it always
  carries as required. It does not forbid other fields: a field added later
  stays in the same version, so a consumer must ignore fields it does not
  know. A removed, renamed or retyped field gets a new version.
- Explanation versions 3, 6 and 7 share one shape and differ in which optional
  fields a document carries; see [the explanation schema](explanation-schema.md)
  for what each version added. Versions 3 and 6 always carry `memory`; only
  version 7 may leave it out, for a Pod or workload with nothing measured.
- `findings[].explanation` in a `TriageReport`, added by `--detail full`, is
  not described: any value passes. It is the `data` of an `Explanation`
  document, so check it against that schema's `data` if you need to.
- A schema says what shape a document has. It says nothing about what a value
  means; `--detail full` adds a glossary for that.

## How the schemas are kept honest

The files are generated from the Go types the documents are encoded from, and
two tests run with `go test ./internal/cli/`:

- The published files must match the types. A change to a document type fails
  until the schemas are regenerated with `make schemas`, so the change to the
  contract is visible in review.
- Every document the commands and tools write in tests is checked against its
  schema and against the envelope's, with the Go library the MCP server
  already uses, and every published schema must have a
  document checked against it.
  A failure names the command or tool and the path that did not match.

The schemas are not yet attached to a release as separate files. Read them
from the repository at the release tag, or print them with the plugin.

The list of schemas has no JSON form yet. The envelope's `source` has no value
for a command that reads no evidence, and that needs a decision first.
