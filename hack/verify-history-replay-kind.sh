#!/usr/bin/env bash

# Checks the agents' Pod history replay (ADR 0039) on a disposable cluster.
# It reads one agent's loopback metrics through a port-forward and requires
# its history buffer to be on, filling and inside its byte ceiling. It then
# restarts the collector once, which starts a new collector generation, and
# requires that agent to replay its buffered Pods to it, and status and
# history pod to show what was replayed. Opt-in from hack/e2e-kind.sh. It creates nothing; the restart loses the collector's
# in-memory state, which is what it is there to test.
set -Eeuo pipefail

required_acknowledgement=restart-the-kube-memlens-collector-once
context=${REPLAY_CONTEXT:-}
kubeconfig=${REPLAY_KUBECONFIG:-}
cli=${REPLAY_CLI:-}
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

for command in kubectl curl awk jq; do
  command -v "${command}" >/dev/null 2>&1 || fail "required command not found: ${command}"
done
[ "${REPLAY_ACKNOWLEDGE:-}" = "${required_acknowledgement}" ] || fail "set REPLAY_ACKNOWLEDGE=${required_acknowledgement}"
[ -n "${context}" ] || fail "REPLAY_CONTEXT is required"
[ -f "${kubeconfig}" ] || fail "REPLAY_KUBECONFIG must be a file"
[ -x "${cli}" ] || fail "REPLAY_CLI must be executable"
[ -n "${artifact_dir}" ] || fail "REPLAY_ARTIFACT_DIR is required"

kctl() { kubectl --kubeconfig "${kubeconfig}" --context "${context}" "$@"; }
memlens() { "${cli}" --kubeconfig "${kubeconfig}" --context "${context}" --collector-namespace "${collector_namespace}" "$@"; }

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
  cp "${work_dir}"/agent-metrics-*.txt "${work_dir}"/agent-args.txt "${work_dir}"/status.json "${work_dir}"/status.txt "${artifact_dir}/" 2>/dev/null || true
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

replayed_before=$(value "${work_dir}/agent-metrics-2.txt" 'kubememlens_agent_history_replay_series_total')
[ -n "${replayed_before}" ] || fail "agent Pod ${agent_pod} does not report kubememlens_agent_history_replay_series_total"
pods_buffered=$(value "${work_dir}/agent-metrics-2.txt" 'kubememlens_agent_history_buffer{kind="pods"}')

# A new collector Pod is a new generation and a new ingestion epoch.
kctl rollout restart -n "${collector_namespace}" deployment/kube-memlens-collector > /dev/null
kctl rollout status -n "${collector_namespace}" deployment/kube-memlens-collector --timeout=3m > /dev/null ||
  fail "the collector did not become ready after its restart"

# The agent adopts the new epoch on its next post, and sends a page of up to
# 20 Pods beside each post after that.
replayed_after=${replayed_before}
for _ in $(seq 1 30); do
  sleep 5
  read_metrics "${work_dir}/agent-metrics-3.txt"
  replayed_after=$(value "${work_dir}/agent-metrics-3.txt" 'kubememlens_agent_history_replay_series_total')
  if [ "$((replayed_after - replayed_before))" -ge "${pods_buffered}" ]; then
    break
  fi
done
replayed=$((replayed_after - replayed_before))
if [ "${replayed}" -lt "${pods_buffered}" ]; then
  fail "agent Pod ${agent_pod} buffered ${pods_buffered} Pods before the collector restart and, 150 seconds after it, the new collector had accepted the replay of ${replayed}"
fi
if [ "${agent_pod}" != "$(kctl get pods -n "${collector_namespace}" -l app.kubernetes.io/name=kube-memlens-agent --field-selector=status.phase=Running -o jsonpath='{.items[0].metadata.name}')" ]; then
  fail "the agent Pod changed during the check, so its buffer was not the one replayed"
fi
echo "collector restart: agent replayed ${replayed} Pod series to the new collector generation"

# What the operator sees. The agent Pod itself ran through the restart, so its
# own series is one the agent gave back.
memlens status -o json > "${work_dir}/status.json" 2> "${work_dir}/status.err" ||
  fail "status failed after the replay: $(tr '\n' ' ' < "${work_dir}/status.err")"
jq -e '.store.reliability.history as $history | $history.replay
  | .nodesReplayed >= 1 and .nodesReplayed <= .nodesExpected and .pointsAccepted > 0
    and (.replayedFrom | sub("\\.[0-9]+"; "") | fromdateiso8601) < ($history.resetAt | sub("\\.[0-9]+"; "") | fromdateiso8601)' \
  "${work_dir}/status.json" > /dev/null ||
  fail "status does not report the replay, or reports points from after this generation started: $(jq -c '.store.reliability.history' "${work_dir}/status.json")"
memlens status > "${work_dir}/status.txt" 2>> "${work_dir}/status.err" || fail "status failed in text"
grep -q '^  history replayed by agents: [1-9]' "${work_dir}/status.txt" ||
  fail "status text has no replay line: $(grep -i 'history' "${work_dir}/status.txt" | tr '\n' ' ')"
memlens history pod "${agent_pod}" -n "${collector_namespace}" > "${work_dir}/history-pod.txt" 2> "${work_dir}/history-pod.err" ||
  fail "history pod failed for ${agent_pod}: $(tr '\n' ' ' < "${work_dir}/history-pod.err")"
if ! grep -q ' \*  ' "${work_dir}/history-pod.txt" || ! grep -q 'are marked \*' "${work_dir}/history-pod.txt"; then
  fail "history pod marks no replayed point for ${agent_pod}, which ran through the restart: $(tail -3 "${work_dir}/history-pod.txt" | tr '\n' ' ')"
fi
echo "operator view: $(grep '^  history replayed by agents' "${work_dir}/status.txt" | sed 's/^  //'); $(tail -1 "${work_dir}/history-pod.txt")"
outcome=passed
echo "history replay verification passed"
