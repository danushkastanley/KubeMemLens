# Support and compatibility contract

This is the canonical support contract for KubeMemLens. Other documents link here instead of defining their own provider, runtime, availability or retention promises.

The standard `v1.1.0` release provides read-only memory inspection with authenticated
agent writes and tenant-scoped reads. The essential AWS EKS evidence recorded
for v1.0.0 covers inspection, capture/replay, access isolation, recovery and
cleanup. v1.1.0 adds no provider, runtime or terminal claim. Its scale claim is
the local `rc-5000` profile measured again on 1 January 2027, on commit
`0a8b090`; the live scale row below says what that run does not cover.
[Send feedback through a GitHub issue](https://github.com/danushkastanley/KubeMemLens/issues/new/choose).

Historical provider, scale and terminal evidence remains bound to its recorded
artefacts and environment. Optional profiles retain their specific contracts;
standard release publication does not promote the separate eBPF extension.

## Current provider scope

The current support scope is one managed-provider profile: AWS EKS managed
Linux nodes with AL2023, containerd and amd64. Other providers and self-managed
environments are outside the current support scope.

The GKE and self-managed rows below record lifecycle runs against the
`v0.0.1-alpha.3` pre-release. They show what passed for that exact version and
environment; they are not a current support claim, and their status says
**Historical** to make that explicit.

## Status terms

| Status | Meaning |
| --- | --- |
| Implemented | The code path exists and has focused automated tests. |
| Locally verified | A repeatable kind or local runtime test passed. This does not prove a managed-provider profile. |
| Qualified | A reviewed, sanitised live result passed for the exact recorded artefacts and environment. |
| Qualification required | The profile is part of the intended v1 contract but cannot be claimed until its named ticket records a passing result. |
| Unsupported | The current deep-mode contract rejects or excludes the profile. This may be reconsidered after an architecture or provider-capability change and fresh evidence. |
| Deferred | The capability belongs to a later release and is not part of v1. |

## Recorded profile evidence

| Profile | v1 contract | Current evidence | Status |
| --- | --- | --- | --- |
| Kubernetes API | Upstream-maintained minor releases whose kind lifecycle lane passes. For v1.1.0 these are 1.35, 1.36 and 1.37. The 1 January 2027 preparation readback shows upstream release branches for 1.36, 1.37 and 1.38, with 1.35 patched until 28 February 2027. Kubernetes 1.38, released on 16 December 2026, is not yet in this contract: no kind node image exists for it, so no lane has run. | Required kind lifecycle CI covers all three current minors. Provider evidence records, but does not extend, the exact Kubernetes versions it exercised. | Locally verified |
| Deep-mode node base | Linux, cgroup v2, a readable `/sys/fs/cgroup`, DaemonSet scheduling and an enforcing NetworkPolicy-capable CNI. | Parser, walker and chart tests plus the [reviewed provider/runtime matrix](qualification-results/provider-runtime-0.0.1-alpha.3-b878c14/README.md). | Qualified |
| GKE Standard | COS with containerd and Ubuntu with containerd on amd64 Linux nodes. Support is limited to the exact recorded GKE, image, kernel, runtime and CNI versions. | Reviewed [COS](qualification-results/provider-runtime-0.0.1-alpha.3-b878c14/gke-cos-containerd-amd64/provider-qualification.json) and [Ubuntu](qualification-results/provider-runtime-0.0.1-alpha.3-b878c14/gke-ubuntu-containerd-amd64/provider-qualification.json) lifecycle bundles. | Historical (outside current support scope) |
| EKS managed nodes | AL2023 with containerd on amd64 managed-node-group Linux nodes. Bottlerocket is not claimed. | Reviewed [AL2023 lifecycle bundle](qualification-results/provider-runtime-0.0.1-alpha.3-b878c14/eks-al2023-containerd-amd64/provider-qualification.json). | Qualified |
| AKS node pools | Standard Ubuntu/containerd node pools are not supported by the recorded candidate. Azure Linux is also unclaimed. | The reviewed [AKS result](qualification-results/provider-runtime-0.0.1-alpha.3-b878c14/aks-ubuntu-containerd-amd64/provider-qualification.json) confirms that AKS supplied an empty request-header allowed-name list while the candidate required a named aggregation proxy and failed closed. | Unsupported |
| Self-managed containerd | Linux cgroup v2 on amd64 with containerd and the documented mount, scheduling and NetworkPolicy prerequisites. Support is limited to the recorded distribution, kernel and runtime. | Reviewed [containerd lifecycle bundle](qualification-results/provider-runtime-0.0.1-alpha.3-b878c14/self-managed-containerd/provider-qualification.json). | Historical (outside current support scope) |
| Self-managed CRI-O | One real amd64 Linux cgroup v2 CRI-O distribution. Recognising a CRI-O cgroup path in a fixture is not qualification. | Reviewed [CRI-O lifecycle bundle](qualification-results/provider-runtime-0.0.1-alpha.3-b878c14/self-managed-crio-amd64/provider-qualification.json). | Historical (outside current support scope) |
| Shared multi-tenant clusters | Supported only when authenticated agent writes, tenant-scoped reads and adversarial isolation tests pass. | The candidate contains the authenticated boundary, and the adversarial tenant-isolation suite passed on local kind `v1.35.5`, including NetworkPolicy removal. The legacy `v0.0.1-alpha.3` release does not have this boundary. | Locally verified |
| Collector availability | One best-effort, single-replica, in-memory collector with visible restart, partial, stale and history-loss states. | Automated state, retry, readiness and shutdown tests plus the local kind `v1.35.5` failure harness: API recovery 9s, stale transition 29s, agent recovery 7s, partial-rollout detection 4s, removed-Node recovery 15s and graceful shutdown 5s. Provider timing remains unqualified. | Locally verified |
| Live scale | Only the live container, node and refresh profile measured and published for the release candidate. Configured store ceilings are rejection bounds, not scale claims. | The [local `rc-5000` record](qualification-results/rc-5000-local-kind-2027-01-01.md) passed with 5,000 containers for 30 minutes on four-Node kind `v1.37.0`, on `0a8b090`. Three later changes to the collector in this release were not run at this scale: the OpenTelemetry update and the fixes for replayed removed records and for older readers. The [26 August 2026 record](qualification-results/rc-5000-local-kind-2026-08-26.md) on `v1.35.5` remains as history. Provider qualification does not turn this local density into a managed-provider scale claim. See the [scale gate](scale-qualification.md). | Locally verified |
| Linux terminal UI | xterm 390, Kitty 0.32.2 and Alacritty 0.13.2 on Ubuntu 24.04 arm64 at 80x24, 120x30 and 180x50; tmux 3.4 and OpenSSH 9.6p1 at 120x30. | The reviewed [terminal runtime matrix](qualification-results/terminal-runtime-e631f20/README.md), including 30-minute PTY and Kitty runs. | Qualified |
| macOS terminal UI | Apple Terminal, Ghostty, iTerm2 and Warp on supported Darwin CLI builds. | The Darwin arm64 PTY lifecycle passed, but no named macOS emulator completed the required real-emulator run. | Qualification required |
| Release artefacts | Signed CLI archives, a non-root multi-architecture Linux image and an OCI Helm chart, all tied to one immutable release identity. | The immutable [`v1.0.0-rc.1` release](https://github.com/danushkastanley/KubeMemLens/releases/tag/v1.0.0-rc.1) contains six checked archives, per-platform SBOMs, signed checksums, image/chart provenance and the signed candidate manifest. The clean consumer verified the exact image and chart digests through install, test, upgrade, rollback and uninstall. | Qualified |

CLI archives exist for Darwin, Linux and Windows on amd64 and arm64. The release workflow checks their construction, checksums and SBOMs. Archive availability does not prove every operating system and terminal combination; the terminal UI rows above define the interactive client claim. The deep-mode agent remains Linux-only.

KubeMemLens builds with Go 1.27. Darwin archives therefore require macOS 13 or later, matching the Go 1.27 runtime baseline.

[Kubernetes upstream maintains the latest three minor release branches](https://kubernetes.io/releases/). A new minor enters the general KubeMemLens API contract only after the automated kind matrix passes. Provider claims remain limited to their recorded Kubernetes versions unless a separate, explicitly approved requalification widens them. The oldest minor leaves at the next KubeMemLens release after upstream stops maintaining it. Historical provider evidence never extends an upstream end-of-life date.

Kubernetes 1.37 reached GA on 26 August 2026 and is part of the current upstream-maintained window. Kubernetes 1.38 reached GA on 16 December 2026 and enters this contract when a kind lane for it passes; 1.35 leaves at the first KubeMemLens release after 28 February 2027. The 1.35, 1.36 and 1.37 lifecycle lanes must remain green on the frozen candidate commit. This general API window does not widen any version-bound provider claim.

The [Kubernetes 1.37 release audit](kubernetes-1.37-audit.md) records final feature
defaults and the distinction between runtime compatibility and optional API
features that require separate implementation and qualification.

## Node-context qualification

The optional direct-kubelet Node-context producer has a separate qualification
contract. Historical cgroup provider rows above do not qualify its serving TLS,
Pod-bound audience, `nodes/stats` authorisation or refresh overhead.

| Node-context profile | Current status | Required evidence |
| --- | --- | --- |
| Local kind 1.36.1 and 1.37.0 | Locally verified | Owned-fixture preflight, fixed workload and overhead measurements, projected credential rotation and lifecycle recovery. Fixture TLS and Node re-registration do not prove provider TLS or machine replacement. |
| GKE Standard | Outside current support scope | Historical tooling retained. |
| EKS managed Linux | Locally verified implementation | Earlier cgroup results do not establish Node-context behaviour. |
| AKS Linux | Outside current support scope | Historical tooling retained. |
| Self-managed Linux | Outside current support scope | Historical tooling retained. |

See the [Node-context qualification protocol](node-context-qualification.md) for
the digest-bound profiles, budgets, privacy rules, review gate and expiry.
Neither an unrun profile nor a local result adds a managed-provider support claim.

## Unsupported and deferred profiles

| Environment or capability | v1 position | Reason |
| --- | --- | --- |
| GKE Autopilot | Unsupported for deep mode | Autopilot does not allow the required read-only `/sys/fs/cgroup` hostPath. |
| EKS Fargate | Unsupported for deep mode | Fargate does not run DaemonSets. |
| AKS standard node pools | Unsupported for the recorded candidate | AKS reported no request-header proxy client-name constraint. The candidate deliberately requires a named aggregation proxy and fails closed rather than trusting forwarded identity under a wider CA-only rule. |
| AKS virtual nodes | Unsupported for deep mode | DaemonSets do not schedule to virtual nodes and NetworkPolicy support is limited. |
| Windows worker nodes | Unsupported for deep mode | The agent and cgroup reader are Linux cgroup v2 components. |
| cgroup v1 | Unsupported | KubeMemLens has no cgroup v1 parser or deployment path. The agent checks the mounted cgroup root on every scan. On a cgroup v1 node, or a hybrid node whose memory controller is on v1, it does not walk the tree: it reports the node with `cgroupVersion` `v1` and no containers, and logs the version once. `kubectl memlens doctor` fails its `cgroup mode` check and says how many nodes use cgroup v1, and `kubectl memlens status` adds a `cgroup version` line. Those nodes have no container memory evidence; this is not the same as running no containers. A cgroup root that cannot be read, or that is neither a cgroup v2 nor a cgroup v1 hierarchy, is still a scan failure and nothing is published for the node. |
| Provider modes without an enforcing CNI | Unsupported for v1 deep mode | The standard profile requires NetworkPolicy enforcement, although NetworkPolicy is not tenant authorisation. |
| High-availability collector or durable history | Deferred | v1 deliberately uses one in-memory collector. |
| Restricted or agentless mode | Development preview with local validation; managed-provider qualification pending | [Working-set workflows](restricted-mode.md) have a separate source and completeness contract. |
| eBPF tracing, process inspection and path telemetry | Deferred | The [R6 candidate failed the local idle budget](ebpf/IDLE_LOCAL_QUALIFICATION.md). No trace profile is supported; packaging, independent review and other qualification gates remain open. |
| Automatic remediation or workload mutation | Unsupported | KubeMemLens is read-only. |

The provider restrictions above are sourced and exercised by the [qualification runbook](qualification.md). They describe the current deep-mode candidate, not an irreversible promise about future architectures. The project will not add a privileged or weaker-authentication workaround merely to turn a restricted profile into deep mode.

Restricted provider results are tracked separately from deep deployment results:

| Restricted profile | Qualification |
| --- | --- |
| Local kind | CLI/TUI and incident workflows exercised with a controlled Metrics API; fixture behaviour does not prove provider accuracy. |
| GKE Autopilot | Unqualified; no approved restricted-mode provider run recorded. |
| EKS Fargate | Unqualified; no approved restricted-mode provider run recorded. |
| AKS virtual nodes | Unqualified; no approved restricted-mode provider run recorded. |

The [restricted qualification runbook](restricted-qualification.md) records exact
versions, binary digests, served sources, permissions and unavailable operations.
The harness does not grant permissions or install node workloads.

## Multi-tenant security boundary

Shared multi-tenant clusters are a mandatory v1 threat environment. The candidate has local application-boundary evidence; provider and enforcing-CNI claims remain limited to their exact qualification rows.

The legacy `v0.0.1-alpha.3` release separates read and ingestion ports but does not provide the complete boundary. The candidate routes production reads and writes through the Kubernetes aggregated API, validates forwarded identity, delegates exact authorisation and filters namespace data before aggregation. The production chart exposes only TLS port `443`; it has no legacy direct workload-read or collector-metrics Service path.

The v1 shared-cluster claim requires all of the following:

- every collector read must have an authenticated principal and a server-side namespace or cluster-scope decision;
- every snapshot write must authenticate the agent, bind it to the expected node and reject replay or forged-node data;
- direct HTTP, service proxy, history, comparison, capture and metrics paths must preserve the same boundary; and
- an adversarial isolation suite must prove isolation with NetworkPolicy present and removed.

TUI filters, namespace selection, Kubernetes service-proxy permission and NetworkPolicy reachability are not substitutes for application authorisation.

The implemented interface is defined in the [authentication and authorisation architecture](security/authentication-and-authorisation.md), [ADR 0004](adr/0004-use-kubernetes-aggregation-for-authentication.md), the [tenant read runbook](runbooks/tenant-scoped-reads.md) and the [tenant isolation validation record](security/tenant-isolation-validation.md). A new or widened provider-specific shared-cluster claim requires reviewed provider and enforcing-CNI evidence.

## Availability and history

The v1 collector contract is best effort:

- exactly one collector replica holds independent in-memory state;
- there is no database, persistent volume, replica consensus or high-availability promise;
- a collector restart or upgrade loses current snapshots, event-delta baselines and recent history;
- agents repopulate current state on their next successful post;
- the API and TUI must report rebuilding, partial, stale and unavailable states instead of presenting missing evidence as healthy; and
- recovery timing, readiness and failure-state evidence are recorded in the reliability contract.

The [reliability and availability contract](reliability.md) defines the probes, states, retry and shutdown bounds. Its [operator runbook](runbooks/reliability.md) covers agent, API, collector, node and partial-rollout failures. These contracts do not add collector replication or persistence.

Default Pod history is retained in collector memory for at most 15 minutes, with at most 181 points per Pod instance and 1,000 series in total. One history lookup returns at most 20 Pod instances. Operators may configure lower limits. Higher limits require measured capacity evidence and remain bounded.

An incident capture is a separate local file, not collector retention. KubeMemLens writes it with mode `0600`, refuses replacement without explicit confirmation and leaves retention and deletion to the operator.

## Data and metadata exposure

Kubernetes names and runtime identifiers can reveal tenant and workload structure. Treat every collector read and capture as sensitive operational data even when it contains no application payload.

| Surface | Data present | Retention and visibility rules |
| --- | --- | --- |
| Agent ingestion | Node, namespace, Pod, Pod UID, container, container ID, cgroup path, bounded labels, resource and owner context, sample times, memory composition, boundaries, pressure and event counters. | Current state and selected Pod history stay in collector memory. The candidate requires authenticated, node-bound ingestion. |
| Collector read API | Container, Pod, namespace, workload and node names; raw runtime identifiers and cgroup paths on container records; Kubernetes context; current memory evidence; bounded Pod history. | The candidate requires namespaced or explicit cluster RBAC through the aggregated API. The legacy `v0.0.1-alpha.3` release remains cluster-wide for any caller that can reach it. |
| CLI and TUI | Authorised API data needed for the selected view, including Kubernetes names and memory evidence. | Interactive views may show identifiable names. They must not broaden the caller's server-authorised scope. |
| Collector metrics | Namespace, Pod and node names by default; container names only when container metrics are enabled. Memory, diagnosis, event and freshness values are exported. | The secure profile requires the separate metrics-reader role. No KubeMemLens persistence. The operator's metrics system controls retention. Pod UID, container ID, cgroup path, image, file path, owner reference and arbitrary labels are excluded. |
| Agent metrics | Scan, post, mapping, duration and cache counts. | No namespace, Pod, container, cgroup or node labels. |
| Logs | Node names, bounded counts, operational errors and configured limits may appear. | Candidate error text requires review before sharing. Tests prove that credentials, Pod UIDs, container IDs, raw label maps, cgroup paths and file paths stay out of logs. |
| Default deep incident capture (schemas 1 and 2) | Capture-local aliases such as `namespace-1`, `pod-2`, `node-1`, `container-1` and `deployment-1` in place of every namespace, Pod, node, container, owner and workload name; owner and workload kinds, phase, QoS class and termination reason; memory evidence; optional bounded history. | Pod UIDs, container IDs, cgroup paths, label maps and the runtime class name are removed. The file holds no mapping back to real names: aliases are numbered per file, and `replay` lists them. Memory values, timings and kinds can still describe a workload, so the result is redacted, not anonymous. Files written by earlier versions are marked redacted but keep real names; they still replay and compare. |
| Default restricted incident capture (schema 3) | Pod, namespace, node, container and workload display names; memory evidence. | Pod and Node UIDs and label maps are removed. See [restricted incidents](restricted-incidents.md). |
| Sensitive incident capture | Real names plus Pod UID, container ID, cgroup path and bounded labels. | Requires `--include-sensitive`, stays local and must not be attached to a public issue without manual redaction. |
| File, process and volume names | File and process names are not collected. Optional caller-authorised volume views include volume/PVC names. | Volume schema 6 responses and explicit sensitive schema-5 incidents carry authorised identities; default volume captures use local aliases. Names remain excluded from default metrics, logs and redacted captures. |

KubeMemLens does not send product telemetry or copy cluster data to a hosted service.

## Compatibility and deprecation policy

- Stable v1 CLI flags, collector API paths, schema fields and Helm values follow semantic versioning.
- A v1 schema may add optional fields. Removing a field, changing its meaning or changing its type requires a new schema or API major version.
- A public v1 interface is deprecated in the changelog and documentation for at least one KubeMemLens minor release before removal. A critical security fix may remove an unsafe path sooner, with a release note and migration instruction.
- The release candidate may still change before stable promotion. Any replacement candidate must state incompatible changes in its release notes.
- Kubernetes, provider and runtime evidence applies only to the recorded combination. `reviewDueAt` reports advisory freshness; passing evidence does not expire into a release failure. A change to the Kubernetes version, node image family, kernel, runtime major, cgroup mode, CNI policy behaviour, chart privileges, authentication boundary or collection path must narrow the affected claim unless maintainers explicitly approve a new opt-in qualification run.

### Deprecated interfaces

These still work and print a one-line warning on stderr that names the replacement. Standard output is unchanged. They are removed or change meaning in 2.0.0; the full list of 2.0.0 changes is in [breaking changes in 2.0.0](breaking-changes-2.0.md).

| Deprecated | Use instead | In 2.0.0 |
| --- | --- | --- |
| `top --sort-by rss` | `--sort-by anon` | `rss` is rejected as an unknown sort field |
| `replay --export-schema <n> -o <file>` (or `--output`) | `--export-file <file>` | `-o` selects an output format, as on other commands |

## Changing this contract

A pull request that adds, widens or removes a support row is a release decision. It must:

1. update this file and the changelog;
2. name the exact profile and its evidence;
3. link a reviewed, sanitised qualification result for any new support claim;
4. update installation, security or release notes when operator behaviour changes; and
5. pass the release documentation gate and clean-consumer checks before publication.

One passing provider run supports only the recorded profile. Live-cloud qualification is not scheduled, run in CI or repeated automatically for releases. A manifest render, fixture, binary archive or configured safety ceiling is not provider, scale or terminal evidence.

## Report a compatibility gap

Use the compatibility issue form and submit synthetic or redacted evidence. Include KubeMemLens, Kubernetes, kernel, runtime, operating system and cgroup-mode versions. Never attach credentials or unredacted production identifiers.

Volume correlation uses snapshot schema 6 and incident schema 5. Older snapshot
schemas project out I/O pressure and binding references; earlier incident domains
retain their meanings. Workload volume reads are an independent opt-in profile.
See [volume context](volume-context.md) for disclosure and compatibility details.
The local hostpath CSI fixture does not qualify EBS, GCE PD or Azure Disk CSI.
Usage, health and source availability remain separate provider capabilities;
no storage-operation latency support is claimed.

### Optional Node topology

[NUMA and HugeTLB context](node-memory-topology.md) uses snapshot schema 7 and
explicit Node incident schema 7. Ordinary memory quantities and schema-4 Node
captures are unchanged. The profile adds read-only host source mounts and a
separate, unbound Node topology reader role. Local source evidence is not a
managed-provider compatibility claim.

### Pod cgroup evidence

Snapshot schema 8 adds the Pod's own cgroup (`memory.current`, `memory.max`
and `memory.events.local`) and the `zswap` and `oom_group_kill` values that
the kernel already reports. Older snapshot schemas project all of it out, so
schema 7 and earlier readers, agents and collectors see what they saw before.
Incident schemas 1, 2 and 5 never contain it. Per-Pod HugeTLB is not
collected. No permission, host mount or chart value changes. See
[ADR 0032](adr/0032-observe-the-pod-cgroup-under-snapshot-schema-8.md).

### Containers that are not running

Snapshot schema 9 adds `notRunning`: the containers Kubernetes places on the
Node that are waiting, such as in `CrashLoopBackOff`, or that terminated with
a non-zero exit code, such as `OOMKilled`, and that had no cgroup to measure.
Each entry carries the container's state, its Kubernetes context and, when the
agent could read it, the Pod's own cgroup. It carries no memory, so nothing
that sums, ranks, stores or exports memory reads it as zero. A Pod whose
containers are all in that list is listed at schema 9 with no measured memory.

Older snapshot schemas project all of it out: a schema 8 or earlier reader sees
exactly what it saw before, and a Pod with no measured container is not listed.
An agent at schema 9 posting to an older collector negotiates down and leaves
the list out; an older agent posting to a newer collector sends none. Metrics,
workloads and namespaces do not include these containers. History has no points
for a Pod with nothing measured: at schema 9 its series is empty, and `history
pod` says why. Incident files of every schema leave these containers out, and
schemas 1 and 2 say so in a caveat; a capture of one Pod with nothing measured
is refused. The CLI asks for schema 9: `top`, `triage`, `explain`, `recommend`,
the terminal UI and the MCP tools show a Pod with no measured memory as not
running, never as zero bytes. A `top` row for such a Pod has no byte fields in
JSON or YAML and empty byte cells in CSV; every row with a container that is not
running carries `notRunning`. A Pod summary (`?summary=true`, which the terminal
UI's table reads when it uses the aggregated API; a direct collector connection
reads full Pods) keeps no nested evidence: for a Pod
with a measured container it leaves out the containers that are not running, so
its restart count and last termination cover the measured containers only. The
full Pod, which `top`, `triage`, `explain` and `recommend` read, counts both.
Against an older collector it negotiates down and
shows what it showed before. Only cgroup v2 Nodes report the list. No permission,
host mount or chart value changes. See
[ADR 0037](adr/0037-report-containers-that-are-not-running-under-snapshot-schema-9.md).

### History replayed by agents

Snapshot schema 10 lets an agent's snapshot post carry a `replay` page beside
the snapshot: up to 20 Pod series of the history the agent buffered for its own
node. An agent sends pages only after it adopts a new collector generation, and
only points older than the first snapshot that generation accepted from it. The
collector marks every point it takes as `replayed`.

A page may also carry up to 20 removed-container records (`removed`): the last
entry the agent held for a container its node stopped listing. This is part of
schema 10 as first released; no released version has schema 10 without it.

An agent at schema 10 posting to an older collector negotiates down, sends no
page and keeps its buffer. An older agent posting to a newer collector sends
none, and that node's history starts again as before. A reader below schema 10
is given live points only, exactly as before. The CLI asks for schema 10:
`history pod` and the MCP Pod history tool show replayed points, each marked
(`replayed` in structured output), and `status` reports the replay in
`store.reliability.history.replay`, an optional block that an older collector
does not send. Against an older collector the CLI negotiates down and shows
what it showed before. Metrics, baselines, `history trends` and current
readings never use replayed points. No permission, path, port or host mount
changes. See
[ADR 0039](adr/0039-replay-a-bounded-history-window-from-agents.md).

### What an older CLI is given

A CLI refuses a field it does not know, so the collector leaves out of each
read what the reader's snapshot schema cannot represent, through the
Kubernetes API and through its own API (`--collector-url`). Below schema 10 the
cluster status has no `store.removed` and no
`store.reliability.history.replay`, and a Pod's history has no
`reliability.replay`. Below schema 13 a Node's status has no `pressure`, and a
Node analysis has no `pressure` section and no CPU or I/O column on a
contributor. The `v1.0.6` CLI asks for schema 8: its `doctor`, `status`,
`top`, `explain pod`, `recommend pod` and `history pod` read a `v1.1.0`
collector as they read a `v1.0.6` one.

A request with no `X-KubeMemLens-Snapshot-Schema` header is served as a schema
1 reader, on every read of both APIs. `kubectl get --raw` sends no header, so
it shows none of the fields above and no `store.nodeContext`; use
`kubectl memlens status -o json`, or send the header, to see them. Before
`v1.1.0` the collector's own `/api/v1/nodes` and `/api/v1/debug/store` ignored
the header and always gave the newest document.

### Listing removed Pods

A list of Pods with `removed=true` returns the removed Pods of the scope whose
last recorded state was an OOM kill or an eviction, as `RemovedPodMemoryList`,
at most 100 with a count of the rest. `since` is a duration of at most one
hour. It is authorised as the list of Pods it is, so no role changes. It is
served at snapshot schema 11 and above; an older reader gets 404. A collector
from before this read ignores the parameter and returns the ordinary list,
which the CLI does not take for removed Pods: `triage --since` then reports
`removed-pods-not-available`. The collector's own API (`--collector-url`) does
not serve the list.

### CPU quota and throttling

Snapshot schema 12 adds a `cpu` object to a container's memory evidence and to
the Pod cgroup: the quota and period from `cpu.max`, and the cumulative usage
and throttling counters from `cpu.stat`. It also adds a container's CPU
request and limit to its context, read from the Pod spec the agent already
lists. The collector sets the change between two snapshots of the same
container, and refuses a snapshot that claims one. A value that was not read
is marked not known; it is never zero by default. A cgroup v1 node reports
none of it.

An agent at schema 12 posting to an older collector negotiates down and leaves
all of it out, of its snapshot and of any removed record it replays. An older
agent sends none. A reader below schema 12 is given every value without it.
The collector refuses it below schema 12. Incident files do not keep it; an
export records a caveat.

The `cpu-throttled` diagnosis reads this evidence, in `explain pod`, `triage`,
`recommend pod`, the dashboard and the MCP tools. With an agent or collector
below schema 12, or on a cgroup v1 node, there is no evidence and no Pod is
diagnosed as throttled; nothing else changes. The `Explanation` and
`Recommendation` schemas also admit an optional `cpu` object under
`cgroup.memory`, because they share the type; nothing sets it today. See
[ADR 0041](adr/0041-diagnose-cpu-throttling-under-snapshot-schema-12.md).

### CPU pressure and Node pressure

Snapshot schema 13 adds `cpuPressure` to a container's evidence and to the Pod
cgroup, read from `cpu.pressure`, and `nodePressure` to an agent's snapshot:
the Node's memory, CPU and I/O pressure, read from the root cgroup's three
pressure files. Those report for the whole Node what `/proc/pressure` does, so
the agent needs no new mount. Each reading has its own state; a file that is
missing or cannot be read is never reported as zero. The collector sets the
change in a cgroup's stall time between two snapshots, and refuses a snapshot
that claims one.

An agent at schema 13 posting to an older collector negotiates down and leaves
all of it out. An older agent sends none. A reader below schema 13 is given
every value without it; schema 12 keeps the CPU quota and throttling. The
collector refuses it below schema 13. Incident files do not keep it; an export
records a caveat.

A container's `cpuPressure` is served to a schema 13 reader. The Node's
pressure is not served as it was read: node analysis interprets it, and
`explain node` reports each resource under pressure with its contributors
(see [Node memory analysis](node-memory-analysis.md#node-pressure-from-the-agent)).
A Node whose agent predates schema 13 has no pressure evidence from this
source. See
[ADR 0042](adr/0042-report-node-pressure-and-its-contributors-under-snapshot-schema-13.md).

### Evictions and disruptions

Snapshot schema 11 adds `podDisruption` to a container's context and
`disruption` to a Pod's context: whether Kubernetes reports the Pod as evicted,
the resource and cause the agent classified from the kubelet's message, and the
reason of the Pod's `DisruptionTarget` condition. The agent reads these from
the Pod status it already lists; no permission, path, port or host mount
changes.

Kubernetes usually reports an evicted Pod's containers with no container ID.
At schema 11 the agent reports them all the same, which no earlier schema
allows, and the collector accepts an empty `containerID` only for an evicted
Pod.

An agent at schema 11 posting to an older collector negotiates down and leaves
the object out, of its snapshot and of any removed record it replays, along
with every entry that has no container ID. An older
agent posting to a newer collector sends none, and its Pods are diagnosed as
before. A reader below schema 11 is given every value without the object: an
evicted Pod reads there as `not-running`. The collector refuses the object below schema 11, and any
value outside its vocabulary. The CLI asks for schema 11: `explain pod`,
`recommend pod`, `triage`, the dashboard and the MCP tools give the diagnosis
`evicted` for an evicted Pod. Against an older collector the CLI negotiates
down, and an evicted Pod is not named as evicted, as before. Incident files do
not keep the object. An export to incident schema 1 or 2 that drops it records
a caveat; a volume incident leaves it out as it does schema 8 evidence. See
[ADR 0040](adr/0040-identify-evictions-in-post-mortems-under-snapshot-schema-11.md).
