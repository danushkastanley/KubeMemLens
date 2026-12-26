#!/usr/bin/env bash

# Reads one agent's loopback metrics twice through a port-forward and checks
# that its Pod history buffer (ADR 0039) is on, is filling and is inside its
# byte ceiling. Opt-in from hack/e2e-kind.sh. It creates nothing in the
# cluster.
set -Eeuo pipefail

context=${REPLAY_CONTEXT:-}
kubeconfig=${REPLAY_KUBECONFIG:-}
artifact_dir=${REPLAY_ARTIFACT_DIR:-}
collector_namespace=${REPLAY_COLLECTOR_NAMESPACE:-kube-memlens}
local_port=${REPLAY_LOCAL_PORT:-18482}
byte_ceiling=16777216
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-replay.XXXXXX")
port_forward_pid=""
outcome=failed

fail() {
  echo "history replay check error: $*" >&2
  exit 1
}

for command in kubectl curl awk; do
  command -v "${command}" >/dev/null 2>&1 || fail "required command not found: ${command}"
done
[ -n "${context}" ] || fail "REPLAY_CONTEXT is required"
[ -f "${kubeconfig}" ] || fail "REPLAY_KUBECONFIG must be a file"
[ -n "${artifact_dir}" ] || fail "REPLAY_ARTIFACT_DIR is required"

kctl() { kubectl --kubeconfig "${kubeconfig}" --context "${context}" "$@"; }

stop_port_forward() {
  if [ -n "${port_forward_pid}" ]; then
    kill "${port_forward_pid}" >/dev/null 2>&1 || true
    wait "${port_forward_pid}" 2>/dev/null || true
    port_forward_pid=""
  fi
}

cleanup() {
  local status=$?
  trap - EXIT
  # bash 3.2, the macOS default, leaves $? at 0 here when the script died on an
  # unbound variable. Only the last line of the script sets the outcome to
  # passed, so anything else is a failure whatever $? says.
  if [ "${outcome}" != passed ] && [ "${status}" -eq 0 ]; then
    status=1
  fi
  stop_port_forward
  mkdir -p "${artifact_dir}"
  # The metrics hold counts and sizes only, no workload names.
  cp "${work_dir}"/agent-metrics-*.txt "${work_dir}"/agent-args.txt "${artifact_dir}/" 2>/dev/null || true
  rm -rf -- "${work_dir:?}"
  exit "${status}"
}
trap cleanup EXIT

# value <file> <series> prints the sample of one exact series, or nothing.
value() { awk -v series="$2" '$1 == series {print $2}' "$1"; }

read_metrics() {
  local output=$1 ready=false
  kctl port-forward -n "${collector_namespace}" "pod/${agent_pod}" "${local_port}:8082" \
    > "${work_dir}/port-forward.log" 2>&1 &
  port_forward_pid=$!
  for _ in $(seq 1 50); do
    if curl -fsS --connect-timeout 1 --max-time 2 "http://127.0.0.1:${local_port}/metrics" > "${output}" 2>/dev/null; then
      ready=true
      break
    fi
    kill -0 "${port_forward_pid}" >/dev/null 2>&1 || break
    sleep 0.2
  done
  stop_port_forward
  [ "${ready}" = true ] || fail "could not read the metrics of agent Pod ${agent_pod} through a port-forward: $(tr '\n' ' ' < "${work_dir}/port-forward.log")"
}

agent_pod=$(kctl get pods -n "${collector_namespace}" -l app.kubernetes.io/name=kube-memlens-agent \
  --field-selector=status.phase=Running -o jsonpath='{.items[0].metadata.name}')
[ -n "${agent_pod}" ] || fail "no running agent Pod in namespace ${collector_namespace}"

kctl get pod -n "${collector_namespace}" "${agent_pod}" -o jsonpath='{range .spec.containers[0].args[*]}{@}{"\n"}{end}' > "${work_dir}/agent-args.txt"
if grep -q -- '^--history-replay=false$' "${work_dir}/agent-args.txt"; then
  fail "agent Pod ${agent_pod} was started with its history buffer off; its arguments: $(tr '\n' ' ' < "${work_dir}/agent-args.txt")"
fi

read_metrics "${work_dir}/agent-metrics-1.txt"
pods_before=$(value "${work_dir}/agent-metrics-1.txt" 'kubememlens_agent_history_buffer{kind="pods"}')
points_before=$(value "${work_dir}/agent-metrics-1.txt" 'kubememlens_agent_history_buffer{kind="points"}')
if [ -z "${pods_before}" ] || [ -z "${points_before}" ]; then
  fail "agent Pod ${agent_pod} does not report kubememlens_agent_history_buffer; the buffer is off or the metric is gone"
fi
[ "${pods_before}" -gt 0 ] || fail "agent Pod ${agent_pod} buffers history for 0 Pods on a node that runs Pods"

# Three scans at the chart's 5-second interval.
sleep 16
read_metrics "${work_dir}/agent-metrics-2.txt"
points_after=$(value "${work_dir}/agent-metrics-2.txt" 'kubememlens_agent_history_buffer{kind="points"}')
bytes_after=$(value "${work_dir}/agent-metrics-2.txt" 'kubememlens_agent_history_buffer{kind="estimated_bytes"}')
[ "${points_after:-0}" -gt "${points_before}" ] ||
  fail "the buffer of agent Pod ${agent_pod} held ${points_before} points and, 16 seconds later, ${points_after:-none}; it is not filling"
if [ "${bytes_after:-0}" -le 0 ] || [ "${bytes_after}" -gt "${byte_ceiling}" ]; then
  fail "the buffer of agent Pod ${agent_pod} estimates ${bytes_after:-no} bytes; want more than 0 and at most ${byte_ceiling}"
fi
for kind in pod_samples_over_pod_ceiling points_over_byte_ceiling; do
  losses=$(value "${work_dir}/agent-metrics-2.txt" "kubememlens_agent_history_buffer_losses_total{kind=\"${kind}\"}")
  [ "${losses}" = 0 ] || fail "a small kind node reports ${losses:-no} ${kind} losses; want 0"
done

echo "agent history buffer: ${pods_before} Pods, points went from ${points_before} to ${points_after}, ${bytes_after} estimated bytes"
outcome=passed
echo "history replay verification passed"
