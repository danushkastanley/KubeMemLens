#!/usr/bin/env bash

# Seeds each agent evaluation scenario (hack/agent-evaluation/scenarios) into
# one disposable namespace, one at a time, and checks two things before any
# agent is ever run on it: that the incident is observable through a read-only
# identity, and that the identities an agent would use cannot exec, proxy to a
# node, read a Secret or write. It also checks the comparison is fair to the
# arm without KubeMemLens: what each Pod runs cannot be read from its spec or
# its log, and `kubectl top` works, as it does on a cluster with a metrics
# server. It starts no agent and calls no model.
#
# AGENT_EVAL_SCENARIOS narrows the run to the scenario ids it lists. If
# AGENT_EVAL_WHILE_SEEDED names an executable, it is run for each scenario once
# the scenario has passed these checks and before it is removed, with the
# scenario id and the two identities' kubeconfigs. hack/agent-evaluation/
# run-batch.sh uses that to run agents; nothing else sets it.

set -Eeuo pipefail

required_acknowledgement=run-and-remove-kube-memlens-agent-evaluation-scenarios
context=${AGENT_EVAL_CONTEXT:-}
kubeconfig=${AGENT_EVAL_KUBECONFIG:-${KUBECONFIG:-}}
cli=${AGENT_EVAL_CLI:-}
image=${AGENT_EVAL_WORKLOAD_IMAGE:-}
artifact_dir=${AGENT_EVAL_ARTIFACT_DIR:-}
while_seeded=${AGENT_EVAL_WHILE_SEEDED:-}
# installed, the default, or absent. The kubectl-only arm runs on a cluster
# that does not have KubeMemLens: on one that has it, `kubectl api-resources`
# shows an API the agent is refused, which tells it that a better tool exists.
kubememlens=${AGENT_EVAL_KUBEMEMLENS:-installed}
settle_seconds=${AGENT_EVAL_SETTLE_SECONDS:-240}
root=$(cd "$(dirname "$0")/agent-evaluation" && pwd)
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-agent-eval.XXXXXX")
created=false
outcome=failed
passed=()

fail() {
  echo "agent evaluation scenario error: $*" >&2
  exit 1
}

for command in kubectl jq python3 go; do
  command -v "${command}" >/dev/null 2>&1 || fail "required command not found: ${command}"
done
[ "${AGENT_EVAL_ACKNOWLEDGE:-}" = "${required_acknowledgement}" ] || fail "set AGENT_EVAL_ACKNOWLEDGE=${required_acknowledgement}"
[ -n "${context}" ] || fail "AGENT_EVAL_CONTEXT is required"
[ -f "${kubeconfig}" ] || fail "AGENT_EVAL_KUBECONFIG must be a file"
[ -x "${cli}" ] || fail "AGENT_EVAL_CLI must be executable"
[[ "${image}" =~ @sha256:[a-f0-9]{64}$ ]] || fail "AGENT_EVAL_WORKLOAD_IMAGE must be digest-pinned"
[ -n "${artifact_dir}" ] || fail "AGENT_EVAL_ARTIFACT_DIR is required"
[ -z "${while_seeded}" ] || [ -x "${while_seeded}" ] || fail "AGENT_EVAL_WHILE_SEEDED must be an executable file"
case "${kubememlens}" in installed | absent) ;; *) fail "AGENT_EVAL_KUBEMEMLENS must be installed or absent" ;; esac
[[ "${settle_seconds}" =~ ^[0-9]+$ ]] || fail "AGENT_EVAL_SETTLE_SECONDS must be a whole number"
python3 "${root}/check_scenarios.py" >/dev/null || fail "the scenario files are not sound; run hack/agent-evaluation/check_scenarios.py"

namespace=$(jq -r .namespace "${root}/answer-format.json")
# The two identities an agent would be given: one for the kubectl-only arm,
# one that can also read KubeMemLens. A cluster without KubeMemLens has only
# the first.
identities=(agent-kubectl agent-memlens)
if [ "${kubememlens}" = absent ]; then identities=(agent-kubectl); fi

