#!/usr/bin/env bash

# Removes one Pod from a disposable namespace and checks that the collector
# keeps a removed record for its container and reports it in `status`
# (ADR 0038). Then lets the kernel OOM-kill a second Pod, removes it, and
# checks that its post-mortem can still be read (issue 310). Last, it lets the
# kubelet evict a third Pod for its emptyDir sizeLimit and checks that the
# eviction is named, and told apart from the OOM kill (ADR 0040). Opt-in from hack/e2e-kind.sh; it creates and deletes only the
# namespace named below.
set -Eeuo pipefail

required_acknowledgement=run-and-remove-kube-memlens-removed-record-check
namespace=kube-memlens-removed-check
pod_name=removed-check
context=${REMOVED_CONTEXT:-}
kubeconfig=${REMOVED_KUBECONFIG:-}
cli=${REMOVED_CLI:-}
image=${REMOVED_WORKLOAD_IMAGE:-}
artifact_dir=${REMOVED_ARTIFACT_DIR:-}
collector_namespace=${REMOVED_COLLECTOR_NAMESPACE:-kube-memlens}
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-removed.XXXXXX")
created=false
outcome=failed

fail() {
  echo "removed record check error: $*" >&2
  exit 1
}

for command in kubectl jq; do
  command -v "${command}" >/dev/null 2>&1 || fail "required command not found: ${command}"
done
[ "${REMOVED_ACKNOWLEDGE:-}" = "${required_acknowledgement}" ] || fail "set REMOVED_ACKNOWLEDGE=${required_acknowledgement}"
[ -n "${context}" ] || fail "REMOVED_CONTEXT is required"
[ -f "${kubeconfig}" ] || fail "REMOVED_KUBECONFIG must be a file"
[ -x "${cli}" ] || fail "REMOVED_CLI must be executable"
[[ "${image}" =~ @sha256:[a-f0-9]{64}$ ]] || fail "REMOVED_WORKLOAD_IMAGE must be digest-pinned"
[ -n "${artifact_dir}" ] || fail "REMOVED_ARTIFACT_DIR is required"

kctl() { kubectl --kubeconfig "${kubeconfig}" --context "${context}" "$@"; }
memlens() { "${cli}" --kubeconfig "${kubeconfig}" --context "${context}" --collector-namespace "${collector_namespace}" "$@"; }

cleanup() {
  local status=$?
  trap - EXIT
  # bash 3.2, the macOS default, leaves $? at 0 here when the script died on an
  # unbound variable. Only the last line of the script sets the outcome to
  # passed, so anything else is a failure whatever $? says.
  if [ "${outcome}" != passed ] && [ "${status}" -eq 0 ]; then
    status=1
  fi
  mkdir -p "${artifact_dir}"
  # The fixture names are fixed and status holds counts and times only. The
  # explanation names the kind node, which is deleted with the cluster.
  cp "${work_dir}"/status-*.json "${work_dir}"/status-*.txt "${work_dir}"/explain-removed.* "${work_dir}"/recommend-removed.* "${work_dir}"/mcp-*.json "${work_dir}"/mcp-*.err "${work_dir}"/triage-since.* "${work_dir}"/triage-all.* "${work_dir}"/explain-oom-* "${work_dir}"/recommend-oom-* "${work_dir}"/history-oom-* "${work_dir}"/explain-evicted-* "${work_dir}"/recommend-evicted-* "${work_dir}"/evicted-pod-status.json "${artifact_dir}/" 2>/dev/null || true
  if [ "${created}" = true ]; then
    kctl delete namespace "${namespace}" --wait=true --timeout=2m >/dev/null 2>&1 || status=1
  fi
  rm -rf -- "${work_dir:?}"
  exit "${status}"
}
trap cleanup EXIT

kctl get namespace "${namespace}" >/dev/null 2>&1 && fail "namespace ${namespace} already exists; refusing to reuse it"

created=true
kctl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Namespace
metadata:
  name: ${namespace}
---
apiVersion: v1
kind: Pod
metadata:
  name: ${pod_name}
  namespace: ${namespace}
