# Security Model

The optional Node-context design has a [separate permission and data contract](node-context.md)
and [threat review](security/node-context-threat-review.md). Its producer is not
yet enabled. Standard agent permissions are unchanged.

KubeMemLens is privacy-first and local-first.

## Standard release profile

The standard `1.x` profile reads local cgroup sample files, node cgroup v2 memory files, Kubernetes pod/node metadata, and collector snapshots from the in-cluster collector. From `v1.1.0` the agent also reads `cpu.max`, `cpu.stat` and `cpu.pressure` beside each cgroup's memory files, and the Node's memory, CPU and I/O pressure from the root cgroup, through the same read-only mount. It does not send telemetry and does not include SaaS behaviour.

From `v1.1.0` two things are kept in memory that were not before, and neither is written to disk. The collector keeps the last recorded evidence of a removed container, at most 2,000 records and 8 MiB by estimate: reads stop returning a record one hour after its removal, and the collector deletes it from memory the next time it stores an agent's snapshot after that, so while no snapshot is stored it can stay in memory longer ([ADR 0038](adr/0038-retain-bounded-evidence-for-removed-containers.md)). Each agent keeps a bounded copy of its Node's recent Pod history and removed-container records, to give back to a restarted collector ([ADR 0039](adr/0039-replay-a-bounded-history-window-from-agents.md)). Reads of removed-container records apply the same namespace authorisation as live reads, and an agent's buffer is sent only to the collector.