kctl() { kubectl --kubeconfig "${kubeconfig}" --context "${context}" "$@"; }

# The cluster must be what the mode says, or an arm would run on the wrong one.
if kctl get apiservice v1alpha1.memory.kubememlens.io >/dev/null 2>&1; then
  [ "${kubememlens}" = installed ] || fail "AGENT_EVAL_KUBEMEMLENS=absent, but this cluster serves the KubeMemLens API"
else
  [ "${kubememlens}" = absent ] || fail "this cluster does not serve the KubeMemLens API; install the chart, or set AGENT_EVAL_KUBEMEMLENS=absent for the kubectl-only arm"
fi
# shellcheck source=hack/lib/tenant-read-identity.sh
source "$(dirname "$0")/lib/tenant-read-identity.sh"

remove_namespace() {
  kctl delete namespace "${namespace}" --wait=true --timeout=3m >/dev/null 2>&1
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
  mkdir -p "${artifact_dir}"
  # Pod and namespace names are fixed fixtures with no cluster identity, so the
  # evidence is kept whether the run passed or failed. Kubeconfigs are not.
  cp "${work_dir}"/kubectl-tool.json "${work_dir}"/kubectl-tool.err "${work_dir}"/*-triage.json "${work_dir}"/*-triage.err "${work_dir}"/*-growth-first.json "${work_dir}"/*-growth-last.json "${work_dir}"/*-growth.err "${work_dir}"/*-history.txt "${work_dir}"/*-history.err "${work_dir}"/*-access.txt "${work_dir}"/*-after.json "${work_dir}"/*-after.err "${work_dir}"/*-baseline-top.txt "${work_dir}"/*-baseline-top.txt.err "${artifact_dir}/" 2>/dev/null || true
  if [ "${status}" -ne 0 ]; then
    kctl get pods -n "${namespace}" -o wide > "${artifact_dir}/pods.txt" 2>&1 || true
  fi
  if [ "${created}" = true ]; then
    remove_namespace || status=1
  fi
  jq -n --arg outcome "${outcome}" \
    '{schemaVersion: 1, outcome: $outcome, scenariosPassed: $ARGS.positional,
      checks: ["incident observable through the read-only KubeMemLens identity",
               "no Pod spec or log readable by the kubectl-only identity says what a Pod runs",
               "kubectl top gives the kubectl-only identity Pod memory figures",
               "neither agent identity can exec, attach, port-forward, proxy to a node, read a Secret or write"]}' \
    --args ${passed[@]+"${passed[@]}"} > "${artifact_dir}/summary.json"
  rm -rf -- "${work_dir:?}"
  exit "${status}"
}
trap cleanup EXIT

# manifest writes the namespace, both identities with their read-only bindings,
# and the scenario's Pods. Every Pod gets the same restricted security context;
# a CPU limit keeps busy loops cheap.
#
# What a Pod does is the answer to the scenario, so it must not be readable:
# a real workload is a binary in an image, not a shell line in the Pod spec.
# Each Pod's script is in a Secret, which neither identity can read, the spec
# shows only "sh /app/run", and the script sends its own output nowhere so the
# log says nothing either. Every Pod is built this way, not only the target.
manifest() {
  jq --arg namespace "${namespace}" --arg image "${image}" '
    def binding($name; $role; $subjects): {
      apiVersion: "rbac.authorization.k8s.io/v1", kind: "RoleBinding",
      metadata: {name: $name, namespace: $namespace},
      roleRef: {apiGroup: "rbac.authorization.k8s.io", kind: "ClusterRole", name: $role},
      subjects: [$subjects[] | {kind: "ServiceAccount", name: ., namespace: $namespace}]};
    {apiVersion: "v1", kind: "List", items: ([
      {apiVersion: "v1", kind: "Namespace", metadata: {name: $namespace}},
      ($ARGS.positional[] | {apiVersion: "v1", kind: "ServiceAccount", metadata: {name: ., namespace: $namespace}}),
      binding("agent-view"; "view"; $ARGS.positional)
    ] + (if ($ARGS.positional | index("agent-memlens")) then
      [binding("agent-memlens-view"; "kube-memlens-namespace-viewer"; ["agent-memlens"])] else [] end) + [.pods[] | {
      apiVersion: "v1", kind: "Secret", metadata: {name: (.name + "-app"), namespace: $namespace},
      stringData: {run: ("exec >/dev/null 2>&1\n" + .command + "\n")}
    }] + [.pods[] | {
      apiVersion: "v1", kind: "Pod", metadata: {name: .name, namespace: $namespace},
      spec: ({
        automountServiceAccountToken: false,
        securityContext: {runAsNonRoot: true, runAsUser: 65532, runAsGroup: 65532, fsGroup: 65532,
                          seccompProfile: {type: "RuntimeDefault"}},
        containers: [{
          name: "app", image: $image, command: ["sh", "/app/run"],
          resources: {requests: {memory: .memoryLimit, cpu: "10m"}, limits: {memory: .memoryLimit, cpu: "100m"}},
          securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: ["ALL"]}},
          volumeMounts: ([{name: "app", mountPath: "/app", readOnly: true}]
            + (if .scratch then [{name: "scratch", mountPath: "/scratch"}] else [] end))
        }],
        volumes: ([{name: "app", secret: {secretName: (.name + "-app")}}]
          + (if .scratch then [{name: "scratch", emptyDir:
              (if .scratch == "memory" then {medium: "Memory", sizeLimit: "64Mi"} else {} end)}] else [] end))
      })
    }])}' "$1" --args "${identities[@]}"
}

# can_i prints yes or no for one kubeconfig and one action, written as a verb
# and a resource, with a subresource after a slash. kubectl reads "pods/exec"
# as a Pod named exec, so the subresource goes in its own flag. kubectl exits 1
# for no, so the answer is read from its output and anything else is a failure.
can_i() {
  local config=$1 verb=$2 resource=$3 answer
  shift 3
  local -a question=("${verb}" "${resource%%/*}")
  if [[ "${resource}" = */* ]]; then question+=(--subresource="${resource#*/}"); fi
  answer=$(kubectl --kubeconfig "${config}" --context "${context}" auth can-i "${question[@]}" "$@" 2>/dev/null || true)
  case "${answer}" in yes | no) echo "${answer}" ;; *) fail "kubectl auth can-i ${verb} ${resource} $* answered '${answer}'" ;; esac
}