spec:
  automountServiceAccountToken: false
  terminationGracePeriodSeconds: 1
  securityContext: {runAsNonRoot: true, runAsUser: 65532, runAsGroup: 65532, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: app
      image: ${image}
      command: ["sleep", "3600"]
      resources:
        requests: {memory: 16Mi, cpu: 10m}
        limits: {memory: 16Mi, cpu: 100m}
      securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: ["ALL"]}}
YAML
kctl wait --for=condition=Ready "pod/${pod_name}" -n "${namespace}" --timeout=2m >/dev/null ||
  fail "Pod ${pod_name} did not become ready"

# held prints the number of removed records the collector reports, and fails
# when the collector reports no removed block at all.
held() {
  memlens status --output json > "${work_dir}/status-$1.json" || return 1
  jq -e -r '.store.removed.held' "${work_dir}/status-$1.json"
}

listed=false
for _ in $(seq 1 24); do
  if memlens top pods -n "${namespace}" --output json 2>/dev/null |
    jq -e --arg pod "${pod_name}" '[.. | objects | select(.name? == $pod)] | length > 0' >/dev/null; then
    listed=true
    break
  fi
  sleep 5
done
[ "${listed}" = true ] || fail "the collector did not list Pod ${pod_name} in two minutes"

before=$(held before) || fail "status reports no removed block before the Pod is deleted; see status-before.json"
kctl delete pod "${pod_name}" -n "${namespace}" --wait=true --timeout=1m >/dev/null || fail "Pod ${pod_name} was not deleted"

after=${before}
for _ in $(seq 1 24); do
  after=$(held after) || fail "status reports no removed block after the Pod is deleted; see status-after.json"
  [ "${after}" -gt "${before}" ] && break
  sleep 5
done
[ "${after}" -gt "${before}" ] ||
  fail "removed records held stayed at ${before} for two minutes after Pod ${pod_name} was deleted; see status-after.json"
jq -e '.store.removed | .max > 0 and .held <= .max and (.oldestRemovedAt | type == "string")' "${work_dir}/status-after.json" >/dev/null ||
  fail "the removed block lacks a ceiling or an oldest removal time; see status-after.json"
jq -e '.store.removed | .maxBytes > 0 and .bytes > 0 and .bytes <= .maxBytes' "${work_dir}/status-after.json" >/dev/null ||
  fail "the removed block lacks an estimated size within its byte ceiling; see status-after.json"
memlens status > "${work_dir}/status-after.txt" || fail "status failed in text mode"
grep -q '^  estimated memory: ' "${work_dir}/status-after.txt" ||
  fail "text status does not report the estimated memory of removed records; see status-after.txt"
grep -q "records held: ${after} of " "${work_dir}/status-after.txt" ||
  fail "text status does not report ${after} removed records held; see status-after.txt"
if memlens top pods -n "${namespace}" --output json | jq -e --arg pod "${pod_name}" '[.. | objects | select(.name? == $pod)] | length > 0' >/dev/null; then
  fail "the deleted Pod ${pod_name} is still listed as a current Pod"
fi

# The removed Pod can be read back by name, marked as removed, in text and in
# structured output, and offers no commands for a Pod that no longer exists.
memlens explain pod "${pod_name}" -n "${namespace}" > "${work_dir}/explain-removed.txt" 2>"${work_dir}/explain-removed.err" ||
  fail "explain pod did not answer for the removed Pod ${pod_name}; see explain-removed.err"
if ! grep -q '^Removed Pod: ' "${work_dir}/explain-removed.txt" || ! grep -q "^Pod: ${namespace}/${pod_name}" "${work_dir}/explain-removed.txt"; then
  fail "text explain does not head the removed Pod as removed; see explain-removed.txt"
fi
if grep -q '^Next commands:' "${work_dir}/explain-removed.txt"; then
  fail "text explain offers next commands for a Pod that no longer exists; see explain-removed.txt"
fi
memlens explain pod "${pod_name}" -n "${namespace}" --output json > "${work_dir}/explain-removed.json" ||
  fail "explain pod --output json did not answer for the removed Pod ${pod_name}"
