#!/usr/bin/env bash

# Seeds the memory scenarios in ADR 0035 into one disposable namespace and
# checks that triage ranks them: an OOM loop first, Pods near their limit
# listed, page cache, large anonymous memory and idle Pods counted but not
# listed, and the same findings for a namespace viewer.

set -Eeuo pipefail

required_acknowledgement=run-and-remove-kube-memlens-triage-scenarios
context=${TRIAGE_CONTEXT:-}
kubeconfig=${TRIAGE_KUBECONFIG:-${KUBECONFIG:-}}
cli=${TRIAGE_CLI:-}
image=${TRIAGE_WORKLOAD_IMAGE:-}
artifact_dir=${TRIAGE_ARTIFACT_DIR:-}
namespace=kube-memlens-triage
viewer=triage-viewer
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-triage.XXXXXX")
created=false
outcome=failed

fail() {
  echo "triage scenario error: $*" >&2
  exit 1
}

for command in kubectl jq; do
  command -v "${command}" >/dev/null 2>&1 || fail "required command not found: ${command}"
done
[ "${TRIAGE_ACKNOWLEDGE:-}" = "${required_acknowledgement}" ] || fail "set TRIAGE_ACKNOWLEDGE=${required_acknowledgement}"
[ -n "${context}" ] || fail "TRIAGE_CONTEXT is required"
[ -f "${kubeconfig}" ] || fail "TRIAGE_KUBECONFIG must be a file"
[ -x "${cli}" ] || fail "TRIAGE_CLI must be executable"
[[ "${image}" =~ @sha256:[a-f0-9]{64}$ ]] || fail "TRIAGE_WORKLOAD_IMAGE must be digest-pinned"
[ -n "${artifact_dir}" ] || fail "TRIAGE_ARTIFACT_DIR is required"

kctl() { kubectl --kubeconfig "${kubeconfig}" --context "${context}" "$@"; }
# shellcheck source=hack/lib/tenant-read-identity.sh
source "$(dirname "$0")/lib/tenant-read-identity.sh"

cleanup() {
  local status=$?
  # bash 3.2, the macOS default, leaves $? at 0 here when the script died on an
  # unbound variable. Only the script's last step sets outcome=passed, so
  # anything else is a failure whatever $? says.
  if [ "${outcome}" != passed ] && [ "${status}" -eq 0 ]; then
    status=1
  fi
  trap - EXIT
  mkdir -p "${artifact_dir}"
  # The fixture names are fixed and carry no cluster identity, so the triage
  # output is kept as evidence whether the run passed or failed.
  cp "${work_dir}"/triage-*.json "${work_dir}"/triage-*.txt "${artifact_dir}/" 2>/dev/null || true
  if [ "${status}" -ne 0 ]; then
    kctl get pods -n "${namespace}" -o wide > "${artifact_dir}/pods.txt" 2>&1 || true
  fi
  if [ "${created}" = true ]; then
    kctl delete namespace "${namespace}" --wait=true --timeout=2m >/dev/null 2>&1 || status=1
  fi
  jq -n --arg outcome "${outcome}" \
    '{schemaVersion: 1, outcome: $outcome,
      checks: ["oom loop ranked first", "anonymous memory near limit listed", "tmpfs near limit listed with shmem",
               "page cache counted, not listed", "large anonymous memory counted, not listed", "idle Pods not listed",
               "full detail defines the fields it carries",
               "namespace viewer sees the same findings with Pod-derived coverage"]}' > "${artifact_dir}/summary.json"
  rm -rf -- "${work_dir}"
  exit "${status}"
}
trap cleanup EXIT

kctl get namespace "${namespace}" >/dev/null 2>&1 && fail "namespace ${namespace} already exists; refusing to reuse it"

# pod writes one Pod: name, memory limit, the shell command, and an optional
# emptyDir medium ("Memory" or "disk"). The command goes in a YAML
# single-quoted string, so it must not contain a single quote. A CPU limit
# keeps busy loops cheap.
pod() {
  local name=$1 limit=$2 command=$3 medium=${4:-}
  cat <<YAML
---
apiVersion: v1
kind: Pod
metadata:
  name: ${name}
  namespace: ${namespace}
spec:
  automountServiceAccountToken: false
  securityContext: {runAsNonRoot: true, runAsUser: 65532, runAsGroup: 65532, fsGroup: 65532, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: app
      image: ${image}
      command: ["sh", "-c", '${command}']
      resources:
        requests: {memory: ${limit}, cpu: 10m}
        limits: {memory: ${limit}, cpu: 100m}
      securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: ["ALL"]}}
YAML
  if [ -n "${medium}" ]; then
    local volume_medium='{}'
    [ "${medium}" = Memory ] && volume_medium='{medium: Memory, sizeLimit: 64Mi}'
    cat <<YAML
      volumeMounts: [{name: scratch, mountPath: /scratch}]
  volumes:
    - name: scratch
      emptyDir: ${volume_medium}
YAML
  fi
}

{
  cat <<YAML
apiVersion: v1
kind: Namespace
metadata:
  name: ${namespace}
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ${viewer}
  namespace: ${namespace}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: kube-memlens-namespace-viewer
  namespace: ${namespace}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: kube-memlens-namespace-viewer}
