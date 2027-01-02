# v1.1.0 release preparation

Prepared: 1 January 2027. Signed manifests and workflow results become the
artefact authority once a candidate tag freezes the source; this record does
not publish a release.

## Identity and scope

| Item | Status |
| --- | --- |
| Target stable version | `v1.1.0` |
| Proposed candidate | `v1.1.0-rc.1`; exact-tag approval remains required |
| Implementation baseline | `main` at `7be0459`: 116 pull requests merged since `v1.0.6` (#467 to #603), 108 into `main` and eight into another pull request's branch, plus this update |
| Candidate source | Must be the final reviewed preparation commit merged to `main` |
| Publication | No candidate or stable release published |
| Rollback reference | Published `v1.0.6` |
| Support | Existing standard EKS managed Linux scope; no new provider, runtime or terminal qualification. The local `rc-5000` scale profile was measured again |

## Why this is a minor release

The release adds commands, an MCP server, five snapshot schemas and three
diagnoses, and removes nothing. Every command, flag and chart value of
`v1.0.6` still works, no command drops a field from the document of a Pod it
could already read (that document can gain optional fields, such as
`cpuThrottling`, and a different diagnosis), and a `v1.0.6` agent, collector or CLI keeps working
beside a `v1.1.0` one.

The maintainer decided on 31 December 2026 to release `main` as `v1.1.0` before
any breaking change merges. The [list of breaking changes for 2.0.0](breaking-changes-2.0.md)
records that decision: the compatibility policy requires a deprecation notice
one minor release before a removal, and no 1.x release had announced one.
`v1.1.0` prints the two notices, and its changelog lists all six accepted
changes under "Deprecated".

The [roadmap](roadmap.md) had planned this work as `v1.1.0` to `v1.5.0`. It is
one release because it was built and verified on `main` as one programme. One
part of the roadmap's `v1.1.0` line is not in it: the versioned envelope for
every existing command. That is the breaking change, and it stays in 2.0.0. The
roadmap is corrected in this update.

## Included changes

The [changelog](../CHANGELOG.md) lists every user-visible change. In groups:

- **Triage.** `kubectl memlens triage` (#471, #473, #477, #485, #487, #518,
  #519), designed in ADR 0035, with the output contract of ADR 0034 (#468): one
  envelope, an `Error` document and exit statuses. Idle Pods are no longer
  called `slab-heavy` (#476).
- **MCP server.** `kubectl memlens mcp` with six tools, output schemas,
  resources and two prompts (#489, #492, #494, #495, #509, #510, #511), designed
  in ADR 0036.
- **Published schemas.** JSON Schemas, the `schema` command and the schemas in
  each release archive (#506, #517).
- **Agent output safety.** Tenant-chosen text kept out of sentences and emptied
  from typed fields when it fails its shape (#488, #491).
- **Containers that are not running.** Snapshot schema 9 and the `not-running`
  diagnosis (#496, #497, #498, #502, #505), ADR 0037.
- **Post-mortems.** Bounded evidence for removed containers (#534, #538 to
  #540, #542 to #544, #546), ADR 0038; evictions under snapshot schema 11
  (#552 to #555), ADR 0040.
- **History across a collector restart.** Snapshot schema 10: the agent's
  history buffer and replay (#545, #547 to #551), ADR 0039. The checks for
  this update found that the collector had refused replayed removed records
  carrying a CPU delta since snapshot schema 12 merged; #601 fixes that before
  any release carried it.
- **Older CLIs.** The upgrade check for this update found that the published
  `v1.0.6` CLI could not read a `v1.1.0` collector: its `doctor` refused the
  removed-record block in the cluster status, and the Node list, Pod history
  and Node analysis carried other fields it does not know. #603 leaves them
  out for a reader below the schema that introduced them, on both read APIs,
  before any release carried the fault.
- **CPU throttling.** Snapshot schema 12 and `cpu-throttled` (#556 to #559),
  ADR 0041.
- **Node pressure.** Snapshot schema 13, `explain node` and the `triage`
  section (#560 to #565, #570), ADR 0042.
- **Cost estimates.** `--prices` on `recommend` and `mcp` (#566, #569, #574,
  #576, #577), ADR 0043.
- **Deprecation notices.** `top --sort-by rss` and `replay -o` (#589, #590),
  after the 2.0.0 plan and the decision to release 1.x first (#467, #472).
- **Reliability and cost at scale.** The collector's readiness tolerance
  (#591), the Go memory limit at 65% for both components (#592, #595), cheaper
  cgroup parsing, walking and reading in the agent (#593, #594), and the
  1 January `rc-5000` record (#597).
- **Security updates.** Go 1.27.5 and `golang.org/x/net` (#503), the volume
  read refusal (#504), and the OpenTelemetry exporters at 1.48.0 (#598), which
  closes the eight Dependabot alerts open on 1 January 2027.
- **Dependencies.** Kubernetes modules 0.37.4 (#508), the terminal and MCP
  modules (#533, #541), trace module updates (#532, #573), OpenTelemetry 1.48.0
  (#598), pinned GitHub Actions (#481, #483), and builder and fixture digests
  (#522, #524 to #531, #535).
- **Agent guidance and evaluation.** The agent skill (#520) and the agent
  evaluation harness with its scenarios (#521, #536, #578 to #583, #588). The
  harness is a test tool and is in no release artefact.
- **Checks.** CodeQL on every pull request (#499), verifiers that fail when
  they crash under bash 3.2 (#537), offline chart validation (#575), the
  OOM-kill post-mortem fixture (#553), the soak's namespace removal (#596),
  mapping counts in the Node qualification's `doctor` failure (#600) and the
  reason in its terminal capture failure (#602).

## Compatibility and rollback

There is no stored data to migrate.

The chart changes:

- The default render is 34 resources, up from 33. The addition is the
  `kube-memlens-node-context-viewer` ClusterRole, bound to nobody, which used to
  be installed only with the optional node context component. The agent and the
  collector gain no permission.
- New optional values `agent.historyReplay.enabled` (`true`) and
  `agent.historyReplay.maxPods` (`256`). `helm upgrade --reuse-values` from
  `v1.0.6` keeps working.
- `GOMEMLIMIT` is 65% of the container memory limit for the agent and the
  collector. The agent's was 90% and the collector had none.
- The collector serves the Node record, list and analysis routes on every
  install.

The release machinery changes: each of the six archives carries a `schemas/`
directory (`.goreleaser.yml`), and the candidate and release workflows check
it. Asset names and counts do not change. `deploy/krew/memlens.yaml.tmpl` and
the promotion workflows are unchanged since `v1.0.6`. The runtime Dockerfile
changes only its Go builder image.

Behaviour that scripts and people can depend on does change. The changelog's
"Changed" section is the full list; the main points:

- Pods whose containers are not running are listed, with no byte fields in
  `top -o json`.
- `not-running`, `cpu-throttled` and `evicted` are new diagnosis names.
- Explanation sentences carry no tenant-chosen names.
- `explain -o json` can write explanation schema 7.
- Two CLI forms print a deprecation warning on stderr.

Mixed versions during an upgrade or rollback, from ADRs 0037 and 0039 to 0042:

- A `v1.1.0` agent posts at the schema a `v1.0.6` collector offers.
- A `v1.1.0` collector accepts schema 8 from a `v1.0.6` agent; those Nodes
  report no not-running containers, CPU evidence, pressure or replay.
- A `v1.0.6` CLI gets responses projected to its own schema (#603): its
  `doctor`, `status`, `top`, `explain`, `recommend pod` and `history pod` read
  a `v1.1.0` collector as they read a `v1.0.6` one.
- A request with no schema header, such as `kubectl get --raw`, is served as
  a schema 1 reader on every read.
- After a collector rollback, a post at a newer schema is refused once and the
  agent renegotiates.

Helm upgrade and rollback restart the collector. With `v1.1.0` agents and a
`v1.1.0` collector, agents replay their buffered history and removed-container
records to the new collector; `status` reports what was replayed. A rollback to
`v1.0.6` resets history as before. Follow the recorded Helm revision and
fresh-data checks in the [reliability runbook](runbooks/reliability.md#roll-back).

## Kubernetes versions

The [upstream page](https://kubernetes.io/releases/) on 1 January 2027 lists
release branches for 1.36, 1.37 and 1.38, and patches for 1.35 until
28 February 2027. Kubernetes 1.38.0 was released on 16 December 2026.

The CI kind matrix covers 1.35.5, 1.36.1 and 1.37.0. It does not cover 1.38:
kind's newest release, `v0.33.0` of 26 August 2026, ships node images up to
`v1.37.0`, and the `kindest/node` repository has no 1.38 tag. Step 7 of the
[pre-release gate](release-process.md#pre-release-gate) asks for the matrix to
move to the three supported minors, and that step is **not met** for 1.38.

This update therefore states the claim as tested: `v1.1.0` covers 1.35, 1.36
and 1.37, and the [support contract](compatibility.md) says that 1.38 is not
yet in it. The contract already holds that a new minor enters only after its
kind lane passes. A support-contract change is a release decision: the
maintainer confirmed this wording on 2 January 2027, and confirmed on the same
day that only the newest published stable `1.x` receives security fixes.

## Verification

The following preparation checks completed on 2 January 2027. They ran on a
clean checkout whose tree (`e089e8d`) is this branch as it stood before this
section was written, merged with `main` after #603 and with the OpenTelemetry
update (#598). Three things have changed since: this section; #599, which
adds the review bot's configuration (`.coderabbit.yaml`) and one line of
`CLAUDE.md`; and wording corrected after review in the changelog, the README,
`SECURITY.md`, `SUPPORT.md`, the support contract, the security model, the
roadmap and this record. None of these files is compiled, copied into the
runtime image or rendered by the chart. `README.md` is copied into each
release archive as text, and one sentence of it changed; no other of these
files is packaged. The checks were therefore not repeated for them; the link
check and the release, support, community, scale,
terminal and provider contract checks were run again on the final text. The
machine was kept awake and did not sleep during the run; an earlier run that
it slept through is discarded.

- `make -k check` ran every target. All passed except `check-trace-worker`,
  described below. Total statement coverage was 76.8%, against 76.0% for
  v1.0.6.
- `check-trace-worker` did not pass locally: the optional worker's SDK imports
  Linux-only packages, so its race tests cannot build on macOS, as for v1.0.2
  to v1.0.6. The Linux `Trace worker checks` workflow passed on `12c7fa6`,
  the head of #598 after `main` was merged into it.
- `govulncheck` v1.7.0 scans of the standard, trace and Linux/amd64 worker
  modules reported no vulnerabilities. Eight Dependabot alerts were open on
  the repository, all for the OpenTelemetry exporters below 1.48.0. GitHub
  marked all eight fixed when #598 merged, and none is open now. Secret
  scanning and code scanning had no open alerts.
- All 16 steps of the CI `Helm checks` job passed when run locally from the
  workflow file. The default render uses the `1.1.0` image, and the pinned
  kubeconform validator accepted all 34 rendered resources offline with no
  errors or skips.
- The pinned Trivy 0.72.0 configuration and secret scans of the tracked files,
  and the high and critical vulnerability scan of a freshly built runtime
  image, each exited 0. The image runs as UID/GID 65532 with the expected
  source, licence and revision labels.
- `hack/e2e-kind.sh` passed on a disposable kind cluster with every opt-in
  check: restricted CLI and terminal, agentless, authenticated ingestion,
  reliability, tenant-scoped reads and isolation, resource metrics, MemoryQoS,
  Pod resources, evidence discovery, triage, history replay, removed records
  and Node pressure. CI runs the last five only when a change matches their
  trigger rows. Mapping was 11 of 11 containers.
- Upgrade from the published `v1.0.6` chart and CLI archive, checked against
  the published checksums, on a disposable kind cluster: install 1.0.6,
  upgrade to this build, restart the collector once so that it holds a
  removed record and replayed history, then roll back to 1.0.6. Helm tests and
  `doctor --strict` from both CLIs passed at each stage. Against the new
  collector the published `v1.0.6` CLI ran `doctor --strict`, `status`,
  `top pods`, `top nodes`, `top namespaces`, `top workloads`, `explain pod`,
  `recommend pod`, `history pod` and `explain node`, and all ten passed. The
  first run of this check is what found the faults fixed by #601 and #603.
- Live release-environment, tag-ruleset and immutability checks
  (`hack/release/check_repository_settings.sh`) passed. No `v1.1.0` tag or
  release exists.
- Dependabot pull requests: #584 to #587 are replaced by #598; #482, #523,
  #571 and #572 stay open and are not part of this release.

Not covered by these checks:

- The Node qualification lanes run only in CI. Their network-policy lane
  failed twice on #598 before `main` was merged into it, with `doctor`
  reporting a mapping coverage warning, and passed once afterwards. The cause
  of the two failures is not known. #600 makes a later failure report the
  mapping counts.
- The 5,000-container scale profile was last run on `0a8b090`
  ([record](qualification-results/rc-5000-local-kind-2027-01-01.md)), before
  #598 and #600 to #603. It was not repeated on this tree.
- Kubernetes 1.38, as stated above.

## Remaining release gates

1. Review and merge this preparation update through the normal protected PR
   path. Complete required CI on the exact final `main` commit; that commit is
   the candidate source.
2. The changelog date is 2027-01-02, as the maintainer decided on 2 January
   2027. The candidate freezes it; change it in a reviewed update if the
   candidate is tagged on a later day.
3. Record the v1.1.0 adopter decision on
   [release evidence issue #50](https://github.com/danushkastanley/KubeMemLens/issues/50).
   The v1.0.6 decision does not carry over automatically.
4. With the maintainer's approval naming the exact tag, create the annotated
   `v1.1.0-rc.1` tag on the merged commit and dispatch the candidate workflow
   from it. The stable tag must not exist yet.
5. Check the generated candidate prerelease notes. Obtain independent
   protected-environment approvals and verify the candidate archives, image,
   chart, reproducibility, signatures, SBOMs, provenance, clean-consumer
   lifecycle and full draft inventory before publication. Confirm each archive
   carries its `schemas/` directory and that the shipped README files name no
   candidate.
6. Decide how long the candidate is left published before promotion. This
   release is much larger than any 1.0.x patch, and a period of use on the
   candidate is the only check that real clusters can add.
7. Obtain exact stable-tag and publication approval and promote the same
   candidate bytes through the existing workflow. Verify the stable draft and
   immutable publication before describing v1.1.0 as released.
8. After publication, confirm each channel:
   - the [Krew index update](release-process.md#krew-index-update) workflow
     succeeded and its pull request appeared on krew-index;
   - the [Homebrew tap](release-process.md#homebrew-tap) and the
     [Scoop bucket](release-process.md#scoop-bucket) committed the new
     version within a few hours, each after verifying the release;
   - [Artifact Hub](release-process.md#artifact-hub) lists chart `1.1.0`.

The [release process](release-process.md) remains authoritative. Append
post-freeze evidence and decisions to release evidence issue #50 without
rewriting historical records.