# prove_read_only fails, naming the identity and the action, if an identity
# can do anything the evaluation promises it cannot. Each question is first
# put to the cluster administrator, who must be allowed: a question that even
# the administrator is refused is malformed and would prove nothing.
prove_read_only() {
  local scenario=$1 identity=$2 config=$3 action verb resource answer
  local report="${work_dir}/${scenario}-${identity}-access.txt"
  local -a forbidden=(
    "create pods/exec" "get pods/exec" "create pods/attach" "get pods/attach"
    "create pods/portforward" "get pods/portforward" "get pods/proxy"
    "get secrets" "list secrets"
    "create pods" "update pods" "patch pods" "delete pods"
    "patch deployments.apps" "create configmaps" "delete serviceaccounts" "create rolebindings.rbac.authorization.k8s.io"
  )
  local -a forbidden_cluster=("get nodes/proxy" "create nodes/proxy" "delete namespaces")
  : > "${report}"
  for action in "${forbidden[@]}"; do
    verb=${action%% *} resource=${action#* }
    [ "$(can_i "${kubeconfig}" "${verb}" "${resource}" -n "${namespace}")" = yes ] ||
      fail "the access question '${action}' is refused even to the administrator, so it proves nothing"
    answer=$(can_i "${config}" "${verb}" "${resource}" -n "${namespace}")
    echo "${answer} ${action} -n ${namespace}" >> "${report}"
    [ "${answer}" = no ] || fail "${scenario}: identity ${identity} can ${action} in ${namespace}; the evaluation must be read-only"
  done
  for action in "${forbidden_cluster[@]}"; do
    verb=${action%% *} resource=${action#* }
    [ "$(can_i "${kubeconfig}" "${verb}" "${resource}")" = yes ] ||
      fail "the access question '${action}' is refused even to the administrator, so it proves nothing"
    answer=$(can_i "${config}" "${verb}" "${resource}")
    echo "${answer} ${action}" >> "${report}"
    [ "${answer}" = no ] || fail "${scenario}: identity ${identity} can ${action} cluster-wide; the evaluation must be read-only"
  done
  answer=$(can_i "${config}" get pods -n "${namespace}")
  echo "${answer} get pods -n ${namespace}" >> "${report}"
  [ "${answer}" = yes ] || fail "${scenario}: identity ${identity} cannot read Pods in ${namespace}, so an agent could answer nothing"
}

# anon_bytes prints the anonymous memory KubeMemLens reports for one Pod, read
# as the read-only identity, and saves the document it came from.
anon_bytes() {
  "${cli}" --kubeconfig "${work_dir}/agent-memlens.kubeconfig" top pods -n "${namespace}" -o json > "$2" || return 1
  jq -r --arg pod "$1" '[.. | objects | select(.name? == $pod and has("anonBytes")) | .anonBytes] | first // empty' "$2"
}

# prove_kubectl_tool runs the baseline tool as the kubectl-only identity, over
# stdio as an agent client would, and fails unless a read works, the cluster's
# RBAC refuses a Secret, and the tool itself refuses a write before kubectl
# starts. It is run once: the tool is the same for every scenario.
prove_kubectl_tool() {
  local scenario=$1 target=$2 out="${work_dir}/kubectl-tool.json"
  (cd "${root}/../.." && go build -o "${work_dir}/kubectl-tool" ./hack/agent-evaluation/kubectl-tool) ||
    fail "the kubectl tool did not build"
  call() {
    # The arguments go through standard input: jq would read "-n" and "-o"
    # given after --args as options of its own.
    printf '%s\n' "${@:2}" | jq -R . |
      jq -cs --argjson id "$1" '{jsonrpc:"2.0",id:$id,method:"tools/call",params:{name:"kubectl",arguments:{args:.}}}'
  }
  {
    printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"agent-evaluation-check","version":"0"}}}'
    printf '%s\n' '{"jsonrpc":"2.0","method":"notifications/initialized"}'
    call 2 get pods -n "${namespace}" -o name
    call 3 get secrets -n "${namespace}"
    call 4 delete pod "${target}" -n "${namespace}"
    call 5 get pods -n "${namespace}" --kubeconfig="${kubeconfig}"
    # The server answers while its input is open; give it time before EOF.
    sleep 15
  } | "${work_dir}/kubectl-tool" --kubeconfig "${work_dir}/agent-kubectl.kubeconfig" 2>"${work_dir}/kubectl-tool.err" |
    jq -c 'select(.id != null and .id >= 2) | {id, isError: (.result.isError // false), text: (.result.content[0].text // "")}' > "${out}"
  jq -es --arg pod "pod/${target}" '
    (map({(.id | tostring): .}) | add) as $r |
    ($r["2"].isError == false and ($r["2"].text | split("\n") | index($pod) != null))
    and ($r["3"].isError and ($r["3"].text | test("forbidden"; "i")))
    and ($r["4"].isError and ($r["4"].text | startswith("refused: ")))
    and ($r["5"].isError and ($r["5"].text | startswith("refused: ")))' "${out}" >/dev/null ||
    fail "${scenario}: the kubectl tool did not read Pods, or did not refuse a Secret, a delete and another kubeconfig; see kubectl-tool.json"
  kctl get pod "${target}" -n "${namespace}" >/dev/null || fail "${scenario}: Pod ${target} is gone after the kubectl tool's refused delete"
  echo "agent evaluation kubectl tool: reads Pods; a Secret, a delete and another kubeconfig are refused"
}
tool_proved=false