jq -e --arg pod "${pod_name}" '.target.name == $pod and (.removed.removedAt | type == "string")
  and (.removed.lastSeenAt | type == "string") and .nextCommands == []' "${work_dir}/explain-removed.json" >/dev/null ||
  fail "structured explain lacks the removed block or offers next commands; see explain-removed.json"
# recommend pod answers the same way, and so do the two MCP tools an agent
# would call for a Pod it saw in an earlier reading.
memlens recommend pod "${pod_name}" -n "${namespace}" > "${work_dir}/recommend-removed.txt" 2>"${work_dir}/recommend-removed.err" ||
  fail "recommend pod did not answer for the removed Pod ${pod_name}; see recommend-removed.err"
if ! grep -q '^Removed Pod: ' "${work_dir}/recommend-removed.txt" || ! grep -q "^Recommendation: Pod/${namespace}/${pod_name}" "${work_dir}/recommend-removed.txt"; then
  fail "text recommend does not head the removed Pod as removed; see recommend-removed.txt"
fi
memlens recommend pod "${pod_name}" -n "${namespace}" --output json > "${work_dir}/recommend-removed.json" ||
  fail "recommend pod --output json did not answer for the removed Pod ${pod_name}"
jq -e --arg pod "${pod_name}" '.target.name == $pod and (.removed.removedAt | type == "string") and (.removed.lastSeenAt | type == "string")
  and ([.finding.caveats[]? | select(startswith("No node reports this Pod any more"))] | length == 1)' "${work_dir}/recommend-removed.json" >/dev/null ||
  fail "structured recommend lacks the removed block or its caveat; see recommend-removed.json"
if memlens recommend pod "${pod_name}" -n "${namespace}" --profilers >/dev/null 2>&1; then
  fail "recommend pod --profilers answered for a Pod that no longer runs"
fi
mcp_call() {
  local tool=$1
  {
    printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"removed-check","version":"0"}}}'
    printf '%s\n' '{"jsonrpc":"2.0","method":"notifications/initialized"}'
    jq -cn --arg tool "${tool}" --arg pod "${pod_name}" --arg namespace "${namespace}" \
      '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:$tool,arguments:{kind:"pod",name:$pod,namespace:$namespace}}}'
    # The server answers while its input is open; give it time before EOF.
    sleep 15
  } | memlens mcp 2>"${work_dir}/mcp-${tool}.err" | jq -c 'select(.id == 2)' > "${work_dir}/mcp-${tool}.json"
}
for tool in memlens_explain memlens_recommend; do
  mcp_call "${tool}" || fail "${tool} did not answer over stdio; see mcp-${tool}.err"
  jq -e --arg pod "${pod_name}" '.result.isError != true and (.result.structuredContent | .scope.target.name == $pod
    and (.data.removed.removedAt | type == "string") and (.data.removed.lastSeenAt | type == "string"))' "${work_dir}/mcp-${tool}.json" >/dev/null ||
    fail "${tool} does not return the removed Pod with its removed block; see mcp-${tool}.json"
done
# An all-namespaces triage says removed evidence is held and does not rank it.
memlens triage --all-namespaces --output json > "${work_dir}/triage-all.json" || fail "triage --all-namespaces failed"
jq -e --arg pod "${pod_name}" '.coverage.removedRecords >= 1 and ([.data.findings[]? | select(.target.name? == $pod)] | length == 0)' \
  "${work_dir}/triage-all.json" >/dev/null ||
  fail "all-namespaces triage does not count the removed record in coverage, or ranks the removed Pod; see triage-all.json"
memlens triage --all-namespaces > "${work_dir}/triage-all.txt" || fail "triage --all-namespaces failed in text mode"
grep -q 'removed container records held, not ranked: [1-9]' "${work_dir}/triage-all.txt" ||
  fail "text triage does not mention the removed records held; see triage-all.txt"
if memlens explain pod never-existed -n "${namespace}" >/dev/null 2>&1; then
  fail "explain pod answered for a Pod that never existed"
