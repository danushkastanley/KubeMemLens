#!/usr/bin/env bash
set -Eeuo pipefail

cluster_name=${E2E_CLUSTER_NAME:-kube-memlens-e2e}
namespace=${E2E_NAMESPACE:-kube-memlens}
node_image=${E2E_NODE_IMAGE:-kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5}
image=${E2E_IMAGE:-kube-memlens:local-e2e}
chart=${E2E_CHART:-./charts/kube-memlens}
artifact_dir=${E2E_ARTIFACT_DIR:-}
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-e2e.XXXXXX")
kubeconfig=${work_dir}/kubeconfig
cli=${work_dir}/kubectl-memlens
cluster_created=false

run_linux_fixture_benchmarks() {
  if [ "${E2E_RUN_DENSITY_BENCHMARKS:-false}" != true ]; then
    return
  fi
  node_container="${cluster_name}-control-plane"
  node_machine=$(docker exec "${node_container}" uname -m)
  case "${node_machine}" in
    x86_64) node_arch=amd64 ;;
    aarch64|arm64) node_arch=arm64 ;;
    *)
      echo "unsupported kind node architecture for benchmark: ${node_machine}" >&2
      return 1
      ;;
  esac
  CGO_ENABLED=0 GOOS=linux GOARCH="${node_arch}" go test -c -o "${work_dir}/cgroup-bench.test" ./internal/cgroup
  CGO_ENABLED=0 GOOS=linux GOARCH="${node_arch}" go test -c -o "${work_dir}/kube-bench.test" ./internal/kube
  cgroup_bench_path=/usr/local/bin/kube-memlens-cgroup-bench.test
  kube_bench_path=/usr/local/bin/kube-memlens-mapping-bench.test
  docker cp "${work_dir}/cgroup-bench.test" "${node_container}:${cgroup_bench_path}"
  docker cp "${work_dir}/kube-bench.test" "${node_container}:${kube_bench_path}"
  docker exec "${node_container}" test -x "${cgroup_bench_path}"
  docker exec "${node_container}" test -x "${kube_bench_path}"
  output_dir=${artifact_dir:-${work_dir}}
  mkdir -p "${output_dir}"
  docker exec "${node_container}" "${cgroup_bench_path}" \
    -test.run '^$' -test.bench 'BenchmarkWalker/containers-(5000|10000)$' \
    -test.benchmem -test.benchtime=1x -test.count=3 \
    | tee "${output_dir}/linux-cgroup-density-benchmark.txt"
  docker exec "${node_container}" "${kube_bench_path}" \
    -test.run '^$' -test.bench 'BenchmarkBuildPodIndexAndLookup/pods-(5000|10000)$' \
    -test.benchmem -test.benchtime=1x -test.count=3 \
    | tee "${output_dir}/linux-mapping-density-benchmark.txt"
  docker exec "${node_container}" rm -f "${cgroup_bench_path}" "${kube_bench_path}"
}

run_live_density_smoke() {
  if [ "${E2E_RUN_LIVE_DENSITY_SMOKE:-false}" != true ]; then
    return
  fi
  local output_dir=${artifact_dir:-${work_dir}/artifacts}/live-density-smoke
  SOAK_CONTEXT="kind-${cluster_name}" \
    SOAK_COLLECTOR_NAMESPACE="${namespace}" \
    SOAK_NAMESPACE=kube-memlens-soak-e2e \
    SOAK_ARTIFACT_DIR="${output_dir}" \
    SOAK_PROFILE_PATH=hack/scale-profiles/development-smoke.json \
    SOAK_READY_TIMEOUT=5m \
    SOAK_ACKNOWLEDGE=run-and-remove-kube-memlens-density-soak \
    KUBECONFIG="${kubeconfig}" \
    hack/soak-live-density.sh
}

run_resource_metrics_smoke() {
  if [ "${E2E_RUN_RESOURCE_METRICS_SMOKE:-false}" != true ]; then return; fi
  RESOURCE_METRICS_KUBECONFIG="${kubeconfig}" RESOURCE_METRICS_CONTEXT="kind-${cluster_name}" \
    RESOURCE_METRICS_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/resource-metrics" \
    RESOURCE_METRICS_ACKNOWLEDGE=run-and-remove-metrics-api-fixture hack/verify-resource-metrics-kind.sh
}

# Opt-in: off by default and not run in CI.
run_evidence_discovery_smoke() {
  if [ "${E2E_RUN_EVIDENCE_DISCOVERY_SMOKE:-false}" != true ]; then return; fi
  EVIDENCE_KUBECONFIG="${kubeconfig}" EVIDENCE_CONTEXT="kind-${cluster_name}" EVIDENCE_CLI="${cli}" \
    EVIDENCE_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/evidence-discovery" \
    EVIDENCE_ACKNOWLEDGE=run-and-remove-evidence-fixture hack/verify-evidence-discovery-kind.sh
}

run_memory_qos_smoke() {
  if [ "${E2E_RUN_MEMORY_QOS_SMOKE:-false}" != true ]; then return; fi
  QOS_KUBECONFIG="${kubeconfig}" QOS_CONTEXT="kind-${cluster_name}" QOS_CLI="${cli}" \
    QOS_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/memory-qos" \
    QOS_PROFILE="${E2E_MEMORY_QOS_PROFILE:-default}" \
    QOS_ACKNOWLEDGE=run-and-remove-memory-qos-fixtures hack/verify-memory-qos-kind.sh
}