The legacy `v0.0.1-alpha.3` release is not suitable for shared multi-tenant clusters. The candidate authenticates node agents and operator reads through the Kubernetes aggregated API and enforces namespace or explicit cluster scope at the collector. Its local adversarial isolation result does not widen the exact provider and enforcing-CNI claims in the [support and compatibility contract](compatibility.md#multi-tenant-security-boundary).

The implemented v1 security interface validates the aggregation proxy, delegates an uncached exact `SubjectAccessReview`, filters namespace data before aggregation and binds writes to Pod and node identity. It is documented in [ADR 0004](adr/0004-use-kubernetes-aggregation-for-authentication.md), the [authentication and authorisation architecture](security/authentication-and-authorisation.md), the [tenant read runbook](runbooks/tenant-scoped-reads.md) and the [threat model](security/KubeMemLens-threat-model.md).

With the Kubernetes 1.37 libraries, both authoriser entry points use this same
unconditional decision path. The conditions-aware entry point does not bypass
identity validation or issue a second access review. The collector does not
evaluate conditional grants; such evaluation returns denial and an explicit
unsupported error. Delegated errors remain sanitised and cannot become an allow.

## Host Access

DaemonSet mode uses a read-only hostPath mount for `/sys/fs/cgroup`. This path is sensitive because it exposes node-level cgroup and container metadata. The chart keeps the root filesystem read-only by default and does not mount host `/proc`.

## Permissions

The candidate stays cgroup-read focused. It does not require privileged containers in its qualified profiles. The agent ServiceAccount needs `get`, `list`, and `watch` access for Pods across namespaces so it can map cgroups to Kubernetes metadata. It also has `get` on Nodes so each agent can read only its scheduled node's MemoryPressure condition; the client caches that GET for 30 seconds. Kubernetes RBAC cannot restrict a ClusterRole's `get` verb dynamically to the Pod's node name, so a compromised agent token could read another Node object. The agent code never lists or watches Nodes. The collector receives a separate projected token that can read the aggregation authentication ConfigMap, create SubjectAccessReviews and list core Nodes for expected-agent coverage. It cannot read Pods, Secrets or workload objects.

Top-level workload resolution adds `get` only for ReplicaSets and Jobs. The agent follows only direct owner references from Pods already scheduled on its node: ReplicaSet to Deployment and Job to CronJob. Successful lookups are cached for five to six minutes in a bounded 2,000-entry cache; the lifetime is spread per owner so that owners first seen together are not all read again together. A failed lookup is not repeated for 30 seconds, and an owner that was already known stays in use for up to ten minutes if it cannot be refreshed. Before each scan the agent spends at most two seconds on these reads and its Node read, separately from the scan timeout, so a slow API server delays workload context and never the cgroup scan. Owners not resolved in that time are resolved by later scans. It does not list or watch these workload resources. Kubernetes RBAC cannot constrain these `get` permissions to only names referenced by local Pods, so this is an explicit metadata-read trade-off surfaced by `doctor`.

The agent and collector use separate ServiceAccounts and explicitly projected rotating tokens. The collector token can read aggregation authentication configuration, submit SubjectAccessReviews and list Nodes. Production code retains only Linux Node names from that list; a compromised collector could read the full Node objects allowed by Kubernetes RBAC. It cannot read workload resources or Secrets. Both workloads run as non-root with the runtime-default seccomp profile, privilege escalation disabled, all Linux capabilities dropped, a read-only root filesystem by default, and explicit memory limits.

Pod watch data supplies requests, limits, QoS, restart/termination state, phase, creation time, runtime class, labels, memory-backed `emptyDir` counts/aggregate limits, and direct controller ownership to local explanations. Volume names are not collected. The agent sends at most 64 labels for a Pod and omits any label whose key or value is longer than 253 bytes. The `profiling.kubememlens.io/<container>` labels of the Pod's own containers, which KubeMemLens itself reads, are kept first; the rest follow in key order. KubeMemLens evaluates selectors against the labels it was sent, so for a Pod with omitted labels a selector that requires an omitted label does not match, and one that excludes it (`!key`, `key!=value`, `key notin (...)`) does match, unlike `kubectl`. It likewise omits a direct owner or resolved top-level workload whose kind is longer than 64 bytes or whose name is longer than 253, and a runtime class name or termination reason longer than 64 bytes, and reports at most 256 memory-backed `emptyDir` volumes, counting those without a size limit first so that an unbounded volume is never reported as limited; the total of known size limits still covers every limited volume the Pod declares. These are the collector's limits: it rejects a whole node snapshot that exceeds one, so the agent stays inside them and one Pod's metadata cannot take its node's snapshot over them. A snapshot has no field for an omitted value, so an omitted owner, runtime class or label reads as absent; the agent counts the Pods it reduces in `kubememlens_agent_metadata_reduced_pods`. Label maps are bounded again by snapshot request limits. They support local Kubernetes label selection but are not emitted as Prometheus labels or included in default redacted incident bundles. The cached own-node GET adds MemoryPressure and allocatable-memory context. Bounded owner GETs add the top-level workload, and `doctor` reports both Node and workload-owner permission failures.

The CLI and TUI use the user's kubeconfig to access virtual `memory.kubememlens.io` resources through the Kubernetes API server. Namespace RoleBindings grant only that namespace. All-namespace, node and cluster-status reads require the separate cluster-viewer role. Metrics require another explicit role. Direct HTTP and Service-proxy client code remains only for controlled pre-v1 rollback and is not enabled by the production chart.

Text in a response is untrusted, whichever transport returned it. Before anything is displayed or exported, the CLI and TUI replace terminal control, format and line-separator characters in every decoded string with U+FFFD, so a name cannot send escape sequences to the operator's terminal or into CSV output, and a capture of it can still be written. The content of the metrics resource is Prometheus exposition text and is passed through unchanged.

The collector remains cluster-internal. KubeMemLens does not expose it through an external load balancer or create a port-forward automatically.

Authenticated reads, workload metrics and agent writes enter through the Kubernetes API server and TLS Service port `443`. The collector Pod retains a data-free health listener on port `8080`, but the secure Service exposes neither that port nor plaintext ingestion port `8081`. NetworkPolicy permits control-plane traffic to the extension port because managed control-plane source ranges are not portable; authentication and exact delegated authorisation remain the boundary if NetworkPolicy is absent.

The collector defaults to at most 5,000 node records, 100,000 current container snapshots, 1,000 history series, 500 identities per read page, 16 MiB of encoded JSON per response and four admitted authenticated reads. Keyset selection retains bounded identities instead of copying the full authorised view; Pod and workload nested evidence has a separate byte budget, and aggregate construction is serialised. Cluster status counts immutable shards without copying container records. The metrics view retains only aggregates permitted by both its entity limits and response budget, and reports dropped levels when the response budget is tighter. A capacity breach is rejected and counted rather than silently dropping or growing state. `doctor` reports storage bounds and warns near a ceiling. Operators should size them below the collector Pod's tested memory budget.

## Metrics Exposure

The aggregated metrics resource exposes namespace names, pod names, container names only when container metrics are enabled, node names, memory buckets, memory event counts, and KubeMemLens diagnoses.

Agent metrics contain only scan outcome, duration, mapping totals, post outcomes, and metadata-cache size. They do not contain workload or node identifiers, but their node-local aggregate counts can still reveal workload density. The chart therefore binds this endpoint to Pod-local loopback, does not advertise a metrics port and adds no scrape annotations. An explicit non-loopback CLI override is a reviewed local-development choice, not part of the shared-cluster profile.

The endpoint intentionally does not export pod UID, container ID, cgroup path, image, file path, owner references, or arbitrary Kubernetes labels in the v1 candidate. Container metrics are disabled by default to reduce metric cardinality.

Metrics require `get` on the cluster-scoped KubeMemLens metrics resource. The cluster-viewer role does not include that permission. The production chart exposes no direct collector `/metrics` route or `ServiceMonitor`.

## Telemetry

There is no telemetry by default and the CLI does not make external network calls. The authenticated metrics resource is local to the user's cluster. Any future export path should remain explicit and local to the user's infrastructure unless the project intentionally adds a separate hosted product.

## Collector Storage

The collector stores latest snapshots and bounded recent Pod history in memory only. It has no database or persistent long-term retention.

An agent can give a new collector generation back the Pod history it buffered for its own node ([ADR 0039](adr/0039-replay-a-bounded-history-window-from-agents.md)). The page rides on the agent's authenticated snapshot post, so it is trusted as that node's live snapshot is and no further. The collector takes a series only for the node the request is authenticated for, only points older than that node's first live snapshot in this generation and inside the history window, and each series once. It applies the same series, point, text and size limits as to live data, marks every point it takes, and never lets one change a current reading, a baseline or a total. The same page can carry removed-container records, and the same limits hold: a record is checked as a live container entry of that node is, taken only if its removal is older than the node's first live snapshot in this generation and inside its one-hour retention, never for a container the node lists now, and never over a record the collector already holds. It counts against the removed-record ceilings and is marked. So an agent can add to the recent past of its own node and to nothing else; it cannot rewrite what this generation has seen, write for another node, or reach further back than the history window.

The [data and metadata exposure contract](compatibility.md#data-and-metadata-exposure) lists the identifiers present in ingestion, reads, metrics, logs and captures. A default deep, volume or history capture replaces Kubernetes names with capture-local aliases; a default restricted capture still contains them. No redacted capture is anonymous: memory values, timings and kinds remain.

## Build and supply chain

CI verifies modules, runs `govulncheck`, reports Go statement coverage, scans committed configuration and secret patterns, builds the actual scratch runtime image, and fails on high or critical image vulnerabilities. Release tags repeat the runtime-image vulnerability scan before publishing the multi-architecture image.

The scanner itself is part of the threat model. Trivy `0.72.0` is invoked as an official container pinned by SHA-256 digest rather than through a mutable action tag. This follows Aqua Security's [2026 supply-chain incident guidance](https://github.com/aquasecurity/trivy/security/advisories/GHSA-69fq-xp46-6x23), which identifies digest-pinned images as unaffected. Scanner version or digest changes require normal dependency review.

## Operational Logs

Agent scan logs report a bounded failure reason and count rather than the raw cgroup error. This keeps cgroup paths, Pod UIDs and container IDs out of logs even when a filesystem read or parse fails.

## Incident Bundles

Source discovery uses the caller's Kubernetes identity and exact-scope self access
reviews without enumerating workloads or granting permissions. It keeps missing,
forbidden and failed sources separate, bounds review responses and omits raw
authorisation text. Every later query still enforces current access. See
[ADR 0006](adr/0006-select-evidence-sources-before-rendering.md) for this client-side
trust boundary and failure behaviour.

`capture` writes schema-versioned JSON with mode `0600` and refuses to replace an existing file unless `--force` is explicit. Deep Pod bundles (schemas 1 and 2) remove Pod UIDs, container IDs, cgroup paths, bounded selector label maps and the runtime class name by default, and replace every namespace, Pod, node, container, owner and workload name with a capture-local alias. The file holds no mapping back to real names; a single-Pod capture prints its Pod's alias, and `replay` lists the aliases in a file. Address a Pod in a redacted file by alias, for example `--pod namespace-1/pod-1`. Aliases are numbered per file, so the same alias names the same Pod in two captures only when both held the same Pods. KubeMemLens does not collect images or file names. `--include-sensitive` is an explicit opt-in for local debugging. Recent history is opt-in and limited to 100 selected Pods per capture. `replay` makes no cluster connection, rejects unknown/trailing JSON, enforces a 64 MiB input/output limit and entity caps, and recomputes the explanation from the captured evidence. A capture is treated as untrusted text: `replay`, `compare` and `capture` refuse a bundle whose names, labels, reasons or tool version contain control or format characters, so a crafted file cannot send escape sequences to the terminal. Capture caveats are free text and are printed quoted.

## Future eBPF Mode

An eBPF attribution mode may require elevated capabilities and kernel helpers. It will not be added to the standard agent or default chart. The proposed separately installed profile, managed GKE/EKS/AKS boundary, multi-tenant controls and raw-path policy are documented in the [optional eBPF design](ebpf/OPTIONAL_EBPF_DESIGN.md), [threat model](security/KubeMemLens-threat-model.md), [benchmark protocol](ebpf/BENCHMARK_PROTOCOL.md), and [ADR 0001](adr/0001-defer-ebpf-until-security-and-benchmark-gates.md). Prototype measurements and an independent security review are required before implementation or a support claim.

Restricted [schema 3 captures](restricted-incidents.md) retain caller-authorised
observations and omit Node/Pod UIDs and label maps by default. They reject cgroup
payloads, inconsistent sums/coverage and control characters before replay. Files
are staged with mode `0600`; publication without overwrite fails atomically if
the destination already exists. Explicit replacement uses an atomic rename and
preserves the original file on publication failure. Oversized stdout captures
are rejected before any capture content is emitted. Offline processing does not
load a kubeconfig or contact Kubernetes. Display names remain sensitive.