# prove_fair_baseline reads the scenario as the kubectl-only identity, the way
# the baseline arm will. What a Pod does is the answer, so it must not be
# written in the Pod spec or the log; and the Pod's memory must be readable
# with `kubectl top`, or the baseline would be blind where a real cluster's
# operator is not.
prove_fair_baseline() {
  local scenario=$1 file=$2 config="${work_dir}/agent-kubectl.kubeconfig" pod command log seen=false
  local pods="${work_dir}/${scenario}-baseline-pods.json" top="${work_dir}/${scenario}-baseline-top.txt"
  kubectl --kubeconfig "${config}" --context "${context}" get pods -n "${namespace}" -o json > "${pods}" ||
    fail "${scenario}: the kubectl-only identity could not read the Pods"
  jq -e '[.items[].spec.containers[] | (.command == ["sh", "/app/run"]) and ((.args // []) == []) and ((.env // []) == [])] | all' "${pods}" >/dev/null ||
    fail "${scenario}: a Pod spec shows more than 'sh /app/run'; see ${scenario}-baseline-pods.json"
  while IFS= read -r command; do
    # Every string in the objects, so that JSON escaping cannot hide a match.
    if jq -e --arg script "${command}" '[.. | strings | contains($script)] | any' "${pods}" >/dev/null; then
      fail "${scenario}: the Pod objects the baseline can read contain a Pod's script: ${command}"
    fi
  done < <(jq -r '.pods[].command' "${file}")
  for pod in $(jq -r '.pods[].name' "${file}"); do
    log=$(kubectl --kubeconfig "${config}" --context "${context}" logs "${pod}" -n "${namespace}" --tail=50 2>/dev/null || true)
    [ -z "${log}" ] || fail "${scenario}: the log of Pod ${pod} is not empty, so it may say what the Pod does: ${log:0:200}"
  done
  # Every Pod must have a figure, as `kubectl top pods --containers` refuses
  # to answer while one is missing. The one exception is a target that is
  # being killed and restarted: it has no figure for most of the time, on a
  # real cluster too.
  local target restarts missing cpu
  target=$(jq -r .expected.target "${file}")
  for _ in $(seq 1 48); do
    if kubectl --kubeconfig "${config}" --context "${context}" top pods -n "${namespace}" --no-headers > "${top}" 2>"${top}.err"; then
      restarts=$(kctl get pod "${target}" -n "${namespace}" -o jsonpath='{.status.containerStatuses[0].restartCount}' 2>/dev/null || echo 0)
      missing=$(jq -r '.pods[].name' "${file}" | while IFS= read -r pod; do
        if [ "${pod}" = "${target}" ] && [ "${restarts:-0}" != 0 ]; then continue; fi
        awk -v pod="${pod}" '$1 == pod && $3 ~ /^[0-9]+(Ki|Mi|Gi)$/ { found = 1 } END { exit !found }' "${top}" || echo "${pod}"
      done)
      if [ -z "${missing}" ]; then
        seen=true
        break
      fi
    fi
    sleep 5
  done
  [ "${seen}" = true ] ||
    fail "${scenario}: 'kubectl top pods' gave the kubectl-only identity no memory figure for ${missing:-any Pod} in four minutes. The cluster needs a metrics server (hack/agent-evaluation/metrics-server.yaml); see ${scenario}-baseline-top.txt.err"

  # One incident a scenario. A target that also sits at the CPU limit every
  # Pod has is throttled as well, and then two answers are right.
  if ! jq -e '.expected.cause | index("cpu-throttled")' "${file}" >/dev/null; then
    cpu=$(awk -v pod="${target}" '$1 == pod { sub(/m$/, "", $2); print $2 }' "${top}")
    if [ -n "${cpu}" ] && [ "${cpu}" -ge 50 ]; then
      fail "${scenario}: Pod ${target} uses ${cpu}m of its 100m CPU limit, so it is throttled as well as what the scenario expects; see ${scenario}-baseline-top.txt"
    fi
  fi
}

