# Installation, Upgrade, and Uninstall

Install KubeMemLens `v1.1.0` and use the terminal dashboard to inspect workload
memory. The essential EKS evidence
recorded for v1.0.0 covers the core inspection and incident paths, access
isolation, recovery and cleanup. v1.1.0 does not add a provider claim.
[Send feedback through a GitHub issue](https://github.com/danushkastanley/KubeMemLens/issues/new/choose).

Use the [support and compatibility contract](compatibility.md) for environment
and permission requirements. The standard chart uses the authenticated
Kubernetes aggregated API for agent writes and operator reads.

## Requirements

- A Linux Kubernetes node using cgroup v2 for deep agent mode.
- Kubernetes RBAC permission to install the chart.
- A namespace viewer RoleBinding in every namespace the operator may inspect, or an explicit cluster-viewer binding.
- A NetworkPolicy-capable CNI to enforce the default ingestion restriction.

The agent is not required for local sample commands.

## Install the CLI

With [Krew](https://krew.sigs.k8s.io/docs/user-guide/setup/install/):

```sh
kubectl krew install memlens
kubectl memlens version
```

On macOS or Linux, with [Homebrew](https://brew.sh):

```sh
brew install danushkastanley/tap/kubectl-memlens
kubectl memlens version
```

On Windows, with [Scoop](https://scoop.sh):

```pwsh
scoop bucket add kubememlens https://github.com/danushkastanley/scoop-bucket
scoop install kubememlens/kubectl-memlens
kubectl memlens version
```

Without Krew, Homebrew or Scoop, install a release archive as described in the
[README quick start](../README.md#quick-start), or build from source.

## Build the CLI from source

```sh
go build -trimpath -o kubectl-memlens ./cmd/kubectl-memlens
./kubectl-memlens version
./kubectl-memlens sample top
```

Putting the binary on `PATH` as `kubectl-memlens` enables `kubectl memlens` discovery.

## Development cluster install

Build and load an image into a disposable local cluster as described in [README.md](../README.md), then install the local chart with an explicit image override:

```sh
helm upgrade --install kube-memlens ./charts/kube-memlens \
  --namespace kube-memlens \
  --create-namespace \
  --set image.repository=kube-memlens \
  --set image.tag=local-smoke \
  --set image.pullPolicy=Never
```

Do not use `collector.replicas` above `1`; the chart rejects this because each collector has an independent in-memory store.

The chart validates all values strictly. Before upgrading from a pre-v1 chart, remove retired keys such as `agent.ingestionMode`, `agent.collectorURL`, `collector.ingestion.port`, `metrics.serviceAnnotations` and `metrics.serviceMonitor`. Do not use `--reuse-values` across that boundary; supply reviewed current values or use Helm's reset-values path.

The install namespace must allow the `privileged` Pod Security level. The agent mounts the node's cgroup tree through a read-only `hostPath` volume, which the `baseline` and `restricted` levels forbid; that is its only violation, and the collector meets `restricted`. A namespace made by `--create-namespace` has no Pod Security label and takes the cluster's default. Where that default enforces `baseline` or `restricted`, the agent Pods are refused; label the namespace first:

```sh
kubectl create namespace kube-memlens
kubectl label namespace kube-memlens pod-security.kubernetes.io/enforce=privileged
```

With `namespace.create=true`, set `namespace.podSecurityEnforce=privileged` to have the chart label the namespace it creates. The chart sets no Pod Security label unless you ask, so it never changes the level of an existing namespace on its own. Keep write access to the namespace tight: anyone who can create Pods in it can use the level it allows.

The agent targets `kubernetes.io/os: linux`. Node pools with custom taints require explicitly reviewed `agent.tolerations`; the chart does not grant a blanket toleration by default.

## Optional Node-context development profile

The Node-context profile requires a current source image containing
`memlens-node-context`; earlier candidate images cannot run it. It remains off
by default. Follow the [Node-context enablement guide](node-context.md#enablement-and-read-contract)
for CA, audience, network ranges, explicit collector sizing and the separate
Node-only viewer role. Managed-provider support remains unqualified.

## Install v1.1.0

```sh
helm upgrade --install kube-memlens \
  oci://ghcr.io/danushkastanley/charts/kube-memlens \
  --version 1.1.0 \
  --namespace kube-memlens \
  --create-namespace
```

The chart is listed on
[Artifact Hub](https://artifacthub.io/packages/helm/kubememlens/kube-memlens),
which reads the same OCI repository.

By default, use the Helm CLI or a tool that runs `helm upgrade` against the
cluster. With the default `extensionTLS.source=chart`, rendering the chart
without cluster access, as Argo CD and `helm template | kubectl apply` do, is
not supported: it creates a new serving certificate on every render. Set
`extensionTLS.source=bootstrap` to have the certificate created in the cluster
instead. See the
[chart README](../charts/kube-memlens/README.md#install-methods-and-the-serving-certificate).

The chart selects the version-matched standard image. To pin its immutable
digest, set `image.digest` to the complete `sha256:` value from the signed
`promotion-subjects.txt` in the [release assets](https://github.com/danushkastanley/KubeMemLens/releases/tag/v1.1.0).

## Verify an install

```sh
kubectl get daemonset,deployment,service,networkpolicy -n kube-memlens
kubectl rollout status daemonset/kube-memlens-agent -n kube-memlens
kubectl rollout status deployment/kube-memlens-collector -n kube-memlens
kubectl logs -n kube-memlens daemonset/kube-memlens-agent
kubectl logs -n kube-memlens deployment/kube-memlens-collector
kubectl memlens status
kubectl memlens doctor
kubectl memlens top pods -A
kubectl memlens history pod <pod-name> -n <namespace>
```

`status` without a namespace, strict `doctor` and `-A` examples require the explicit cluster-viewer binding. A namespace viewer can use `kubectl memlens status -n <tenant-namespace>`, `kubectl memlens top pods -n <tenant-namespace>` and a Pod/history action in that same namespace. See [evidence source discovery](evidence-sources.md) for mode selection and [restricted workflows](restricted-mode.md), which use the caller's Kubernetes RBAC without a KubeMemLens installation.

`status` reports the collector evidence state, generation, expected, fresh, stale and missing node counts, and history reset state. A successful connection can still report `rebuilding`, `degraded` or `stale`. Treat the install as populated only after the intended nodes have fresh evidence. The [reliability contract](reliability.md) defines each state and the [reliability runbook](runbooks/reliability.md) covers recovery checks.

Authenticated reads and agent ingestion enter through the Kubernetes API server and TLS Service port `443`. Agent operational metrics bind only to `127.0.0.1:8082` inside each agent Pod and are not advertised for remote scraping. The collector Pod keeps port `8080` for health probes only. The production Service exposes neither port `8080` nor a plaintext ingestion or collector-metrics port.

The chart creates unbound namespace-viewer, cluster-viewer and metrics-reader ClusterRoles. It never chooses principals on the administrator's behalf. To grant one user access to one namespace:

The collector ServiceAccount has `list` on core `nodes` so it can distinguish a missing agent from a Node Kubernetes has removed. It uses the same `agent.nodeSelector` and configured tolerations as the DaemonSet, and pages results within `collector.store.maxNodes`. It does not read Node proxies, logs, secrets or workload objects through this permission. The readiness contract fails closed if this bounded inventory cannot refresh.

```sh
kubectl create rolebinding kube-memlens-namespace-viewer \
  --namespace <tenant-namespace> \
  --clusterrole kube-memlens-namespace-viewer \
  --user <authenticated-kubernetes-username>
```

Grant cluster-wide reads only after explicit review:

```sh
kubectl create clusterrolebinding kube-memlens-cluster-viewer \
  --clusterrole kube-memlens-cluster-viewer \
  --user <approved-cluster-operator>
```

Workload-labelled metrics require a separate binding to `kube-memlens-metrics-reader`. See the [tenant-scoped read runbook](runbooks/tenant-scoped-reads.md) for policy checks, revocation and verification.

## Upgrade

1. Read [CHANGELOG.md](../CHANGELOG.md) and release notes.
2. Export current values:

   ```sh
   helm get values kube-memlens -n kube-memlens -o yaml > kube-memlens-values-backup.yaml
   ```

3. Render and review the new version with the saved values.
4. Run `helm upgrade` with an exact chart version.
5. Wait for both rollouts and exercise `status`, `top`, `explain`, and metrics.

The collector is single-replica and in-memory. Its Deployment uses `Recreate`, so an upgrade drains and stops the old generation before starting the new one. The resulting availability gap prevents traffic from crossing independent stores and epochs. Restarting or upgrading discards latest snapshots, bounded history and event-delta baselines. The new generation reports `rebuilding` until agents post again. It is not highly available and has no persisted user data or CRD migration. The [support contract](compatibility.md#availability-and-history) and [reliability contract](reliability.md) define this boundary.

Current state defaults to at most 5,000 node records and 100,000 container snapshots, with an 8 MiB per-node snapshot request ceiling, 500 items per keyset page, a 16 MiB encoded JSON response ceiling and four admitted authenticated reads. The collector requests 192 MiB of memory and has a 256 MiB limit. Pod and workload pages build only selected identities and reserve half of the response ceiling for nested container evidence; aggregate construction is serialised. History defaults to 15 minutes, at most 181 points per Pod instance, 1,000 series in total and 20 returned instances for one Pod lookup. Tune `collector.ingestion.maxSnapshotBytes`, `collector.store`, `collector.read`, `collector.maxResponseBytes` and `collector.history` only from measured cluster density and within the collector Pod's memory limit. Capacity breaches fail explicitly; they do not silently evict current nodes or truncate API results. When a page does not fit within the response ceiling, the CLI reads it again at half the size, down to 25 items, before it gives up.

The [local 5,000-container, 30-minute kind profile](qualification-results/rc-5000-local-kind-2027-01-01.md) measured agent p95 memory at 62% of its 128 MiB limit and collector p95 memory at 61% of its 256 MiB limit, with the chart's Go soft memory limit at 65% of each. Requests stay at 96 MiB per agent and 192 MiB for the collector, above both measured figures, and the limits stay at 128 MiB and 256 MiB. The [26 August 2026 run](qualification-results/rc-5000-local-kind-2026-08-26.md) set those requests. The 24 GiB Docker allocation in the result is a local harness requirement, not a production-node recommendation. Store ceilings remain rejection bounds rather than live sizing claims. Re-run the [scale qualification gate](scale-qualification.md) when the agent interval, limits, live density, cluster shape or provider changes.

Rollback uses the normal Helm revision path:

```sh
helm history kube-memlens -n kube-memlens
helm rollback kube-memlens <revision> -n kube-memlens
```

Rollback also resets collector history. Follow the [reliability runbook](runbooks/reliability.md#roll-back) and verify a new collection timestamp before treating the rollback as recovered.

## Uninstall

```sh
helm uninstall kube-memlens -n kube-memlens
```

If the namespace was created only for KubeMemLens and contains nothing else, delete it explicitly after inspecting it:

```sh
kubectl get all -n kube-memlens
kubectl delete namespace kube-memlens
```

The chart installs no CRDs or persistent volumes. Uninstall removes the workloads, Services, ServiceAccounts, RBAC objects and NetworkPolicies managed by the release. RoleBindings or ClusterRoleBindings created separately by an administrator are not Helm-owned; remove them before uninstall. If an uninstall was interrupted, verify that the agent, namespace-viewer, cluster-viewer and metrics-reader ClusterRoles are absent and that `kube-system/kube-memlens-extension-authentication-reader` no longer exists.

After a certificate-bootstrap failure, inspect the retained Job logs before
cleanup. The next hook attempt replaces its previous hook resources. If removing
the failed installation instead, also check the `kube-memlens-cert-bootstrap`
ClusterRole and ClusterRoleBinding; verify their `meta.helm.sh/release-name` and
`meta.helm.sh/release-namespace` annotations before deleting them. Failed hook
resources are retained for diagnosis and are not ordinary Helm-managed objects.
