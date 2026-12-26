# Metrics

KubeMemLens exposes Prometheus/OpenMetrics-compatible content through the aggregated `metrics/current` resource. The production chart requires a separate metrics-reader binding and does not expose a direct collector `/metrics` route or `ServiceMonitor`. Scrapers reach the resource through the Kubernetes API server; see [Scrape with Prometheus](#scrape-with-prometheus).

The [support and compatibility contract](compatibility.md#data-and-metadata-exposure) is the canonical source for metric metadata visibility, retention ownership and tenant-boundary requirements.

Each agent also exposes low-cardinality operational metrics at `/metrics` on loopback port `8082` by default. These metrics contain scan and mapping counts only; they do not contain namespace, Pod, container, cgroup or node identifiers.

The endpoint renders latest in-memory snapshots. Memory event values are gauges, not counters, because snapshots can reset when pods restart, agents restart, or collector state expires.

Collector reliability metrics describe user-visible evidence state, freshness, ingestion rejection and history loss. They follow the [reliability contract](reliability.md). Alert response must verify a newer collection timestamp, not only a green Pod.

## Defaults

- Namespace metrics: enabled.
- Pod metrics: enabled.
- Container metrics: disabled.
- Diagnosis metrics: enabled.
- Memory event metrics: enabled.
- Maximum pods before pod metrics are dropped: `2000`.
- Maximum containers before container metrics are dropped: `5000`.

Container metrics are disabled by default to avoid high-cardinality series in busy clusters.

## Labels

Namespace metrics use:

- `namespace`
- `type`, `event`, or `diagnosis`

Pod metrics use:

- `namespace`
- `pod`
- `node`
- `type`, `event`, or `diagnosis`

Container metrics use:

- `namespace`
- `pod`
- `container`
- `node`
- `type`, `event`, or `diagnosis`

KubeMemLens intentionally does not export pod UID, container ID, image, cgroup path, file path, owner references, or arbitrary Kubernetes labels in the v1 candidate.

Because those identifiers are not labels, two instances that share every label above are reported as one series whose values are their sum. This happens when a Pod is recreated under the same name on the same node while the old cgroup still exists. `kubememlens_collector_store_entities` still counts each instance.

## Collector Metrics

`kubememlens_collector_store_entities`

- Type: gauge.
- Labels: `kind`.
- Kind values: `containers`, `stale_containers`, `pods`, `namespaces`, `history_series`, `history_points`.

`kubememlens_extension_serving_certificate_not_after_seconds`

- Type: gauge.
- Labels: none.
- Expiry of the aggregated API serving certificate as Unix seconds, read from the certificate file mounted in the collector. Absent when the file cannot be read. After a rotation it changes once the kubelet has refreshed the mounted Secret.

`kubememlens_collector_agent_snapshot_age_seconds`

- Type: gauge.
- Labels: `node`.
- Age of the newest agent snapshot seen for the node.

`kubememlens_collector_agent_capture_skew_seconds`

- Type: gauge.
- Labels: `node`.
- The collector's receive time minus the agent's capture time for the newest snapshot of a node. It combines clock difference and delivery delay. The collector accepts snapshots up to two minutes old but treats evidence older than the snapshot lifetime (30 seconds by default) as stale, so a node whose clock is between those two values behind is accepted on every post and still reported stale. A steady value above the snapshot lifetime points at the node's clock.

`kubememlens_collector_agent_last_seen_timestamp_seconds`

- Type: gauge.
- Labels: `node`.
- Unix timestamp of the newest agent snapshot seen for the node.

`kubememlens_collector_ingestion_requests_total`

- Type: counter.
- Labels: `result`.
- Result values include `accepted`, `unsupported_media_type`, `payload_too_large`, `invalid_json`, `invalid_snapshot`, `out_of_order`, and `store_error`.

`kubememlens_collector_ingestion_last_duration_seconds`

- Type: gauge.
- Duration of the latest snapshot ingestion request.

## Reliability metrics

| Metric | Type | Meaning |
| --- | --- | --- |
| `kubememlens_collector_state{state}` | gauge | One-hot state for `rebuilding`, `ready`, `degraded`, `stale` and `unavailable`. An unreachable metrics resource is absent rather than a reported unavailable sample. |
| `kubememlens_collector_evidence_nodes{freshness}` | gauge | Selected Nodes split into `fresh`, `stale` and `missing`. |
| `kubememlens_collector_expected_nodes` | gauge | Nodes matching the agent scheduling scope in the latest successful inventory. |
| `kubememlens_collector_evidence_completeness{completeness}` | gauge | One-hot `complete` or `partial` current evidence. |
| `kubememlens_collector_user_visible_available` | gauge | `1` when ready, degraded or stale evidence exists. `0` while rebuilding. |
| `kubememlens_collector_snapshot_ttl_seconds` | gauge | Configured freshness TTL. |
| `kubememlens_collector_started_timestamp_seconds` | gauge | Start of the current in-memory collector generation. |
| `kubememlens_collector_state_transition_timestamp_seconds` | gauge | Latest reliability state transition. An expiry is dated by the snapshot TTL passing, not by the read that noticed it; see [reliability](reliability.md). |
| `kubememlens_collector_first_snapshot_timestamp_seconds` | gauge | Earliest source collection time accepted in this generation. |
| `kubememlens_collector_last_snapshot_timestamp_seconds` | gauge | Newest source collection time accepted in this generation. |
| `kubememlens_collector_ingestion_last_received_timestamp_seconds` | gauge | Collector receive time of the latest accepted snapshot. |
| `kubememlens_collector_ingestion_last_received_age_seconds` | gauge | Age since that collector receive time. |
| `kubememlens_collector_node_inventory_updated_timestamp_seconds` | gauge | Latest successful Linux Node inventory refresh. |
| `kubememlens_collector_history_reset_timestamp_seconds` | gauge | History reset time for the current generation. |
| `kubememlens_collector_history_available_from_timestamp_seconds` | gauge | Oldest retained history point. |
| `kubememlens_collector_history_last_loss_timestamp_seconds` | gauge | Latest series rejection or per-series point eviction in this generation. |
| `kubememlens_collector_history_completeness{completeness}` | gauge | One-hot `complete` or `partial` history state. |
| `kubememlens_collector_history_loss_total{reason}` | counter | Cumulative loss in this generation. Reasons are `dropped_series` and `evicted_points`. |
| `kubememlens_collector_mapping_containers{result}` | gauge | Current collector evidence counts for `found`, `mapped` and `unmapped` container cgroups. |

Source collection time and collector receive time are separate. Use the source time to judge evidence age. Use receive time to diagnose the ingestion path.

`kubememlens_metrics_dropped_entities`

- Type: gauge.
- Labels: `level`, `reason`.
- Level values: `namespace`, `pod`, `container`.
- Reason values: `disabled`, `max_entities_exceeded`, `response_budget_exceeded`.
- Value: the number of entities at that level whose series were left out.

`response_budget_exceeded` means the level's series did not fit in the response. The scrape still succeeds: collector state, agent freshness, ingestion and store-count series are always returned, and the most detailed level is left out first (container, then Pod, then namespace). Alert on this series to learn that entity series are missing.

## Agent Metrics

- `kubememlens_agent_scans_total{result="success|failure"}`
- `kubememlens_agent_snapshot_posts_total{result="success|failure"}`
- `kubememlens_agent_snapshots_withheld_total{reason="metadata_cache_unsynchronised|partial_scan_not_published"}`
- `kubememlens_agent_last_scan_timestamp_seconds`
- `kubememlens_agent_last_scan_duration_seconds`
- `kubememlens_agent_last_scan_containers{kind="found|mapped|unmapped"}`
- `kubememlens_agent_metadata_cache_pods`
- `kubememlens_agent_metadata_reduced_pods`
- `kubememlens_agent_history_buffer{kind="pods|points|estimated_bytes"}`
- `kubememlens_agent_history_buffer_losses_total{kind="pod_samples_over_pod_ceiling|points_over_byte_ceiling"}`
- `kubememlens_agent_history_replay_series_total`
- `kubememlens_agent_history_replay_removed_total`

A scan can succeed and still not be published. The agent withholds a snapshot while its Pod metadata cache has not synchronised (`metadata_cache_unsynchronised`) and when the cgroup walk was incomplete (`partial_scan_not_published`), so the collector keeps the last complete data. A withheld snapshot counts as a successful scan and as no post attempt, so alert on `kubememlens_agent_snapshots_withheld_total` rising while `kubememlens_agent_snapshot_posts_total{result="success"}` stays flat. Both reasons are always present, starting at zero, and match the `reason` in the agent log line.

`kubememlens_agent_metadata_reduced_pods` is the number of Pods in the agent's metadata cache whose metadata the agent reduces to stay inside the collector's snapshot limits: more than 64 labels, a label key or value over 253 bytes, an over-length owner, workload, runtime class or termination reason, or more than 256 memory-backed `emptyDir` volumes. For those Pods an omitted value reads as absent, and label selectors see only the labels that were sent; see [security-model.md](security-model.md). It counts Pods that have a container ID, including Pods whose containers have exited and are no longer in the snapshot. Like `kubememlens_agent_metadata_cache_pods`, it is zero until the metadata cache has synchronised, so read the two together. The gauge is always present.

`kubememlens_agent_history_buffer` is the Pod history the agent holds in memory for its own node, to replay to a new collector ([ADR 0039](adr/0039-replay-a-bounded-history-window-from-agents.md)): the Pods buffered, their points and the estimated bytes, which stay under 16 MiB. `kubememlens_agent_history_buffer_losses_total` counts what the ceilings cost: a Pod sample left out because the node runs more Pods than `agent.historyReplay.maxPods`, and a point dropped at the byte ceiling. Points that age out of the window are not losses. `kubememlens_agent_history_replay_series_total` counts the Pod series a collector accepted a post for when this agent replayed its buffer to a new collector generation; it rises by about the number of buffered Pods after each collector restart. `kubememlens_agent_history_buffer{kind="removed_records"}` is how many removed-container records the agent holds for replay, and `kubememlens_agent_history_replay_removed_total` counts those a collector accepted a post for. All four families are absent when `agent.historyReplay.enabled=false`.

The chart binds agent metrics to `127.0.0.1:8082` inside each agent Pod. It does not declare a metrics container port or add Prometheus scrape annotations, so another workload cannot scrape node-local density counts through the Pod network by default. Set `agent.metrics.enabled=false` to disable even this loopback diagnostics endpoint.

The same listener serves `GET /scan-observations` for bounded diagnostics. Its
version 1 JSON response contains the existing metric text and the latest 32 scan
attempts captured together. Each attempt has a sequence number, completion time
in Unix nanoseconds, duration in nanoseconds and `success` or `failure` result.
The duration metric is emitted as exact decimal seconds, keeping its value
consistent with the retained nanosecond timing.
It contains no workload identifiers, paths or error messages. The fixed history
uses in-memory storage only; restart resets it, and older attempts are overwritten.
Consumers must detect missing sequences rather than infer durations from the
latest gauge. Metric names and units are unchanged; disabling the listener disables both
routes. This diagnostic history is not a durable metrics backend.

For an explicitly authorised local diagnostic, forward one agent Pod and inspect it locally:

```sh
agent_pod=$(kubectl get pod -n kube-memlens -l app.kubernetes.io/name=kube-memlens-agent -o jsonpath='{.items[0].metadata.name}')
kubectl port-forward -n kube-memlens "pod/${agent_pod}" 18082:8082
curl http://127.0.0.1:18082/metrics
```

Running the agent binary with an explicit non-loopback value such as `--metrics-listen=:8082` widens access and is intended only for a separately reviewed local environment. The metrics contain aggregate container, mapping and Pod-cache counts, so NetworkPolicy must not be their only confidentiality control.

The [local scale gate](scale-qualification.md) keeps this listener on loopback. It forwards to one agent at a time, records aggregate scan, scan-failure and post-failure counters, then closes the forward. Component working set, memory limit and interval cgroup CPU counters come from the local kind runtime observer. API-server `429` and `5xx` counters and Node MemoryPressure come from Kubernetes. None of these qualification sources changes the production scrape contract.

## Memory Metrics

`kubememlens_namespace_memory_bytes`

- Type: gauge.
- Labels: `namespace`, `type`.

`kubememlens_pod_memory_bytes`

- Type: gauge.
- Labels: `namespace`, `pod`, `node`, `type`.

`kubememlens_container_memory_bytes`

- Type: gauge.
- Labels: `namespace`, `pod`, `container`, `node`, `type`.
- Disabled by default.

Memory `type` values:

- `total`
- `anon`
- `file_cache`
- `file`
- `active_file`
- `inactive_file`
- `shmem`
- `slab`
- `slab_reclaimable`
- `slab_unreclaimable`
- `kernel_other`
- `kernel`
- `socket`
- `page_tables`
- `file_mapped`
- `anon_thp`
- `file_thp`
- `shmem_thp`
- `residual`
- `dirty`
- `writeback`
- `peak` when `memory.peak` is available
- `min`, `low`, `high`, and `max` when the corresponding boundary is finite
- `swap_current` and `swap_peak` when available
- `swap_max` when the boundary is finite
- `zswap` (compressed pool size) and `zswapped` (swapped-out memory held in it) when the kernel reports both `memory.stat` keys
- Pod family only: `pod_cgroup_current` when the Pod cgroup's `memory.current` was read, and `pod_cgroup_max` when the Pod cgroup's `memory.max` was read and is finite (snapshot schema 8 agents)

On the Pod family, `max` keeps its meaning: the sum of the container limits, emitted only when every container limit is finite. The Pod cgroup's own limit, which the CLI and TUI use as the Pod limit when it is finite, is the separate `pod_cgroup_max`. `pod_cgroup_current` includes the Pod sandbox, so it is not the sum of the containers' `total`.

The mutually exclusive primary composition is `anon`, `file_cache`, `shmem`, and `residual`; those four values partition `total`, subject to zero-flooring when independently sampled cgroup files briefly disagree. `residual` includes kernel memory and every other charge outside the first three buckets.

Raw `file` includes shmem/tmpfs; `file_cache` is raw `file` minus `shmem`, floored at zero. Raw `kernel` includes slab; `kernel_other` is raw `kernel` minus `slab`, floored at zero. Active/inactive file, kernel, slab, socket, page-table, mapped-file, THP, dirty, and writeback metrics are overlapping secondary detail and must not be summed with the primary composition.

The `kernel` and `kernel_other` types are omitted for a workload whose node kernel does not report a kernel total (Linux before 5.18). See [memory semantics](memory-semantics.md#kernel-detail).

## Event Metrics

`kubememlens_namespace_memory_events`

- Type: gauge.
- Labels: `namespace`, `event`.

`kubememlens_pod_memory_events`

- Type: gauge.
- Labels: `namespace`, `pod`, `node`, `event`.

`kubememlens_container_memory_events`

- Type: gauge.
- Labels: `namespace`, `pod`, `container`, `node`, `event`.
- Disabled by default because container metrics are disabled by default.

Event values:

- `oom`
- `oom_kill`
- `high`
- `max`
- `oom_delta`
- `oom_kill_delta`
- `high_delta`
- `max_delta`
- `local_oom`, `local_oom_kill`, `local_high`, and `local_max`
- local-event `_delta` variants
- `swap_high`, `swap_max`, and `swap_fail`
- swap-event `_delta` variants
- `oom_group_kill` and `local_oom_group_kill`, and their `_delta` variants, each only when the kernel reports the key in `memory.events` or `memory.events.local`
- Pod family only: `pod_cgroup_oom`, `pod_cgroup_oom_kill` and `pod_cgroup_max` from the Pod cgroup's own `memory.events.local`, when it was read, and their `_delta` variants when the collector computed them

Raw values are the cumulative cgroup counters from the latest snapshot. Delta values compare the latest two snapshots for the same container ID; Pod cgroup deltas compare the latest two snapshots of the same Pod on its node. A series that is absent was not read; it is never written as zero. If two Pod instances share a namespace, name and node, their Pod cgroup series are left out because one cannot stand for both. The first observation establishes a baseline and reports zero deltas, so historical events do not keep an `oom-risk` diagnosis active forever. Diagnoses prefer `memory.events.local` when the kernel exposes it, while retaining hierarchical counters for inspection.

## Diagnosis Metrics

`kubememlens_namespace_diagnosis`

- Type: gauge.
- Labels: `namespace`, `diagnosis`.
- Value is `1` for the current diagnosis.

`kubememlens_pod_diagnosis`

- Type: gauge.
- Labels: `namespace`, `pod`, `node`, `diagnosis`.
- Value is `1` for the current diagnosis.
- Uses the Pod cgroup's finite `memory.max` as the Pod limit and its recent local events as OOM evidence when they were read; otherwise unchanged.

`kubememlens_container_diagnosis`

- Type: gauge.
- Labels: `namespace`, `pod`, `container`, `node`, `diagnosis`.
- Disabled by default because container metrics are disabled by default.

Diagnosis values:

- `cache-heavy`
- `rss-heavy`
- `tmpfs-heavy`
- `dirty-writeback-heavy`
- `slab-heavy`
- `oom-risk`
- `memory-pressure`
- `limit-risk`
- `mixed`
- `normal`

## Helm Values

```yaml
metrics:
  enabled: true
  includeNamespaces: true
  includePods: true
  includeContainers: false
  includeDiagnosis: true
  includeEvents: true
  maxPods: 2000
  maxContainers: 5000
  prometheusRule:
    enabled: false
    labels: {}
    runbookBaseURL: https://github.com/danushkastanley/KubeMemLens/blob/main/docs/runbooks
  grafanaDashboard:
    enabled: false
    labels:
      grafana_dashboard: "1"
```

The optional `PrometheusRule` includes `KubeMemLensCollectorUnavailable`, `KubeMemLensCollectorRecoveryDelayed`, `KubeMemLensCollectorEvidenceDegraded`, `KubeMemLensIngestionRejectionsHigh` and `KubeMemLensHistoryLoss`. `KubeMemLensServingCertificateExpiring` fires when the serving certificate expires within 14 days and links to the [serving certificate runbook](runbooks/serving-certificate-expiring.md). It also retains stale-agent, mapping-coverage and Pod memory alerts. Reliability alerts link to the [collector reliability runbook](runbooks/reliability.md). The optional dashboard ConfigMap contains a small four-panel dashboard for top Pods, selected-Pod composition, diagnosis state, and agent freshness. Both resources require the operator's existing Prometheus/Grafana discovery setup and are disabled by default.

`maxPods` and `maxContainers` are upper bounds. The collector also derives a conservative entity ceiling from `collector.maxResponseBytes`; a tighter response budget takes precedence. Namespace, Pod or container series that exceed these bounds, or that do not fit in the rendered response, are omitted and counted by `kubememlens_metrics_dropped_entities`. In v1.0.4 and earlier a level that passed the entity ceiling but did not fit made the whole resource return 507; at chart defaults that affected clusters of roughly 1,000 to 1,920 Pods. Store counts, agent freshness and ingestion outcomes remain available without materialising the full container view.

Enable container metrics:

```sh
helm upgrade --install kube-memlens ./charts/kube-memlens \
  -n kube-memlens \
  --set metrics.includeContainers=true
```

Disable pod metrics:

```sh
helm upgrade --install kube-memlens ./charts/kube-memlens \
  -n kube-memlens \
  --set metrics.includePods=false
```

## Scrape with Prometheus

`metrics/current` returns the exposition text when the request asks for it, and a JSON object otherwise:

| `Accept` header | Response |
| --- | --- |
| Lists `application/openmetrics-text` (no version, `1.0.0` or `0.0.1`) with a quality at least as high as JSON | OpenMetrics text, `Content-Type: application/openmetrics-text; version=1.0.0; charset=utf-8` |
| Lists `text/plain` (no version or `0.0.4`) with a quality at least as high as JSON | Prometheus text, `Content-Type: text/plain; version=0.0.4; charset=utf-8` |
| Missing, `*/*`, `application/json` or anything else | `Metrics` JSON object with the text in `content`, as used by `kubectl get --raw` and the CLI |

The two text forms carry the same series and differ only in how a counter is declared. OpenMetrics names the family without the `_total` suffix (`# TYPE kubememlens_collector_history_loss counter`); the Prometheus text format names the series itself (`# TYPE kubememlens_collector_history_loss_total counter`). Series names, labels and values are identical, so queries, dashboards and alerts are unaffected. The agent and Node-context producer endpoints serve OpenMetrics only.

Prometheus sends a suitable `Accept` header by default. The OpenTelemetry Collector's Prometheus receiver and Grafana Alloy use the same scrape library, but only Prometheus has been verified. Both forms use the same authorisation, size limit and cardinality guardrails, and responses carry `Vary: Accept`.

Give the scraper its own ServiceAccount bound only to the chart's `kube-memlens-metrics-reader` ClusterRole. It needs no other access:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: prometheus
  namespace: monitoring
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: prometheus-kube-memlens-metrics
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: kube-memlens-metrics-reader
subjects:
  - kind: ServiceAccount
    name: prometheus
    namespace: monitoring
```

For Prometheus running in the cluster under that ServiceAccount, scrape the API server:

```yaml
scrape_configs:
  - job_name: kubememlens
    scheme: https
    metrics_path: /apis/memory.kubememlens.io/v1alpha1/metrics/current
    authorization:
      credentials_file: /var/run/secrets/kubernetes.io/serviceaccount/token
    tls_config:
      ca_file: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt
    static_configs:
      - targets: ["kubernetes.default.svc:443"]
```

Every scrape is a request to the Kubernetes API server, which forwards it to the collector. Keep the interval at 15 seconds or longer to limit API server load. Agents scan every 5 seconds by default (`agent.interval`), so a shorter scrape interval adds load without adding much new evidence. A ServiceAccount without the binding receives `403 Forbidden` and no metrics.

This configuration was verified on 9 November 2026 with Prometheus 3.15.0 on a single-node kind Kubernetes 1.36.1 cluster: the target reported `up == 1` with no scrape error, `kubememlens_pod_memory_bytes` and counter series were queryable, and an unbound ServiceAccount was refused. It is local evidence, not a managed-provider qualification.

## PromQL Examples

Top namespaces by total memory:

```promql
topk(10, sum by (namespace) (kubememlens_namespace_memory_bytes{type="total"}))
```

Namespaces where file cache dominates:

```promql
(
  kubememlens_namespace_memory_bytes{type="file_cache"}
  /
  kubememlens_namespace_memory_bytes{type="total"}
) > 0.4
```

Top pods by anonymous memory:

```promql
topk(20, kubememlens_pod_memory_bytes{type="anon"})
```

Top pods by file cache:

```promql
topk(20, kubememlens_pod_memory_bytes{type="file_cache"})
```

Pods likely cache-heavy:

```promql
kubememlens_pod_diagnosis{diagnosis="cache-heavy"} == 1
```

Pods with OOM-risk diagnosis:

```promql
kubememlens_pod_diagnosis{diagnosis="oom-risk"} == 1
```

## Smoke Test

```sh
kubectl get --raw '/apis/memory.kubememlens.io/v1alpha1/metrics/current' | jq -r '.content' | head -40
```