run_pod_resource_smoke() {
  if [ "${E2E_RUN_POD_RESOURCE_SMOKE:-false}" != true ]; then
    return
  fi
  POD_RESOURCE_KUBECONFIG="${kubeconfig}" \
    POD_RESOURCE_CONTEXT="kind-${cluster_name}" \
    POD_RESOURCE_CLI="${cli}" \
    POD_RESOURCE_COLLECTOR_NAMESPACE="${namespace}" \
    POD_RESOURCE_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/pod-resources" \
    POD_RESOURCE_TEST_VOLUME_RESIZE="${E2E_TEST_VOLUME_RESIZE:-false}" \
    POD_RESOURCE_ACKNOWLEDGE=run-and-remove-pod-resource-fixtures \
    hack/verify-pod-resources-kind.sh
}

run_tui_smoke() {
  if [ "${E2E_RUN_TUI_SMOKE:-false}" != true ]; then
    return
  fi
  local output_dir=${artifact_dir:-${work_dir}/artifacts}/tui-smoke
  TUI_E2E_CONTEXT="kind-${cluster_name}" \
    TUI_E2E_KUBECONFIG="${kubeconfig}" \
    TUI_E2E_CLI="${cli}" \
    TUI_E2E_COLLECTOR_NAMESPACE="${namespace}" \
    TUI_E2E_WORKLOAD_IMAGE="${E2E_TUI_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    TUI_E2E_ARTIFACT_DIR="${output_dir}" \
    TUI_E2E_ACKNOWLEDGE=run-and-remove-kube-memlens-tui-smoke \
    hack/e2e-tui-kind.sh
}

run_triage_smoke() {
  if [ "${E2E_RUN_TRIAGE_SMOKE:-false}" != true ]; then
    return
  fi
  TRIAGE_CONTEXT="kind-${cluster_name}" \
    TRIAGE_KUBECONFIG="${kubeconfig}" \
    TRIAGE_CLI="${cli}" \
    TRIAGE_WORKLOAD_IMAGE="${E2E_TRIAGE_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    TRIAGE_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/triage" \
    TRIAGE_ACKNOWLEDGE=run-and-remove-kube-memlens-triage-scenarios \
    hack/verify-triage-kind.sh
}

