# Breaking changes in 2.0.0

Status: **draft for the owner's ruling** (issue 463, roadmap item E1). Nothing
here is built yet. Each candidate carries a recommendation; the owner accepts
or rejects it, and this file then becomes the final list that the
[migration guide](roadmap-2.0.md#e-release-and-compatibility) (E2, issue 464) and the changelog
are written from.

A change is listed here when a script, an agent or an operator who does
nothing would see different behaviour after upgrading from the last 1.x
release. Additions, such as new commands, new optional fields and new flags,
are not breaks and are not listed.

## Already decided

The owner decided these on 29 November 2026 in
[ADR 0034](adr/0034-one-output-contract-for-machine-readable-output.md). They
are listed so the final list is complete; they need no new ruling.

| # | Change | Who notices | What to do |
| --- | --- | --- | --- |
| 1 | Every `-o json` and `-o yaml` document moves inside one envelope: `apiVersion`, `kind`, `schemaVersion`, `generatedAt`, `scope`, `source`, `coverage`, `warnings`, `truncated`, `data`. The 1.x document is unchanged inside `data`. | Anything that parses JSON or YAML from `top`, `explain`, `recommend`, `volumes`, `status`, `doctor`, `version`, `history node`, `history trends`, `replicas` or `session`. | Add one filter: `jq .data` gives the 1.x document, and `jq .data.items` gives the old `top` list. |
| 2 | With `-o json` or `-o yaml`, a failed command prints an `Error` document on stdout with a `code`, in place of text on stderr only. | Scripts that read stdout and assume it holds a result whenever it is not empty; scripts that match error text. | Check the exit status first. Read `data.code` instead of matching words. |
| 3 | Failures exit 2 (usage), 3 (access), 4 (not found), 5 (evidence unavailable) or 6 (`doctor` checks failed), where 1.x exits 1 for all of them. 1 remains for internal failures. | Scripts that test for exactly 1. Scripts that test zero against non-zero do not change. | Test for non-zero, or branch on the documented codes. |
| 4 | SIGTERM exits 143. 1.x exits 130 for both SIGINT and SIGTERM. | Wrappers that treat 130 as "stopped on purpose". | Accept 143 as well. |

Two details of these that the migration guide should spell out:

- **`status -o json` loses its `error` string.** Today a failed `status` prints
  its document with an `error` field and exits 1. Under decision 2 the failure
  is an `Error` document. Whether the partial status document is still printed
  is not settled; see [Open details](#open-details).
- **`doctor --strict` gates do not change.** Every gate in this repository
  tests zero against non-zero.

## Candidates that need a ruling

| # | Candidate | Recommendation | Reason |
| --- | --- | --- | --- |
| 5 | `replay -o <file>` stops meaning "legacy export file"; the file moves to `--export-file`, and `-o` means format, as on every other command. The old use fails with a message that names the new flag. | **Accept** | It is the one command where `-o` on a reader means a file. Only people exporting a volume incident as legacy schema 1 or 2 use it. |
| 6 | `capture -o`, `capture trends -o` and `session export -o` keep meaning a file path. | **Reject the break** (keep as they are) | These commands write a file and have no format to choose. Changing them breaks every capture script for consistency alone. Their help already says "output file". |
| 7 | `--sort-by rss` is removed from `top`; `anon` is the name. | **Accept** | One name for one field. The fix is a one-word edit, and the error names `anon`. Keeping it costs almost nothing, so rejecting is also defensible. |
| 8 | The aggregated API moves from `memory.kubememlens.io/v1alpha1` to `v1beta1`, with the CLI reading both for one release. | **Reject for 2.0.0** | Nothing for it is built, and it reaches the APIService name, the chart, every direct API caller and about fifteen source files. It changes a label, not behaviour. It would also need a dual-serving design of its own. Revisit after 2.0.0. |
| 9 | `trace preflight`, which always prints JSON and has no `-o`, moves inside the envelope. | **Reject the break** (leave it outside) | It already carries `kind` and `schemaVersion`, and belongs to the separately built trace extension. ADR 0034 covers documents written for `-o json` or `-o yaml`; this is neither. |

## A process point: deprecation notice

[The compatibility policy](compatibility.md#compatibility-and-deprecation-policy)
says a public v1 interface is deprecated in the changelog and documentation for
at least one minor release before it is removed.

No 1.x release has announced any of the changes above. The last release is
1.0.6, and `main` holds the additive 2.0.0 work unreleased.

| Option | What it means |
| --- | --- |
| **Release 1.1.0 first** (recommended) | Tag `main` as 1.1.0 before the break merges. It ships `triage`, the MCP server and the other additive work, and its changelog and documentation announce changes 1 to 5 and 7. `--sort-by rss` and `replay -o` print a notice on stderr that names the replacement. The roadmap already planned additive work as 1.x minors. Cost: one more release cycle, with its qualification, before 2.0.0. |
| Go straight to 2.0.0 | Skip the notice period. It needs the policy amended to say a major release may remove an interface without it. Cost: users first hear of the break in the release that makes it. |

## Not broken by 2.0.0

- **Explanation, recommendation, incident and snapshot schemas.** They keep
  their own version numbers and negotiation. An older agent and a newer
  collector, or the reverse, keep working as they do today.
- **Incident, history, session and trace files.** `replay` and `compare` read
  files written by 1.x.
- **Text, table and CSV output, and `top --watch`.** Not part of the contract,
  and not changed on purpose.
- **Helm values and collector metrics.** No value or metric name present in
  1.0.6 has been removed or renamed on `main`.
- **`top -o json` stays unlimited** (ADR 0034, decision 5).
- **`explain` and `recommend` documents.** They default to `--detail full`, so
  the document inside `data` is the 1.x one.
- **RBAC.** The API group and resource names do not change, so existing roles
  and bindings keep working.

`triage`, `schema` and the MCP tools already use the envelope, `Error`
documents and the new exit codes. They are not in any release, so they have no
earlier behaviour to break.

## Open details

These do not change which breaks are accepted, but the migration guide needs
them. They are settled when the envelope is built.

- Whether a failed `status -o json` or `doctor -o json` prints its partial
  document, an `Error` document, or both. ADR 0034 says one output document
  per command.
- Whether `history pod`, `compare`, `sample` and `session show` get new kinds
  or reuse existing ones (ADR 0034, "Not yet decided"). They have no structured
  output today, so either way is an addition.
- `session` accepts `-o compact` today. Whether it stays as a text format
  beside `json` and `yaml` is for A2 (issue 451).

## What this repository must change

The envelope breaks this repository's own scripts in the same way: about 50
calls in 23 scripts under `hack/`, and `.github/workflows/candidate.yml`, parse
`kubectl-memlens` JSON. They change in the same pull request as the envelope,
and the kind harness checks them (ADR 0034, "Consequences").