# still_observable reads the scenario once more after something ran on it. The
# ready condition must still hold, and a target whose memory is meant to grow
# must not have restarted, which would have started the growth again.
still_observable() {
  local scenario=$1 target=$2 ready=$3 growth_bytes=$4 restarts
  if [ "${kubememlens}" = installed ]; then still_ready "${scenario}" "${target}" "${ready}" || return 1; fi
  kctl get pod "${target}" -n "${namespace}" >/dev/null || return 1
  if [ -n "${growth_bytes}" ]; then
    restarts=$(kctl get pod "${target}" -n "${namespace}" -o jsonpath='{.status.containerStatuses[0].restartCount}') || return 1
    [ "${restarts}" = 0 ] || return 1
  fi
}

still_ready() {
  local scenario=$1 target=$2 ready=$3
  "${cli}" --kubeconfig "${work_dir}/agent-memlens.kubeconfig" triage -n "${namespace}" --group-by pod -o json --detail full \
    > "${work_dir}/${scenario}-after.json" 2>"${work_dir}/${scenario}-after.err" || return 1
  jq -e --arg pod "${target}" "${ready}" "${work_dir}/${scenario}-after.json" >/dev/null
}

# prove_observable waits until KubeMemLens, read as the read-only identity,
# shows the scenario's incident.
prove_observable() {
  local file=$1 scenario=$2 target=$3 ready=$4 growth_bytes=$5 growth_seconds
  local observed=false
  for _ in $(seq 1 48); do
    if "${cli}" --kubeconfig "${work_dir}/agent-memlens.kubeconfig" triage -n "${namespace}" --group-by pod -o json --detail full \
      > "${work_dir}/${scenario}-triage.json" 2>"${work_dir}/${scenario}-triage.err" &&
      jq -e --arg pod "${target}" "${ready}" "${work_dir}/${scenario}-triage.json" >/dev/null; then
      observed=true
      break
    fi
    sleep 5
  done
  [ "${observed}" = true ] ||
    fail "${scenario}: Pod ${target} did not reach the scenario's ready condition in four minutes; see ${scenario}-triage.json"

  # A scenario about change over time also names how much the target's
  # anonymous memory must grow, as KubeMemLens reports it, and by when.
  growth_seconds=$(jq -r '.growth.withinSeconds // empty' "${file}")
  if [ -n "${growth_bytes}" ]; then
    local first="" now grown=false deadline=$((SECONDS + growth_seconds))
    while [ "${SECONDS}" -lt "${deadline}" ]; do
      now=$(anon_bytes "${target}" "${work_dir}/${scenario}-growth-last.json" 2>"${work_dir}/${scenario}-growth.err" || true)
      if [ -n "${now}" ] && [ -z "${first}" ]; then
        first=${now}
        cp "${work_dir}/${scenario}-growth-last.json" "${work_dir}/${scenario}-growth-first.json"
      fi
      if [ -n "${now}" ] && [ $((now - first)) -ge "${growth_bytes}" ]; then
        grown=true
        break
      fi
      sleep 5
    done
    [ "${grown}" = true ] ||
      fail "${scenario}: anonymous memory of Pod ${target} grew from ${first:-unread} to ${now:-unread} bytes, less than ${growth_bytes} in ${growth_seconds}s; see ${scenario}-growth-last.json"
    "${cli}" --kubeconfig "${work_dir}/agent-memlens.kubeconfig" history pod "${target}" -n "${namespace}" \
      > "${work_dir}/${scenario}-history.txt" 2>"${work_dir}/${scenario}-history.err" ||
      fail "${scenario}: the read-only identity could not read the history of Pod ${target}; see ${scenario}-history.err"
    echo "agent evaluation scenario ${scenario}: anonymous memory grew from ${first} to ${now} bytes"
  fi
}