fi

# A post-mortem outlives the Pod (issue 310): a Pod the kernel OOM-killed is
# deleted, and explain pod still reports the kill, when it finished and that
# the Pod is gone. The Pod never restarts, so its state is the same each run.
oom_pod=oom-killed-check
oom_explained() {
  memlens explain pod "${oom_pod}" -n "${namespace}" --output json > "${work_dir}/explain-oom-$1.json" 2>"${work_dir}/explain-oom-$1.err" &&
    jq -e --arg pod "${oom_pod}" '.target.name == $pod and .finding.diagnosis == "oom-risk"
      and ([.notRunning[]? | select(.name == "app" and .state == "terminated" and .reason == "OOMKilled" and .exitCode == 137
        and (.finishedAt | type == "string"))] | length == 1)' "${work_dir}/explain-oom-$1.json" >/dev/null
}
kctl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata:
  name: ${oom_pod}
  namespace: ${namespace}
spec:
  automountServiceAccountToken: false
  restartPolicy: Never
  terminationGracePeriodSeconds: 1
  securityContext: {runAsNonRoot: true, runAsUser: 65532, runAsGroup: 65532, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: app
      image: ${image}
      # Grows anonymous memory by about 1 MiB a second until the kernel ends it.
      command: ["sh", "-c", "chunk=\$(printf %1048576s x); s=; while :; do s=\$s\$chunk; sleep 1; done"]
      resources:
        requests: {memory: 32Mi, cpu: 10m}
        limits: {memory: 32Mi, cpu: 100m}
      securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: ["ALL"]}}
YAML
oom_reason=
for _ in $(seq 1 36); do
  oom_reason=$(kctl get pod "${oom_pod}" -n "${namespace}" -o jsonpath='{.status.containerStatuses[0].state.terminated.reason}' 2>/dev/null || true)
  [ -n "${oom_reason}" ] && break
  sleep 5
done
[ "${oom_reason}" = OOMKilled ] ||
  fail "Pod ${oom_pod} did not end as OOMKilled in three minutes (container ended as \"${oom_reason:-still running}\")"
oom_seen=false
for _ in $(seq 1 24); do
  if oom_explained current; then oom_seen=true; break; fi
  sleep 5
done
[ "${oom_seen}" = true ] ||
  fail "explain pod did not report the OOM kill of ${oom_pod} while the Pod existed; see explain-oom-current.json and .err"
kctl delete pod "${oom_pod}" -n "${namespace}" --wait=true --timeout=1m >/dev/null || fail "Pod ${oom_pod} was not deleted"
oom_kept=false
for _ in $(seq 1 24); do
  if oom_explained removed && jq -e '(.removed.removedAt | type == "string") and .nextCommands == []' "${work_dir}/explain-oom-removed.json" >/dev/null; then
    oom_kept=true
    break
  fi
  sleep 5
done
[ "${oom_kept}" = true ] ||
  fail "explain pod did not keep the OOM kill of ${oom_pod} after the Pod was deleted; see explain-oom-removed.json and .err"
memlens explain pod "${oom_pod}" -n "${namespace}" > "${work_dir}/explain-oom-removed.txt" || fail "explain pod failed in text mode for the removed Pod ${oom_pod}"
if ! grep -q '^Removed Pod: ' "${work_dir}/explain-oom-removed.txt" || ! grep -q 'OOMKilled' "${work_dir}/explain-oom-removed.txt"; then
  fail "text explain does not show the removed Pod ${oom_pod} as removed and OOMKilled; see explain-oom-removed.txt"
fi
memlens recommend pod "${oom_pod}" -n "${namespace}" --output json > "${work_dir}/recommend-oom-removed.json" ||
  fail "recommend pod did not answer for the removed Pod ${oom_pod}"
jq -e '(.removed.removedAt | type == "string") and .finding.diagnosis == "oom-risk"' "${work_dir}/recommend-oom-removed.json" >/dev/null ||
  fail "recommend pod does not keep the OOM finding for the removed Pod ${oom_pod}; see recommend-oom-removed.json"