subjects: [{kind: ServiceAccount, name: ${viewer}, namespace: ${namespace}}]
YAML
  # Grows anonymous memory by about 1 MiB a second until the OOM killer ends
  # it, so the restarted container lives long enough to be observed.
  # shellcheck disable=SC2016 # The command expands inside the Pod, not here.
  pod oom-loop 64Mi 'chunk=$(printf %1048576s x); s=; while :; do s=$s$chunk; sleep 1; done'
  # Holds 58 MiB of anonymous memory in one buffer, under a 64 MiB limit.
  pod anon-tight 64Mi 'exec dd if=/dev/zero of=/dev/null bs=60817408 count=1000000000'
  # Fills a memory-backed emptyDir to 58 MiB under a 64 MiB limit.
  pod tmpfs-near-limit 64Mi 'dd if=/dev/zero of=/scratch/fill bs=1048576 count=58 && exec sleep 3600' Memory
  # Writes and re-reads 64 MiB on disk: page cache, well under 256 MiB.
  pod cache-heavy 256Mi 'dd if=/dev/zero of=/scratch/file bs=1048576 count=64 && sync && while :; do cat /scratch/file >/dev/null; sleep 5; done' disk
  # Holds 80 MiB of anonymous memory, well under a 128 MiB limit.
  pod anon-large 128Mi 'exec dd if=/dev/zero of=/dev/null bs=83886080 count=1000000000'
  for index in $(seq 0 19); do
    pod "idle-${index}" 32Mi 'exec sleep 3600'
  done
} > "${work_dir}/scenarios.yaml"
# The namespace was absent a moment ago, so anything there now is ours, even
# if the apply fails part-way.
created=true
kctl apply -f "${work_dir}/scenarios.yaml" >/dev/null

# ranked holds when every scenario is where ADR 0035 says it should be.
ranked='
  .kind == "TriageReport" and .data.summary.podsSeen >= 25 and
  (.data.findings[0].target.name == "oom-loop" and .data.findings[0].diagnosis == "oom-risk") and
  any(.data.findings[]; .target.name == "anon-tight" and .diagnosis == "limit-risk") and
  any(.data.findings[]; .target.name == "tmpfs-near-limit" and .diagnosis == "limit-risk" and (.numbers.shmemBytes // 0) > 0) and
  all(.data.findings[]; .target.name | test("^(cache-heavy|anon-large|idle-)") | not) and
  (.data.summary.notListedByDiagnosis["cache-heavy"] // 0) >= 1 and
  (.data.summary.notListedByDiagnosis["rss-heavy"] // 0) >= 1'

wait_for_ranking() {
  local label=$1
  shift
  for _ in $(seq 1 48); do
    if "$@" triage -n "${namespace}" --group-by pod -o json > "${work_dir}/triage-${label}.json" 2>"${work_dir}/triage-${label}.err" &&
      jq -e "${ranked}" "${work_dir}/triage-${label}.json" >/dev/null; then
      return 0
    fi
    sleep 5
  done
  return 1
}

wait_for_ranking operator "${cli}" --kubeconfig "${kubeconfig}" --context "${context}" ||
  fail "triage did not rank the seeded scenarios as ADR 0035 expects; see triage-operator.json"
"${cli}" --kubeconfig "${kubeconfig}" --context "${context}" triage -n "${namespace}" > "${work_dir}/triage-operator.txt"
grep -q '^Pods seen: ' "${work_dir}/triage-operator.txt" || fail "triage text output has no summary line"

# Full detail carries a glossary for the fields it holds and no others: the
# tmpfs Pod's shmem is defined, and a deep document defines no working set.
"${cli}" --kubeconfig "${kubeconfig}" --context "${context}" triage -n "${namespace}" --group-by pod -o json --detail full \
  > "${work_dir}/triage-full.json" || fail "triage --detail full failed"
jq -e '(.data.findings | length) > 0' "${work_dir}/triage-full.json" >/dev/null ||
  fail "triage --detail full listed no findings a moment after the ranking held; see triage-full.json"
jq -e '(.glossary.shmemBytes.definition | length) > 0 and (.glossary.fileCacheBytes.doesNotProve | length) > 0 and
  (.glossary["memory.limit.bytes"].source | length) > 0 and (.glossary | has("workingSetBytes") | not)' \
  "${work_dir}/triage-full.json" >/dev/null ||
  fail "triage --detail full did not define the fields it carries; see the glossary in triage-full.json"
jq -e '.glossary == null' "${work_dir}/triage-operator.json" >/dev/null ||
  fail "triage summary detail carries a glossary; the default document must stay small"

tenant_read_make_service_account_kubeconfig "${work_dir}/viewer.json" "${namespace}" "${viewer}"
wait_for_ranking viewer "${cli}" --kubeconfig "${work_dir}/viewer.json" ||
  fail "a namespace viewer did not see the same triage ranking; see triage-viewer.json"
jq -e '.coverage.nodesExpected == null' "${work_dir}/triage-viewer.json" >/dev/null ||
  fail "a namespace viewer's triage claimed collector Node coverage"

outcome=passed
echo "triage scenario verification passed"