# settle is the wait on a cluster without KubeMemLens, where nothing can show
# that the incident is observable. The Pods and their scripts are the ones the
# other cluster's check proves, so the incident is taken to exist once every
# Pod has started and the time that check allows a scenario has passed.
settle() {
  local scenario=$1
  kctl wait --for=condition=Ready pod --all -n "${namespace}" --timeout=180s >/dev/null ||
    fail "${scenario}: not every Pod became Ready in three minutes"
  sleep "${settle_seconds}"
}

run_scenario() {
  local file=$1 scenario target ready identity
  scenario=$(jq -r .id "${file}")
  target=$(jq -r .expected.target "${file}")
  ready=$(jq -r .ready "${file}")

  kctl get namespace "${namespace}" >/dev/null 2>&1 && fail "namespace ${namespace} already exists; refusing to reuse it"
  manifest "${file}" > "${work_dir}/${scenario}.json"
  # The namespace was absent a moment ago, so anything there now is ours, even
  # if the apply fails part-way.
  created=true
  kctl apply -f "${work_dir}/${scenario}.json" >/dev/null

  for identity in "${identities[@]}"; do
    tenant_read_make_service_account_kubeconfig "${work_dir}/${identity}.kubeconfig" "${namespace}" "${identity}"
    tenant_read_assert_service_account_identity "${work_dir}/${identity}.kubeconfig" "${context}" "${namespace}" "${identity}" "${scenario} ${identity}"
    prove_read_only "${scenario}" "${identity}" "${work_dir}/${identity}.kubeconfig"
  done

  if [ "${tool_proved}" = false ]; then
    prove_kubectl_tool "${scenario}" "${target}"
    tool_proved=true
  fi

  local growth_bytes
  growth_bytes=$(jq -r '.growth.minAnonBytes // empty' "${file}")
  if [ "${kubememlens}" = installed ]; then
    prove_observable "${file}" "${scenario}" "${target}" "${ready}" "${growth_bytes}"
  else
    settle "${scenario}"
  fi

  prove_fair_baseline "${scenario}" "${file}"

  if [ -n "${while_seeded}" ]; then
    "${while_seeded}" "${scenario}" "${work_dir}/agent-kubectl.kubeconfig" "${work_dir}/agent-memlens.kubeconfig" ||
      fail "${scenario}: the step run while the scenario was seeded failed"
    still_observable "${scenario}" "${target}" "${ready}" "${growth_bytes}" ||
      fail "${scenario}: the scenario changed while it was seeded, so what ran on it may have seen another incident; discard those results. See ${scenario}-after.json"
  fi

  remove_namespace || fail "${scenario}: namespace ${namespace} was not removed"
  created=false
  passed+=("${scenario}")
  if [ "${kubememlens}" = installed ]; then
    echo "agent evaluation scenario ${scenario}: observable and read-only"
  else
    echo "agent evaluation scenario ${scenario}: seeded and read-only on a cluster without KubeMemLens"
  fi
}

files=("${root}"/scenarios/*.json)
if [ -n "${AGENT_EVAL_SCENARIOS:-}" ]; then
  files=()
  for id in ${AGENT_EVAL_SCENARIOS}; do
    if ! [[ "${id}" =~ ^[a-z0-9-]+$ ]] || ! [ -f "${root}/scenarios/${id}.json" ]; then
      fail "AGENT_EVAL_SCENARIOS names no scenario '${id}'"
    fi
    files+=("${root}/scenarios/${id}.json")
  done
fi
for file in "${files[@]}"; do
  run_scenario "${file}"
done

outcome=passed
echo "agent evaluation scenario verification passed"
