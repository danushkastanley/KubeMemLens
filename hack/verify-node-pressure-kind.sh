#!/usr/bin/env bash

# Puts one CPU of a disposable cluster's Node under contention and checks that
# `explain node` reports CPU pressure from the agent's reading, with the Pods
# that caused it listed by use and by stall (ADR 0042). Four busy loops are
# pinned to the same CPU, so the Node stalls while only one core is busy.
# Memory pressure is not produced: it is not safe on a shared Docker VM.
# Opt-in from hack/e2e-kind.sh; it creates and deletes only the namespace
# named below.
set -Eeuo pipefail

required_acknowledgement=run-and-remove-kube-memlens-node-pressure-check
namespace=kube-memlens-node-pressure-check
loops=4
context=${NODE_PRESSURE_CONTEXT:-}
kubeconfig=${NODE_PRESSURE_KUBECONFIG:-}
cli=${NODE_PRESSURE_CLI:-}
image=${NODE_PRESSURE_WORKLOAD_IMAGE:-}
artifact_dir=${NODE_PRESSURE_ARTIFACT_DIR:-}
collector_namespace=${NODE_PRESSURE_COLLECTOR_NAMESPACE:-kube-memlens}
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-node-pressure.XXXXXX")
created=false
outcome=failed

fail() {
  echo "node pressure check error: $*" >&2
  exit 1
}

for command in kubectl jq; do
  command -v "${command}" >/dev/null 2>&1 || fail "required command not found: ${command}"
done
[ "${NODE_PRESSURE_ACKNOWLEDGE:-}" = "${required_acknowledgement}" ] || fail "set NODE_PRESSURE_ACKNOWLEDGE=${required_acknowledgement}"
[ -n "${context}" ] || fail "NODE_PRESSURE_CONTEXT is required"
[ -f "${kubeconfig}" ] || fail "NODE_PRESSURE_KUBECONFIG must be a file"
[ -x "${cli}" ] || fail "NODE_PRESSURE_CLI must be executable"
[[ "${image}" =~ @sha256:[a-f0-9]{64}$ ]] || fail "NODE_PRESSURE_WORKLOAD_IMAGE must be digest-pinned"
[ -n "${artifact_dir}" ] || fail "NODE_PRESSURE_ARTIFACT_DIR is required"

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
  # The fixture names are fixed. The documents name the kind node, which is
  # deleted with the cluster.
  cp "${work_dir}"/explain-node.* "${artifact_dir}/" 2>/dev/null || true
  if [ "${created}" = true ]; then
    kctl delete namespace "${namespace}" --wait=true --timeout=2m >/dev/null 2>&1 || status=1
  fi
  rm -rf -- "${work_dir:?}"
  exit "${status}"
}
trap cleanup EXIT

kctl get namespace "${namespace}" >/dev/null 2>&1 && fail "namespace ${namespace} already exists; refusing to reuse it"
node=$(kctl get nodes -o jsonpath='{.items[0].metadata.name}')
[ -n "${node}" ] || fail "the cluster has no Node"

# Before the load, explain node must already answer: this install has no node
# context component. A busy cluster can be under CPU pressure already, so the
# check below does not rest on the Node's own number alone: it requires the
# four Pods created here to be listed, each with its use and its stall.
memlens explain node "${node}" --output json > "${work_dir}/explain-node.before.json" 2> "${work_dir}/explain-node.before.err" ||
  fail "explain node failed before the load; see explain-node.before.err"
jq -e '.analysis.nodeName != "" and (.analysis.caveats | index("node-source-missing") != null)' "${work_dir}/explain-node.before.json" >/dev/null ||
  fail "explain node did not answer as an install without the node context component; see explain-node.before.json"

created=true
kctl create namespace "${namespace}" >/dev/null
for index in $(seq 0 $((loops - 1))); do
  kctl apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata:
  name: cpu-wait-${index}
  namespace: ${namespace}