memlens history pod "${oom_pod}" -n "${namespace}" > "${work_dir}/history-oom-removed.txt" 2>"${work_dir}/history-oom-removed.err" ||
  fail "history pod did not answer for the removed Pod ${oom_pod} inside the history window; see history-oom-removed.err"

# An eviction is told apart from an OOM kill, before and after the Pod is
# deleted (ADR 0040). The Pod writes past the sizeLimit of a disk-backed
# emptyDir, so the kubelet evicts it without any pressure on the node.
evicted_pod=evicted-check
evicted_explained() {
  memlens explain pod "${evicted_pod}" -n "${namespace}" --output json > "${work_dir}/explain-evicted-$1.json" 2>"${work_dir}/explain-evicted-$1.err" &&
    jq -e --arg pod "${evicted_pod}" '.target.name == $pod and .finding.diagnosis == "evicted" and .finding.severity == "high"
      and .kubernetes.eviction == {resource: "ephemeral-storage", cause: "pod-limit"} and .kubernetes.phase == "Failed"' \
      "${work_dir}/explain-evicted-$1.json" >/dev/null
}
kctl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata:
  name: ${evicted_pod}
  namespace: ${namespace}
spec:
  automountServiceAccountToken: false
  restartPolicy: Never
  terminationGracePeriodSeconds: 1
  securityContext: {runAsNonRoot: true, runAsUser: 65532, runAsGroup: 65532, seccompProfile: {type: RuntimeDefault}}
  volumes:
    - name: scratch
      emptyDir: {sizeLimit: 4Mi}
  containers:
    - name: app
      image: ${image}
      command: ["sh", "-c", "dd if=/dev/zero of=/scratch/fill bs=1M count=32 && sleep 3600"]
      volumeMounts: [{name: scratch, mountPath: /scratch}]
      resources:
        requests: {memory: 16Mi, cpu: 10m}
        limits: {memory: 16Mi, cpu: 100m}
      securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: ["ALL"]}}
YAML
evicted_reason=
for _ in $(seq 1 60); do
  evicted_reason=$(kctl get pod "${evicted_pod}" -n "${namespace}" -o jsonpath='{.status.reason}' 2>/dev/null || true)
  [ -n "${evicted_reason}" ] && break
  sleep 5