# Opt-in: off by default and not run in CI.
run_history_replay_smoke() {
  if [ "${E2E_RUN_HISTORY_REPLAY_SMOKE:-false}" != true ]; then
    return
  fi
  REPLAY_CONTEXT="kind-${cluster_name}" REPLAY_KUBECONFIG="${kubeconfig}" REPLAY_COLLECTOR_NAMESPACE="${namespace}" REPLAY_CLI="${cli}" \
    REPLAY_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/history-replay" \
    REPLAY_WORKLOAD_IMAGE="${E2E_TRIAGE_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    REPLAY_ACKNOWLEDGE=create-and-remove-a-pod-and-restart-the-kube-memlens-collector-once \
    hack/verify-history-replay-kind.sh
}

run_removed_records_smoke() {
  if [ "${E2E_RUN_REMOVED_RECORDS_SMOKE:-false}" != true ]; then
    return
  fi
  REMOVED_CONTEXT="kind-${cluster_name}" REMOVED_KUBECONFIG="${kubeconfig}" REMOVED_CLI="${cli}" \
    REMOVED_COLLECTOR_NAMESPACE="${namespace}" \
    REMOVED_WORKLOAD_IMAGE="${E2E_TRIAGE_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    REMOVED_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/removed-records" \
    REMOVED_ACKNOWLEDGE=run-and-remove-kube-memlens-removed-record-check \
    hack/verify-removed-records-kind.sh
}

# Opt-in: off by default and not run in CI. Keeps one CPU of the Node busy
# for about a minute.
run_node_pressure_smoke() {
  if [ "${E2E_RUN_NODE_PRESSURE_SMOKE:-false}" != true ]; then
    return
  fi
  NODE_PRESSURE_CONTEXT="kind-${cluster_name}" NODE_PRESSURE_KUBECONFIG="${kubeconfig}" NODE_PRESSURE_CLI="${cli}" \
    NODE_PRESSURE_COLLECTOR_NAMESPACE="${namespace}" \
    NODE_PRESSURE_WORKLOAD_IMAGE="${E2E_TRIAGE_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    NODE_PRESSURE_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/node-pressure" \
    NODE_PRESSURE_ACKNOWLEDGE=run-and-remove-kube-memlens-node-pressure-check \
    hack/verify-node-pressure-kind.sh
}

# Opt-in: off by default and not run in CI. Seeds scenarios only; no agent.
# The agent batch smoke runs hack/agent-evaluation/run-batch.sh on one scenario
# with a stand-in for the model client, so no agent starts and no model is
# called. The stand-in makes one real read through each MCP server a run would
# have. The kubectl-only arm runs before the chart is installed and the other
# arm after, as a real batch does.
agent_batch_smoke() {
  local arm=$1 acknowledgement=$2
  env "AGENT_EVAL_CONTEXT=kind-${cluster_name}" "AGENT_EVAL_KUBECONFIG=${kubeconfig}" "AGENT_EVAL_CLI=${cli}" \
    "AGENT_EVAL_WORKLOAD_IMAGE=${E2E_TRIAGE_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    "AGENT_EVAL_ARTIFACT_DIR=${artifact_dir:-${work_dir}/artifacts}/agent-batch-${arm}" \
    AGENT_EVAL_ACKNOWLEDGE=run-and-remove-kube-memlens-agent-evaluation-scenarios \
    AGENT_EVAL_SCENARIOS=page-cache AGENT_EVAL_MODEL=stand-in-client AGENT_EVAL_MAX_BUDGET_USD=0.01 \
    "AGENT_EVAL_OUTPUT=${work_dir}/agent-batch" "AGENT_EVAL_CLIENT=${PWD}/hack/agent-evaluation/stand-in-client.py" \
    ANTHROPIC_API_KEY=not-a-key-the-client-is-a-stand-in AGENT_EVAL_SETTLE_SECONDS=20 \
    "AGENT_EVAL_ARM=${arm}" "AGENT_EVAL_RUN_ACKNOWLEDGE=${acknowledgement}" hack/agent-evaluation/run-batch.sh
}

run_agent_batch_smoke_kubectl() {
  local out="${work_dir}/agent-batch" status=0
  # Without the acknowledgement that names the batch, nothing is seeded.
  agent_batch_smoke kubectl "" > "${work_dir}/agent-batch-refused.txt" 2>&1 || status=$?
  if [ "${status}" -ne 2 ] || [ -e "${out}" ] || kubectl --kubeconfig "${kubeconfig}" get namespace shop-eu1 >/dev/null 2>&1; then
    cat "${work_dir}/agent-batch-refused.txt" >&2
    echo "agent batch: an unacknowledged batch exited ${status}, not 2, or left a namespace or output behind" >&2
    exit 1
  fi
  agent_batch_smoke kubectl start-2-agent-runs-with-stand-in-client-capped-at-0.01-usd-each
}

run_agent_batch_smoke_memlens() {
  local out="${work_dir}/agent-batch" artifacts="${artifact_dir:-${work_dir}/artifacts}/agent-batch"
  agent_batch_smoke memlens start-2-agent-runs-with-stand-in-client-capped-at-0.01-usd-each
  mkdir -p "${artifacts}"
  cp "${out}"/*.summary.json "${out}"/*.stderr "${artifacts}/" 2>/dev/null || true
  jq -es 'length == 2 and all(.[]; .clientExit == 0 and .grade == "abstained" and all(.toolCalls[]; .failed == false)
            and (.answer.evidence | test("pod/report-export")))
          and (map(select(.arm == "kubectl")) | length == 1 and .[0].toolCallCount == 1)
          and (map(select(.arm == "memlens")) | length == 1 and .[0].toolCallCount == 2 and (.[0].answer.evidence | test("podsSeen=4")))' \
    "${out}"/*.summary.json >/dev/null || {
    echo "agent batch: the stand-in client's runs did not read the seeded scenario through each arm's servers; see ${artifacts}" >&2
    exit 1
  }
  if kubectl --kubeconfig "${kubeconfig}" get namespace shop-eu1 >/dev/null 2>&1; then
    echo "agent batch: namespace shop-eu1 is still there after the batch" >&2
    exit 1
  fi
  echo "agent batch: ran a stand-in client on page-cache, the kubectl arm before KubeMemLens was installed and the other arm after"
}

# The agent evaluation compares an agent with plain kubectl against one that
# also has KubeMemLens. Plain kubectl has `kubectl top` on most real clusters,
# so the evaluation cluster gets a metrics server for as long as it runs. It is
# removed afterwards: other smokes install a stand-in for the same API.
with_metrics_server() {
  local manifest=hack/agent-evaluation/metrics-server.yaml status=0
  if kubectl --kubeconfig "${kubeconfig}" get apiservice v1beta1.metrics.k8s.io >/dev/null 2>&1; then
    echo "refusing to replace an existing metrics API for the agent evaluation" >&2
    exit 1
  fi
  kubectl --kubeconfig "${kubeconfig}" apply -f "${manifest}" >/dev/null
  kubectl --kubeconfig "${kubeconfig}" rollout status deployment/metrics-server -n kube-system --timeout=180s >/dev/null
  kubectl --kubeconfig "${kubeconfig}" wait --for=condition=Available apiservice/v1beta1.metrics.k8s.io --timeout=120s >/dev/null
  "$@" || status=$?
  kubectl --kubeconfig "${kubeconfig}" delete -f "${manifest}" --wait=true --timeout=2m >/dev/null
  return "${status}"
}

run_agent_evaluation_smoke() {
  if [ "${E2E_RUN_AGENT_EVALUATION_SMOKE:-false}" != true ]; then return; fi
  with_metrics_server run_agent_evaluation_checks
}

run_agent_evaluation_checks() {
  AGENT_EVAL_CONTEXT="kind-${cluster_name}" AGENT_EVAL_KUBECONFIG="${kubeconfig}" AGENT_EVAL_CLI="${cli}" \
    AGENT_EVAL_WORKLOAD_IMAGE="${E2E_TRIAGE_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    AGENT_EVAL_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/agent-evaluation" \
    AGENT_EVAL_ACKNOWLEDGE=run-and-remove-kube-memlens-agent-evaluation-scenarios hack/verify-agent-evaluation-kind.sh
  run_agent_batch_smoke_memlens
}

# run_agent_pilot starts real agent runs: hack/agent-evaluation/run-batch.sh on
# this cluster, with the model client the caller's environment names. It spends
# money and sends tool results to the model provider, so it is never part of a
# smoke: the caller sets E2E_RUN_AGENT_PILOT and everything run-batch.sh needs
# to name and acknowledge the batch.
run_agent_pilot() {
  if [ "${E2E_RUN_AGENT_PILOT:-false}" != true ]; then return; fi
  with_metrics_server run_agent_pilot_batch memlens
}

# The kubectl-only arm of the agent evaluation runs here, on the cluster as it
# is before the chart is installed: it must not have KubeMemLens.
run_agent_kubectl_arm() {
  if [ "${E2E_RUN_AGENT_EVALUATION_SMOKE:-false}" = true ]; then with_metrics_server run_agent_batch_smoke_kubectl; fi
  if [ "${E2E_RUN_AGENT_PILOT:-false}" = true ]; then with_metrics_server run_agent_pilot_batch kubectl; fi
}

run_agent_pilot_batch() {
  AGENT_EVAL_ARM="$1" AGENT_EVAL_CONTEXT="kind-${cluster_name}" AGENT_EVAL_KUBECONFIG="${kubeconfig}" AGENT_EVAL_CLI="${cli}" \
    AGENT_EVAL_WORKLOAD_IMAGE="${E2E_TRIAGE_WORKLOAD_IMAGE:-public.ecr.aws/docker/library/busybox@sha256:9532d8c39891ca2ecde4d30d7710e01fb739c87a8b9299685c63704296b16028}" \
    AGENT_EVAL_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/agent-pilot-$1" \
    AGENT_EVAL_ACKNOWLEDGE=run-and-remove-kube-memlens-agent-evaluation-scenarios hack/agent-evaluation/run-batch.sh
}

run_tenant_scoped_read_smoke() {
  local phase=$1
  if [ "${E2E_RUN_TENANT_SCOPED_READ_SMOKE:-false}" != true ] &&
    { [ "${phase}" != install ] || [ "${E2E_RUN_TENANT_ISOLATION_SMOKE:-false}" != true ]; }; then
    return
  fi
  local output_dir=${artifact_dir:-${work_dir}/artifacts}/tenant-scoped-reads/${phase}
  local verifier=hack/verify-tenant-scoped-reads-kind.sh
  local isolation_acknowledgement=
  local expected_commit="" expected_image="" expected_runtime="" expected_local_image="" expected_chart=""
  if [ "${phase}" = install ] && [ "${E2E_RUN_TENANT_ISOLATION_SMOKE:-false}" = true ]; then
    verifier=hack/verify-tenant-isolation-kind.sh
    isolation_acknowledgement=remove-and-restore-kube-memlens-security-controls
    expected_commit=$(git rev-parse HEAD)
    expected_image=${image}
    expected_runtime=$(KUBECONFIG="${kubeconfig}" kubectl get pods -n "${namespace}" -o json |
      jq -r '.items[] | select(.metadata.labels["app.kubernetes.io/name"] | startswith("kube-memlens-")) | .status.containerStatuses[].imageID' | sort -u)
    expected_local_image=$(docker image inspect "${image}" --format '{{.Id}}')
    expected_chart=$(git ls-files charts/kube-memlens | sort | xargs shasum -a 256 | shasum -a 256 | awk '{print $1}')
  fi
  TENANT_READ_KUBECONFIG="${kubeconfig}" \
    TENANT_READ_CONTEXT="kind-${cluster_name}" \
    TENANT_READ_NAMESPACE="${namespace}" \
    TENANT_READ_CLI="${cli}" \
    TENANT_READ_PHASE="${phase}" \
    TENANT_READ_ARTIFACT_DIR="${output_dir}" \
    TENANT_READ_ACKNOWLEDGE=run-and-clean-tenant-read-verification \
    ISOLATION_RELEASE_NAME=kube-memlens \
    ISOLATION_ACKNOWLEDGE="${isolation_acknowledgement}" \
    ISOLATION_EXPECTED_COMMIT="${expected_commit}" \
    ISOLATION_EXPECTED_IMAGE_REFERENCE="${expected_image}" \
    ISOLATION_EXPECTED_RUNTIME_IMAGE_ID="${expected_runtime}" \
    ISOLATION_EXPECTED_LOCAL_IMAGE_ID="${expected_local_image}" \
    ISOLATION_EXPECTED_CHART_SOURCE_SHA256="${expected_chart}" \
    "${verifier}"
}

assert_authenticated_ingestion_healthy() {
  KUBECONFIG="${kubeconfig}" kubectl wait \
    --for=condition=Available apiservice/v1alpha1.memory.kubememlens.io --timeout=90s >/dev/null
  local ports
  ports=$(KUBECONFIG="${kubeconfig}" kubectl get service kube-memlens-collector -n "${namespace}" \
    -o jsonpath='{range .spec.ports[*]}{.port}{"\n"}{end}')
  if [ "${ports}" != 443 ]; then
    echo "secure collector Service ports differ; got: ${ports}" >&2
    return 1
  fi
  for _ in $(seq 1 30); do
    if KUBECONFIG="${kubeconfig}" kubectl logs daemonset/kube-memlens-agent -n "${namespace}" --tail=20 2>/dev/null |
      grep -q 'posted=true'; then
      return
    fi
    sleep 1
  done
  echo "authenticated agent did not resume publishing" >&2
  return 1
}

for command in docker go helm jq kind kubectl; do
  if ! command -v "${command}" >/dev/null 2>&1; then
    echo "required command not found: ${command}" >&2
    exit 1
  fi
done

if [ "${E2E_RUN_AGENT_PILOT:-false}" = true ]; then
  # Before a cluster is built: an agent pilot that could not start is refused.
  for name in AGENT_EVAL_MODEL AGENT_EVAL_MAX_BUDGET_USD AGENT_EVAL_OUTPUT AGENT_EVAL_RUN_ACKNOWLEDGE ANTHROPIC_API_KEY; do
    if [ -z "${!name:-}" ]; then
      echo "E2E_RUN_AGENT_PILOT needs ${name}; see hack/agent-evaluation/README.md" >&2
      exit 1
    fi
  done
fi

if kind get clusters | grep -Fxq "${cluster_name}"; then
  echo "refusing to replace existing kind cluster: ${cluster_name}" >&2
  exit 1
fi

collect_diagnostics() {
  if [ "${cluster_created}" != true ]; then
    return
  fi
  if [ -z "${artifact_dir}" ]; then
    artifact_dir=${work_dir}/artifacts
  fi
  mkdir -p "${artifact_dir}"
  kind export logs "${artifact_dir}/kind" --name "${cluster_name}" >/dev/null 2>&1 || true
  KUBECONFIG="${kubeconfig}" kubectl get all -A -o wide > "${artifact_dir}/resources.txt" 2>&1 || true
  KUBECONFIG="${kubeconfig}" kubectl describe pods -n "${namespace}" > "${artifact_dir}/pods.txt" 2>&1 || true
  # Bind diagnostics to the current hook Job rather than a generated Pod name.
  local hook_uid
  hook_uid=$(KUBECONFIG="${kubeconfig}" kubectl get job kube-memlens-test-connection \
    -n "${namespace}" -o jsonpath='{.metadata.uid}' 2>/dev/null) || hook_uid=
  if [ -n "${hook_uid}" ] && KUBECONFIG="${kubeconfig}" kubectl get pods -n "${namespace}" \
    --selector "batch.kubernetes.io/controller-uid=${hook_uid}" -o json \
    > "${work_dir}/helm-hook-status.private.json" 2>/dev/null; then
    jq '[.items[] | {phase: .status.phase, reason: .status.reason,
      containers: [.status.containerStatuses[]? | {name, terminated: (.state.terminated | {reason, exitCode, signal})}]}]' \
      "${work_dir}/helm-hook-status.private.json" >&2 || true
    # Waiting Pods have no exit reason; retain only allow-listed state counts.
    python3 hack/node-qualification/readiness_failure.py \
      --input "${work_dir}/helm-hook-status.private.json" \
      --output "${artifact_dir}/helm-hook-readiness.json" >&2 || true
  fi
}

cleanup() {
  status=$?
  if [ "${status}" -ne 0 ]; then
    collect_diagnostics
    echo "kind end-to-end test failed; diagnostics: ${artifact_dir:-${work_dir}/artifacts}" >&2
  fi
  if [ "${cluster_created}" = true ]; then
    kind delete cluster --name "${cluster_name}" >/dev/null 2>&1 || true
  fi
  if [ "${status}" -eq 0 ] && [ -z "${E2E_ARTIFACT_DIR:-}" ]; then
    rm -rf "${work_dir}"
  fi
  exit "${status}"
}
trap cleanup EXIT

echo "Building ${image}"
docker build \
  --build-arg VERSION=e2e \
  --build-arg COMMIT="$(git rev-parse HEAD 2>/dev/null || printf unknown)" \
  --build-arg BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -t "${image}" .
go build -trimpath -o "${cli}" ./cmd/kubectl-memlens

echo "Creating ${cluster_name} with ${node_image}"
kind_args=(--name "${cluster_name}" --image "${node_image}" --kubeconfig "${kubeconfig}" --wait 120s)
if [ -n "${E2E_KIND_CONFIG:-}" ]; then
  kind_args+=(--config "${E2E_KIND_CONFIG}")
fi
kind create cluster "${kind_args[@]}"
cluster_created=true
source hack/lib/helm-hook-preflight.sh
source hack/lib/namespace-guard-check.sh
prefetch_helm_hook_image "${cluster_name}" "${chart}" "${work_dir}"
if [ "${E2E_RUN_AGENTLESS_SMOKE:-false}" = true ]; then
  AGENTLESS_KUBECONFIG="${kubeconfig}" AGENTLESS_CONTEXT="kind-${cluster_name}" \
    AGENTLESS_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/agentless" \
    AGENTLESS_ACKNOWLEDGE=run-and-remove-agentless-fixture hack/verify-agentless-kind.sh
fi
kind load docker-image "${image}" --name "${cluster_name}"
run_linux_fixture_benchmarks

# Before the install, while the cluster has no KubeMemLens.
run_agent_kubectl_arm

# Before the install: a server dry run refuses objects another release owns.
verify_namespace_guard "${chart}" "${kubeconfig}" kube-public "${work_dir}"

helm upgrade --install kube-memlens "${chart}" \
  --kubeconfig "${kubeconfig}" \
  --namespace "${namespace}" \
  --create-namespace \
  --set image.repository="${image%:*}" \
  --set image.tag="${image##*:}" \
  --set image.pullPolicy=Never \
  --wait \
  --timeout 3m

KUBECONFIG="${kubeconfig}" kubectl rollout status daemonset/kube-memlens-agent -n "${namespace}" --timeout=2m
KUBECONFIG="${kubeconfig}" kubectl rollout status deployment/kube-memlens-collector -n "${namespace}" --timeout=2m
assert_authenticated_ingestion_healthy
helm test kube-memlens \
  --kubeconfig "${kubeconfig}" \
  --namespace "${namespace}" \
  --timeout 1m

if [ "${E2E_RUN_AUTHENTICATED_INGESTION_SMOKE:-false}" = true ]; then
  AUTH_INGEST_KUBECONFIG="${kubeconfig}" \
    AUTH_INGEST_CONTEXT="kind-${cluster_name}" \
    AUTH_INGEST_NAMESPACE="${namespace}" \
    AUTH_INGEST_ACKNOWLEDGE=run-and-clean-authenticated-ingestion \
    hack/verify-authenticated-ingestion-kind.sh
fi
run_tenant_scoped_read_smoke install

cli_args=(
  --kubeconfig "${kubeconfig}"
  --context "kind-${cluster_name}"
  --collector-namespace "${namespace}"
)

wait_for_doctor() {
  doctor_ok=false
  for _ in $(seq 1 24); do
    if "${cli}" "${cli_args[@]}" doctor --strict > "${work_dir}/doctor.txt" 2>&1; then
      doctor_ok=true
      break
    fi
    sleep 5
  done
  if [ "${doctor_ok}" != true ]; then
    cat "${work_dir}/doctor.txt" >&2
    return 1
  fi
  cat "${work_dir}/doctor.txt"
}

wait_for_doctor
"${cli}" "${cli_args[@]}" status --output json > "${work_dir}/status.json"
jq -e '.data.status == "ready" and .store.reliability.state == "ready"' "${work_dir}/status.json" >/dev/null
"${cli}" "${cli_args[@]}" top pods --all-namespaces > "${work_dir}/top.txt"
grep -q '^NAMESPACE' "${work_dir}/top.txt"
"${cli}" "${cli_args[@]}" top workloads --all-namespaces > "${work_dir}/workloads.txt"
grep -q 'Deployment.*kube-memlens-collector' "${work_dir}/workloads.txt"
"${cli}" "${cli_args[@]}" top pods --all-namespaces \
  --selector app.kubernetes.io/name=kube-memlens-collector \
  --field-selector metadata.namespace="${namespace}" \
  --sort-by name --no-headers > "${work_dir}/selected-top.txt"
"${cli}" "${cli_args[@]}" top pods --all-namespaces --output json > "${work_dir}/top.json"
grep -q '"kind": "Pod"' "${work_dir}/top.json"
collector_pod=$(KUBECONFIG="${kubeconfig}" kubectl get pods -n "${namespace}" \
  -l app.kubernetes.io/name=kube-memlens-collector \
  -o jsonpath='{.items[0].metadata.name}')
grep -q "${collector_pod}" "${work_dir}/selected-top.txt"
agent_pod=$(KUBECONFIG="${kubeconfig}" kubectl get pods -n "${namespace}" \
  -l app.kubernetes.io/name=kube-memlens-agent \
  -o jsonpath='{.items[0].metadata.name}')
"${cli}" "${cli_args[@]}" compare "pod/${collector_pod}" "pod/${agent_pod}" -n "${namespace}" > "${work_dir}/compare-live.txt"
grep -q '^Live comparison:' "${work_dir}/compare-live.txt"
evidence_window_ok=false
for _ in $(seq 1 12); do
  "${cli}" "${cli_args[@]}" explain pod "${collector_pod}" -n "${namespace}" --output json > "${work_dir}/explain.json"
  if jq -e '.schemaVersion == 6 and (.finding.severity | length > 0) and
    (.finding.confidence | length > 0) and (.finding.caveats | length > 0) and
    (.finding.evidenceWindow.observationStart != null) and
    .finding.evidenceWindow.counterDeltaKnown == true' "${work_dir}/explain.json" >/dev/null; then
    evidence_window_ok=true
    break
  fi
  sleep 2
done
[ "${evidence_window_ok}" = true ] || {
  echo "Pod explanation did not match schema 6 with a counter-delta evidence window" >&2
  exit 1
}
"${cli}" "${cli_args[@]}" explain pod "${collector_pod}" -n "${namespace}" > "${work_dir}/explain.txt"
grep -q '^Pod:' "${work_dir}/explain.txt"
grep -q '^Severity:' "${work_dir}/explain.txt"
grep -q '^Observation window:' "${work_dir}/explain.txt"
grep -Eq '^Counter window: .+ to .+' "${work_dir}/explain.txt"
for sensitive_field in containerID cgroupPath labels podUID; do
  if grep -q "\"${sensitive_field}\"" "${work_dir}/explain.json"; then
    echo "machine explanation contains sensitive field: ${sensitive_field}" >&2
    exit 1
  fi
done
"${cli}" "${cli_args[@]}" explain workload deployment/kube-memlens-collector -n "${namespace}" > "${work_dir}/explain-workload.txt"
grep -q '^Workload: Deployment/' "${work_dir}/explain-workload.txt"
triage_ok=false
for _ in $(seq 1 12); do
  "${cli}" "${cli_args[@]}" triage --all-namespaces --output json > "${work_dir}/triage.json"
  if jq -e '.apiVersion == "output.kubememlens.io/v1" and .kind == "TriageReport" and .data.schemaVersion == 1 and
    .data.summary.podsSeen > 0 and .coverage.completeness == "complete" and (.coverage.nodesExpected // 0) > 0' \
    "${work_dir}/triage.json" >/dev/null; then
    triage_ok=true
    break
  fi
  sleep 2
done
[ "${triage_ok}" = true ] || {
  echo "triage --all-namespaces did not return a complete TriageReport" >&2
  exit 1
}
"${cli}" "${cli_args[@]}" triage -n "${namespace}" > "${work_dir}/triage.txt"
grep -q '^Pods seen: ' "${work_dir}/triage.txt"
"${cli}" "${cli_args[@]}" recommend pod "${collector_pod}" -n "${namespace}" --output json > "${work_dir}/recommend.json"
grep -q '"automaticMutation": false' "${work_dir}/recommend.json"
# Cost section (ADR 0043): priced only when a price file is named, from the
# collector Pod's own request and its cgroup's peak.
if jq -e 'has("cost")' "${work_dir}/recommend.json" >/dev/null; then
  echo "recommend printed a cost section without --prices" >&2
  exit 1
fi
printf 'apiVersion: memlens.kubememlens.io/v1\nkind: Prices\ncurrency: USD\nmemory:\n  perGiBMonth: "3.20"\n' > "${work_dir}/prices.yaml"
"${cli}" "${cli_args[@]}" recommend pod "${collector_pod}" -n "${namespace}" --prices "${work_dir}/prices.yaml" --output json > "${work_dir}/recommend-cost.json"
jq -e '
  .cost.currency == "USD" and .cost.hoursPerMonth == 730 and .cost.memory.pricePerGiBMonth == "3.20"
  and .cost.memory.requested.bytes > 0 and .cost.memory.peak.bytes > 0 and .cost.memory.containersWithPeak >= 1
  and ([.cost.memory.requested.perMonth, .cost.memory.peak.perMonth, .cost.memory.requestedAbovePeak.perMonth] | all(test("^[0-9]+\\.[0-9]{2}$")))
  and (.cost.memory.peakSince | type == "string") and ([.cost.caveats[]?.code] | index("peak-window-unknown") | not)
  and (.cost | has("cpu") | not) and .automaticMutation == false' "${work_dir}/recommend-cost.json" >/dev/null || {
  echo "recommend --prices did not price the collector Pod's request and peak, with the period the peak covers" >&2
  jq -c '.cost' "${work_dir}/recommend-cost.json" >&2 || true
  exit 1
}
echo "recommend --prices: $(jq -r '.cost.memory | "requested \(.requested.bytes) bytes at \(.requested.perMonth), peak \(.peak.bytes) bytes at \(.peak.perMonth), not used \(.requestedAbovePeak.perMonth) USD a month, peak since \(.peakSince)"' "${work_dir}/recommend-cost.json")"
# The MCP server started with the same price file returns the same section
# from memlens_recommend, over stdio; started without one it returns none.
mcp_recommend() {
  local output=$1
  shift
  {
    printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"cost-check","version":"0"}}}'
    printf '%s\n' '{"jsonrpc":"2.0","method":"notifications/initialized"}'
    jq -cn --arg pod "${collector_pod}" --arg namespace "${namespace}" \
      '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:"memlens_recommend",arguments:{kind:"pod",name:$pod,namespace:$namespace}}}'
    # The server answers while its input is open; give it time before EOF.
    sleep 15
  } | "${cli}" "${cli_args[@]}" mcp "$@" 2>"${output}.err" | jq -c 'select(.id == 2)' > "${output}"
}
mcp_recommend "${work_dir}/mcp-recommend-cost.json" --prices "${work_dir}/prices.yaml"
jq -e '.result.structuredContent | (.kind == "Recommendation" and .data.cost.currency == "USD"
  and .data.cost.memory.requested.bytes > 0 and (.data.cost.memory.peakSince | type == "string"))' "${work_dir}/mcp-recommend-cost.json" >/dev/null || {
  echo "memlens_recommend did not return the cost section from the server's price file" >&2
  jq -c '.result.structuredContent.data.cost // .error // .' "${work_dir}/mcp-recommend-cost.json" >&2 || true
  exit 1
}
mcp_recommend "${work_dir}/mcp-recommend.json"
jq -e '.result.structuredContent | (.kind == "Recommendation" and (.data | has("cost") | not))' "${work_dir}/mcp-recommend.json" >/dev/null || {
  echo "memlens_recommend returned a cost section although the server had no price file" >&2
  exit 1
}
echo "memlens_recommend over stdio: cost section with --prices, none without"
"${cli}" "${cli_args[@]}" history pod "${collector_pod}" -n "${namespace}" > "${work_dir}/history.txt"
grep -q '^Pod:' "${work_dir}/history.txt"
grep -q '^TIME' "${work_dir}/history.txt"
"${cli}" "${cli_args[@]}" history pod "${collector_pod}" -n "${namespace}" --since 15m > "${work_dir}/history-since.txt"
grep -q '^TIME' "${work_dir}/history-since.txt"
"${cli}" "${cli_args[@]}" capture --namespace "${namespace}" --pod "${collector_pod}" --include-history --output "${work_dir}/incident.json" > "${work_dir}/capture.txt"
grep -q '"redacted": true' "${work_dir}/incident.json"
if grep -q '/kubepods' "${work_dir}/incident.json"; then
  echo "redacted incident contains a cgroup path" >&2
  exit 1
fi
# A redacted capture names nothing in the cluster: names are capture-local
# aliases, and a single-Pod capture always holds namespace-1/pod-1.
collector_node=$(KUBECONFIG="${kubeconfig}" kubectl get pod "${collector_pod}" -n "${namespace}" -o jsonpath='{.spec.nodeName}')
for real_name in "${collector_pod}" "${collector_node}"; do
  if grep -Fq "${real_name}" "${work_dir}/incident.json"; then
    echo "redacted incident contains the real name ${real_name}" >&2
    exit 1
  fi
done
grep -Fq -- '--pod namespace-1/pod-1' "${work_dir}/capture.txt" || {
  echo "capture did not print the alias to replay with; it printed:" >&2
  cat "${work_dir}/capture.txt" >&2
  exit 1
}
"${cli}" replay "${work_dir}/incident.json" --pod namespace-1/pod-1 > "${work_dir}/replay.txt"
grep -q '^Diagnosis:' "${work_dir}/replay.txt"
grep -q '^Severity:' "${work_dir}/replay.txt"
grep -q '^Confidence:' "${work_dir}/replay.txt"
grep -q '^Observation window:' "${work_dir}/replay.txt"
grep -q '^Counter window:' "${work_dir}/replay.txt"
grep -q '^Caveats:' "${work_dir}/replay.txt"
"${cli}" "${cli_args[@]}" capture --namespace "${namespace}" --pod "${collector_pod}" --output "${work_dir}/incident-after.json" > "${work_dir}/capture-after.txt"
"${cli}" compare --before "${work_dir}/incident.json" --after "${work_dir}/incident-after.json" --pod namespace-1/pod-1 > "${work_dir}/compare-incidents.txt"
grep -q '^Incident comparison:' "${work_dir}/compare-incidents.txt"
"${cli}" compare --before "${work_dir}/incident.json" --after "${work_dir}/incident-after.json" --workload namespace-1/deployment/deployment-1 > "${work_dir}/compare-workload-incidents.txt"
grep -q '^Workload incident comparison:' "${work_dir}/compare-workload-incidents.txt"

KUBECONFIG="${kubeconfig}" kubectl get --raw \
  "/apis/memory.kubememlens.io/v1alpha1/metrics/current" \
  | jq -r '.content' > "${work_dir}/collector-metrics.txt"
grep -q '^kubememlens_collector_ingestion_requests_total' "${work_dir}/collector-metrics.txt"
grep -q 'kind="history_points"' "${work_dir}/collector-metrics.txt"
if KUBECONFIG="${kubeconfig}" kubectl get --raw \
  "/api/v1/namespaces/${namespace}/pods/${agent_pod}:8082/proxy/metrics" \
  > "${work_dir}/agent-metrics.txt" 2>&1; then
  echo "agent metrics are remotely reachable through the Pod proxy" >&2
  exit 1
fi
run_resource_metrics_smoke
run_memory_qos_smoke
run_evidence_discovery_smoke
run_pod_resource_smoke
run_tui_smoke
run_triage_smoke
run_removed_records_smoke
run_node_pressure_smoke
run_agent_evaluation_smoke
run_agent_pilot
run_live_density_smoke
[ "${E2E_RUN_RELIABILITY_SMOKE:-false}" != true ] || RELIABILITY_KUBECONFIG="${kubeconfig}" RELIABILITY_ARTIFACT_DIR="${artifact_dir:-${work_dir}/artifacts}/reliability" RELIABILITY_ACKNOWLEDGE=disrupt-and-restore-kube-memlens-components hack/verify-reliability-kind.sh

# Last before the upgrade: it restarts the collector, which loses its state.
run_history_replay_smoke

helm upgrade kube-memlens "${chart}" \
  --kubeconfig "${kubeconfig}" \
  --namespace "${namespace}" \
  --reuse-values \
  --set agent.interval=6s \
  --wait \
  --timeout 3m
KUBECONFIG="${kubeconfig}" kubectl rollout status daemonset/kube-memlens-agent -n "${namespace}" --timeout=2m
KUBECONFIG="${kubeconfig}" kubectl rollout status deployment/kube-memlens-collector -n "${namespace}" --timeout=2m
assert_authenticated_ingestion_healthy
helm test kube-memlens \
  --kubeconfig "${kubeconfig}" \
  --namespace "${namespace}" \
  --timeout 1m
run_tenant_scoped_read_smoke upgrade

helm rollback kube-memlens 1 \
  --kubeconfig "${kubeconfig}" \
  --namespace "${namespace}" \
  --wait \
  --timeout 3m
KUBECONFIG="${kubeconfig}" kubectl rollout status daemonset/kube-memlens-agent -n "${namespace}" --timeout=2m
KUBECONFIG="${kubeconfig}" kubectl rollout status deployment/kube-memlens-collector -n "${namespace}" --timeout=2m
assert_authenticated_ingestion_healthy
helm test kube-memlens \
  --kubeconfig "${kubeconfig}" \
  --namespace "${namespace}" \
  --timeout 1m
wait_for_doctor
run_tenant_scoped_read_smoke rollback

helm uninstall kube-memlens --kubeconfig "${kubeconfig}" --namespace "${namespace}" --wait
if KUBECONFIG="${kubeconfig}" kubectl get clusterrole kube-memlens-agent >/dev/null 2>&1; then
  echo "cluster role remains after uninstall" >&2
  exit 1
fi
if KUBECONFIG="${kubeconfig}" kubectl get clusterrolebinding kube-memlens-agent >/dev/null 2>&1; then
  echo "cluster role binding remains after uninstall" >&2
  exit 1
fi
for resource in \
  apiservice/v1alpha1.memory.kubememlens.io \
  clusterrole/kube-memlens-namespace-viewer \
  clusterrole/kube-memlens-cluster-viewer \
  clusterrole/kube-memlens-metrics-reader \
  clusterrolebinding/kube-memlens-auth-delegator \
  clusterrole/kube-memlens-collector-node-reader clusterrolebinding/kube-memlens-collector-node-reader \
  clusterrole/kube-memlens-cert-bootstrap \
  clusterrolebinding/kube-memlens-cert-bootstrap; do
  if KUBECONFIG="${kubeconfig}" kubectl get "${resource}" >/dev/null 2>&1; then
    echo "cluster-scoped authenticated-ingestion resource remains after uninstall: ${resource}" >&2
    exit 1
  fi
done
if KUBECONFIG="${kubeconfig}" kubectl get secret kube-memlens-extension-tls -n "${namespace}" >/dev/null 2>&1; then
  echo "extension TLS Secret remains after uninstall" >&2
  exit 1
fi
if KUBECONFIG="${kubeconfig}" kubectl get rolebinding kube-memlens-extension-authentication-reader -n kube-system >/dev/null 2>&1; then
  echo "extension authentication reader binding remains after uninstall" >&2
  exit 1
fi

echo "kind end-to-end test passed"