spec:
  nodeName: ${node}
  restartPolicy: Never
  terminationGracePeriodSeconds: 0
  automountServiceAccountToken: false
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: loop
      image: ${image}
      # Every loop is pinned to CPU 0, so three of the four always wait.
      command: ["taskset", "1", "sh", "-c", "while :; do :; done"]
      resources:
        requests:
          cpu: 10m
          memory: 8Mi
        limits:
          memory: 16Mi
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: ["ALL"]
YAML
done
kctl wait --namespace "${namespace}" --for=condition=Ready pod --all --timeout=2m >/dev/null ||
  fail "the busy Pods did not start; taskset may not be allowed to pin to CPU 0 on this Node"

# The Node's CPU "some" average over ten seconds must cross the warning
# threshold, from the agent's reading, and every busy Pod must be listed with
# what it used and how much it stalled. The list is ordered by use.
# shellcheck disable=SC2016 # A jq program: its variables are jq's, not the shell's.
pressured='
  [.analysis.pressure[]? | select(.resource == "cpu")][0] as $cpu
  | $cpu != null and $cpu.severity == "warning" and $cpu.source == "cgroup" and $cpu.someAvg10 >= 10
  and ($cpu | has("fullAvg10") | not) and $cpu.orderedBy == "use"
  and ([$cpu.contributors[] | select(.namespace == $ns and (.name | startswith("cpu-wait-")) and .usePercent > 0 and .stalledSomeAvg10 > 0)] | length) == $loops
  and ([$cpu.contributors[].usePercent // 0] | . == (sort | reverse))
  and (.analysis.caveats | index("contribution-is-correlation") != null)
  and ([.analysis.signals[] | select(.code == "node-cpu-some-stall-10s" and .severity == "warning" and .source == "cgroup")] | length) == 1
  and (.analysis.severity == "warning" or .analysis.severity == "critical")'
seen=false
for _ in $(seq 1 24); do
  if memlens explain node "${node}" --output json > "${work_dir}/explain-node.json" 2> "${work_dir}/explain-node.err" &&
    jq -e --arg ns "${namespace}" --argjson loops "${loops}" "${pressured}" "${work_dir}/explain-node.json" >/dev/null; then
    seen=true
    break
  fi
  sleep 5
done
[ "${seen}" = true ] || fail "explain node did not report CPU pressure with the ${loops} busy Pods as contributors; see explain-node.json"

memlens explain node "${node}" > "${work_dir}/explain-node.txt" 2>> "${work_dir}/explain-node.err" || fail "explain node text output failed"
grep -Eq '^cpu: warning; some avg10 [0-9.]+%; source cgroup;' "${work_dir}/explain-node.txt" ||
  fail "the text output has no CPU pressure line; see explain-node.txt"
# The text view wraps at 100 columns, so the sentence is matched across lines.
tr '\n' ' ' < "${work_dir}/explain-node.txt" | tr -s ' ' | grep -q "That does not show which Pod caused it\." ||
  fail "the text output lists contributors without saying what the list does not show; see explain-node.txt"
grep -Eq "^  [0-9]+\. ${namespace}/cpu-wait-[0-9]: uses [0-9.]+%; stalled some avg10 [0-9.]+%$" "${work_dir}/explain-node.txt" ||
  fail "the text output does not list a busy Pod with its use and stall; see explain-node.txt"

# triage on the Node carries the same pressure as a section of its own, with
# at most five Pods for the resource, and never among the ranked findings. A
# namespace scope has no such section.
memlens triage --node "${node}" --all-namespaces --output json > "${work_dir}/explain-node.triage.json" 2>> "${work_dir}/explain-node.err" ||
  fail "triage --node failed; see explain-node.err"
jq -e --arg node "${node}" --arg ns "${namespace}" '
  .data.nodePressure as $section
  | ($section.nodes | length) == 1 and $section.nodes[0].node == $node and $section.nodesNotListed == 0
  and ([$section.nodes[0].resources[] | select(.resource == "cpu")][0] as $cpu
    | $cpu.severity == "warning" and $cpu.someAvg10 >= 10 and ($cpu | has("fullAvg10") | not) and $cpu.orderedBy == "use"
    and ($cpu.contributors | length) <= 5
    and ([$cpu.contributors[] | select(.namespace == $ns and (.name | startswith("cpu-wait-")) and .usePercent > 0 and .stalledSomeAvg10 > 0)] | length) == 4)
  and $section.caveat == "contribution-is-correlation"
  and ([.data.findings[] | tostring | select(test("cpu-wait-"))] | length) == 0' "${work_dir}/explain-node.triage.json" >/dev/null ||
  fail "triage --node does not carry the Node pressure section with the busy Pods; see explain-node.triage.json"
memlens triage -n "${namespace}" --output json 2>> "${work_dir}/explain-node.err" | jq -e '.data | has("nodePressure") | not' >/dev/null ||
  fail "a namespace-scoped triage carries a Node pressure section"
memlens triage --node "${node}" --all-namespaces > "${work_dir}/explain-node.triage.txt" 2>> "${work_dir}/explain-node.err" || fail "triage --node text output failed"
grep -Eq "^  ${node}: cpu warning, some avg10 [0-9.]+%$" "${work_dir}/explain-node.triage.txt" ||
  fail "the triage text has no Node pressure line; see explain-node.triage.txt"
grep -Eq "^    ${namespace}/cpu-wait-[0-9]: uses [0-9.]+%, stalled [0-9.]+%$" "${work_dir}/explain-node.triage.txt" ||
  fail "the triage text does not list a busy Pod under the Node; see explain-node.triage.txt"

# --rank cpu puts the four busy Pods first, by the CPU time they used.
memlens explain node "${node}" --rank cpu --limit 4 --output json > "${work_dir}/explain-node.rank-cpu.json" 2>> "${work_dir}/explain-node.err" ||
  fail "explain node --rank cpu failed; see explain-node.err"
jq -e --arg ns "${namespace}" '
  .analysis.rankings.metric == "cpu" and (.analysis.rankings.pods | length) == 4
  and all(.analysis.rankings.pods[]; .namespace == $ns and (.name | startswith("cpu-wait-")) and .cpuUsageMicros > 0 and .cpuSomeAvg10 > 0)
  and ([.analysis.rankings.pods[].cpuUsageMicros] | . == (sort | reverse))' "${work_dir}/explain-node.rank-cpu.json" >/dev/null ||
  fail "explain node --rank cpu does not put the busy Pods first; see explain-node.rank-cpu.json"

some=$(jq -r '[.analysis.pressure[] | select(.resource == "cpu")][0].someAvg10' "${work_dir}/explain-node.json")
covered=$(jq -r '[.analysis.pressure[] | select(.resource == "cpu")][0].coveredUsePercent' "${work_dir}/explain-node.json")
echo "node pressure check: ${node} reports CPU pressure, some avg10 ${some}%, from the agent's reading"
echo "node pressure check: all ${loops} busy Pods are listed by use with their stall; the list covers ${covered}% of mapped CPU use"
echo "node pressure check: explain node --rank cpu puts the ${loops} busy Pods first"
echo "node pressure check: triage --node lists the Node under CPU pressure with the busy Pods, apart from the findings"

# A capture taken while the Node is under pressure carries the pressure list
# and its contributors, and must read back from its file. replay reads the
# file with no cluster access. compare is not used: it needs the kubelet's
# memory samples, which a default install does not have.
capture="${work_dir}/node-under-pressure.incident.json"
memlens capture --node "${node}" --output "${capture}" > /dev/null 2>> "${work_dir}/explain-node.err" ||
  fail "capture --node failed while the Node was under pressure; see explain-node.err"
jq -e '.evidence.analysis.pressure | length >= 1' "${capture}" >/dev/null ||
  fail "the Node capture carries no resource pressure; see node-under-pressure.incident.json"
"${cli}" --kubeconfig "${work_dir}/missing-offline-config" replay "${capture}" \
  > "${work_dir}/node-under-pressure.replay.txt" 2>> "${work_dir}/explain-node.err" ||
  fail "a Node capture taken under pressure could not be read back; see explain-node.err"
grep -q '^Node incident captured: ' "${work_dir}/node-under-pressure.replay.txt" ||
  fail "replay of the Node capture printed no Node incident; see node-under-pressure.replay.txt"
echo "node pressure check: a capture taken under pressure reads back from its file"
outcome=passed
echo "node pressure verification passed"