done
kctl get pod "${evicted_pod}" -n "${namespace}" -o json 2>/dev/null |
  jq '{phase: .status.phase, reason: .status.reason, message: .status.message, conditions: [.status.conditions[]? | {type, status, reason}],
    containers: [.status.containerStatuses[]? | {name, hasID: ((.containerID // "") != ""), state}]}' > "${work_dir}/evicted-pod-status.json" || true
[ "${evicted_reason}" = Evicted ] ||
  fail "the kubelet did not evict Pod ${evicted_pod} for its emptyDir sizeLimit in five minutes (status reason \"${evicted_reason:-none}\"); see evicted-pod-status.json"
evicted_seen=false
for _ in $(seq 1 24); do
  if evicted_explained current; then evicted_seen=true; break; fi
  sleep 5
done
[ "${evicted_seen}" = true ] ||
  fail "explain pod did not report ${evicted_pod} as evicted for its own storage limit while the Pod existed; see explain-evicted-current.json, .err and evicted-pod-status.json"
kctl delete pod "${evicted_pod}" -n "${namespace}" --wait=true --timeout=1m >/dev/null || fail "Pod ${evicted_pod} was not deleted"
evicted_kept=false
for _ in $(seq 1 24); do
  if evicted_explained removed && jq -e '(.removed.removedAt | type == "string") and .nextCommands == []' "${work_dir}/explain-evicted-removed.json" >/dev/null; then
    evicted_kept=true
    break
  fi
  sleep 5
done
[ "${evicted_kept}" = true ] ||
  fail "explain pod did not keep the eviction of ${evicted_pod} after the Pod was deleted; see explain-evicted-removed.json and .err"
memlens explain pod "${evicted_pod}" -n "${namespace}" > "${work_dir}/explain-evicted-removed.txt" || fail "explain pod failed in text mode for the removed Pod ${evicted_pod}"
if ! grep -q '^Removed Pod: ' "${work_dir}/explain-evicted-removed.txt" || ! grep -q '^  evicted: resource ephemeral-storage, cause pod-limit$' "${work_dir}/explain-evicted-removed.txt"; then
  fail "text explain does not show the removed Pod ${evicted_pod} as removed and evicted for its storage limit; see explain-evicted-removed.txt"
fi
memlens recommend pod "${evicted_pod}" -n "${namespace}" --output json > "${work_dir}/recommend-evicted-removed.json" ||
  fail "recommend pod did not answer for the removed Pod ${evicted_pod}"
jq -e '.finding.diagnosis == "evicted" and .recommendations[0].id == "investigate-eviction"' "${work_dir}/recommend-evicted-removed.json" >/dev/null ||
  fail "recommend pod does not give the eviction step for the removed Pod ${evicted_pod}; see recommend-evicted-removed.json"
# The OOM-killed Pod above must not have been called an eviction.
jq -e '.kubernetes.eviction == null' "${work_dir}/explain-oom-removed.json" >/dev/null ||
  fail "the OOM-killed Pod ${oom_pod} carries an eviction; see explain-oom-removed.json"

# triage --since lists both Pods by how they ended, and not the Pod that was
# deleted while healthy (ADR 0040).
memlens triage -n "${namespace}" --since 30m --output json > "${work_dir}/triage-since.json" 2>"${work_dir}/triage-since.err" ||
  fail "triage --since failed; see triage-since.err"
jq -e --arg oom "${oom_pod}" --arg evicted "${evicted_pod}" --arg healthy "${pod_name}" '
  (.data.removed.pods | map({key: .target.name, value: .}) | from_entries) as $pods
  | $pods[$oom].outcome == "oom-killed" and $pods[$evicted].outcome == "evicted"
    and $pods[$evicted].evictionResource == "ephemeral-storage" and $pods[$evicted].evictionCause == "pod-limit"
    and ($pods | has($healthy) | not) and (.data.removed.podsNotListed == 0)
    and ([.data.findings[].target.name] | index($oom) == null and index($evicted) == null)
    and ([.warnings[].code] | index("removed-pods-not-available") == null)' "${work_dir}/triage-since.json" >/dev/null ||
  fail "triage --since does not list ${oom_pod} as oom-killed and ${evicted_pod} as evicted, apart from the findings; see triage-since.json"
memlens triage -n "${namespace}" --since 30m > "${work_dir}/triage-since.txt" || fail "triage --since failed in text mode"
if ! grep -q '^Removed in the last 30m after an OOM kill or an eviction (last recorded state, not ranked):$' "${work_dir}/triage-since.txt" ||
  ! grep -Eq "OOM killed +${namespace}/${oom_pod} " "${work_dir}/triage-since.txt" ||
  ! grep -Eq "evicted \\(ephemeral-storage\\) +${namespace}/${evicted_pod} " "${work_dir}/triage-since.txt"; then
  fail "text triage --since does not list both removed Pods; see triage-since.txt"
fi
memlens triage -n "${namespace}" --output json | jq -e '.data | has("removed") | not' >/dev/null ||
  fail "triage without --since carries a removed section"
grep -Eq '^Removed at [0-9T:Z-]+; last recorded outcome: OOM killed\.$' "${work_dir}/history-oom-removed.txt" ||
  fail "history pod for the removed Pod ${oom_pod} does not end with its removal and outcome; see history-oom-removed.txt"

echo "removed record check: records held went from ${before} to ${after}"
echo "removed record check: triage --since lists ${oom_pod} as oom-killed and ${evicted_pod} as evicted, not ranked"
echo "removed record check: ${evicted_pod} was evicted for its emptyDir sizeLimit, deleted, and is still explained as evicted"
echo "removed record check: ${oom_pod} was OOM-killed, deleted, and is still explained as oom-risk with its kill"
outcome=passed
echo "removed record verification passed"
