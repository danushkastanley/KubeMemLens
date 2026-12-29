#!/usr/bin/env bash

# Runs one arm of a batch of agent runs end to end: for each scenario it seeds
# the scenario, runs the verifier's checks on it, runs that arm's agents,
# checks the scenario did not change meanwhile, and removes it.
#
# The two arms run on different clusters, so this script is run once for each
# with AGENT_EVAL_ARM: kubectl on a cluster that does not have KubeMemLens,
# memlens on one that has. On a cluster with KubeMemLens, `kubectl
# api-resources` shows the kubectl-only agent an API it is refused, which tells
# it a better tool exists. The verifier refuses the wrong kind of cluster.
#
# Seeding, the proofs and the removal are hack/verify-agent-evaluation-kind.sh,
# unchanged; the agents are run.py. This script only joins them, so an agent
# never runs on a scenario that has not just passed the verifier's checks.
#
# It spends money, so it starts nothing by default. It first asks run.py to
# check the whole batch; that prints every run and the acknowledgement that
# names them, and nothing is seeded until AGENT_EVAL_RUN_ACKNOWLEDGE holds it.
#
# Needs what the verifier needs (AGENT_EVAL_CONTEXT, AGENT_EVAL_KUBECONFIG,
# AGENT_EVAL_CLI, AGENT_EVAL_WORKLOAD_IMAGE, AGENT_EVAL_ARTIFACT_DIR and its
# AGENT_EVAL_ACKNOWLEDGE), and:
#
#   AGENT_EVAL_ARM              kubectl or memlens: the arm this cluster is for
#   AGENT_EVAL_MODEL            the model the client is asked for
#   AGENT_EVAL_MAX_BUDGET_USD   spend cap for each run
#   AGENT_EVAL_OUTPUT           new directory outside the repository
#   AGENT_EVAL_SCENARIOS        scenario ids; every scenario when unset
#   AGENT_EVAL_ARMS             "kubectl", "memlens" or both; both when unset
#   AGENT_EVAL_TRIALS           runs of each scenario and arm; 1 when unset
#   AGENT_EVAL_TIMEOUT_SECONDS  time limit for each run; run.py's when unset
#   AGENT_EVAL_CLIENT           the client; claude when unset

set -Eeuo pipefail

here=$(cd "$(dirname "$0")" && pwd)
self="${here}/$(basename "$0")"

fail() {
  echo "agent batch error: $*" >&2
  exit 2
}

# The arguments run.py gets are built from the environment each time, so the
# check before anything is seeded and every scenario's runs name one batch.
run_arguments() {
  local id arm
  local -a scenarios=()
  if [ -n "${AGENT_EVAL_SCENARIOS:-}" ]; then
    for id in ${AGENT_EVAL_SCENARIOS}; do scenarios+=("${id}"); done
  else
    for id in "${here}"/scenarios/*.json; do scenarios+=("$(basename "${id}" .json)"); done
  fi
  arguments=()
  for id in "${scenarios[@]}"; do arguments+=(--scenario "${id}"); done
  for arm in ${AGENT_EVAL_ARMS:-kubectl memlens}; do arguments+=(--arm "${arm}"); done
  arguments+=(--trials "${AGENT_EVAL_TRIALS:-1}" --model "${AGENT_EVAL_MODEL:-}"
    --max-budget-usd "${AGENT_EVAL_MAX_BUDGET_USD:-}" --output "${AGENT_EVAL_OUTPUT:-}"
    --kubectl-tool "${AGENT_EVAL_BATCH_TOOL}" --memlens "${AGENT_EVAL_CLI:-}" --client "${AGENT_EVAL_CLIENT:-claude}")
  if [ -n "${AGENT_EVAL_TIMEOUT_SECONDS:-}" ]; then arguments+=(--timeout-seconds "${AGENT_EVAL_TIMEOUT_SECONDS}"); fi
}

# The verifier runs this script again for each scenario it has seeded and
# checked, with the scenario id and the two identities' kubeconfigs.
if [ -n "${AGENT_EVAL_BATCH_TOOL:-}" ]; then
  [ "$#" -eq 3 ] || fail "the seeded step takes a scenario id and two kubeconfigs"
  run_arguments
  exec python3 "${here}/run.py" "${arguments[@]}" --only "$1" --only-arm "${AGENT_EVAL_ARM}" \
    --kubeconfig-kubectl "$2" --kubeconfig-memlens "$3"
fi

[ "$#" -eq 0 ] || fail "this script takes no arguments; see the comment at its top"
for name in AGENT_EVAL_ARM AGENT_EVAL_MODEL AGENT_EVAL_MAX_BUDGET_USD AGENT_EVAL_OUTPUT AGENT_EVAL_CLI; do
  [ -n "${!name:-}" ] || fail "${name} is required"
done
case "${AGENT_EVAL_ARM}" in
  kubectl) export AGENT_EVAL_KUBEMEMLENS=absent ;;
  memlens) export AGENT_EVAL_KUBEMEMLENS=installed ;;
  *) fail "AGENT_EVAL_ARM must be kubectl or memlens" ;;
esac
case " ${AGENT_EVAL_ARMS:-kubectl memlens} " in
  *" ${AGENT_EVAL_ARM} "*) ;;
  *)
    echo "agent batch: arm ${AGENT_EVAL_ARM} is not part of this batch; nothing to do"
    exit 0
    ;;
esac
command -v go >/dev/null 2>&1 || fail "required command not found: go"

scratch=$(mktemp -d "${TMPDIR:-/tmp}/kube-memlens-agent-batch.XXXXXX")
trap 'rm -rf -- "${scratch:?}"' EXIT
(cd "${here}/../.." && go build -o "${scratch}/kubectl-tool" ./hack/agent-evaluation/kubectl-tool) ||
  fail "the kubectl tool did not build"

export AGENT_EVAL_BATCH_TOOL="${scratch}/kubectl-tool"
run_arguments
if [ -e "${AGENT_EVAL_OUTPUT}" ]; then
  # The batch's other arm has run. Each scenario's runs are still checked
  # against the acknowledgement and the key before they start.
  echo "agent batch: continuing the batch in ${AGENT_EVAL_OUTPUT} with arm ${AGENT_EVAL_ARM}"
else
  # Exits 2, having printed the batch and what would acknowledge it, unless
  # the acknowledgement and the key are there. Nothing has touched the cluster.
  python3 "${here}/run.py" "${arguments[@]}" --preflight
fi

AGENT_EVAL_WHILE_SEEDED="${self}" "${here}/../verify-agent-evaluation-kind.sh"
echo "agent batch: arm ${AGENT_EVAL_ARM} finished; results are in ${AGENT_EVAL_OUTPUT}"
